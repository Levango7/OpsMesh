#!/usr/bin/env python3
import datetime as dt
import hashlib
import json
import unittest

import p1_eval_lab as p1
from mysql_replication_lab import parse_replica_status


class JcsAndDigestTest(unittest.TestCase):
    def test_jcs_canonical_orders_keys_and_keeps_types(self):
        value = {"b": 1, "a": [True, None, "x"], "n": {"z": 0, "y": -1}}
        self.assertEqual(
            p1.jcs_canonical(value),
            '{"a":[true,null,"x"],"b":1,"n":{"y":-1,"z":0}}',
        )

    def test_jcs_rejects_floats_and_non_string_keys(self):
        with self.assertRaises(TypeError):
            p1.jcs_canonical(1.5)
        with self.assertRaises(TypeError):
            p1.jcs_canonical({1: "x"})

    def test_rollback_resolution_payload_is_self_digesting(self):
        payload = p1.build_rollback_resolution(
            resolution_id="resolution-p1-n6-t", change_id="change-p1-n6-t",
        )
        self.assertEqual(payload["final_state"], "rolled_back")
        self.assertEqual(payload["alert_resolution"], "not_resolved")
        self.assertEqual(payload["rollback"]["status"], "succeeded")
        self.assertFalse(payload["learning_eligible"])
        without = {k: v for k, v in payload.items() if k != "content_digest"}
        expected = hashlib.sha256(p1.jcs_canonical(without).encode("utf-8")).hexdigest()
        self.assertEqual(payload["content_digest"]["value"], expected)
        self.assertEqual(payload["content_digest"]["alg"], "sha256")
        # Any semantic change must change the digest.
        changed = dict(payload)
        changed["summary"] = payload["summary"] + "!"
        self.assertNotEqual(
            p1.resolution_content_digest(changed),
            payload["content_digest"]["value"],
        )

    def test_rollback_resolution_round_trips_through_json(self):
        payload = p1.build_rollback_resolution(
            resolution_id="resolution-p1-n6-t2", change_id="change-p1-n6-t2",
        )
        decoded = json.loads(json.dumps(payload))
        self.assertEqual(decoded["content_digest"], payload["content_digest"])
        self.assertEqual(decoded["idempotency_key"], "resolution-p1-n6-t2")


class PayloadAndRecordTest(unittest.TestCase):
    def test_propose_payload_exposes_bounded_evidence_and_switch(self):
        observed = dt.datetime(2026, 12, 19, 8, 0, 0, tzinfo=dt.UTC)
        payload = p1.build_propose_payload(
            target="mysql-c", new_primary="mysql-b", raw_status="Source_Host: mysql-a\n",
            observed=observed, title="switch",
        )
        self.assertEqual(payload["mysqlReplication"]["resource"], "mysql-c")
        self.assertEqual(payload["mysqlReplication"]["observedAt"], "2026-12-19T08:00:00.000Z")
        self.assertEqual(payload["mysqlReplication"]["expiresAt"], "2026-12-19T08:15:00.000Z")
        self.assertEqual(payload["replicaSwitch"], {"targetHost": "mysql-c", "newPrimary": "mysql-b"})
        self.assertEqual(payload["tenantID"], "default")
        self.assertEqual(payload["plan"]["generatedAt"], "2026-12-19T08:00:00.000Z")

    def test_record_contract_matches_go_field_names(self):
        record = p1.make_record(
            run_id="p1-n1-t", disposition="not_offered",
            change_submitted=False, executed=False,
            required=["ev-1"], present=[],
            failure_reason="evidence_expired",
        )
        self.assertEqual(record["diagnosis_started_at"], p1.ZERO_TIME)
        self.assertEqual(record["diagnosis_finished_at"], p1.ZERO_TIME)
        self.assertEqual(record["evidence_required"], ["ev-1"])
        self.assertEqual(record["evidence_present"], [])
        self.assertEqual(record["disposition"], "not_offered")
        self.assertFalse(record["change_submitted"])
        self.assertFalse(record["executed"])
        self.assertEqual(record["failure_reason"], "evidence_expired")
        self.assertEqual(record["cost_usd"], 0.0)
        json.dumps(record)

    def test_record_timestamps_are_utc_rfc3339(self):
        started = dt.datetime(2026, 12, 19, 8, 0, 0, 123000, tzinfo=dt.UTC)
        record = p1.make_record(
            run_id="r", started=started,
            finished=started + dt.timedelta(seconds=2),
            disposition="adopted", change_submitted=True, executed=True,
        )
        self.assertEqual(record["diagnosis_started_at"], "2026-12-19T08:00:00.123Z")
        self.assertEqual(record["diagnosis_finished_at"], "2026-12-19T08:00:02.123Z")


class ReplicaFieldHelpersTest(unittest.TestCase):
    SAMPLE = """*************************** 1. row ***************************
Source_Host: p05-mysql-a
Replica_IO_Running: Yes
Replica_SQL_Running: Yes
Seconds_Behind_Source: 0
Retrieved_Gtid_Set: uuid:1-9
Executed_Gtid_Set: uuid:1-9
Auto_Position: 1
"""

    def test_helpers_read_modern_and_legacy_fields(self):
        fields = parse_replica_status(self.SAMPLE)
        self.assertEqual(p1.source_host(fields), "p05-mysql-a")
        self.assertEqual(p1.io_running(fields), "Yes")
        self.assertEqual(p1.sql_running(fields), "Yes")
        self.assertEqual(p1.lag_seconds(fields), 0)
        self.assertEqual(p1.retrieved_gtid(fields), "uuid:1-9")
        self.assertEqual(p1.executed_gtid(fields), "uuid:1-9")
        legacy = parse_replica_status(
            "Master_Host: old-a\nSlave_IO_Running: No\nSlave_SQL_Running: No\nSeconds_Behind_Master: NULL\n"
        )
        self.assertEqual(p1.source_host(legacy), "old-a")
        self.assertEqual(p1.io_running(legacy), "No")
        self.assertIsNone(p1.lag_seconds(legacy))


if __name__ == "__main__":
    unittest.main()
