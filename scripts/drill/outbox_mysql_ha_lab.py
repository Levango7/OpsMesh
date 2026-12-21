#!/usr/bin/env python3
"""Two-process MySQL outbox HA lab (lease takeover + epoch fencing).

Starts a fresh isolated MySQL container, a stub LEVEE acceptance endpoint and
TWO real opsmesh control-plane processes sharing that MySQL database. The
proposal outbox worker in each process is the production code path
(startProposalOutboxLoop); only the environment differs (isolated lab, no
production traffic, no AWS).

Scenarios:
  1. live_lease_exactly_once — two live worker processes, one durable MySQL
     lease: the first delivery is held by the stub while the second process
     polls, proving the lease keeps it out; after release exactly one delivery
     is accepted and neither process replays the terminal row.
  2. crash_lease_takeover — both workers are killed (SIGKILL) while a delivery
     is held by the stub; the row stays 'sending' and leased. Once the real
     MySQL lease expires, a fresh opsmesh process reclaims the row with lease
     epoch 2 and completes the delivery; the dead attempt never completes and
     the terminal row is not replayed.

Evidence (sanitized, no credentials/DSNs) is written to
<work-dir>/outbox-ha-evidence.json. Exit code 0 only when every checked
scenario passes.
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import http.server
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request

TENANT = "default"
LEASE_GRACE_SECONDS = 3.0
POLL_INTERVAL_SECONDS = 1.0

# Bounded SHOW REPLICA STATUS observation (relay backlog, SQL thread stopped)
# used to obtain a high-risk routed ChangeProposal from the real /propose path.
RAW_REPLICA_STATUS = """*************************** 1. row ***************************
             Source_Host: db-primary-a
           Source_User: repl
      Replica_IO_Running: Yes
     Replica_SQL_Running: No
      Seconds_Behind_Source: 42
          Retrieved_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-12
           Executed_Gtid_Set: 3e11fa47-71ca-11e1-9e33-c80aa9429562:1-10
             Auto_Position: 1
