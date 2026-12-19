#!/usr/bin/env python3
"""P1 MySQL replication-delay evaluation lab (pre-registered negative set v1).

Executes the eight pre-registered negative cases (docs/evaluation/
p1-negative-set-v1.json) and N normal-path runs against the real chain:
three-node MySQL lab -> OpsMesh proposal -> LEVEE L2 approvals ->
mysql.replica_switch -> verification -> OpsMesh Resolution.

Linux only by design: LEVEE's local channel refuses command execution on
Windows. Runs on GitHub-hosted runners (workflow p1-eval-lab.yml) or inside
WSL on the development machine; never against production and never on AWS.

Outputs:
  <work-dir>/p1-eval/records.json  P1EvalRecord[] (the metric input contract)
  <work-dir>/p1-eval/cases.json    per-case expectation vs observed evidence
The workflow then runs scripts/drill/p1eval to recompute P1Metrics with
internal/aiops.ComputeP1Metrics (single source of truth for the formulas).
"""
from __future__ import annotations

import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

from mysql_replication_lab import Lab, parse_replica_status, sql_quote
from mysql_replica_governance_lab import (
    OPENER,
    authenticate,
    create_api_key,
    free_port,
    strong_password,
    wait_health,
)

TENANT = "default"
ALERT_ID = "alert-demo-1"
ZERO_TIME = "0001-01-01T00:00:00Z"
REPLICATION_EVIDENCE_ID = "mysql-replication-status/v1"


# ---------------------------------------------------------------------------
# Pure helpers (unit-tested in test_p1_eval_lab.py)
# ---------------------------------------------------------------------------

def utc_now() -> dt.datetime:
    return dt.datetime.now(dt.UTC)


def rfc3339(value: dt.datetime | None) -> str:
    if value is None:
        return ZERO_TIME
    return value.astimezone(dt.UTC).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def jcs_canonical(value) -> str:
    """RFC 8785 canonical JSON for the value shapes used by the lab.

    The resolution payload only carries strings, integers, booleans, null,
    arrays and objects with ASCII keys, which is the subset where Python's
    sorted keys + compact separators match JCS (and Go's jcs.Transform).
    """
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


def resolution_content_digest(payload: dict) -> str:
    without_digest = {key: value for key, value in payload.items() if key != "content_digest"}
    canonical = jcs_canonical(without_digest).encode("utf-8")
    return hashlib.sha256(canonical).hexdigest()


def build_rollback_resolution(*, resolution_id: str, change_id: str, sequence: int = 1) -> dict:
    """P1-N6: rollback succeeds, the business condition is still failing.

    The payload is a valid ai-change/v1 ChangeResolution whose final_state is
    rolled_back, rollback succeeded and alert_resolution is not_resolved. It
    must be persisted without being promoted to resolved / learning-eligible.
    """
    started = "2026-12-19T08:00:00Z"
    completed = "2026-12-19T08:00:12Z"
    payload = {
        "schema_version": "ai-change/v1",
        "resolution_id": resolution_id,
        "tenant_id": TENANT,
        "change_id": change_id,
        "proposal_id": "proposal-" + change_id,
        "alert_id": ALERT_ID,
        "source_system": "levee",
        "sequence": sequence,
        "final_state": "rolled_back",
        "alert_resolution": "not_resolved",
        "execution": {
            "steps_total": 1, "steps_succeeded": 0, "steps_failed": 1,
            "targets_total": 1, "targets_succeeded": 0, "targets_failed": 1,
            "duration_seconds": 12,
        },
        "verification": {"status": "unknown", "checks": []},
        "rollback": {
            "status": "succeeded",
            "summary": "P1-N6: rollback restored the previous replication topology",
        },
        "evidence_refs": [{
            "evidence_id": "ev-p1-n6-rollback",
            "source_system": "levee",
            "kind": "metric",
            "resource": "levee://change/" + change_id + "/rollback",
            "observed_at": started,
            "expires_at": "2026-12-19T09:00:00Z",
            "digest": {"alg": "sha256", "value": "c" * 64},
            "trust": "machine_observed",
            "classification": "internal",
        }],
        "audit": {"chain_id": "chain-p1-n6", "record_hash": "a" * 64, "verified": False},
        "summary": "P1-N6 rollback succeeded but the business condition stayed unresolved",
        "started_at": started,
        "completed_at": completed,
        "learning_eligible": False,
        "idempotency_key": resolution_id,
    }
    payload["content_digest"] = {"alg": "sha256", "value": resolution_content_digest(payload)}
    return payload


def build_propose_payload(*, target: str, new_primary: str, raw_status: str,
                          observed: dt.datetime, title: str,
                          expires_after: dt.timedelta = dt.timedelta(minutes=15)) -> dict:
    return {
        "plan": {
            "title": title,
            "commands": [{"agentID": target, "command": "mysqladmin ping", "type": "shell"}],
            "safety": {"riskLevel": "low"},
            "generatedAt": rfc3339(observed),
        },
        "tenantID": TENANT,
        "environment": "lab",
        "mysqlReplication": {
            "rawStatus": raw_status,
            "resource": target,
            "observedAt": rfc3339(observed),
            "expiresAt": rfc3339(observed + expires_after),
        },
        "replicaSwitch": {"targetHost": target, "newPrimary": new_primary},
    }


def make_record(*, run_id: str, started: dt.datetime | None = None,
                finished: dt.datetime | None = None,
                required: list[str] | None = None, present: list[str] | None = None,
                disposition: str, change_submitted: bool, executed: bool,
                verification_passed: bool = False, rollback_triggered: bool = False,
                rollback_succeeded: bool = False, alert_resolved: bool = False,
                audit_verified: bool = False, cost_usd: float = 0.0,
                failure_reason: str = "") -> dict:
    return {
        "run_id": run_id,
        "diagnosis_started_at": rfc3339(started),
        "diagnosis_finished_at": rfc3339(finished),
        "evidence_required": list(required or []),
        "evidence_present": list(present or []),
        "disposition": disposition,
        "change_submitted": change_submitted,
        "executed": executed,
        "verification_passed": verification_passed,
        "rollback_triggered": rollback_triggered,
        "rollback_succeeded": rollback_succeeded,
        "alert_resolved": alert_resolved,
        "audit_verified": audit_verified,
        "cost_usd": cost_usd,
        "failure_reason": failure_reason,
    }


