#!/usr/bin/env python3
"""Three-node MySQL replication lab for GitHub-hosted runners.

Creates A (source), B (replica/candidate) and C (replica/target), proves GTID
replication, pauses C's SQL thread to create a real relay backlog, captures
sanitized evidence, then resumes replication and verifies recovery. It never
performs a failover or invokes an execution path. All resources are removed on
exit. The script uses only the Python standard library and the Docker CLI.
"""
from __future__ import annotations

import argparse
import datetime as dt
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time

REDACT: list[str] = []


def safe(text: str) -> str:
    """Redact generated credentials from logs and errors."""
    for value in REDACT:
        if value:
            text = text.replace(value, "<redacted>")
    return text


def sql_quote(value: str) -> str:
    """Quote one SQL string literal."""
    return "'" + value.replace("'", "''") + "'"


def run_cmd(args: list[str], *, env: dict[str, str] | None = None) -> str:
    # The executable is fixed; only Docker subcommands/arguments are expanded.
    proc = subprocess.run(["docker", *args[1:]], text=True, capture_output=True, env=env, check=False, shell=False)
    if proc.returncode != 0:
        detail = safe((proc.stderr or proc.stdout or "").strip())
        raise RuntimeError(f"command failed (docker): {detail[:500]}")
    return proc.stdout.strip()


def parse_replica_status(raw: str) -> dict[str, str]:
    """Parse whitelisted fields from SHOW REPLICA STATUS output."""
    allowed = {
        "Source_Host", "Replica_IO_Running", "Replica_SQL_Running",
        "Seconds_Behind_Source", "Retrieved_Gtid_Set", "Executed_Gtid_Set",
        "Channel_Name", "Auto_Position", "Last_IO_Errno", "Last_SQL_Errno",
        "Master_Host", "Slave_IO_Running", "Slave_SQL_Running",
        "Seconds_Behind_Master",
    }
    fields: dict[str, str] = {}
    for line in raw.splitlines():
        key, sep, value = line.partition(":")
        if not sep or key.strip() not in allowed:
            continue
        fields[key.strip()] = value.strip()
    return fields


def evidence_from_status(resource: str, raw: str, pending_gtid: str, recovered: bool) -> dict[str, object]:
    """Build the sanitized evidence document, never including raw SQL text."""
    fields = parse_replica_status(raw)
    lag: int | None = None
    raw_lag = fields.get("Seconds_Behind_Source", fields.get("Seconds_Behind_Master", ""))
    if raw_lag and raw_lag != "NULL":
        lag = int(raw_lag)
    return {
        "schema_version": "mysql-replication-lab/v1",
        "resource": resource,
        "source_host": fields.get("Source_Host", fields.get("Master_Host", "")),
        "io_running": fields.get("Replica_IO_Running", fields.get("Slave_IO_Running", "")),
        "sql_running": fields.get("Replica_SQL_Running", fields.get("Slave_SQL_Running", "")),
        "lag_seconds": lag,
        "pending_gtid_set": pending_gtid,
        "recovered": recovered,
        "observed_at": dt.datetime.now(dt.UTC).isoformat(),
        "expires_at": (dt.datetime.now(dt.UTC) + dt.timedelta(minutes=15)).isoformat(),
    }


