"""Runtime invariants, honest limitations, and actual subprocess death."""
from dataclasses import replace
import json
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest

from scripts.research.execution_contracts.adapters import FileAdapter
from scripts.research.execution_contracts.contracts import Rejected, Uncertain
from scripts.research.execution_contracts.runtime import Runtime


class RuntimeTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)
        self.adapter = FileAdapter(self.root / "receiver")
        self.adapter.put("basis", "80")
        self.adapter.put("target", "old")
        self.runtime = Runtime(self.root / "caller.sqlite")

    def tearDown(self):
        self.runtime.close()
        self.adapter.close()
        self.temp.cleanup()

    def prepare(self):
        node = self.runtime.capture(self.adapter, "basis")
        return self.runtime.prepare(self.adapter, "target", "new", [node])

    def test_unapproved_cannot_execute(self):
        c = self.prepare()
        with self.assertRaisesRegex(Rejected, "action_not_approved"):
            self.runtime.execute(self.adapter, c)
        self.assertEqual((self.root / "receiver/target").read_text(), "old")

    def test_runtime_exclusive_ownership(self):
        with self.assertRaisesRegex(Rejected, "runtime_already_open"):
            Runtime(self.root / "caller.sqlite")

    def test_contract_strict_version_types(self):
        c = self.prepare()
        for changed in (replace(c, schema=True), replace(c, authority_epoch=True),
                        replace(c, authority_epoch=-1), replace(c, tool_version=""),
                        replace(c, observations=(replace(c.observations[0], version=True),))):
            with self.subTest(contract=changed):
                with self.assertRaises(Rejected):
                    changed.validate()

    def test_cross_owner_rejected(self):
        c = self.prepare()
        other = replace(c.observations[0], adapter_id="other")
        with self.assertRaisesRegex(Rejected, "cross_owner"):
            replace(c, observations=(other,) + c.observations[1:]).validate()

    def test_conflicting_versions_cannot_derive(self):
        old = self.runtime.capture(self.adapter, "basis")
        self.adapter.put("basis", "60")
        new = self.runtime.capture(self.adapter, "basis")
        with self.assertRaisesRegex(Rejected, "conflicting_evidence"):
            self.runtime.derive([old, new], "ambiguous")

    def test_capture_detects_read_race(self):
        original = self.adapter.read
        def change(key):
            self.adapter.put(key, "changed during read")
            return original(key)
        self.adapter.read = change
        with self.assertRaisesRegex(Rejected, "observation_race"):
            self.runtime.capture(self.adapter, "basis")

    def test_graph_persists_and_refreshes_after_restart(self):
        leaf = self.runtime.capture(self.adapter, "basis")
        summary = self.runtime.derive([leaf], "80", kind="summary")
        candidate = self.runtime.derive([summary], "limit=80", kind="candidate")
        self.runtime.close()
        self.runtime = Runtime(self.root / "caller.sqlite")
        self.adapter.put("basis", "60")
        invalid = self.runtime.refresh(self.adapter)
        self.assertEqual(set(invalid), {leaf, summary, candidate})
        with self.assertRaisesRegex(Rejected, "stale_evidence"):
            self.runtime.prepare(self.adapter, "target", "80", [candidate])
        new = self.runtime.capture(self.adapter, "basis")
        c = self.runtime.prepare(self.adapter, "target", "60", [new])
        self.runtime.approve(self.adapter, c)
        self.runtime.execute(self.adapter, c)
        self.assertEqual((self.root / "receiver/target").read_text(), "60")

    def test_late_result_cannot_derive_from_invalid_inputs(self):
        leaf = self.runtime.capture(self.adapter, "basis")
        self.adapter.put("basis", "60")
        self.runtime.refresh(self.adapter)
        with self.assertRaisesRegex(Rejected, "stale_evidence"):
            self.runtime.derive([leaf], "late result based on 80")

    def test_managed_aba_not_hidden_by_equal_content(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        self.adapter.put("basis", "60")
        self.adapter.put("basis", "80")
        with self.assertRaisesRegex(Rejected, "dependency_changed"):
            self.runtime.execute(self.adapter, c)

    def test_wrong_receipt_remains_unknown_and_can_reconcile(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        original = self.adapter.commit
        self.adapter.commit = lambda contract: replace(original(contract), payload_digest="0" * 64)
        with self.assertRaises(Uncertain):
            self.runtime.execute(self.adapter, c)
        self.assertEqual(self.runtime.state(c.action_id), "unknown")
        self.assertEqual((self.root / "receiver/target").read_text(), "new")
        self.assertIsNotNone(self.runtime.reconcile(self.adapter, c))

    def test_query_unavailable_does_not_authorize_retry(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        self.adapter.commit = lambda contract: (_ for _ in ()).throw(TimeoutError())
        with self.assertRaises(Uncertain):
            self.runtime.execute(self.adapter, c)
        self.adapter.query = lambda *args: (_ for _ in ()).throw(TimeoutError())
        self.assertIsNone(self.runtime.reconcile(self.adapter, c))
        with self.assertRaises(Uncertain):
            self.runtime.execute(self.adapter, c)
        self.assertEqual((self.root / "receiver/target").read_text(), "old")

    def test_before_dispatch_exit_leaves_approved(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        def fault(stage):
            if stage == "before_dispatch":
                raise RuntimeError("not sent")
        with self.assertRaises(RuntimeError):
            self.runtime.execute(self.adapter, c, fault)
        self.assertEqual(self.runtime.state(c.action_id), "approved")
        self.assertEqual((self.root / "receiver/target").read_text(), "old")

    def test_new_action_id_cannot_bypass_unknown(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        self.adapter.commit = lambda contract: (_ for _ in ()).throw(TimeoutError())
        with self.assertRaises(Uncertain):
            self.runtime.execute(self.adapter, c)
        with self.assertRaisesRegex(Uncertain, "equivalent_operation_unresolved"):
            self.prepare()

    def test_post_effect_rejection_is_not_reported_as_no_effect(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        def fault(stage):
            if stage == "after_effect":
                raise Rejected("late_error")
        with self.assertRaisesRegex(Uncertain, "post_effect_exception"):
            self.runtime.execute(self.adapter, c, fault)
        self.assertEqual(self.runtime.state(c.action_id), "unknown")
        self.assertEqual((self.root / "receiver/target").read_text(), "new")
        self.assertIsNotNone(self.runtime.reconcile(self.adapter, c))

    def test_missing_declared_input_is_an_explicit_negative_control(self):
        # A deliberately dishonest caller omits basis. This demonstrates a
        # limitation, not an assertion that dependency inference is complete.
        c = self.runtime.prepare(self.adapter, "target", "80", [])
        self.runtime.approve(self.adapter, c)
        self.adapter.put("basis", "60")
        self.runtime.execute(self.adapter, c)
        self.assertEqual((self.root / "receiver/target").read_text(), "80")

    def test_caller_intent_persistence_failure_prevents_dispatch(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        self.runtime.db.execute("PRAGMA query_only=ON")
        with self.assertRaises(sqlite3.OperationalError):
            self.runtime.execute(self.adapter, c)
        self.assertEqual(self.runtime.state(c.action_id), "approved")
        self.assertEqual((self.root / "receiver/target").read_text(), "old")

    def test_caller_receipt_persistence_failure_recovers_by_query(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        def read_only(stage):
            if stage == "after_effect":
                self.runtime.db.execute("PRAGMA query_only=ON")
        with self.assertRaises(sqlite3.OperationalError):
            self.runtime.execute(self.adapter, c, read_only)
        self.runtime.close()
        self.runtime = Runtime(self.root / "caller.sqlite")
        self.assertEqual(self.runtime.state(c.action_id), "unknown")
        self.assertEqual((self.root / "receiver/target").read_text(), "new")
        self.assertIsNotNone(self.runtime.reconcile(self.adapter, c))

    def test_actual_process_exit_reconciles_once(self):
        c = self.prepare()
        self.runtime.approve(self.adapter, c)
        self.runtime.close()
        code = """
import os, sys
from pathlib import Path
from scripts.research.execution_contracts.runtime import Runtime
from scripts.research.execution_contracts.adapters import FileAdapter
p=Path(sys.argv[1]); r=Runtime(p/'caller.sqlite'); a=FileAdapter(p/'receiver')
c=r.contract(sys.argv[2])
def crash(stage):
    if stage=='after_effect': os._exit(73)
r.execute(a,c,crash)
"""
        result = subprocess.run([sys.executable, "-c", code, str(self.root), c.action_id],
                                capture_output=True, text=True, timeout=15)
        self.runtime = Runtime(self.root / "caller.sqlite")
        self.assertEqual(result.returncode, 73, result.stderr)
        self.assertEqual(self.runtime.state(c.action_id), "unknown")
        self.assertEqual((self.root / "receiver/target").read_text(), "new")
        with self.assertRaises(Uncertain):
            self.runtime.execute(self.adapter, c)
        self.assertIsNotNone(self.runtime.reconcile(self.adapter, c))
        with sqlite3.connect(str(self.root / "receiver/.execution-contracts-state/receiver.sqlite")) as db:
            self.assertEqual(db.execute("SELECT count(*) FROM effects").fetchone()[0], 1)


if __name__ == "__main__":
    unittest.main()