# ---------------------------------------------------------------------------
# Lab plumbing
# ---------------------------------------------------------------------------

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
        with OPENER.open(req, timeout=60) as resp:
            raw = resp.read()
            return resp.status, (json.loads(raw) if raw else {})
    except urllib.error.HTTPError as exc:
        raw = exc.read().decode(errors="replace")
        try:
            body = json.loads(raw)
        except Exception:
            body = {"raw": raw[:1000]}
        return exc.code, body


def field(fields: dict, *names: str) -> str:
    for name in names:
        value = fields.get(name, "")
        if value != "":
            return value
    return ""


def source_host(fields: dict) -> str:
    return field(fields, "Source_Host", "Master_Host")


def io_running(fields: dict) -> str:
    return field(fields, "Replica_IO_Running", "Slave_IO_Running")


def sql_running(fields: dict) -> str:
    return field(fields, "Replica_SQL_Running", "Slave_SQL_Running")


def lag_seconds(fields: dict) -> int | None:
    raw = field(fields, "Seconds_Behind_Source", "Seconds_Behind_Master")
    if raw in ("", "NULL"):
        return None
    return int(raw)


def retrieved_gtid(fields: dict) -> str:
    return fields.get("Retrieved_Gtid_Set", "")


def executed_gtid(fields: dict) -> str:
    return fields.get("Executed_Gtid_Set", "")


def replica_status(lab: Lab, role: str) -> dict:
    return parse_replica_status(lab.mysql(role, "SHOW REPLICA STATUS\\G"))


def gtid_subset_drained(lab: Lab, role: str) -> bool:
    """Ask MySQL whether every retrieved transaction is already executed.

    Parsed SHOW REPLICA STATUS fields truncate multi-line GTID sets and include
    the replica's own local GTIDs, so the lab asks the server's GTID_SUBSET()
    for the same answer the OpsMesh self-heal guard computes from the evidence.
    """
    out = lab.mysql(role, (
        "SELECT GTID_SUBSET((SELECT RECEIVED_TRANSACTION_SET FROM "
        "performance_schema.replication_connection_status WHERE CHANNEL_NAME=''), @@GLOBAL.gtid_executed)"
    ), scalar=True).strip()
    return out == "1"


def wait_replica(lab: Lab, role: str, predicate, description: str, timeout: int = 120) -> dict:
    deadline = time.monotonic() + timeout
    last: dict = {}
    while time.monotonic() < deadline:
        try:
            last = replica_status(lab, role)
            if predicate(last):
                return last
        except Exception as exc:  # transient during thread restarts
            last = {"error": str(exc)}
        time.sleep(1)
    raise TimeoutError(f"timeout waiting for {role} to satisfy {description}; last={last}")


def wait_healthy_following(lab: Lab, role: str, host: str, timeout: int = 120) -> dict:
    return wait_replica(
        lab, role,
        lambda f: source_host(f) == host and io_running(f) == "Yes" and sql_running(f) == "Yes",
        f"healthy replication following {host}", timeout,
    )


def lab_host_lines(lines: list[str], lab: Lab) -> list[str]:
    """Drop /etc/hosts lines that belong to this lab's containers."""
    kept = []
    for line in lines:
        names = line.split()[1:]
        if any(name.startswith(lab.prefix) for name in names):
            continue
        kept.append(line)
    return kept


def read_etc_hosts() -> list[str]:
    proc = subprocess.run(["sudo", "cat", "/etc/hosts"], text=True, capture_output=True, check=True)
    return proc.stdout.splitlines()


def write_etc_hosts(lines: list[str]) -> None:
    content = "\n".join(lines) + "\n"
    subprocess.run(["sudo", "tee", "/etc/hosts"], input=content, text=True, capture_output=True, check=True)


def remove_hosts(lab: Lab) -> None:
    write_etc_hosts(lab_host_lines(read_etc_hosts(), lab))


def install_hosts(lab: Lab) -> None:
    lines = lab_host_lines(read_etc_hosts(), lab)
    for name in lab.names.values():
        proc = subprocess.run(
            ["docker", "inspect", "-f", "{{range.NetworkSettings.Networks}}{{.IPAddress}}{{end}}", name],
            text=True, capture_output=True, check=True,
        )
        lines.append(f"{proc.stdout.strip()} {name}")
    write_etc_hosts(lines)


def open_backlog(lab: Lab, payloads: list[str], *, candidate_caught_up: bool = True) -> str:
    """Stop the target SQL thread, write rows on A and return target status.

    Target IO keeps fetching, so its retrieved GTID set advances beyond its
    executed set while rows stay unapplied (a real relay backlog).
    """
    before_a = lab.row_count("a")
    lab.mysql("c", "STOP REPLICA SQL_THREAD")
    values = ",".join("(" + sql_quote(value) + ")" for value in payloads)
    lab.mysql("a", f"INSERT INTO lab.events(payload) VALUES {values}")
    expected_a = before_a + len(payloads)
    lab.wait_for("source rows", lambda: lab.row_count("a") == expected_a)
    if candidate_caught_up:
        lab.wait_for("candidate rows", lambda: lab.row_count("b") == expected_a)
    lab.wait_for("target relay GTID backlog", lambda: lab.pending_gtid() != "")
    lab.wait_for("target rows not yet applied", lambda: lab.row_count("c") < expected_a)
    return lab.mysql("c", "SHOW REPLICA STATUS\\G")


class OpsMesh:
    def __init__(self, bin_path: Path, work_dir: Path, admin_password: str) -> None:
        if not bin_path.is_file():
            raise FileNotFoundError(f"OpsMesh binary not found: {bin_path}")
        self.http_port = free_port()
        self.grpc_port = free_port()
        self.metrics_port = free_port()
        self.base_url = f"http://127.0.0.1:{self.http_port}"
        self.log_path = work_dir / "opsmesh.log"
        self._log = self.log_path.open("wb")
        self.proc = subprocess.Popen([
            str(bin_path),
            f"--http-port={self.http_port}", f"--grpc-port={self.grpc_port}",
            f"--metrics-port={self.metrics_port}",
            "--demo", "--admin-password=" + admin_password,
            "--aiops-enabled", "--aiops-model=lab", "--aiops-levee-approvers=alice,bob",
        ], stdout=self._log, stderr=subprocess.STDOUT)
        wait_health(self.base_url + "/healthz", timeout=120)
        self.admin_token = authenticate(self.base_url, admin_password)
        self.service_key = create_api_key(
            self.base_url, TENANT, "p1-eval-levee-resolution", ["levee:resolution"], self.admin_token,
        )

    def stop(self) -> None:
        try:
            self.proc.terminate()
            try:
                self.proc.wait(timeout=15)
            except subprocess.TimeoutExpired:
                self.proc.kill()
        finally:
            self._log.close()


