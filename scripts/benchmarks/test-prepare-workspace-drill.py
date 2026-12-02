#!/usr/bin/env python3
import hashlib
import importlib.util
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest


spec = importlib.util.spec_from_file_location("fixture", Path(__file__).with_name("prepare-workspace-drill.py"))
fixture = importlib.util.module_from_spec(spec)
spec.loader.exec_module(fixture)


class WorkspaceDrillFixtureTest(unittest.TestCase):
    def test_repeatable_corpus_and_sentinels(self):
        with TemporaryDirectory() as directory:
            root = Path(directory)
            a = fixture.prepare(root / "a", 2, 3, 64)
            b = fixture.prepare(root / "b", 2, 3, 64)
            self.assertEqual(a, b)
            digest = hashlib.sha256()
            files = sorted((root / "a/data/sessions/active").glob("session-*.json"))
            self.assertEqual(len(files), 2)
            self.assertEqual(sum(p.stat().st_size for p in files), a["historyBytes"])
            for p in files:
                data = p.read_bytes()
                digest.update(p.name.encode() + b"\0" + data)
                record = json.loads(data)
                self.assertEqual(p.stem, "session-" + record["id"])
                self.assertEqual(len(record["messages"]), 6)
                self.assertEqual(len(record["runs"]), 3)
                self.assertEqual(len(record["runs"][0]["steps"][0]["content"].encode()), 64)
                self.assertEqual(record["runs"][-1]["prompt"], record["messages"][-2]["content"])
            self.assertEqual(digest.hexdigest(), a["corpusSha256"])
            history = json.loads(files[0].read_bytes())["messages"]
            self.assertEqual(history[0]["content"], a["oldestPrompt"])
            self.assertEqual(history[-2]["content"], a["latestPrompt"])
            self.assertTrue((root / "a/workspace/workspace-b/only-workspace-b.txt").is_file())
            self.assertFalse((root / "a/workspace/workspace-b/only-workspace-a.txt").exists())

    def test_existing_root_and_bad_parameters_are_not_written(self):
        with TemporaryDirectory() as directory:
            root = Path(directory)
            with self.assertRaises(FileExistsError):
                fixture.prepare(root, 1, 2, 2)
            with self.assertRaises(ValueError):
                fixture.prepare(root / "bad", 0, 2, 2)
            self.assertEqual(list(root.iterdir()), [])


if __name__ == "__main__":
    unittest.main()
