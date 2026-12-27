"""Only synthetic declarations, no task containers or credentials."""
from pathlib import Path
import tempfile
import unittest

from trial_preflight import inventory


class PreflightTest(unittest.TestCase):
    def test_harbor_network_binding_and_resource_screen(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            svc = """
[[environment.mcp_servers]]
name = "browser"
transport = "sse"
url = "http://browser-svc:4000/sse"
"""
            task = "[environment]\ncpus = 2\nmemory_mb = 4096\n"
            for name, config in {
                "public": task + svc,
                "local-only": task + 'network_mode = "no-network"\n' + svc,
                "gpu": task + 'gpus = 1\ngpu_types = ["H100"]\n',
                "heavy": "[environment]\ncpus = 16\nmemory_mb = 16384\n",
            }.items():
                (root / name).mkdir()
                (root / name / "task.toml").write_text(config)
            result = inventory(root, {"memory_bytes": 8 << 30, "cpus": 4})
            self.assertEqual(result["tasks"], 4)
            self.assertEqual(result["declaration_failures"]["aide"], ["local-only"])
            self.assertEqual(result["network_modes"], {"public": 3, "no-network": 1})
            self.assertEqual(result["resource_screen"]["no_gpu_within_cpu_memory"], 2)
            self.assertEqual(result["resource_screen"]["cpu_above_capacity"], 1)
            self.assertEqual(result["gpu"], [{"task": "gpu", "gpu_types": ["H100"]}])
            self.assertEqual(result["manifest_sha256"], inventory(root)["manifest_sha256"])
            self.assertNotIn("http://", str(result))


if __name__ == "__main__":
    unittest.main()