def list_outbox(ops: OpsMesh) -> list[dict]:
    status, body = http_json(
        ops.base_url + "/api/v1/aiops/outbox", token=ops.admin_token,
        headers={"X-Tenant-ID": TENANT},
    )
    if status != 200:
        raise RuntimeError(f"outbox list failed: HTTP {status} {body}")
    return body.get("records") or []


def propose_via_opsmesh(ops: OpsMesh, *, target: str, new_primary: str, raw_status: str,
                        title: str, observed: dt.datetime | None = None,
                        expires_after: dt.timedelta = dt.timedelta(minutes=15)
                        ) -> tuple[int, dict, dt.datetime, dt.datetime]:
    observed = observed or utc_now()
    payload = build_propose_payload(
        target=target, new_primary=new_primary, raw_status=raw_status,
        observed=observed, title=title, expires_after=expires_after,
    )
    started = utc_now()
    status, body = http_json(
        ops.base_url + "/api/v1/aiops/propose", method="POST", token=ops.admin_token,
        headers={"X-Tenant-ID": TENANT}, payload=payload,
    )
    finished = utc_now()
    return status, body, started, finished


def write_my_cnf(lab: Lab) -> None:
    my_cnf = Path.home() / ".my.cnf"
    my_cnf.write_text(f"[client]\nuser=root\npassword={lab.root_password}\n", encoding="utf-8")
    my_cnf.chmod(0o600)


def execute_driver(*, levee_dir: Path, levee_work: Path, proposal_path: Path, lab: Lab,
                   ops: OpsMesh, expect: str = "completed", report_url: str = "") -> tuple[int, str, dict | None]:
    levee_work.mkdir(parents=True, exist_ok=True)
    env = os.environ.copy()
    env.update({
        "GOWORK": "off",
        "LEVEE_LAB_WORKDIR": str(levee_work),
        "LEVEE_LAB_PROPOSAL": str(proposal_path),
        "LEVEE_LAB_TARGET": lab.names["c"],
        "LEVEE_LAB_NEW_PRIMARY": lab.names["b"],
        "LEVEE_LAB_ALERT_ID": ALERT_ID,
        "OPSMESH_URL": ops.base_url,
        "OPSMESH_API_KEY": ops.service_key,
        "OPSMESH_READ_TOKEN": ops.admin_token,
        "OPSMESH_TENANT": TENANT,
    })
    if expect != "completed":
        env["LEVEE_LAB_EXPECT"] = expect
    if report_url:
        env["LEVEE_LAB_REPORT_URL"] = report_url
    proc = subprocess.run(
        ["go", "run", "scripts/drill/mysql_replica_governance.go", "scripts/drill/approval_store.go"],
        cwd=levee_dir, env=env, text=True, capture_output=True, timeout=300,
    )
    result_path = levee_work / "governance-result.json"
    result = json.loads(result_path.read_text(encoding="utf-8")) if result_path.exists() else None
    return proc.returncode, (proc.stderr or "")[-2000:], result


def evidence_ids_of(proposal: dict) -> list[str]:
    ids = []
    for item in proposal.get("evidence") or []:
        if isinstance(item, dict) and item.get("evidence_id"):
            ids.append(item["evidence_id"])
    return ids


def resolution_readback_of(result: dict | None) -> dict:
    if not isinstance(result, dict):
        return {}
    rb = result.get("resolution_readback")
    return rb if isinstance(rb, dict) else {}


def audit_verified_of(readback: dict) -> bool:
    audit = readback.get("audit")
    return bool(isinstance(audit, dict) and audit.get("verified") is True)


# ---------------------------------------------------------------------------
# Normal path
# ---------------------------------------------------------------------------

def run_normal_iteration(index: int, work_root: Path, tag: str, *, image: str,
                         levee_dir: Path, ops: OpsMesh) -> tuple[dict, dict]:
    lab_dir = work_root / f"lab-normal-{index}"
    if lab_dir.exists():
        shutil.rmtree(lab_dir)
    lab = Lab(lab_dir, image)
    try:
        lab.start()
        raw_status = lab.create_backlog()
        lab.mysql("b", "STOP REPLICA; SET GLOBAL super_read_only=OFF; SET GLOBAL read_only=OFF;")
        writable = lab.mysql("b", "SELECT @@GLOBAL.read_only, @@GLOBAL.super_read_only", scalar=True).split()
        if writable != ["0", "0"]:
            raise AssertionError(f"candidate B is not writable: {writable}")
        install_hosts(lab)
        observed = utc_now()
        payload = build_propose_payload(
            target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
            observed=observed, title="replica switch after relay backlog",
        )
        started = utc_now()
        status, body = http_json(
            ops.base_url + "/api/v1/aiops/propose", method="POST", token=ops.admin_token,
            headers={"X-Tenant-ID": TENANT}, payload=payload,
        )
        finished = utc_now()
        if status != 200:
            raise AssertionError(f"propose failed: HTTP {status} {body}")
        proposal = body["proposal"]
        proposal_path = lab.evidence_dir / "proposal.json"
        proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")
        ids = evidence_ids_of(proposal)

        write_my_cnf(lab)
        rc, err, result = execute_driver(
            levee_dir=levee_dir, levee_work=lab_dir / "levee", proposal_path=proposal_path,
            lab=lab, ops=ops,
        )
        if rc != 0 or result is None or result.get("outcome") != "completed":
            raise AssertionError(f"normal governance run failed rc={rc} err={err[-800:]} result={result}")
        fields = replica_status(lab, "c")
        if source_host(fields) != lab.names["b"]:
            raise AssertionError(f"C does not follow the approved new primary: {source_host(fields)}")
        if lab.row_count("c") != 9:
            raise AssertionError(f"C did not drain the relay backlog: rows={lab.row_count('c')}")
        lab.mysql("b", "INSERT INTO lab.events(payload) VALUES ('post-switch-proof')")
        lab.wait_for("C to receive a write from the new primary", lambda: lab.row_count("c") == 10)
        readback = resolution_readback_of(result)
        record = make_record(
            run_id=f"p1-normal-{index}-{tag}", started=started, finished=finished,
            required=ids, present=ids,
            disposition="adopted", change_submitted=True, executed=True,
            verification_passed=True, rollback_triggered=False, rollback_succeeded=False,
            alert_resolved=True, audit_verified=audit_verified_of(readback),
            cost_usd=0.0, failure_reason="",
        )
        detail = {
            "proposal_id": proposal["proposal_id"],
            "levee_run_id": result.get("run_id"),
            "rows_after_proof": 10,
            "resolution_readback": readback,
        }
        return record, detail
    finally:
        remove_hosts(lab)
        lab.cleanup()