class Lab:
    def __init__(self, work_dir: Path, image: str) -> None:
        self.work_dir = work_dir
        self.evidence_dir = work_dir / "evidence"
        self.env_file = work_dir / "p05-lab.env"
        run_id = os.environ.get("GITHUB_RUN_ID", "local")
        self.prefix = f"p05-{run_id}-mysql"
        self.network = f"p05-{run_id}-repl-net"
        self.image = image
        self.names = {role: f"{self.prefix}-{role}" for role in ("a", "b", "c")}
        self.root_password = secrets.token_hex(16)
        self.repl_password = secrets.token_hex(16)
        REDACT.extend([self.root_password, self.repl_password])

    def mysql(self, role: str, sql: str, *, scalar: bool = False) -> str:
        args = [
            "docker", "exec", "-e", f"MYSQL_PWD={self.root_password}",
            self.names[role], "mysql", "-uroot",
        ]
        if scalar:
            args.append("-N")
        args.extend(["-e", sql])
        return run_cmd(args)

    def row_count(self, role: str) -> int:
        return int(self.mysql(role, "SELECT COUNT(*) FROM lab.events", scalar=True).splitlines()[-1])

    def wait_for(self, description: str, predicate, timeout: int = 120) -> None:
        deadline = time.monotonic() + timeout
        last_error = ""
        while time.monotonic() < deadline:
            try:
                if predicate():
                    return
            except Exception as exc:
                last_error = safe(str(exc))
            time.sleep(2)
        raise TimeoutError(f"timeout waiting for {description}: {last_error}")

    def start(self) -> None:
        self.work_dir.mkdir(parents=True, exist_ok=True)
        self.evidence_dir.mkdir(parents=True, exist_ok=True)
        self.env_file.write_text(
            f"MYSQL_ROOT_PASSWORD={self.root_password}\n"
            f"MYSQL_REPLICATION_PASSWORD={self.repl_password}\n",
            encoding="utf-8",
        )
        self.env_file.chmod(0o600)
        run_cmd(["docker", "network", "create", self.network])
        for index, role in enumerate(("a", "b", "c"), start=1):
            args = [
                "docker", "run", "-d", "--name", self.names[role],
                "--network", self.network, "--env-file", str(self.env_file),
                "--memory", "768m", "--cpus", "1.0", self.image,
                f"--server-id={index}", "--log-bin=binlog", "--binlog-format=ROW",
                "--gtid-mode=ON", "--enforce-gtid-consistency=ON",
                "--relay-log=relay-bin", "--performance-schema=ON",
            ]
            run_cmd(args)
        self.wait_for("MySQL containers to accept connections", self._containers_ready)
        # The official image must finish root-password initialization before
        # super_read_only is enabled; enabling it as a startup flag makes the
        # entrypoint fail with ERROR 1290 and kills the container.
        for role in ("b", "c"):
            self.mysql(role, "SET GLOBAL read_only=ON; SET GLOBAL super_read_only=ON;")
        self.mysql("a", (
            f"CREATE USER IF NOT EXISTS 'repl'@'%' IDENTIFIED BY {sql_quote(self.repl_password)}; "
            "GRANT REPLICATION SLAVE ON *.* TO 'repl'@'%'; "
            "CREATE DATABASE IF NOT EXISTS lab; "
            "CREATE TABLE IF NOT EXISTS lab.events(id BIGINT PRIMARY KEY AUTO_INCREMENT, payload VARCHAR(64));"
        ))
        for role in ("b", "c"):
            self.mysql(role, (
                f"CHANGE REPLICATION SOURCE TO SOURCE_HOST={sql_quote(self.names['a'])}, "
                f"SOURCE_USER='repl', SOURCE_PASSWORD={sql_quote(self.repl_password)}, "
                "SOURCE_AUTO_POSITION=1, SOURCE_SSL=1; START REPLICA;"
            ))
        self.wait_for("initial replica health", self._replicas_healthy)
        self.mysql("a", "INSERT INTO lab.events(payload) VALUES ('initial')")
        self.wait_for("initial row on every replica", lambda: all(self.row_count(role) == 1 for role in ("b", "c")))

    def _containers_ready(self) -> bool:
        for role in ("a", "b", "c"):
            self.mysql(role, "SELECT 1")
        return True

    def _replicas_healthy(self) -> bool:
        for role in ("b", "c"):
            fields = parse_replica_status(self.mysql(role, "SHOW REPLICA STATUS\\G"))
            if fields.get("Replica_IO_Running") != "Yes" or fields.get("Replica_SQL_Running") != "Yes":
                return False
        return True

    def pending_gtid(self) -> str:
        return self.mysql("c", (
            "SELECT GTID_SUBTRACT((SELECT RECEIVED_TRANSACTION_SET FROM "
            "performance_schema.replication_connection_status WHERE CHANNEL_NAME=''), @@GLOBAL.gtid_executed)"
        ), scalar=True)

    def create_backlog(self) -> str:
        """Stop C's SQL thread, write eight source rows, and capture evidence.

        Returns the raw SHOW REPLICA STATUS output so a caller (the governance
        lab) can use it as proposal evidence while the relay backlog is still
        real. Recovery is a separate method on purpose.
        """
        self.mysql("c", "STOP REPLICA SQL_THREAD")
        self.mysql("a", (
            "INSERT INTO lab.events(payload) VALUES ('backlog-1'),('backlog-2'),('backlog-3'),"
            "('backlog-4'),('backlog-5'),('backlog-6'),('backlog-7'),('backlog-8')"
        ))
        self.wait_for("source and candidate to receive all rows", lambda: self.row_count("a") == 9 and self.row_count("b") == 9)
        if self.row_count("c") != 1:
            raise AssertionError("C applied rows while its SQL thread was stopped")
        self.wait_for("relay GTID backlog on C", lambda: self.pending_gtid() != "")
        pending = self.pending_gtid()
        raw_status = self.mysql("c", "SHOW REPLICA STATUS\\G")
        evidence = evidence_from_status(self.names["c"], raw_status, pending, recovered=False)
        (self.evidence_dir / "replication-backlog.json").write_text(
            json.dumps(evidence, indent=2), encoding="utf-8",
        )
        (self.evidence_dir / "c-replica-status.txt").write_text(raw_status + "\n", encoding="utf-8")
        return raw_status

    def recover_backlog(self) -> None:
        self.mysql("c", "START REPLICA SQL_THREAD")
        self.wait_for("C to drain the relay backlog", lambda: self.row_count("c") == 9)
        self.wait_for("replica health after recovery", self._replicas_healthy)
        summary = evidence_from_status(self.names["c"], self.mysql("c", "SHOW REPLICA STATUS\\G"), "", recovered=True)
        (self.evidence_dir / "replication-recovered.json").write_text(
            json.dumps(summary, indent=2), encoding="utf-8",
        )
        print("lab passed: initial replication, real relay backlog, and recovery verified")

    def backlog_and_recover(self) -> None:
        self.create_backlog()
        self.recover_backlog()

    def diagnostics(self) -> None:
        for role, name in self.names.items():
            try:
                status = self.mysql(role, "SHOW REPLICA STATUS\\G")
                print(f"--- {role} replica status ---\n{safe(status)}", file=sys.stderr)
            except Exception as exc:
                print(f"--- {role} status query failed: {safe(str(exc))}", file=sys.stderr)
            proc = subprocess.run(
                ["docker", "logs", "--tail", "80", name],
                text=True, capture_output=True, check=False, shell=False,
            )
            output = safe((proc.stdout + proc.stderr).strip())
            if output:
                print(f"--- {role} container logs ---\n{output}", file=sys.stderr)

    def cleanup(self) -> None:
        for name in self.names.values():
            subprocess.run(["docker", "rm", "-f", name], capture_output=True, check=False, shell=False)
        subprocess.run(["docker", "network", "rm", self.network], capture_output=True, check=False, shell=False)
        self.env_file.unlink(missing_ok=True)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["run", "cleanup"])
    parser.add_argument("--work-dir", required=True, type=Path)
    parser.add_argument("--image", default=os.environ.get("MYSQL_IMAGE", "mysql:8.4"))
    args = parser.parse_args()
    lab = Lab(args.work_dir, args.image)
    if args.action == "cleanup":
        lab.cleanup()
        return 0
    try:
        lab.start()
        lab.backlog_and_recover()
        return 0
    except Exception as exc:
        print(f"lab failed: {safe(str(exc))}", file=sys.stderr)
        lab.diagnostics()
        return 1
    finally:
        lab.cleanup()


if __name__ == "__main__":
    raise SystemExit(main())
