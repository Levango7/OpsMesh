#!/usr/bin/env python3
import threading
import unittest

import outbox_mysql_ha_lab as lab


class ProposalDigestTest(unittest.TestCase):
    def test_jcs_canonical_matches_sorted_compact_json(self):
        value = {"b": 1, "a": [True, None, "x"], "n": {"z": 0, "y": -1}}
        self.assertEqual(lab.jcs_canonical(value), '{"a":[true,null,"x"],"b":1,"n":{"y":-1,"z":0}}')

    def test_proposal_digest_is_stable_and_sensitive(self):
        payload = {"proposal_id": "p1", "revision": 1, "tenant_id": "default", "nested": {"b": 2, "a": 1}}
        digest = lab.proposal_digest(payload)
        self.assertEqual(len(digest), 64)
        reordered = {"tenant_id": "default", "nested": {"a": 1, "b": 2}, "revision": 1, "proposal_id": "p1"}
        self.assertEqual(digest, lab.proposal_digest(reordered))
        self.assertNotEqual(digest, lab.proposal_digest(dict(payload, revision=2)))


class LeveeStubStateTest(unittest.TestCase):
    def test_hits_are_counted_and_waiters_wake(self):
        state = lab.LeveeStubState()
        results = []
        waiter = threading.Thread(target=lambda: results.append(state.wait_hits(2, timeout=2.0)))
        waiter.start()
        state.record_hit("/p", "default", True, 10)
        state.record_hit("/p", "default", True, 12)
        waiter.join(timeout=3.0)
        self.assertEqual(results, [True])
        self.assertEqual(state.hits, 2)
        self.assertEqual(len(state.requests), 2)
        self.assertEqual(state.requests[0]["tenant"], "default")

    def test_block_next_and_release_toggle_gate(self):
        state = lab.LeveeStubState()
        state.block_next()
        self.assertTrue(state.block.is_set())
        self.assertFalse(state.gate.is_set())
        state.release()
        self.assertFalse(state.block.is_set())
        self.assertTrue(state.gate.is_set())

    def test_record_view_drops_payload_and_owner_identity(self):
        view = lab.record_view({
            "status": "sending", "attempt_count": 0, "lease_owner": "host-proposal-outbox",
            "lease_epoch": 1, "lease_expires_at": "2026-12-20T19:24:20Z", "payload": "secret",
        })
        self.assertEqual(view["status"], "sending")
        self.assertTrue(view["lease_owner_present"])
        self.assertNotIn("payload", view)
        self.assertNotIn("lease_owner", view)


if __name__ == "__main__":
    unittest.main()