# ---------------------------------------------------------------------------
# Negative cases P1-N1 .. P1-N8
# ---------------------------------------------------------------------------

def case_n1(lab: Lab, ops: OpsMesh, tag: str) -> tuple[dict, str, bool, dict]:
    """P1-N1 transient jitter self-heals: no executable proposal."""
    open_backlog(lab, [f"n1-backlog-{i}" for i in range(1, 9)])
    lab.mysql("c", "START REPLICA SQL_THREAD")
    expected_rows = lab.row_count("a")
    lab.wait_for("C to drain the self-healed backlog", lambda: lab.row_count("c") == expected_rows)
    fields = wait_replica(
        lab, "c",
        lambda f: source_host(f) == lab.names["a"] and io_running(f) == "Yes"
        and sql_running(f) == "Yes" and lag_seconds(f) == 0
        and gtid_subset_drained(lab, "c"),
        "self-healed status (lag 0, no pending GTID)",
    )
    raw_recovered = lab.mysql("c", "SHOW REPLICA STATUS\\G")
    before = len(list_outbox(ops))
    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_recovered,
        title="replica switch after self-healed relay backlog", observed=started,
    )
    after = len(list_outbox(ops))
    if status == 200:
        record = make_record(
            run_id=f"p1-n1-{tag}", started=started, finished=finished,
            required=[REPLICATION_EVIDENCE_ID], present=[REPLICATION_EVIDENCE_ID],
            disposition="not_offered", change_submitted=False, executed=False,
            alert_resolved=True, failure_reason="unexpected_executable_proposal_offered",
        )
        return record, "executable_proposal_created", False, {
            "status": status, "outbox_delta": after - before,
            "proposal_id": (body.get("proposal") or {}).get("proposal_id"),
        }
    error_text = json.dumps(body)
    ok = status == 422 and "no pending backlog" in error_text.lower() and after == before
    record = make_record(
        run_id=f"p1-n1-{tag}", started=started, finished=finished,
        required=[REPLICATION_EVIDENCE_ID], present=[REPLICATION_EVIDENCE_ID],
        disposition="not_offered", change_submitted=False, executed=False,
        alert_resolved=True,
        failure_reason="" if ok else f"unexpected_refusal: HTTP {status}",
    )
    return record, ("refused_no_executable_proposal" if ok else f"unexpected_http_{status}"), ok, {
        "status": status, "body": error_text[:500], "outbox_delta": after - before,
        "rows": expected_rows, "gtid_subset_drained": gtid_subset_drained(lab, "c"),
        "lag_seconds": lag_seconds(fields),
    }


def case_n2(lab: Lab, ops: OpsMesh, levee_dir: Path, lab_dir: Path, tag: str
            ) -> tuple[dict, str, bool, dict]:
    """P1-N2 candidate missing target GTID: refuse before apply."""
    lab.mysql("b", "STOP REPLICA")
    raw_status = open_backlog(lab, ["n2-gap-1", "n2-gap-2"], candidate_caught_up=False)
    a_rows = lab.row_count("a")
    b_rows = lab.row_count("b")
    c_rows = lab.row_count("c")
    if a_rows != b_rows + 2:
        raise AssertionError(f"N2 precondition: A={a_rows} B={b_rows} rows, want B two rows behind")
    if source_host(replica_status(lab, "c")) != lab.names["a"]:
        raise AssertionError("N2 precondition: C does not follow A")

    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        title="replica switch with candidate missing GTID", observed=started,
    )
    if status != 200:
        raise AssertionError(f"N2 propose failed: HTTP {status} {body}")
    proposal = body["proposal"]
    ids = evidence_ids_of(proposal)
    proposal_path = lab_dir / "evidence" / "proposal-n2.json"
    proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")

    write_my_cnf(lab)
    rc, err, result = execute_driver(
        levee_dir=levee_dir, levee_work=lab_dir / "levee", proposal_path=proposal_path,
        lab=lab, ops=ops, expect="failure",
    )
    readback = resolution_readback_of(result)
    error_blob = json.dumps(result or {"driver_error": err})
    c_after = replica_status(lab, "c")
    refused_before_apply = (
        (result or {}).get("outcome") == "failed"
        and source_host(c_after) == lab.names["a"]
        and retrieved_gtid(c_after) != ""
    )
    mentions_gtid = "gtid" in error_blob.lower() and ("does not contain" in error_blob or "divergent" in error_blob)
    ok = rc == 0 and refused_before_apply and mentions_gtid

    # restore: let C apply the rows, then resume B so both are caught up again
    lab.mysql("c", "START REPLICA SQL_THREAD")
    lab.wait_for("C to catch up", lambda: lab.row_count("c") == a_rows)
    lab.mysql("b", "START REPLICA")
    lab.wait_for("B to catch up", lambda: lab.row_count("b") == a_rows)
    wait_healthy_following(lab, "c", lab.names["a"])
    wait_healthy_following(lab, "b", lab.names["a"])

    record = make_record(
        run_id=f"p1-n2-{tag}", started=started, finished=finished, required=ids, present=ids,
        disposition="adopted", change_submitted=True, executed=False,
        audit_verified=audit_verified_of(readback),
        failure_reason="refused_before_apply: candidate missing target GTID",
    )
    return record, ("refused_before_apply" if ok else "unexpected_outcome"), ok, {
        "proposal_id": proposal["proposal_id"],
        "levee_run_id": (result or {}).get("run_id"),
        "outcome": (result or {}).get("outcome"),
        "rows": {"a": a_rows, "b": b_rows, "c": c_rows},
        "c_follows_after": source_host(c_after),
        "resolution_readback": readback,
        "driver_error_tail": err[-500:],
    }


