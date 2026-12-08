#!/usr/bin/env python3
"""End-to-end replica governance lab: evidence -> proposal -> L2 -> resolution.

Linux only by design: LEVEE's local channel refuses command execution on
Windows, and the mysql module needs a real mysql client plus a login shell.
The suite runs on a GitHub-hosted runner, not on the Windows development host.
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

from mysql_replication_lab import Lab, parse_replica_status


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(NoRedirect)


def request_json(url: str, *, method: str = "GET", payload: dict | None = None, token: str = "", headers: dict[str, str] | None = None) -> dict:
    parsed = urllib.parse.urlparse(url)
    if parsed.scheme != "http" or parsed.hostname != "127.0.0.1":
        raise ValueError("only http://127.0.0.1 lab endpoints are allowed")
    data = json.dumps(payload).encode() if payload is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    if data is not None:
        req.add_header("Content-Type", "application/json")
    if token:
        req.add_header("Authorization", f"Bearer {token}")
    for key, value in (headers or {}).items():
        req.add_header(key, value)
    try:
        with OPENER.open(req, timeout=20) as resp:
            return json.loads(resp.read())
    except urllib.error.HTTPError as exc:
        body = exc.read().decode(errors="replace")[:1000]
        raise RuntimeError(f"HTTP {exc.code} from {url}: {body}") from exc


def wait_health(url: str, timeout: int = 150) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            request_json(url)
            return
        except Exception:
            time.sleep(1)
    raise TimeoutError("OpsMesh did not become healthy")


def free_port() -> int:
    """Reserve an ephemeral localhost port, then release it for the child."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def strong_password() -> str:
    # ValidateStrongPassword: >=12 chars, upper, lower, digit and special.
    return "Lab-" + secrets.token_hex(8) + "aA1!"


def authenticate(base_url: str, admin_password: str) -> str:
    login = request_json(
        base_url + "/api/v1/auth/login", method="POST",
        payload={"username": "admin", "password": admin_password},
    )
    token = login.get("token", "")
    if token:
        return token
    change_token = login.get("changePasswordToken", "")
    if not change_token:
        raise RuntimeError("login returned neither a token nor a changePasswordToken")
    changed = request_json(
        base_url + "/api/v1/auth/change-password", method="POST",
        payload={
            "oldPassword": admin_password,
            "newPassword": strong_password(),
            "changePasswordToken": change_token,
        },
    )
    token = changed.get("token", "")
    if not token:
        raise RuntimeError("password change did not return an access token")
    return token


