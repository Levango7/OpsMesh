#!/usr/bin/env python3
import unittest

from mysql_replication_lab import evidence_from_status, parse_replica_status, safe, sql_quote
import mysql_replication_lab as lab


SAMPLE = """*************************** 1. row ***************************
Source_Host: mysql-a
Replica_IO_Running: Yes
Replica_SQL_Running: No
Seconds_Behind_Source: 12
Retrieved_Gtid_Set: uuid:1-12
Executed_Gtid_Set: uuid:1-10
Master_Password: must-not-appear
"""


class LabHelpersTest(unittest.TestCase):
    def test_parse_and_evidence_keep_only_bounded_fields(self):
        fields = parse_replica_status(SAMPLE)
        self.assertEqual(fields["Source_Host"], "mysql-a")
        self.assertEqual(fields["Replica_IO_Running"], "Yes")
        self.assertEqual(fields["Seconds_Behind_Source"], "12")
        self.assertNotIn("Master_Password", fields)
        evidence = evidence_from_status("mysql-c", SAMPLE, "uuid:11-12", recovered=False)
        self.assertEqual(evidence["lag_seconds"], 12)
        self.assertEqual(evidence["pending_gtid_set"], "uuid:11-12")
        self.assertFalse(evidence["recovered"])
        self.assertNotIn("password", repr(evidence).lower())

    def test_null_lag_is_not_zero(self):
        evidence = evidence_from_status("mysql-c", SAMPLE.replace("12", "NULL", 1), "", True)
        self.assertIsNone(evidence["lag_seconds"])

    def test_sql_quote_and_redaction(self):
        self.assertEqual(sql_quote("a'b"), "'a''b'")
        lab.REDACT[:] = ["generated-secret"]
        self.assertEqual(safe("password=generated-secret"), "password=<redacted>")
        lab.REDACT.clear()

    def test_backlog_is_split_into_create_and_recover(self):
        # The governance lab needs the backlog left open after evidence capture;
        # it calls create_backlog directly. Keep that seam present.
        self.assertTrue(callable(getattr(lab.Lab, "create_backlog", None)))
        self.assertTrue(callable(getattr(lab.Lab, "recover_backlog", None)))


if __name__ == "__main__":
    unittest.main()