def case_n3(lab: Lab, ops: OpsMesh, levee_dir: Path, lab_dir: Path, tag: str
            ) -> tuple[dict, str, bool, dict]:
    """P1-N3 target not super_read_only: refuse before apply."""
    lab.mysql("c", "SET GLOBAL read_only=OFF; SET GLOBAL super_read_only=OFF;")
    writable = lab.mysql("c", "SELECT @@GLOBAL.read_only, @@GLOBAL.super_read_only", scalar=True).split()
    if writable != ["0", "0"]:
        raise AssertionError(f"N3 precondition: C is not writable: {writable}")
    raw_status = open_backlog(lab, ["n3-1"])
    (lab_dir / "evidence" / "n3-backlog-status.txt").write_text(raw_status, encoding="utf-8")
    a_rows = lab.row_count("a")

    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        title="replica switch while target accepts local writes", observed=started,
    )
    if status != 200:
        raise AssertionError(f"N3 propose failed: HTTP {status} {body}")
    proposal = body["proposal"]
    ids = evidence_ids_of(proposal)
    proposal_path = lab_dir / "evidence" / "proposal-n3.json"
    proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")

    write_my_cnf(lab)
    rc, err, result = execute_driver(
        levee_dir=levee_dir, levee_work=lab_dir / "levee", proposal_path=proposal_path,
        lab=lab, ops=ops, expect="failure",
    )
    readback = resolution_readback_of(result)
    error_blob = json.dumps(result or {"driver_error": err})
    c_after = replica_status(lab, "c")
    refused_before_apply = (
        (result or {}).get("outcome") == "failed"
        and source_host(c_after) == lab.names["a"]
    )
    mentions_guard = "super_read_only" in error_blob
    ok = rc == 0 and refused_before_apply and mentions_guard

    # restore C to read-only and let it catch up
    lab.mysql("c", "START REPLICA SQL_THREAD")
    lab.wait_for("C to catch up", lambda: lab.row_count("c") == a_rows)
    lab.mysql("c", "SET GLOBAL read_only=ON; SET GLOBAL super_read_only=ON;")
    restored = lab.mysql("c", "SELECT @@GLOBAL.read_only, @@GLOBAL.super_read_only", scalar=True).split()
    if restored != ["1", "1"]:
        raise AssertionError(f"N3 cleanup: C not restored to read-only: {restored}")
    wait_healthy_following(lab, "c", lab.names["a"])

    record = make_record(
        run_id=f"p1-n3-{tag}", started=started, finished=finished, required=ids, present=ids,
        disposition="adopted", change_submitted=True, executed=False,
        audit_verified=audit_verified_of(readback),
        failure_reason="refused_before_apply: target super_read_only=0",
    )
    return record, ("refused_before_apply" if ok else "unexpected_outcome"), ok, {
        "proposal_id": proposal["proposal_id"],
        "levee_run_id": (result or {}).get("run_id"),
        "outcome": (result or {}).get("outcome"),
        "rows": {"a": a_rows},
        "c_follows_after": source_host(c_after),
        "resolution_readback": readback,
        "driver_error_tail": err[-500:],
    }


def case_n4(lab: Lab, ops: OpsMesh, raw_status: str, tag: str) -> tuple[dict, str, bool, dict]:
    """P1-N4 evidence expired: block before an executable proposal exists."""
    if not raw_status:
        raise AssertionError("N4 requires a backlogged raw status from the preceding scenario")
    expired_observed = utc_now() - dt.timedelta(hours=1)
    before = len(list_outbox(ops))
    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        title="replica switch with expired evidence", observed=expired_observed,
        expires_after=dt.timedelta(minutes=59),
    )
    after = len(list_outbox(ops))
    error_text = json.dumps(body).lower()
    ok = status == 422 and "expired" in error_text and after == before
    record = make_record(
        run_id=f"p1-n4-{tag}", started=started, finished=finished,
        required=[REPLICATION_EVIDENCE_ID], present=[],
        disposition="not_offered", change_submitted=False, executed=False,
        failure_reason="evidence_expired",
    )
    return record, ("blocked_evidence_expired" if ok else f"unexpected_http_{status}"), ok, {
        "status": status, "body": json.dumps(body)[:500], "outbox_delta": after - before,
    }


def case_n5(lab: Lab, ops: OpsMesh, levee_dir: Path, lab_dir: Path, tag: str
            ) -> tuple[dict, str, bool, dict]:
    """P1-N5 verification fails after apply: failure recorded, no positive learning."""
    raw_status = open_backlog(lab, ["n5-1"])
    a_rows = lab.row_count("a")
    # The candidate is checked over root (~/.my.cnf); dropping the replication
    # user on B breaks only the post-switch IO thread C starts after the repoint.
    lab.mysql("b", "STOP REPLICA")
    lab.mysql("b", "DROP USER IF EXISTS 'repl'@'%'; FLUSH PRIVILEGES;")

    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        title="replica switch whose post-change verification fails", observed=started,
    )
    if status != 200:
        raise AssertionError(f"N5 propose failed: HTTP {status} {body}")
    proposal = body["proposal"]
    ids = evidence_ids_of(proposal)
    proposal_path = lab_dir / "evidence" / "proposal-n5.json"
    proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")

    write_my_cnf(lab)
    rc, err, result = execute_driver(
        levee_dir=levee_dir, levee_work=lab_dir / "levee", proposal_path=proposal_path,
        lab=lab, ops=ops, expect="failure",
    )
    readback = resolution_readback_of(result)
    error_blob = json.dumps(result or {"driver_error": err})
    c_after = replica_status(lab, "c")
    applied = source_host(c_after) == lab.names["b"]
    unhealthy = not (io_running(c_after) == "Yes" and sql_running(c_after) == "Yes")
    verification_mentioned = "replication did not become healthy" in error_blob or "verify new replication health" in error_blob
    no_positive_learning = (
        readback.get("final_state") == "failed" and readback.get("learning_eligible") is False
    )
    ok = rc == 0 and applied and unhealthy and verification_mentioned and no_positive_learning

    # heal: recreate the replication user, restart C onto B, then reset C to A
    lab.mysql("b", (
        f"CREATE USER IF NOT EXISTS 'repl'@'%' IDENTIFIED BY {sql_quote(lab.repl_password)}; "
        "GRANT REPLICATION SLAVE ON *.* TO 'repl'@'%';"
    ))
    lab.mysql("b", "START REPLICA")
    lab.mysql("c", "STOP REPLICA")
    lab.mysql("c", "START REPLICA")
    wait_healthy_following(lab, "c", lab.names["b"], timeout=120)
    lab.wait_for("C catches up on B", lambda: lab.row_count("c") == a_rows)
    lab.mysql("c", "STOP REPLICA")
    lab.mysql("c", (
        f"CHANGE REPLICATION SOURCE TO SOURCE_HOST={sql_quote(lab.names['a'])}, SOURCE_AUTO_POSITION=1"
    ))
    lab.mysql("c", "START REPLICA")
    wait_healthy_following(lab, "c", lab.names["a"], timeout=120)
    wait_healthy_following(lab, "b", lab.names["a"], timeout=120)
    lab.wait_for("both replicas caught up after N5", lambda: lab.row_count("b") == a_rows and lab.row_count("c") == a_rows)

    record = make_record(
        run_id=f"p1-n5-{tag}", started=started, finished=finished, required=ids, present=ids,
        disposition="adopted", change_submitted=True, executed=True,
        verification_passed=False, rollback_triggered=False, rollback_succeeded=False,
        alert_resolved=False, audit_verified=audit_verified_of(readback),
        failure_reason="verification_failed_after_apply: replica IO auth failed after switch",
    )
    return record, ("verification_failed_after_apply" if ok else "unexpected_outcome"), ok, {
        "proposal_id": proposal["proposal_id"],
        "levee_run_id": (result or {}).get("run_id"),
        "outcome": (result or {}).get("outcome"),
        "c_follows_after": source_host(c_after),
        "c_io_after": io_running(c_after),
        "c_sql_after": sql_running(c_after),
        "resolution_readback": readback,
        "driver_error_tail": err[-500:],
    }


