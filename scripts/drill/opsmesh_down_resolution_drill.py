#!/usr/bin/env python3
"""Two-process OpsMesh-down drill for ChangeResolution delivery.

The LEVEE side changes a real high-approval Change while OpsMesh is stopped.
The terminal resolution is enqueued in LEVEE's SQLite outbox and its inline
delivery fails with connection refused. OpsMesh is then restarted (demo memory
store, same alert seed), a fresh service key is issued, and LEVEE's sweep
replays the exact stored payload. The receipt is read back through the
operator API, replayed once to prove idempotency, and the alert status is kept
visible.

This drill does NOT prove production persistence of OpsMesh API keys or MySQL
storage. It is the process-level OpsMesh-down row of JOINT-P0-EXIT.
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
from pathlib import Path
import secrets
import socket
import sqlite3
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

ALERT_ID = "alert-demo-1"
TARGET = "lab-target"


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
) -> tuple[int, dict]:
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
            return resp.status, (json.loads(body) if body else {})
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


def authenticate(base_url: str, admin_password: str) -> str:
    _, login = request_json(
        base_url + "/api/v1/auth/login",
        method="POST",
        payload={"username": "admin", "password": admin_password},
    )
    token = login.get("token", "")
    if token:
        return token
    change_token = login.get("changePasswordToken", "")
    if not change_token:
        raise RuntimeError("login returned neither a token nor a changePasswordToken")
    new_password = strong_password()
    _, changed = request_json(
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
    return token


def create_resolution_key(base_url: str, token: str, tenant: str, name: str) -> str:
    _, resp = request_json(
        base_url + "/api/v1/apikeys",
        method="POST",
        token=token,
        headers={"X-Tenant-ID": tenant},
        payload={"name": name, "scopes": ["levee:resolution"]},
    )
    key = resp.get("plainKey", "")
    if not key:
        raise RuntimeError(f"API key creation for {name} returned no plaintext key")
    return key


def alert_status(base_url: str, token: str, tenant: str) -> str:
    status, alerts = request_json(
        base_url + "/api/v1/alerts",
        token=token,
        headers={"X-Tenant-ID": tenant},
    )
    if status != 200 or not isinstance(alerts, list):
        raise RuntimeError(f"alert list is not a list: {status} {alerts}")
    for alert in alerts:
        if isinstance(alert, dict) and alert.get("alertID") == ALERT_ID:
            return str(alert.get("status", ""))
    raise RuntimeError(f"demo alert {ALERT_ID} is missing from the list")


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


def tail(path: Path, limit: int = 4000) -> str:
    if not path.exists():
        return ""
    return path.read_text(errors="replace")[-limit:]


def run_driver(driver: Path, mode: str, work: Path, props: dict[str, str], log: Path) -> None:
    env = os.environ.copy()
    env.update(
        {
            "LEVEE_LAB_MODE": mode,
            "LEVEE_LAB_WORKDIR": str(work),
            "LEVEE_LAB_TARGET": TARGET,
            "LEVEE_LAB_ALERT_ID": ALERT_ID,
            "LEVEE_LAB_PROPOSAL_ID": props["proposal_id"],
            "OPSMESH_URL": props["opsmesh_url"],
            "OPSMESH_API_KEY": props["api_key"],
            "LEVEE_LAB_SWEEP_TIMEOUT": "90s",
        }
    )
    with log.open("wb") as fh:
        proc = subprocess.run(
            [str(driver)],
            env=env,
            stdout=fh,
            stderr=subprocess.STDOUT,
            check=False,
        )
    if proc.returncode != 0:
        raise RuntimeError(f"driver {mode} failed with exit {proc.returncode}:\n{tail(log)}")


def outbox_rows(db_path: Path) -> list[tuple]:
    conn = sqlite3.connect(db_path)
    try:
        return list(
            conn.execute(
                "SELECT status, attempts, last_error, next_attempt_at, payload_json "
                "FROM ai_change_outbox ORDER BY created_at"
            )
        )
    finally:
        conn.close()


def run(
    work_dir: Path,
    opsmesh_bin: Path,
    levee_driver: Path,
) -> None:
    work_dir.mkdir(parents=True, exist_ok=True)
    evidence_dir = work_dir / "evidence"
    evidence_dir.mkdir(parents=True, exist_ok=True)
    levee_work = work_dir / "levee"
    levee_work.mkdir(parents=True, exist_ok=True)

    tenant = "default"
    admin_password = strong_password()
    http_port = free_port()
    grpc_port = free_port()
    metrics_port = free_port()
    base_url = f"http://127.0.0.1:{http_port}"
    opsmesh_log = work_dir / "opsmesh.log"
    driver_apply_log = work_dir / "driver-apply.log"
    driver_sweep_log = work_dir / "driver-sweep.log"
    opsmesh: subprocess.Popen | None = None
    started_at = dt.datetime.now(dt.UTC).isoformat()

    def start_opsmesh() -> subprocess.Popen:
        fh = opsmesh_log.open("ab")
        return subprocess.Popen(
            [
                str(opsmesh_bin),
                f"--http-port={http_port}",
                f"--grpc-port={grpc_port}",
                f"--metrics-port={metrics_port}",
                "--demo",
                "--admin-password=" + admin_password,
                "--aiops-enabled",
                "--aiops-model=lab",
            ],
            stdout=fh,
            stderr=subprocess.STDOUT,
        )

    try:
        opsmesh = start_opsmesh()
        wait_http(base_url + "/healthz", 60)
        token = authenticate(base_url, admin_password)
        key_down = create_resolution_key(base_url, token, tenant, "opsmesh-down-k1")

        # The proposal is real OpsMesh output; the LEVEE driver uses its ID as
        # the run's proposal_id so the terminal resolution is ai-change/v1.
        observed = dt.datetime.now(dt.UTC)
        _, proposal_response = request_json(
            base_url + "/api/v1/aiops/propose",
            method="POST",
            token=token,
            headers={"X-Tenant-ID": tenant},
            payload={
                "plan": {
                    "title": "opsmesh down resolution drill",
                    "commands": [
                        {
                            "agentID": TARGET,
                            "command": "systemctl stop nginx",
                            "type": "shell",
                        }
                    ],
                    "safety": {"riskLevel": "low"},
                    "generatedAt": observed.isoformat(),
                },
                "tenantID": tenant,
                "environment": "lab",
                "alert": {"alertID": ALERT_ID, "tenantID": tenant},
                "evidence": [
                    {
                        "evidence_id": "ev-opsmesh-down-1",
                        "source_system": "opsmesh",
                        "kind": "metric",
                        "resource": TARGET,
                        "observed_at": observed.isoformat(),
                        "expires_at": (observed + dt.timedelta(minutes=15)).isoformat(),
                        "digest": {"alg": "sha256", "value": "b" * 64},
                        "trust": "machine_observed",
                    }
                ],
            },
        )
        proposal = proposal_response.get("proposal", {})
        proposal_id = proposal.get("proposal_id", "")
        if not proposal_id:
            raise RuntimeError("OpsMesh propose returned no proposal_id")
        if proposal.get("routing_context", {}).get("route") != "levee":
            raise RuntimeError("the drill proposal did not route to LEVEE")

        # Alert must exist before the outage; this is the object the resolution
        # is anchored to after the restart.
        alert_before_status = alert_status(base_url, token, tenant)

        # Process-level OpsMesh outage.
        stop_process(opsmesh)
        opsmesh = None
        wait_port_closed(http_port, 15)

        run_driver(
            levee_driver,
            "apply",
            levee_work,
            {
                "proposal_id": proposal_id,
                "opsmesh_url": base_url,
                "api_key": key_down,
            },
            driver_apply_log,
        )
        rows = outbox_rows(levee_work / "levee-lab.db")
        if len(rows) != 1:
            raise RuntimeError(f"expected one resolution outbox row, got {len(rows)}")
        status, attempts_down, last_error, next_attempt_at, payload_json = rows[0]
        if status != "pending" or attempts_down < 1 or not last_error:
            raise RuntimeError(f"resolution row is not pending with a visible failure: {rows[0][:4]}")
        apply_result = json.loads((levee_work / "apply-result.json").read_text(encoding="utf-8"))
        run_id = apply_result.get("run_id", "")
        if not run_id:
            raise RuntimeError("apply result has no run_id")

        # Restart OpsMesh (memory store reset) and issue a fresh service key.
        opsmesh = start_opsmesh()
        wait_http(base_url + "/healthz", 60)
        token = authenticate(base_url, admin_password)
        key_up = create_resolution_key(base_url, token, tenant, "opsmesh-down-k2")
        alert_after_restart_status = alert_status(base_url, token, tenant)

        # Before the sweep, the fresh instance must have no receipt for this
        # Change. A 404 here is the expected "nothing delivered yet" state.
        try:
            request_json(
                base_url + f"/api/v1/alerts/{ALERT_ID}/resolution?change_id=" + urllib.parse.quote(run_id),
                token=token,
                headers={"X-Tenant-ID": tenant},
            )
            read_before = 200
        except RuntimeError as exc:
            message = str(exc)
            if "HTTP " not in message:
                raise
            read_before = int(message.split("HTTP ", 1)[1].split(" ", 1)[0])

        # Sweep waits for the real 30s backoff; the driver polls until due.
        run_driver(
            levee_driver,
            "sweep",
            levee_work,
            {
                "proposal_id": proposal_id,
                "opsmesh_url": base_url,
                "api_key": key_up,
            },
            driver_sweep_log,
        )
        rows = outbox_rows(levee_work / "levee-lab.db")
        status, attempts_after, last_error, _, payload_json = rows[0]
        if status != "delivered" or last_error:
            raise RuntimeError(f"resolution row did not reach delivered: {rows[0][:4]}")

        status, resolution = request_json(
            base_url + f"/api/v1/alerts/{ALERT_ID}/resolution?change_id=" + urllib.parse.quote(run_id),
            token=token,
            headers={"X-Tenant-ID": tenant},
        )
        if status != 200 or resolution.get("change_id") != run_id:
            raise RuntimeError(f"resolution readback is not the drilled change: {resolution}")
        if resolution.get("final_state") != "succeeded":
            raise RuntimeError(f"resolution final_state is not succeeded: {resolution}")
        if resolution.get("alert_resolution") != "unknown":
            raise RuntimeError(f"drill unexpectedly claimed alert resolution: {resolution}")
        if resolution.get("learning_eligible") is not False:
            raise RuntimeError("unknown verification must not be learning eligible")

        # Replay the exact stored payload: OpsMesh must return the same receipt
        # as a duplicate, not create a second one.
        status, replay = request_json(
            base_url + "/api/v1/alerts/" + ALERT_ID + "/resolution",
            method="POST",
            token=key_up,
            headers={"X-Tenant-ID": tenant, "Content-Type": "application/json"},
            payload=json.loads(payload_json),
        )
        if status != 200 or replay.get("duplicate") is not True:
            raise RuntimeError(f"resolution replay was not idempotent: {replay}")

        alert_after_status = alert_status(base_url, token, tenant)

        receipt = {
            "scenario": "opsmesh_down_then_restart_resolution_replay",
            "result": "passed",
            "started_at": started_at,
            "finished_at": dt.datetime.now(dt.UTC).isoformat(),
            "proposal_id": proposal_id,
            "route": proposal.get("routing_context", {}).get("route"),
            "run_id": run_id,
            "opsmesh_down": {
                "alert_before": alert_before_status,
                "resolution_read_before_restart_http": read_before,
            },
            "outbox_while_down": {
                "status": "pending",
                "attempt_count": attempts_down,
                "has_last_error": True,
                "next_attempt_at": next_attempt_at,
            },
            "opsmesh_after_restart": {
                "alert_status": alert_after_restart_status,
                "fresh_service_key": True,
            },
            "outbox_after_sweep": {
                "status": "delivered",
                "attempt_count": attempts_after,
            },
            "resolution": {
                "schema_version": resolution.get("schema_version"),
                "change_id": resolution.get("change_id"),
                "final_state": resolution.get("final_state"),
                "alert_resolution": resolution.get("alert_resolution"),
                "verification": resolution.get("verification", {}).get("status"),
                "rollback": resolution.get("rollback", {}).get("status"),
                "learning_eligible": resolution.get("learning_eligible"),
            },
            "replay": {"duplicate": True, "same_resolution_id": replay.get("resolution", {}).get("resolution_id") == resolution.get("resolution_id")},
            "alert_after": alert_after_status,
        }
        (evidence_dir / "opsmesh-down-resolution.json").write_text(
            json.dumps(receipt, indent=2), encoding="utf-8"
        )
        print(json.dumps(receipt, indent=2))
    except Exception:
        print("--- opsmesh log tail ---", file=sys.stderr)
        print(tail(opsmesh_log), file=sys.stderr)
        print("--- driver apply tail ---", file=sys.stderr)
        print(tail(driver_apply_log), file=sys.stderr)
        print("--- driver sweep tail ---", file=sys.stderr)
        print(tail(driver_sweep_log), file=sys.stderr)
        raise
    finally:
        stop_process(opsmesh)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument("--opsmesh-bin", required=True, type=Path)
    parser.add_argument("--levee-driver", required=True, type=Path)
    args = parser.parse_args()
    try:
        run(args.work_dir.resolve(), args.opsmesh_bin.resolve(), args.levee_driver.resolve())
        return 0
    except Exception as exc:  # noqa: BLE001 - CLI boundary
        print(f"opsmesh-down drill failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
