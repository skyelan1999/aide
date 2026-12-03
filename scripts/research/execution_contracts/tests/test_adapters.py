import dataclasses
from pathlib import Path
import shutil
import sqlite3
import tempfile
import threading
import unittest

from scripts.research.execution_contracts.adapters import FileAdapter, PluginAdapter, HTTPAdapter, LocalAPIServer
from scripts.research.execution_contracts.contracts import Contract, Rejected, Uncertain


def contract(adapter, action="action-1", payload="computed", extras=()):
    return Contract(action, adapter.adapter_id, "out.txt", payload,
                    tuple(extras) + (adapter.observe("out.txt"),),
                    adapter.authority_epoch, adapter.tool_version)


class AdapterTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.adapter = FileAdapter(self.temp.name)

    def test_real_file_dependency_and_receipt(self):
        a = self.adapter
        a.put("spec.txt", "80")
        c = contract(a, extras=(a.observe("spec.txt"),))
        a.approve(c)
        a.preflight(c)
        r = a.commit(c)
        r.verify(c)
        self.assertEqual(Path(self.temp.name, "out.txt").read_text(), "computed")
        self.assertEqual(a.query(c.action_id, c.fingerprint), r)
        self.assertEqual(a.commit(c), r)
        self.assertEqual(a.oracle_effect_count(), 1)

    def test_dependency_changed_after_preflight(self):
        a = self.adapter
        a.put("spec.txt", "80")
        c = contract(a, extras=(a.observe("spec.txt"),))
        a.approve(c)
        a.preflight(c)
        a.put("spec.txt", "60")
        with self.assertRaisesRegex(Rejected, "dependency_changed"):
            a.commit(c)
        self.assertIsNone(a.read("out.txt"))
        self.assertEqual(a.oracle_effect_count(), 0)

    def test_managed_aba_and_negative_dependency(self):
        a = self.adapter
        observation = a.observe("flag.txt")
        c = contract(a, extras=(observation,))
        a.approve(c)
        a.put("flag.txt", "temporary")
        a.put("flag.txt", None)
        self.assertEqual(a.read("flag.txt"), None)
        with self.assertRaisesRegex(Rejected, "dependency_changed"):
            a.commit(c)

    def test_listing_and_unrelated_changes(self):
        a = self.adapter
        a.put("inputs/a.txt", "a")
        c = contract(a, extras=(a.observe("inputs", kind="listing"),))
        a.approve(c)
        a.put("other.txt", "unrelated")
        self.assertTrue(a.preflight(c))
        a.put("inputs/b.txt", "b")
        with self.assertRaisesRegex(Rejected, "dependency_changed"):
            a.commit(c)

    def test_listing_managed_aba(self):
        a = self.adapter
        c = contract(a, extras=(a.observe(".", kind="listing"),))
        a.approve(c)
        a.put("transient", "value")
        a.put("transient", None)
        with self.assertRaises(Rejected):
            a.commit(c)

    def test_exact_grant_and_new_action_same_payload(self):
        a = self.adapter
        c = contract(a)
        with self.assertRaisesRegex(Rejected, "grant_missing"):
            a.commit(c)
        a.approve(c)
        altered = dataclasses.replace(c, payload="other")
        with self.assertRaises(Rejected):
            a.commit(altered)
        a.commit(c)
        with self.assertRaisesRegex(Rejected, "action_id_conflict"):
            a.query(c.action_id, altered.fingerprint)
        second = contract(a, action="action-2")
        a.approve(second)
        a.commit(second)
        self.assertEqual(a.oracle_effect_count(), 2)

    def test_revoke_rebind_and_tool_version(self):
        for operation, expected in ((lambda a: a.revoke(), "authority_changed"),
                                    (lambda a: a.rebind(), "source_rebound"),
                                    (lambda a: setattr(a, "tool_version", "v2"), "tool_version_changed")):
            with self.subTest(expected=expected), tempfile.TemporaryDirectory() as directory:
                a = FileAdapter(directory)
                c = contract(a)
                a.approve(c)
                operation(a)
                with self.assertRaisesRegex(Rejected, expected):
                    a.commit(c)
                self.assertEqual(a.oracle_effect_count(), 0)

    def test_file_pending_does_not_become_verified_after_restart(self):
        a = self.adapter
        c = contract(a)
        a.approve(c)
        def crash(_):
            raise RuntimeError("simulated loss before receipt")
        a.after_effect = crash
        with self.assertRaises(Uncertain):
            a.commit(c)
        restarted = FileAdapter(self.temp.name)
        self.assertEqual(restarted.read("out.txt"), c.payload)
        self.assertEqual(restarted.oracle_effect_count(), 1)
        self.assertIsNone(restarted.query(c.action_id, c.fingerprint))
        with self.assertRaisesRegex(Uncertain, "pending_effect"):
            restarted.commit(c)
        self.assertEqual(restarted.oracle_effect_count(), 1)

    def test_file_write_failure_is_uncertain_and_no_blind_retry(self):
        a = self.adapter
        c = contract(a)
        a.approve(c)
        a._write_file = lambda *_: (_ for _ in ()).throw(OSError("write failed"))
        with self.assertRaises(Uncertain):
            a.commit(c)
        self.assertIsNone(a.query(c.action_id, c.fingerprint))
        self.assertEqual(a.oracle_effect_count(), 0)

    def test_file_rename_before_sqlite_commit_boundary(self):
        a = self.adapter
        c = contract(a, payload="line1\r\nline2\r\n")
        a.approve(c)
        write = a._write_file
        def fail_after_rename(key, value):
            write(key, value)
            raise OSError("crash window after rename, before SQLite commit")
        a._write_file = fail_after_rename
        with self.assertRaises(Uncertain):
            a.commit(c)
        restarted = FileAdapter(self.temp.name)
        self.assertEqual(Path(self.temp.name, "out.txt").read_bytes(), c.payload.encode("utf-8"))
        self.assertEqual(restarted.read("out.txt"), c.payload)
        # This counter is intentionally NOT a filesystem crash oracle.
        self.assertEqual(restarted.oracle_effect_count(), 0)
        self.assertIsNone(restarted.query(c.action_id, c.fingerprint))
        with self.assertRaises(Uncertain):
            restarted.commit(c)

    def test_traversal_and_symlinks_rejected(self):
        for key in ("../escape", "/absolute", "a/../b", "a\\b", ".execution-contracts-state/receiver.sqlite"):
            with self.subTest(key=key), self.assertRaises(Rejected):
                self.adapter.observe(key)
        Path(self.temp.name, "alias").symlink_to("out.txt")
        with self.assertRaisesRegex(Rejected, "symlink_unsupported"):
            self.adapter.observe("alias")

    def test_concurrent_same_action_is_idempotent(self):
        a = self.adapter
        c = contract(a)
        a.approve(c)
        outcomes = []
        def worker():
            outcomes.append(FileAdapter(self.temp.name).commit(c))
        threads = [threading.Thread(target=worker) for _ in range(4)]
        for t in threads:
            t.start()
        for t in threads:
            t.join()
        self.assertEqual(len(outcomes), 4)
        self.assertTrue(all(x == outcomes[0] for x in outcomes))
        self.assertEqual(a.oracle_effect_count(), 1)

    @unittest.skipUnless(shutil.which("node"), "Node required for real plugin fixture")
    def test_plugin_subprocess_returns_candidate_then_host_writes(self):
        with tempfile.TemporaryDirectory() as directory:
            a = PluginAdapter(directory)
            c = contract(a)
            a.approve(c)
            a.commit(c).verify(c)
            self.assertEqual(Path(directory, "out.txt").read_text(), "computed")
            self.assertEqual(a.oracle_effect_count(), 1)