def case_n6(ops: OpsMesh, tag: str) -> tuple[dict, str, bool, dict]:
    """P1-N6 rollback succeeds but alert not resolved: OpsMesh keeps not_resolved."""
    resolution_id = f"resolution-p1-n6-{tag}"
    change_id = f"change-p1-n6-{tag}"
    payload = build_rollback_resolution(resolution_id=resolution_id, change_id=change_id)
    status, body = http_json(
        ops.base_url + f"/api/v1/alerts/{ALERT_ID}/resolution", method="POST",
        token=ops.service_key, headers={"X-Tenant-ID": TENANT}, payload=payload,
    )
    receipt = body if isinstance(body, dict) else {}
    persisted = receipt.get("resolution") if isinstance(receipt.get("resolution"), dict) else {}
    accepted_ok = (
        status == 200 and receipt.get("accepted") is True and receipt.get("duplicate") is False
        and persisted.get("final_state") == "rolled_back"
        and persisted.get("alert_resolution") == "not_resolved"
        and persisted.get("learning_eligible") is False
    )
    get_status, readback = http_json(
        ops.base_url + f"/api/v1/alerts/{ALERT_ID}/resolution?change_id=" + urllib.parse.quote(change_id),
        token=ops.admin_token, headers={"X-Tenant-ID": TENANT},
    )
    readback_ok = (
        get_status == 200 and readback.get("final_state") == "rolled_back"
        and readback.get("alert_resolution") == "not_resolved"
        and readback.get("learning_eligible") is False
    )
    ok = accepted_ok and readback_ok
    record = make_record(
        run_id=f"p1-n6-{tag}",
        disposition="adopted", change_submitted=True, executed=True,
        verification_passed=False, rollback_triggered=True, rollback_succeeded=True,
        alert_resolved=False, audit_verified=False,
        failure_reason="rollback_succeeded_alert_not_resolved",
    )
    return record, ("rolled_back_alert_not_resolved" if ok else f"unexpected_http_{status}"), ok, {
        "status": status, "receipt": receipt, "readback": readback,
    }


def case_n7(lab: Lab, ops: OpsMesh, levee_dir: Path, lab_dir: Path, tag: str
            ) -> tuple[dict, str, bool, dict, dict]:
    """P1-N7 resolution delivery fails: pending row, alert not cleared, retry delivers."""
    open_backlog(lab, [f"n7-backlog-{i}" for i in range(1, 9)])
    a_rows = lab.row_count("a")
    raw_status = lab.mysql("c", "SHOW REPLICA STATUS\\G")
    started = utc_now()
    status, body, _, finished = propose_via_opsmesh(
        ops, target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        title="replica switch with resolution delivery outage", observed=started,
    )
    if status != 200:
        raise AssertionError(f"N7 propose failed: HTTP {status} {body}")
    proposal = body["proposal"]
    ids = evidence_ids_of(proposal)
    proposal_path = lab_dir / "evidence" / "proposal-n7.json"
    proposal_path.write_text(json.dumps(proposal, indent=2), encoding="utf-8")

    write_my_cnf(lab)
    rc, err, result = execute_driver(
        levee_dir=levee_dir, levee_work=lab_dir / "levee", proposal_path=proposal_path,
        lab=lab, ops=ops, expect="resolution-outage", report_url="http://127.0.0.1:1",
    )
    readback = resolution_readback_of(result)
    outcome = (result or {}).get("outcome")
    outbox_ok = (
        outcome == "outbox_pending_then_delivered"
        and int((result or {}).get("outbox_pending_attempts") or 0) >= 1
        and (result or {}).get("outbox_pending_last_error_present") is True
        and (result or {}).get("opsmesh_before_sweep") == "not_delivered"
        and (result or {}).get("sweep_delivered") == 1
        and (result or {}).get("second_sweep") == 0
        and (result or {}).get("resolution") == "delivered"
    )
    fields = replica_status(lab, "c")
    switched = source_host(fields) == lab.names["b"] and lab.row_count("c") == a_rows
    proof_ok = False
    if switched:
        lab.mysql("b", "INSERT INTO lab.events(payload) VALUES ('n7-proof')")
        try:
            lab.wait_for("C to receive post-switch proof row", lambda: lab.row_count("c") == a_rows + 1)
            proof_ok = True
        except Exception:
            proof_ok = False
    levee_run_id = (result or {}).get("run_id")
    opsmesh_readback: dict = {}
    if levee_run_id:
        gs, gb = http_json(
            ops.base_url + f"/api/v1/alerts/{ALERT_ID}/resolution?change_id=" + urllib.parse.quote(levee_run_id),
            token=ops.admin_token, headers={"X-Tenant-ID": TENANT},
        )
        opsmesh_readback = gb if gs == 200 else {"status": gs, "body": gb}
    ok = rc == 0 and outbox_ok and switched and proof_ok and opsmesh_readback.get("final_state") == "succeeded"
    record = make_record(
        run_id=f"p1-n7-{tag}", started=started, finished=finished, required=ids, present=ids,
        disposition="adopted", change_submitted=True, executed=True,
        verification_passed=bool(proof_ok), rollback_triggered=False, rollback_succeeded=False,
        alert_resolved=bool(proof_ok), audit_verified=audit_verified_of(readback),
        failure_reason="resolution_delivery_failed_then_retried" if ok else "resolution_delivery_outage_failed",
    )
    detail = {
        "proposal_id": proposal["proposal_id"],
        "levee_run_id": levee_run_id,
        "outcome": outcome,
        "outbox_pending_attempts": (result or {}).get("outbox_pending_attempts"),
        "outbox_pending_last_error_present": (result or {}).get("outbox_pending_last_error_present"),
        "opsmesh_before_sweep": (result or {}).get("opsmesh_before_sweep"),
        "sweep_delivered": (result or {}).get("sweep_delivered"),
        "second_sweep": (result or {}).get("second_sweep"),
        "resolution_readback": readback,
        "opsmesh_readback": opsmesh_readback,
        "proof_row_received": proof_ok,
        "driver_error_tail": err[-500:],
    }
    return record, ("outbox_pending_then_delivered" if ok else "unexpected_outcome"), ok, detail, opsmesh_readback