"""


def utc_now() -> dt.datetime:
    return dt.datetime.now(dt.UTC)


def rfc3339(value: dt.datetime) -> str:
    return value.astimezone(dt.UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def parse_rfc3339(value: str) -> dt.datetime:
    parsed = dt.datetime.fromisoformat(value.replace("Z", "+00:00"))
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=dt.UTC)
    return parsed.astimezone(dt.UTC)


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def strong_password() -> str:
    return "Lab-" + secrets.token_hex(8) + "aA1!"


# ---------------------------------------------------------------------------
# Proposal digest (same RFC 8785 canonical JSON as proto.ComputeProposalDigest)
# ---------------------------------------------------------------------------

def jcs_canonical(value) -> str:
    if value is None:
        return "null"
    if value is True:
        return "true"
    if value is False:
        return "false"
    if isinstance(value, int):
        return str(value)
    if isinstance(value, str):
        return json.dumps(value, ensure_ascii=False)
    if isinstance(value, list):
        return "[" + ",".join(jcs_canonical(item) for item in value) + "]"
    if isinstance(value, dict):
        parts = []
        for key in sorted(value.keys()):
            if not isinstance(key, str):
                raise TypeError(f"JCS object key must be a string, got {type(key).__name__}")
            parts.append(json.dumps(key, ensure_ascii=False) + ":" + jcs_canonical(value[key]))
        return "{" + ",".join(parts) + "}"
    raise TypeError(f"unsupported JCS value type: {type(value).__name__}")


def proposal_digest(payload: dict) -> str:
    canonical = jcs_canonical(payload).encode("utf-8")
    return hashlib.sha256(canonical).hexdigest()


# ---------------------------------------------------------------------------
# HTTP helpers (loopback only)
# ---------------------------------------------------------------------------

class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


OPENER = urllib.request.build_opener(NoRedirect)


def http_json(url: str, *, method: str = "GET", payload=None, token: str = "",
              headers: dict[str, str] | None = None) -> tuple[int, dict]:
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
        with OPENER.open(req, timeout=30) as resp:
            raw = resp.read()
            return resp.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode(errors="replace")
        try:
            body = json.loads(raw)
        except Exception:
            body = {"raw": raw[:1000]}
        return exc.code, body


def wait_health(base_url: str, timeout: int = 150) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            status, _ = http_json(base_url + "/healthz")
            if status == 200:
                return
        except Exception:
            pass
        time.sleep(1)
    raise TimeoutError("opsmesh did not become healthy")


def authenticate(base_url: str, admin_password: str) -> str:
    """Log in as admin; handle the forced first-login password change.

    Both replicas share the same JWT secret in this lab, so the token issued
    by one replica is valid on the others.
    """
    status, body = http_json(
        base_url + "/api/v1/auth/login", method="POST",
        payload={"username": "admin", "password": admin_password},
    )
    if status != 200:
        raise RuntimeError(f"admin login failed: HTTP {status} {json.dumps(body)[:300]}")
    token = body.get("token", "")
    if token:
        return token
    change_token = body.get("changePasswordToken", "")
    if not change_token:
        raise RuntimeError("login returned neither a token nor a changePasswordToken")
    status, body = http_json(
        base_url + "/api/v1/auth/change-password", method="POST",
        payload={
            "oldPassword": admin_password,
            "newPassword": strong_password(),
            "changePasswordToken": change_token,
        },
    )
    token = body.get("token", "")
    if status != 200 or not token:
        raise RuntimeError(f"change password failed: HTTP {status} {json.dumps(body)[:300]}")
    return token


# ---------------------------------------------------------------------------
# Stub LEVEE acceptance endpoint
# ---------------------------------------------------------------------------

class LeveeStubState:
    def __init__(self) -> None:
        self.lock = threading.Lock()
        self.cond = threading.Condition(self.lock)
        self.hits = 0
        self.requests: list[dict] = []
        self.block = threading.Event()
        self.gate = threading.Event()

    def record_hit(self, path: str, tenant: str, auth_present: bool, size: int) -> int:
        with self.cond:
            self.hits += 1
            self.requests.append({
                "path": path, "tenant": tenant, "auth_present": auth_present, "bytes": size,
            })
            self.cond.notify_all()
            return self.hits

    def wait_hits(self, want: int, timeout: float) -> bool:
        deadline = time.monotonic() + timeout
        with self.cond:
            while self.hits < want:
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    return False
                self.cond.wait(min(remaining, 0.5))
            return True

    def block_next(self) -> None:
        self.gate.clear()
        self.block.set()

    def release(self) -> None:
        self.block.clear()
        self.gate.set()


class LeveeStubHandler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):  # noqa: N802 - stdlib naming
        length = int(self.headers.get("Content-Length", "0") or "0")
        raw = self.rfile.read(min(length, 1 << 20))
        state: LeveeStubState = self.server.state  # type: ignore[attr-defined]
        state.record_hit(self.path, self.headers.get("X-Tenant-ID", ""),
                         bool(self.headers.get("Authorization")), len(raw))
        if state.block.is_set():
            state.gate.wait(timeout=300)
        try:
            body = json.loads(raw)
        except Exception:
            self.send_response(400)
            self.end_headers()
            return
        if not isinstance(body, dict):
            self.send_response(400)
            self.end_headers()
            return
        acceptance = {
            "schema_version": "ai-change/v1",
            "proposal_id": body.get("proposal_id", ""),
            "revision": body.get("revision", 1),
            "tenant_id": body.get("tenant_id", ""),
            "proposal_digest": {"alg": "sha256", "value": proposal_digest(body)},
            "state": "awaiting_approval",
            "change_id": "run-outbox-ha-drill",
            "plan_hash": "b" * 64,
            "approval_state": "pending",
            "errors": [],
            "received_at": utc_now().strftime("%Y-%m-%dT%H:%M:%SZ"),
        }
        data = json.dumps(acceptance).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        try:
            self.wfile.write(data)
        except Exception:
            return

    def log_message(self, format, *args):  # noqa: A002 - stdlib signature
        return


def start_levee_stub() -> tuple[http.server.ThreadingHTTPServer, LeveeStubState, str]:
    state = LeveeStubState()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), LeveeStubHandler)
    server.daemon_threads = True
    server.state = state  # type: ignore[attr-defined]
    port = int(server.server_address[1])
    thread = threading.Thread(target=server.serve_forever, name="levee-stub", daemon=True)
    thread.start()
    return server, state, f"http://127.0.0.1:{port}"


# ---------------------------------------------------------------------------
# Isolated MySQL container
# ---------------------------------------------------------------------------

class MysqlContainer:
    def __init__(self, work_dir: Path, image: str) -> None:
        self.name = "opsmesh-outbox-ha-" + secrets.token_hex(4)
        self.port = free_port()
        self.root_password = secrets.token_hex(16)
        self.env_file = work_dir / f"{self.name}.env"
        self.image = image
        self.started = False

    def start(self, work_dir: Path) -> None:
        work_dir.mkdir(parents=True, exist_ok=True)
        self.env_file.write_text(
            f"MYSQL_ROOT_PASSWORD={self.root_password}\nMYSQL_DATABASE=opsmesh\n",
            encoding="utf-8",
        )
        self.env_file.chmod(0o600)
        subprocess.run([
            "docker", "run", "-d", "--name", self.name,
            "--env-file", str(self.env_file),
            "-p", f"127.0.0.1:{self.port}:3306",
            self.image,
        ], check=True, capture_output=True, text=True)
        self.started = True
        deadline = time.monotonic() + 150
        while time.monotonic() < deadline:
            logs = subprocess.run(["docker", "logs", self.name], check=False, capture_output=True, text=True)
            if "ready for connections" in (logs.stdout + logs.stderr):
                time.sleep(1)
                return
            time.sleep(1)
        raise TimeoutError("MySQL container did not report ready for connections")

    def dsn(self) -> str:
        return f"root:{self.root_password}@tcp(127.0.0.1:{self.port})/opsmesh?parseTime=true"

    def cleanup(self) -> None:
        if self.started:
            subprocess.run(["docker", "rm", "-f", self.name], check=False, capture_output=True, text=True)
            self.started = False
        self.env_file.unlink(missing_ok=True)


# ---------------------------------------------------------------------------
# opsmesh process
# ---------------------------------------------------------------------------

class OpsMeshProcess:
    def __init__(self, bin_path: Path, work_dir: Path, name: str, *, mysql_dsn: str,
                 levee_url: str, admin_password: str, jwt_secret: str) -> None:
        self.name = name
        self.http_port = free_port()
        self.grpc_port = free_port()
        self.metrics_port = free_port()
        self.base_url = f"http://127.0.0.1:{self.http_port}"
        self.log_path = work_dir / f"opsmesh-{name}.log"
        self._log = self.log_path.open("wb")
        env = os.environ.copy()
        env.update({
            "OPSMESH_STORE": "mysql",
            "OPSMESH_MYSQL_DSN": mysql_dsn,
            "OPSMESH_ALLOW_INSECURE_STORE": "true",
            "OPSMESH_DEMO": "true",
            "OPSMESH_ADMIN_PASSWORD": admin_password,
            "OPSMESH_JWT_SECRET": jwt_secret,
            "OPSMESH_AIOPS_ENABLED": "true",
            "OPSMESH_AIOPS_MODEL": "lab",
            "OPSMESH_AIOPS_LEVEE_ENDPOINT": levee_url,
            "OPSMESH_AIOPS_LEVEE_API_TOKEN": "service-token",
            "OPSMESH_AIOPS_LEVEE_OUTBOX_INTERVAL": "1",
            "OPSMESH_AIOPS_LEVEE_MAX_ATTEMPTS": "4",
            "OPSMESH_AIOPS_LEVEE_APPROVERS": "alice,bob",
        })
        self.proc = subprocess.Popen([
            str(bin_path),
            f"--http-port={self.http_port}",
            f"--grpc-port={self.grpc_port}",
            f"--metrics-port={self.metrics_port}",
        ], stdout=self._log, stderr=subprocess.STDOUT, env=env)
        try:
            wait_health(self.base_url, timeout=150)
        except Exception:
            self.force_stop()
            tail = self.log_path.read_text(errors="replace")[-2000:]
            raise RuntimeError(f"opsmesh {name} did not become healthy; log tail:\n{tail}") from None

    def force_stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.kill()
        try:
            self.proc.wait(timeout=10)
        except Exception:
            self.proc.kill()
        self._log.close()

    def stop(self) -> None:
        if self.proc.poll() is None:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=10)
            except subprocess.TimeoutExpired:
                self.proc.kill()
                self.proc.wait(timeout=10)
        self._log.close()


# ---------------------------------------------------------------------------
# Scenario helpers
# ---------------------------------------------------------------------------

def build_proposal_payload(title: str, observed: dt.datetime) -> dict:
    return {
        "plan": {
            "title": title,
            "commands": [{"agentID": "drill-target", "command": "mysqladmin ping", "type": "shell"}],
            "safety": {"riskLevel": "low"},
            "generatedAt": rfc3339(observed),
        },
        "tenantID": TENANT,
        "environment": "lab",
        "mysqlReplication": {
            "rawStatus": RAW_REPLICA_STATUS,
            "resource": "drill-target",
            "observedAt": rfc3339(observed),
            "expiresAt": rfc3339(observed + dt.timedelta(minutes=15)),
        },
        "replicaSwitch": {"targetHost": "drill-target", "newPrimary": "drill-new-primary"},
    }


def create_proposal(base_url: str, token: str, title: str) -> str:
    observed = utc_now()
    status, body = http_json(
        base_url + "/api/v1/aiops/propose", method="POST", token=token,
        headers={"X-Tenant-ID": TENANT}, payload=build_proposal_payload(title, observed),
    )
    if status != 200:
        raise RuntimeError(f"propose failed: HTTP {status} {json.dumps(body)[:400]}")
    delivery = body.get("delivery") or {}
    key = delivery.get("id") or (body.get("proposal") or {}).get("idempotency_key", "")
    if not key:
        raise RuntimeError("propose response carried no outbox idempotency key")
    return key


def find_outbox_record(base_url: str, token: str, key: str) -> dict | None:
    status, body = http_json(
        base_url + "/api/v1/aiops/outbox", token=token, headers={"X-Tenant-ID": TENANT},
    )
    if status != 200:
        raise RuntimeError(f"outbox list failed: HTTP {status}")
    for record in body.get("records") or []:
        if record.get("idempotency_key") == key:
            return record
    return None


def wait_record(base_url: str, token: str, key: str, description: str, predicate,
                timeout: float = 30.0) -> dict:
    deadline = time.monotonic() + timeout
    last: dict | None = None
    while time.monotonic() < deadline:
        last = find_outbox_record(base_url, token, key)
        if last is not None and predicate(last):
            return last
        time.sleep(0.25)
    raise TimeoutError(f"timed out waiting for {description}; last={json.dumps(last)[:500]}")


def wait_until_expired(lease_until: dt.datetime) -> None:
    while True:
        remaining = (lease_until - utc_now()).total_seconds()
        if remaining <= 0:
            return
        time.sleep(min(remaining, 5.0))


def record_view(record: dict) -> dict:
    """Project only the bounded fields the evidence file needs (no payload)."""
    return {
        "status": record.get("status"),
        "attempt_count": record.get("attempt_count"),
        "lease_owner_present": bool(record.get("lease_owner")),
        "lease_epoch": record.get("lease_epoch"),
        "lease_expires_at": record.get("lease_expires_at"),
        "last_error_present": bool(record.get("last_error")),
    }


def run_live_lease_scenario(replica_a: OpsMeshProcess, token: str,
                            stub: LeveeStubState) -> dict:
    title = "outbox ha live two-process lease " + secrets.token_hex(4)
    stub.block_next()
    key = create_proposal(replica_a.base_url, token, title)
    if not stub.wait_hits(1, timeout=45):
        raise TimeoutError("no replica delivered the queued proposal while the lease scenario ran")
    sending = wait_record(replica_a.base_url, token, key, "record leased (epoch 1)",
                          lambda rec: rec.get("status") == "sending" and rec.get("lease_epoch") == 1)
    # Both processes keep polling at 1s while the first delivery is held by the
    # stub. A live lease must keep the second process from claiming/submitting.
    time.sleep(POLL_INTERVAL_SECONDS * 2.5)
    hits_while_held = stub.hits
    held = record_view(find_outbox_record(replica_a.base_url, token, key) or {})
    stub.release()
    delivered = wait_record(replica_a.base_url, token, key, "record delivered",
                            lambda rec: rec.get("status") == "delivered", timeout=30)
    # Terminal rows must never be replayed while both processes keep polling.
    time.sleep(POLL_INTERVAL_SECONDS * 2.5)
    final = record_view(find_outbox_record(replica_a.base_url, token, key) or {})
    hits_after = stub.hits
    checks = {
        "lease_claimed_epoch_1": sending.get("lease_epoch") == 1,
        "second_process_blocked_by_live_lease": hits_while_held == 1,
        "lease_still_sending_while_held": held.get("status") == "sending" and held.get("lease_epoch") == 1,
        "exactly_one_delivery": hits_after == 1,
        "delivered_once": delivered.get("status") == "delivered" and delivered.get("attempt_count") == 1,
        "terminal_not_replayed": final.get("status") == "delivered" and final.get("attempt_count") == 1,
    }
    return {
        "idempotency_key": key,
        "hits_while_held": hits_while_held,
        "hits_after_release": hits_after,
        "observed_while_held": held,
        "observed_final": final,
        "checks": checks,
        "passed": all(checks.values()),
    }


def run_crash_takeover_scenario(mysql_dsn: str, stub_url: str, stub: LeveeStubState, *,
                                work_dir: Path, bin_path: Path, admin_password: str,
                                jwt_secret: str, token: str,
                                replica_a: OpsMeshProcess, replica_b: OpsMeshProcess,
                                ) -> tuple[dict, OpsMeshProcess | None]:
    title = "outbox ha crash lease takeover " + secrets.token_hex(4)
    stub.block_next()
    key = create_proposal(replica_a.base_url, token, title)
    if not stub.wait_hits(2, timeout=45):
        raise TimeoutError("no replica delivered the second queued proposal")
    leased = wait_record(replica_a.base_url, token, key, "second record leased (epoch 1)",
                         lambda rec: rec.get("status") == "sending" and rec.get("lease_epoch") == 1)
    if not leased.get("lease_expires_at"):
        raise RuntimeError("leased record carries no lease_expires_at")
    lease_until = parse_rfc3339(leased["lease_expires_at"])
    # Crash both workers (SIGKILL) while the delivery request is held by the
    # stub: the row must stay 'sending' with its lease, not be completed.
    replica_a.force_stop()
    replica_b.force_stop()
    crashed_checked_at = utc_now()
    wait_until_expired(lease_until)
    time.sleep(LEASE_GRACE_SECONDS)
    # The lease is expired now; let the stub accept immediately so the takeover
    # delivery is observed as one accepted attempt (holding it past the LEVEE
    # client timeout would only turn it into a retry, which is a different
    # scenario already covered by failure-matrix tests).
    stub.release()
    takeover_started_at = utc_now()

    survivor = OpsMeshProcess(
        bin_path, work_dir, "takeover", mysql_dsn=mysql_dsn, levee_url=stub_url,
        admin_password=admin_password, jwt_secret=jwt_secret,
    )
    try:
        delivered = wait_record(
            survivor.base_url, token, key, "record delivered after lease-expiry takeover",
            lambda rec: rec.get("status") == "delivered", timeout=90,
        )
        hits_after = stub.hits
        # Terminal rows must never be replayed after the takeover delivery.
        time.sleep(POLL_INTERVAL_SECONDS * 2.5)
        final_record = find_outbox_record(survivor.base_url, token, key) or {}
        final = record_view(final_record)
        checks = {
            "killed_worker_left_row_sending": leased.get("status") == "sending" and leased.get("lease_epoch") == 1,
            "lease_expired_before_takeover": lease_until <= takeover_started_at,
            "takeover_claimed_epoch_2": delivered.get("lease_epoch") == 2,
            "dead_attempt_not_completed": delivered.get("attempt_count") == 1,
            "takeover_delivered_once": hits_after == 3 and delivered.get("status") == "delivered",
            "terminal_not_replayed": final.get("status") == "delivered" and final.get("lease_epoch") == 2
            and final.get("attempt_count") == 1 and stub.hits == hits_after,
        }
        return {
            "idempotency_key": key,
            "lease_expires_at_before_crash": leased.get("lease_expires_at"),
            "waited_seconds_after_crash": round((takeover_started_at - crashed_checked_at).total_seconds(), 2),
            "hits_after_takeover": hits_after,
            "observed_after_crash": record_view(leased),
            "observed_final": final,
            "checks": checks,
            "passed": all(checks.values()),
        }, survivor
    except Exception:
        survivor.force_stop()
        raise


def run(work_dir: Path, image: str, opsmesh_bin: Path, mysql_dsn: str) -> int:
    work_dir.mkdir(parents=True, exist_ok=True)
    evidence: dict = {
        "schema_version": "opsmesh-outbox-mysql-ha-evidence/v1",
        "started_at": rfc3339(utc_now()),
        "environment": {
            "mysql_image": image if not mysql_dsn else "external-dsn",
            "mysql_source": "external-dsn" if mysql_dsn else "isolated-docker-container",
            "opsmesh_processes": 2,
        },
    }
    admin_password = strong_password()
    jwt_secret = secrets.token_hex(32)
    container = None
    stub_server = None
    stub_state: LeveeStubState | None = None
    processes: list[OpsMeshProcess] = []
    ok = False
    try:
        if not mysql_dsn:
            container = MysqlContainer(work_dir, image)
            container.start(work_dir)
            mysql_dsn = container.dsn()
        stub_server, stub_state, stub_url = start_levee_stub()

        replica_a = OpsMeshProcess(opsmesh_bin, work_dir, "a", mysql_dsn=mysql_dsn,
                                   levee_url=stub_url, admin_password=admin_password, jwt_secret=jwt_secret)
        processes.append(replica_a)
        token = authenticate(replica_a.base_url, admin_password)
        replica_b = OpsMeshProcess(opsmesh_bin, work_dir, "b", mysql_dsn=mysql_dsn,
                                   levee_url=stub_url, admin_password=admin_password, jwt_secret=jwt_secret)
        processes.append(replica_b)

        live = run_live_lease_scenario(replica_a, token, stub_state)
        print(f"[{'PASS' if live['passed'] else 'FAIL'}] live_lease_exactly_once: {json.dumps(live['checks'])}")
        crashed = {"passed": False, "checks": {"skipped": True}}
        survivor: OpsMeshProcess | None = None
        try:
            crashed, survivor = run_crash_takeover_scenario(
                mysql_dsn, stub_url, stub_state, work_dir=work_dir, bin_path=opsmesh_bin,
                admin_password=admin_password, jwt_secret=jwt_secret, token=token,
                replica_a=replica_a, replica_b=replica_b,
            )
            print(f"[{'PASS' if crashed['passed'] else 'FAIL'}] crash_lease_takeover: {json.dumps(crashed['checks'])}")
        finally:
            if survivor is not None:
                survivor.stop()
        evidence["scenarios"] = {
            "live_lease_exactly_once": live,
            "crash_lease_takeover": crashed,
        }
        ok = bool(live["passed"] and crashed["passed"])
    finally:
        for proc in processes:
            try:
                proc.force_stop()
            except Exception:
                pass
        if stub_state is not None:
            stub_state.release()
        if stub_server is not None:
            stub_server.shutdown()
            stub_server.server_close()
        if container is not None:
            container.cleanup()
    evidence["finished_at"] = rfc3339(utc_now())
    evidence["passed"] = ok
    evidence_path = work_dir / "outbox-ha-evidence.json"
    evidence_path.write_text(json.dumps(evidence, indent=2), encoding="utf-8")
    print(f"evidence={evidence_path} passed={ok}")
    return 0 if ok else 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument("--image", default=os.environ.get("MYSQL_IMAGE", "mysql:8.4"))
    parser.add_argument("--opsmesh-bin", default=os.environ.get("OPSMESH_BIN", "opsmesh"))
    parser.add_argument("--mysql-dsn", default="")
    args = parser.parse_args()
    try:
        return run(args.work_dir.resolve(), args.image, Path(args.opsmesh_bin).resolve(), args.mysql_dsn)
    except Exception as exc:
        print(f"outbox mysql HA lab failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