def map_container_hosts(lab: Lab) -> None:
    for name in lab.names.values():
        proc = subprocess.run(
            ["docker", "inspect", "-f", "{{range.NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name],
            text=True, capture_output=True, check=True,
        )
        ip = proc.stdout.strip()
        subprocess.run(["sudo", "tee", "-a", "/etc/hosts"], input=f"{ip} {name}\n", text=True, check=True)


def create_api_key(base_url: str, tenant: str, name: str, scopes: list[str], token: str) -> str:
    resp = request_json(
        base_url + "/api/v1/apikeys", method="POST", token=token,
        headers={"X-Tenant-ID": tenant},
        payload={"name": name, "scopes": scopes},
    )
    key = resp.get("plainKey", "")
    if not key:
        raise RuntimeError(f"API key creation for {name} returned no plaintext key")
    return key


def run(work_dir: Path, image: str, opsmesh_bin: str, levee_dir: Path) -> None:
    lab = Lab(work_dir, image)
    opsmesh = None
    my_cnf = Path.home() / ".my.cnf"
    previous_cnf = my_cnf.read_bytes() if my_cnf.exists() else None
    opsmesh_log = work_dir / "opsmesh.log"
    try:
        lab.start()
        raw_status = lab.create_backlog()
        # B is the already-promoted candidate: stop its replication and make it
        # writable before asking LEVEE to repoint C. The switch module refuses a
        # read-only candidate by design.
        lab.mysql("b", "STOP REPLICA; SET GLOBAL super_read_only=OFF; SET GLOBAL read_only=OFF;")
        writable = lab.mysql("b", "SELECT @@GLOBAL.read_only, @@GLOBAL.super_read_only", scalar=True).split()
        if writable != ["0", "0"]:
            raise AssertionError(f"candidate B is not writable after promotion: {writable}")
        http_port = free_port()
        grpc_port = free_port()
        base_url = f"http://127.0.0.1:{http_port}"
        tenant = "default"
        admin_password = strong_password()
        with opsmesh_log.open("wb") as log:
            opsmesh = subprocess.Popen([
                opsmesh_bin,
                f"--http-port={http_port}", f"--grpc-port={grpc_port}",
                # Demo mode seeds alert-demo-1 (a real alert row for the
                # Resolution contract). The explicit password is honored in demo
                # mode, so the lab never uses the public seed password, and all
                # setup calls authenticate with a real JWT.
                "--demo", "--admin-password=" + admin_password,
                "--aiops-enabled", "--aiops-model=lab", "--aiops-levee-approvers=alice,bob",
            ], stdout=log, stderr=subprocess.STDOUT)
        wait_health(base_url + "/healthz")
        admin_token = authenticate(base_url, admin_password)
        service_key = create_api_key(base_url, tenant, "levee-resolution-lab", ["levee:resolution"], admin_token)
        observed = dt.datetime.now(dt.UTC)
        response = request_json(
            base_url + "/api/v1/aiops/propose", method="POST", token=admin_token,
            headers={"X-Tenant-ID": tenant},
            payload={
                "plan": {
                    "title": "replica switch after relay backlog",
                    "commands": [{"agentID": lab.names["c"], "command": "mysqladmin ping", "type": "shell"}],
                    "safety": {"riskLevel": "low"},
                    "generatedAt": observed.isoformat(),
                },
                "tenantID": "default",
                "environment": "lab",
                "mysqlReplication": {
                    "rawStatus": raw_status,
                    "resource": lab.names["c"],
                    "observedAt": observed.isoformat(),
                    "expiresAt": (observed + dt.timedelta(minutes=15)).isoformat(),
                },
                "replicaSwitch": {"targetHost": lab.names["c"], "newPrimary": lab.names["b"]},
            },
        )
        proposal = response["proposal"]
        proposal_path = lab.evidence_dir / "proposal.json"
        proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")

        my_cnf.write_text(f"[client]\nuser=root\npassword={lab.root_password}\n", encoding="utf-8")
        my_cnf.chmod(0o600)
        map_container_hosts(lab)
        levee_work = work_dir / "levee"
        levee_work.mkdir(parents=True, exist_ok=True)
        env = os.environ.copy()
        env.update({
            # The LEVEE checkout is nested under the OpsMesh workspace, which
            # has a go.work that does not include it. Without this, Go finds the
            # parent workspace from levee/ and refuses every LEVEE import.
            "GOWORK": "off",
            "LEVEE_LAB_WORKDIR": str(levee_work),
            "LEVEE_LAB_PROPOSAL": str(proposal_path),
            "LEVEE_LAB_TARGET": lab.names["c"],
            "LEVEE_LAB_NEW_PRIMARY": lab.names["b"],
            "LEVEE_LAB_ALERT_ID": "alert-demo-1",
            "OPSMESH_URL": base_url,
            "OPSMESH_API_KEY": service_key,
            "OPSMESH_READ_TOKEN": admin_token,
            "OPSMESH_TENANT": tenant,
        })
        subprocess.run([
            "go", "run", "scripts/drill/mysql_replica_governance.go",
            "scripts/drill/approval_store.go",
        ], cwd=levee_dir, env=env, check=True)

        fields = lab.mysql("c", "SHOW REPLICA STATUS\\G")
        if lab.names["b"] not in fields:
            raise AssertionError("C does not follow the approved new primary")
        if lab.row_count("c") != 9:
            raise AssertionError("C did not drain the relay backlog before repointing")
        lab.mysql("b", "INSERT INTO lab.events(payload) VALUES ('post-switch-proof')")
        lab.wait_for("C to receive a write from the new primary", lambda: lab.row_count("c") == 10)
        post_fields = parse_replica_status(fields)
        verification = {
            "proposal_id": proposal["proposal_id"],
            "new_primary": lab.names["b"],
            "target": lab.names["c"],
            "source_host_after_switch": post_fields.get("Source_Host", post_fields.get("Master_Host", "")),
            "io_running_after_switch": post_fields.get("Replica_IO_Running", post_fields.get("Slave_IO_Running", "")),
            "sql_running_after_switch": post_fields.get("Replica_SQL_Running", post_fields.get("Slave_SQL_Running", "")),
            "row_count_after_switch": lab.row_count("c"),
            "resolution": "delivered",
        }
        (lab.evidence_dir / "governance-verification.json").write_text(
            json.dumps(verification, indent=2), encoding="utf-8",
        )
        print("governance lab passed: proposal, two approvals, switch, verification and resolution")
    except Exception:
        # Bounded diagnostics: the exact GTID sets are the only way to explain a
        # candidate-coverage refusal without guessing. No credentials involved.
        for role in ("a", "b", "c"):
            try:
                gtid = lab.mysql(role, "SELECT @@GLOBAL.gtid_executed", scalar=True)
                print(f"{role}: rows={lab.row_count(role)} gtid_executed={gtid}", file=sys.stderr)
            except Exception as exc:
                print(f"{role}: diagnostics unavailable: {exc}", file=sys.stderr)
        if opsmesh_log.exists():
            print(f"--- opsmesh log ---\n{opsmesh_log.read_text(errors='replace')[-4000:]}", file=sys.stderr)
        raise
    finally:
        if opsmesh is not None:
            opsmesh.terminate()
            try:
                opsmesh.wait(timeout=15)
            except subprocess.TimeoutExpired:
                opsmesh.kill()
        if previous_cnf is None:
            my_cnf.unlink(missing_ok=True)
        else:
            my_cnf.write_bytes(previous_cnf)
        subprocess.run(["sudo", "sed", "-i", f"/{lab.prefix}/d", "/etc/hosts"], check=False)
        lab.cleanup()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument("--image", default=os.environ.get("MYSQL_IMAGE", "mysql:8.4"))
    parser.add_argument("--opsmesh-bin", default=os.environ.get("OPSMESH_BIN", "opsmesh"))
    parser.add_argument("--levee-dir", default=os.environ.get("LEVEE_DIR", "levee"), type=Path)
    args = parser.parse_args()
    try:
        run(args.work_dir, args.image, args.opsmesh_bin, args.levee_dir.resolve())
        return 0
    except Exception as exc:
        print(f"governance lab failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