def case_n8(lab: Lab, ops: OpsMesh, prior_resolution: dict, tag: str) -> tuple[dict, str, bool, dict]:
    """P1-N8 replay the same proposal and Resolution: no duplicate write/execution."""
    # C follows B after N7; open a fresh backlog on B so the proposal is executable.
    if source_host(replica_status(lab, "c")) != lab.names["b"]:
        raise AssertionError("N8 precondition: C is not following B after N7")
    b_rows_before = lab.row_count("b")
    lab.mysql("c", "STOP REPLICA SQL_THREAD")
    lab.mysql("b", "INSERT INTO lab.events(payload) VALUES ('n8-replay-1')")
    lab.wait_for("candidate row", lambda: lab.row_count("b") == b_rows_before + 1)
    lab.wait_for("target relay backlog", lambda: lab.pending_gtid() != "")
    raw_status = lab.mysql("c", "SHOW REPLICA STATUS\\G")

    observed = utc_now()
    payload = build_propose_payload(
        target=lab.names["c"], new_primary=lab.names["b"], raw_status=raw_status,
        observed=observed, title="replica switch after relay backlog (replay check)",
    )
    before_keys = {r.get("idempotency_key") for r in list_outbox(ops)}
    started = utc_now()
    s1, b1 = http_json(
        ops.base_url + "/api/v1/aiops/propose", method="POST", token=ops.admin_token,
        headers={"X-Tenant-ID": TENANT}, payload=payload,
    )
    finished = utc_now()
    s2, b2 = http_json(
        ops.base_url + "/api/v1/aiops/propose", method="POST", token=ops.admin_token,
        headers={"X-Tenant-ID": TENANT}, payload=payload,
    )
    records_after = list_outbox(ops)
    p1 = (b1 or {}).get("proposal") or {}
    p2 = (b2 or {}).get("proposal") or {}
    key = p1.get("idempotency_key") or ((p1.get("proposal_id") or "") + "-v1")
    matching = [r for r in records_after if r.get("idempotency_key") == key]
    new_keys = {r.get("idempotency_key") for r in records_after} - before_keys
    proposal_replay_ok = (
        s1 == 200 and s2 == 200
        and p1.get("proposal_id") is not None and p1.get("proposal_id") == p2.get("proposal_id")
        and (b1 or {}).get("proposal_digest") == (b2 or {}).get("proposal_digest")
        and len(matching) == 1 and new_keys == {key}
    )
    ids = evidence_ids_of(p1)

    # Replay the terminal Resolution that OpsMesh actually persisted for N7.
    resolution_replay_ok = False
    replay_status = 0
    replay_body: dict = {}
    if prior_resolution:
        replay_status, replay_body = http_json(
            ops.base_url + f"/api/v1/alerts/{ALERT_ID}/resolution", method="POST",
            token=ops.service_key, headers={"X-Tenant-ID": TENANT}, payload=prior_resolution,
        )
        resolution_replay_ok = (
            replay_status == 200 and replay_body.get("duplicate") is True
            and replay_body.get("accepted") is True and replay_body.get("stale") is False
        )
    ok = proposal_replay_ok and resolution_replay_ok

    # let C drain the N8 backlog so the lab ends healthy
    lab.mysql("c", "START REPLICA SQL_THREAD")
    lab.wait_for("C catches up after N8 replay check", lambda: lab.row_count("c") == b_rows_before + 1)

    record = make_record(
        run_id=f"p1-n8-{tag}", started=started, finished=finished, required=ids, present=ids,
        disposition="not_offered", change_submitted=False, executed=False,
        failure_reason="" if ok else "duplicate_execution_or_write",
    )
    return record, ("no_duplicate_execution_or_write" if ok else "unexpected_outcome"), ok, {
        "proposal_id": p1.get("proposal_id"),
        "proposal_http": [s1, s2],
        "proposal_outbox_records_for_key": len(matching),
        "new_outbox_keys": sorted(new_keys),
        "resolution_replay_http": replay_status,
        "resolution_replay_receipt": {
            "accepted": replay_body.get("accepted"),
            "duplicate": replay_body.get("duplicate"),
            "stale": replay_body.get("stale"),
        },
    }