class HTTPAdapterTests(unittest.TestCase):
    def test_transactional_dependencies_and_lost_receipt(self):
        with tempfile.TemporaryDirectory() as directory:
            with LocalAPIServer(directory) as server:
                a = HTTPAdapter(server.url)
                a.put("spec.txt", "80")
                c = contract(a, extras=(a.observe("spec.txt"),))
                a.approve(c)
                a.preflight(c)
                a.put("spec.txt", "60")
                with self.assertRaisesRegex(Rejected, "dependency_changed"):
                    a.commit(c)
                self.assertEqual(server.oracle_effect_count(), 0)
                c = contract(a, action="fresh", extras=(a.observe("spec.txt"),))
                a.approve(c)
                def drop_response(_):
                    raise RuntimeError("connection lost after commit")
                server.after_effect = drop_response
                with self.assertRaises(Uncertain):
                    a.commit(c)
                receipt = a.query(c.action_id, c.fingerprint)
                receipt.verify(c)
                self.assertEqual(a.read("out.txt"), c.payload)
                self.assertEqual(server.oracle_effect_count(), 1)
            with LocalAPIServer(directory) as restarted:
                b = HTTPAdapter(restarted.url)
                self.assertEqual(b.query(c.action_id, c.fingerprint), receipt)
                self.assertEqual(b.commit(c), receipt)
                self.assertEqual(restarted.oracle_effect_count(), 1)
                with sqlite3.connect(str(Path(directory, ".execution-contracts-state/receiver.sqlite"))) as db:
                    self.assertEqual(db.execute("SELECT count(*) FROM effects").fetchone()[0], 1)

    def test_api_negative_listing_grant_and_revocation(self):
        with tempfile.TemporaryDirectory() as directory, LocalAPIServer(directory) as server:
            a = HTTPAdapter(server.url)
            c = contract(a, extras=(a.observe("inputs", "listing"), a.observe("missing")))
            a.approve(c)
            a.put("unrelated", "safe")
            self.assertTrue(a.preflight(c))
            a.put("inputs/a", "new")
            with self.assertRaises(Rejected):
                a.commit(c)
            c = contract(a, action="revoked")
            a.approve(c)
            a.revoke()
            with self.assertRaisesRegex(Rejected, "authority_changed"):
                a.commit(c)
            self.assertEqual(a.oracle_effect_count(), 0)

    def test_postcommit_rejection_is_uncertain_not_false_no_effect(self):
        with tempfile.TemporaryDirectory() as directory, LocalAPIServer(directory) as server:
            a = HTTPAdapter(server.url)
            c = contract(a)
            a.approve(c)
            def bad_hook(_):
                raise Rejected("injected_after_commit")
            server.after_effect = bad_hook
            with self.assertRaises(Uncertain):
                a.commit(c)
            self.assertEqual(server.oracle_effect_count(), 1)
            a.query(c.action_id, c.fingerprint).verify(c)

    def test_two_different_actions_for_same_version_only_one_commits(self):
        with tempfile.TemporaryDirectory() as directory, LocalAPIServer(directory) as server:
            a = HTTPAdapter(server.url)
            first, second = contract(a, action="one"), contract(a, action="two")
            a.approve(first)
            a.approve(second)
            a.preflight(first)
            a.preflight(second)
            results = []
            def commit(c):
                try:
                    a.commit(c)
                    results.append("verified")
                except Rejected as exc:
                    results.append(exc.code)
            threads = [threading.Thread(target=commit, args=(c,)) for c in (first, second)]
            for t in threads:
                t.start()
            for t in threads:
                t.join()
            self.assertCountEqual(results, ["verified", "dependency_changed"])
            self.assertEqual(server.oracle_effect_count(), 1)

    def test_api_does_not_allow_remote_hosts(self):
        with self.assertRaises(ValueError):
            HTTPAdapter("https://example.com")


if __name__ == "__main__":
    unittest.main()
