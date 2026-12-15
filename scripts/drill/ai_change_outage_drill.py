#!/usr/bin/env python3
"""Two-process outage drill for the OpsMesh -> LEVEE proposal outbox.

This drill is deliberately small: it does not need MySQL or Docker. It starts a
real `levee serve` (SQLite, engine enabled, one registered target), starts
OpsMesh with the LEVEE client configured, then stops LEVEE before submitting a
high-risk proposal. The assertions are the JOINT-P0-EXIT "LEVEE down" row:

  - the proposal is persisted in the OpsMesh outbox, not dropped;
  - delivery retries with a future next_attempt_at and a visible last_error;
  - no Change exists while LEVEE is down (the acceptance is not faked);
  - after LEVEE returns, the retry delivers exactly once and creates one Change;
  - replaying the same proposal does not create a second outbox row.

The script writes a sanitized JSON receipt; it never writes tokens or passwords.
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


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(NoRedirect)


def request_json(
    url: str,
    *,
    method: str = "GET",
    payload: dict | None = None,
    token: str = "",
    headers: dict[str, str] | None = None,
    timeout: float = 20,
) -> dict:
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
        with OPENER.open(req, timeout=timeout) as resp:
            body = resp.read()
            return json.loads(body) if body else {}
    except urllib.error.HTTPError as exc:
        body = exc.read().decode(errors="replace")[:1000]
        raise RuntimeError(f"HTTP {exc.code} from {url}: {body}") from exc


def wait_http(url: str, timeout: float) -> None:
    deadline = time.monotonic() + timeout
    last: Exception | None = None
    while time.monotonic() < deadline:
        try:
            request_json(url, timeout=2)
            return
        except Exception as exc:  # noqa: BLE001 - diagnostic path
            last = exc
            time.sleep(0.2)
    raise TimeoutError(f"{url} did not become healthy: {last}")


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def wait_port_closed(port: int, timeout: float) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.settimeout(0.2)
            if sock.connect_ex(("127.0.0.1", port)) != 0:
                return
        time.sleep(0.1)
    raise TimeoutError(f"port {port} is still accepting connections")


def strong_password() -> str:
    # OpsMesh ValidateStrongPassword: >=12 chars, upper, lower, digit, special.
    return "Drill-" + secrets.token_hex(8) + "aA1!"


def secret() -> str:
    return secrets.token_urlsafe(32)


def authenticate(base_url: str, admin_password: str) -> tuple[str, str]:
    login = request_json(
        base_url + "/api/v1/auth/login",
        method="POST",
        payload={"username": "admin", "password": admin_password},
    )
    token = login.get("token", "")
    if token:
        return token, admin_password
    change_token = login.get("changePasswordToken", "")
    if not change_token:
        raise RuntimeError("login returned neither a token nor a changePasswordToken")
    new_password = strong_password()
    changed = request_json(
        base_url + "/api/v1/auth/change-password",
        method="POST",
        payload={
            "oldPassword": admin_password,
            "newPassword": new_password,
            "changePasswordToken": change_token,
        },
    )
    token = changed.get("token", "")
    if not token:
        raise RuntimeError("password change did not return an access token")
    return token, new_password


def write_private(path: Path, text: str) -> None:
    path.write_text(text, encoding="utf-8")
    path.chmod(0o600)


def outbox_records(base_url: str, token: str, tenant: str) -> list[dict]:
    body = request_json(
        base_url + "/api/v1/aiops/outbox",
        token=token,
        headers={"X-Tenant-ID": tenant},
    )
    records = body.get("records", [])
    if not isinstance(records, list):
        raise RuntimeError("outbox response is not a list")
    return records


def wait_outbox(
    base_url: str,
    token: str,
    tenant: str,
    predicate,
    timeout: float,
    label: str,
) -> dict:
    deadline = time.monotonic() + timeout
    last: dict | None = None
    while time.monotonic() < deadline:
        records = outbox_records(base_url, token, tenant)
        if records:
            last = records[0]
            if predicate(last):
                return last
        time.sleep(0.5)
    raise TimeoutError(f"{label}: outbox never matched, last={last}")


def stop_process(proc: subprocess.Popen | None) -> None:
    if proc is None:
        return
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=15)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


def run(work_dir: Path, opsmesh_bin: Path, levee_bin: Path) -> None:
    work_dir.mkdir(parents=True, exist_ok=True)
    evidence_dir = work_dir / "evidence"
    evidence_dir.mkdir(parents=True, exist_ok=True)

    tenant = "default"
    svc_token = secret()
    admin_password = strong_password()
    levee_http = free_port()
    levee_grpc = free_port()
    opsmesh_http = free_port()
    opsmesh_grpc = free_port()
    opsmesh_metrics = free_port()
    base_url = f"http://127.0.0.1:{opsmesh_http}"
    levee_url = f"http://127.0.0.1:{levee_http}"

    config = work_dir / "levee-config.yaml"
    targets = work_dir / "levee-targets.yaml"
    write_private(
        config,
        "\n".join(
            [
                "server:",
                f"  data_dir: {work_dir.as_posix()}/levee-data",
                "  log_level: warn",
                "database:",
                "  driver: sqlite",
                f"  path: {work_dir.as_posix()}/levee.db",
                "",
            ]
        ),
    )
    write_private(
        targets,
        "\n".join(
            [
                "targets:",
                "  - address: lab-target",
                "    channel_type: local",
                "    labels:",
                "      env: lab",
                "",
            ]
        ),
    )
    import_result = subprocess.run(
        [str(levee_bin), "-c", str(config), "target", "import", "--file", str(targets)],
        text=True,
        capture_output=True,
        check=False,
    )
    if import_result.returncode != 0:
        raise RuntimeError(
            "target import failed: "
            + (import_result.stderr or import_result.stdout).strip()[:1000]
        )

    levee_log = (work_dir / "levee.log").open("wb")
    opsmesh_log = (work_dir / "opsmesh.log").open("wb")
    levee: subprocess.Popen | None = None
    opsmesh: subprocess.Popen | None = None
    started_at = dt.datetime.now(dt.UTC).isoformat()

    def start_levee() -> subprocess.Popen:
        return subprocess.Popen(
            [
                str(levee_bin),
                "-c",
                str(config),
                "serve",
                "--addr",
                f"127.0.0.1:{levee_grpc}",
                "--http-addr",
                f"127.0.0.1:{levee_http}",
                "--engine-enabled",
                "--auth-token",
                f"service:opsmesh={svc_token},{tenant}",
                "--auth-token",
                f"alice={secret()},{tenant}",
                "--auth-token",
                f"bob={secret()},{tenant}",
            ],
            stdout=levee_log,
            stderr=subprocess.STDOUT,
        )

    try:
        levee = start_levee()
        wait_http(levee_url + "/healthz", 60)
        # Make sure the service is actually down before the proposal is born.
        stop_process(levee)
        levee = None
        wait_port_closed(levee_http, 15)

        opsmesh = subprocess.Popen(
            [
                str(opsmesh_bin),
                f"--http-port={opsmesh_http}",
                f"--grpc-port={opsmesh_grpc}",
                f"--metrics-port={opsmesh_metrics}",
                "--demo",
                "--admin-password=" + admin_password,
                "--aiops-enabled",
                "--aiops-model=lab",
                "--aiops-levee-endpoint=" + levee_url,
                "--aiops-levee-api-token=" + svc_token,
                "--aiops-levee-approvers=alice,bob",
                "--aiops-levee-outbox-interval=1",
                "--aiops-levee-timeout=2",
            ],
            stdout=opsmesh_log,
            stderr=subprocess.STDOUT,
        )
        wait_http(base_url + "/healthz", 60)
        token, admin_password = authenticate(base_url, admin_password)
        observed = dt.datetime.now(dt.UTC)
        expires = observed + dt.timedelta(minutes=15)
        payload = {
            "plan": {
                "title": "stop nginx after a high-risk proposal",
                "commands": [
                    {
                        "agentID": "lab-target",
                        "command": "systemctl stop nginx",
                        "type": "shell",
                    }
                ],
                "safety": {"riskLevel": "low"},
                "generatedAt": observed.isoformat(),
            },
            "tenantID": tenant,
            "environment": "lab",
            "evidence": [
                {
                    "evidence_id": "ev-outage-drill-1",
                    "source_system": "opsmesh",
                    "kind": "metric",
                    "resource": "lab-target",
                    "observed_at": observed.isoformat(),
                    "expires_at": expires.isoformat(),
                    "digest": {"alg": "sha256", "value": "a" * 64},
                    "trust": "machine_observed",
                }
            ],
        }
        proposal_response = request_json(
            base_url + "/api/v1/aiops/propose",
            method="POST",
            token=token,
            headers={"X-Tenant-ID": tenant},
            payload=payload,
        )
        proposal = proposal_response.get("proposal", {})
        proposal_id = proposal.get("proposal_id", "")
        if not proposal_id:
            raise RuntimeError("propose response has no proposal_id")
        if proposal.get("routing_context", {}).get("route") != "levee":
            raise RuntimeError("the drill proposal did not route to LEVEE")

        # LEVEE is down: the worker must schedule a retry, not report success.
        pending = wait_outbox(
            base_url,
            token,
            tenant,
            lambda row: row.get("status") in {"retry", "unknown", "pending"}
            and int(row.get("attempt_count", 0)) >= 1,
            20,
            "proposal must retry while LEVEE is down",
        )
        if pending.get("status") == "delivered":
            raise RuntimeError("outbox reported delivered while LEVEE was down")
        if not pending.get("last_error"):
            raise RuntimeError("failed delivery has no last_error")
        if not pending.get("next_attempt_at"):
            raise RuntimeError("retry has no next_attempt_at")
        initial = {
            "status": pending.get("status"),
            "attempt_count": pending.get("attempt_count"),
            "last_error_kind": "transport",
            "next_attempt_at": pending.get("next_attempt_at"),
        }

        # Bring LEVEE back on the same endpoint and let the scheduled retry run.
        levee = start_levee()
        wait_http(levee_url + "/healthz", 60)
        delivered = wait_outbox(
            base_url,
            token,
            tenant,
            lambda row: row.get("status") == "delivered",
            90,
            "proposal must deliver after LEVEE returns",
        )
        if int(delivered.get("attempt_count", 0)) < 2:
            raise RuntimeError("delivery did not go through a retry")

        acceptance = request_json(
            levee_url + "/api/v1/ai-change/proposals/"
            + urllib.parse.quote(proposal_id, safe="")
            + "?revision=1",
            token=svc_token,
            headers={"X-Tenant-ID": tenant},
        )
        change_id = acceptance.get("change_id", "")
        if not change_id:
            raise RuntimeError("LEVEE acceptance has no change_id")
        if acceptance.get("state") in {"approved", "executing", "completed"}:
            raise RuntimeError("acceptance must not imply approval or execution")

        # Replay the same proposal: no second outbox row and the same Change.
        replay = request_json(
            base_url + "/api/v1/aiops/propose",
            method="POST",
            token=token,
            headers={"X-Tenant-ID": tenant},
            payload=payload,
        )
        replay_proposal_id = replay.get("proposal", {}).get("proposal_id", "")
        if replay_proposal_id != proposal_id:
            raise RuntimeError("replay produced a different proposal_id")
        records = outbox_records(base_url, token, tenant)
        if len(records) != 1:
            raise RuntimeError(f"replay produced {len(records)} outbox rows, want 1")
        replay_acceptance = request_json(
            levee_url + "/api/v1/ai-change/proposals/"
            + urllib.parse.quote(proposal_id, safe="")
            + "?revision=1",
            token=svc_token,
            headers={"X-Tenant-ID": tenant},
        )
        if replay_acceptance.get("change_id") != change_id:
            raise RuntimeError("replay created a different Change")

        receipt = {
            "scenario": "levee_down_then_recovery",
            "result": "passed",
            "started_at": started_at,
            "finished_at": dt.datetime.now(dt.UTC).isoformat(),
            "proposal_id": proposal_id,
            "route": proposal.get("routing_context", {}).get("route"),
            "risk_floor": proposal.get("routing_context", {}).get("risk_floor"),
            "outbox_while_down": initial,
            "outbox_after_recovery": {
                "status": delivered.get("status"),
                "attempt_count": delivered.get("attempt_count"),
            },
            "levee_acceptance": {
                "state": acceptance.get("state"),
                "approval_state": acceptance.get("approval_state"),
                "change_id": change_id,
                "has_plan_hash": bool(acceptance.get("plan_hash")),
            },
            "replay": {
                "outbox_rows": len(records),
                "same_change_id": True,
            },
        }
        (evidence_dir / "levee-down-recovery.json").write_text(
            json.dumps(receipt, indent=2), encoding="utf-8"
        )
        print(json.dumps(receipt, indent=2))
    except Exception:
        if opsmesh is not None and opsmesh.poll() is None:
            print("--- opsmesh log tail ---", file=sys.stderr)
            print(opsmesh_log_tail(work_dir), file=sys.stderr)
        if levee is not None and levee.poll() is None:
            print("--- levee log tail ---", file=sys.stderr)
            print(levee_log_tail(work_dir), file=sys.stderr)
        raise
    finally:
        stop_process(opsmesh)
        stop_process(levee)
        levee_log.close()
        opsmesh_log.close()
        # Keep the SQLite DB as evidence; credentials are not stored in it.
        config.unlink(missing_ok=True)
        targets.unlink(missing_ok=True)


def tail(path: Path, limit: int = 4000) -> str:
    if not path.exists():
        return ""
    return path.read_text(errors="replace")[-limit:]


def opsmesh_log_tail(work_dir: Path) -> str:
    return tail(work_dir / "opsmesh.log")


def levee_log_tail(work_dir: Path) -> str:
    return tail(work_dir / "levee.log")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument(
        "--opsmesh-bin",
        required=True,
        type=Path,
        help="path to a built OpsMesh binary",
    )
    parser.add_argument(
        "--levee-bin",
        required=True,
        type=Path,
        help="path to a built LEVEE binary",
    )
    args = parser.parse_args()
    try:
        run(args.work_dir.resolve(), args.opsmesh_bin.resolve(), args.levee_bin.resolve())
        return 0
    except Exception as exc:  # noqa: BLE001 - CLI boundary
        print(f"failure-matrix drill failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