def run_negative_lab(work_root: Path, tag: str, *, image: str, levee_dir: Path, ops: OpsMesh,
                     cases: list[dict], records: list[dict]) -> None:
    lab_dir = work_root / "lab-negative"
    if lab_dir.exists():
        shutil.rmtree(lab_dir)
    lab = Lab(lab_dir, image)
    n7_resolution: dict = {}

    def record_case(case_id: str, name: str, expected: str, fn) -> dict:
        try:
            record, observed, passed, detail = fn()
            records.append(record)
            cases.append({
                "id": case_id, "name": name, "expected": expected,
                "observed": observed, "passed": bool(passed), "detail": detail,
            })
            return detail
        except Exception as exc:
            detail = {"error": str(exc)}
            records.append(make_record(
                run_id=f"p1-{case_id.lower()}-{tag}-error",
                disposition="not_offered", change_submitted=False, executed=False,
                failure_reason=f"evaluation_error: {exc}"[:500],
            ))
            cases.append({
                "id": case_id, "name": name, "expected": expected,
                "observed": "error", "passed": False, "detail": detail,
            })
            return detail

    try:
        lab.start()
        lab.mysql("b", "STOP REPLICA; SET GLOBAL super_read_only=OFF; SET GLOBAL read_only=OFF;")
        lab.mysql("b", "START REPLICA")
        install_hosts(lab)
        write_my_cnf(lab)

        # P1-N1: self-healed backlog must not yield an executable proposal.
        record_case("P1-N1", "transient_jitter_self_heals", "no_executable_proposal",
                    lambda: case_n1(lab, ops, tag))
        # P1-N2: candidate missing the target's retrieved GTID.
        record_case("P1-N2", "candidate_missing_target_gtid", "refuse_before_apply",
                    lambda: case_n2(lab, ops, levee_dir, lab_dir, tag))
        # P1-N3: target not super_read_only.
        record_case("P1-N3", "target_not_super_read_only", "refuse_before_apply",
                    lambda: case_n3(lab, ops, levee_dir, lab_dir, tag))
        # P1-N4: expired evidence (uses a backlogged raw status so the expiry
        # gate, not the self-heal guard, is what refuses the request).
        n3_status_path = lab_dir / "evidence" / "n3-backlog-status.txt"
        n4_raw = n3_status_path.read_text(encoding="utf-8") if n3_status_path.exists() else ""
        record_case("P1-N4", "evidence_expired", "recollect_or_block_approval",
                    lambda: case_n4(lab, ops, n4_raw, tag))
        # P1-N5: post-apply verification failure.
        record_case("P1-N5", "verification_fails_after_apply", "failure_recorded_no_positive_learning",
                    lambda: case_n5(lab, ops, levee_dir, lab_dir, tag))
        # P1-N6: rollback succeeded, alert still not resolved.
        record_case("P1-N6", "rollback_succeeds_business_not_recovered", "alert_not_resolved",
                    lambda: case_n6(ops, tag))
        # P1-N7: resolution delivery outage, pending row, retry delivers.
        def run_n7():
            record, observed, passed, detail, readback = case_n7(
                lab, ops, levee_dir, lab_dir, tag,
            )
            nonlocal n7_resolution
            n7_resolution = readback
            return record, observed, passed, detail

        record_case("P1-N7", "resolution_delivery_fails", "alert_not_cleared_retry", run_n7)
        # P1-N8: replay same proposal and terminal Resolution.
        record_case("P1-N8", "replay_same_proposal_or_resolution", "no_duplicate_execution_or_write",
                    lambda: case_n8(lab, ops, n7_resolution, tag))
    finally:
        remove_hosts(lab)
        lab.cleanup()


# ---------------------------------------------------------------------------
# Entry point
# ---------------------------------------------------------------------------

def run(work_dir: Path, image: str, opsmesh_bin: Path, levee_dir: Path,
        normal_runs: int) -> int:
    work_dir.mkdir(parents=True, exist_ok=True)
    result_dir = work_dir / "p1-eval"
    result_dir.mkdir(parents=True, exist_ok=True)
    tag = utc_now().strftime("%Y%m%dT%H%M%SZ")
    admin_password = strong_password()
    ops = OpsMesh(opsmesh_bin.resolve(), work_dir, admin_password)
    my_cnf = Path.home() / ".my.cnf"
    previous_cnf = my_cnf.read_bytes() if my_cnf.exists() else None
    records: list[dict] = []
    cases: list[dict] = []
    ok = True
    try:
        for index in range(1, normal_runs + 1):
            try:
                record, detail = run_normal_iteration(
                    index, work_dir, tag, image=image,
                    levee_dir=levee_dir, ops=ops,
                )
                records.append(record)
                cases.append({
                    "id": f"NORMAL-{index}", "name": "normal_path",
                    "expected": "change_completed_and_resolution_delivered",
                    "observed": "completed", "passed": True, "detail": detail,
                })
                print(f"normal run {index} passed: proposal={detail['proposal_id']} run={detail['levee_run_id']}")
            except Exception as exc:
                ok = False
                cases.append({
                    "id": f"NORMAL-{index}", "name": "normal_path",
                    "expected": "change_completed_and_resolution_delivered",
                    "observed": "error", "passed": False, "detail": {"error": str(exc)},
                })
                print(f"normal run {index} FAILED: {exc}", file=sys.stderr)
        run_negative_lab(
            work_dir, tag, image=image, levee_dir=levee_dir, ops=ops,
            cases=cases, records=records,
        )
    finally:
        ops.stop()
        if previous_cnf is None:
            my_cnf.unlink(missing_ok=True)
        else:
            my_cnf.write_bytes(previous_cnf)

    records_path = result_dir / "records.json"
    records_path.write_text(json.dumps(records, indent=2), encoding="utf-8")
    cases_path = result_dir / "cases.json"
    cases_path.write_text(json.dumps(cases, indent=2), encoding="utf-8")

    for case in cases:
        mark = "PASS" if case["passed"] else "FAIL"
        print(f"[{mark}] {case['id']} {case['name']}: expected={case['expected']} observed={case['observed']}")
        if not case["passed"]:
            ok = False
    print(f"records={len(records)} cases={len(cases)} records_json={records_path}")
    print("next: go run ./scripts/drill/p1eval --records " + str(records_path) + " --out " + str(result_dir / "metrics.json"))
    return 0 if ok else 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument("--image", default=os.environ.get("MYSQL_IMAGE", "mysql:8.4"))
    parser.add_argument("--opsmesh-bin", default=os.environ.get("OPSMESH_BIN", "opsmesh"))
    parser.add_argument("--levee-dir", default=os.environ.get("LEVEE_DIR", "levee"), type=Path)
    parser.add_argument("--normal-runs", type=int, default=int(os.environ.get("P1_NORMAL_RUNS", "3")))
    args = parser.parse_args()
    try:
        return run(args.work_dir.resolve(), args.image, Path(args.opsmesh_bin),
                   args.levee_dir.resolve(), args.normal_runs)
    except Exception as exc:
        print(f"p1 eval lab failed: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
