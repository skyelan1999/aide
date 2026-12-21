import hashlib
import io
import os
import subprocess
import tarfile
import unittest
from unittest.mock import patch

import image_provenance as p


class ImageProvenanceTests(unittest.TestCase):
    path = "/home/test/.opam/switch/bin/tool"
    image = "sha256:" + "a" * 64
    container = "b" * 64
    digest = "c" * 64

    def entry(self, digest=None):
        return {"Resolved": self.path, "Regular": True, "Format": "ELF",
                "SHA256": digest or self.digest}

    def compare(self, entries, cache):
        p.compare_image_tools(["docker"], self.container, entries, {}, cache,
                              lambda path: path == self.path)

    def test_matches_differences_cache_and_cleanup(self):
        calls = []
        def run(engine, args, env, **kwargs):
            calls.append(args)
            if args[0] == "inspect": return self.image
            if args[:2] == ["image", "inspect"]: return "null"
            if args[0] == "create": return "d" * 64
            if args[0] == "rm": return ""
            self.fail(args)
        cache = {}
        with patch.object(p, "_run", side_effect=run), patch.object(p, "_image_digest", return_value=self.digest) as digest:
            a, b = self.entry(), self.entry("e" * 64)
            self.compare([a], cache)
            self.compare([b], cache)
        self.assertEqual(a["ImageBaseline"]["Status"], "match")
        self.assertEqual(b["ImageBaseline"]["Status"], "different")
        self.assertEqual(digest.call_count, 1)
        self.assertEqual(sum(c[0] == "create" for c in calls), 1)
        self.assertEqual(sum(c[0] == "rm" for c in calls), 1)
        self.assertFalse(any(c[0] in ("start", "run", "pull") for c in calls))

    def test_untrusted_paths_formats_and_volumes_fail_closed(self):
        entries = [self.entry(), {**self.entry(), "Resolved": "/etc/private"},
                   {**self.entry(), "Format": "script", "ImageBaseline": {"Status": "match"}}]
        with patch.object(p, "_run", side_effect=[self.image, '{" /data":{}}']) as run, \
             patch.object(p, "_image_digest") as digest:
            self.compare(entries, {})
        self.assertTrue(all("ImageBaseline" not in e for e in entries))
        self.assertEqual(run.call_count, 2)
        digest.assert_not_called()

    def test_missing_image_digest_still_removes_stopped_container(self):
        calls = []
        def run(engine, args, env, **kwargs):
            calls.append(args[0])
            return {"inspect": self.image, "image": "null", "create": "d" * 64, "rm": ""}[args[0]]
        entry = self.entry()
        with patch.object(p, "_run", side_effect=run), patch.object(p, "_image_digest", side_effect=OSError()):
            self.compare([entry], {})
        self.assertNotIn("ImageBaseline", entry)
        self.assertEqual(calls[-1], "rm")

    def test_archive_hashes_only_one_regular_elf(self):
        data = b"\x7fELF" + b"fixture" * 10
        raw = io.BytesIO()
        with tarfile.open(fileobj=raw, mode="w") as archive:
            info = tarfile.TarInfo("tool")
            info.size = len(data)
            archive.addfile(info, io.BytesIO(data))
        class Process:
            def __init__(self):
                self.stdout = io.BytesIO(raw.getvalue())
            def wait(self, **kwargs): return 0
            def poll(self): return 0
            def kill(self): pass
        with patch.object(p.subprocess, "Popen", return_value=Process()):
            self.assertEqual(p._image_digest(["docker"], "name", self.path, {}),
                             hashlib.sha256(data).hexdigest())


if __name__ == "__main__":
    unittest.main()
