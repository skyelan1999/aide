"""Cross-adapter faults use receiver state as their independent oracle."""
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

from scripts.research.execution_contracts.run_fault_matrix import ADAPTERS, CASES, run_matrix


class FaultMatrixTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.report = run_matrix()

    def test_all_adapter_scenario_pairs(self):
        self.assertEqual(self.report["summary"]["total"], len(ADAPTERS) * len(CASES))
        self.assertEqual(len({(row["adapter"], row["case"])
                              for row in self.report["results"]}), len(ADAPTERS) * len(CASES))
        for row in self.report["results"]:
            with self.subTest(adapter=row["adapter"], scenario=row["case"]):
                self.assertTrue(row["passed"], json.dumps(row, ensure_ascii=False))

    def test_report_has_reproducibility_and_boundary_metadata(self):
        self.assertEqual(self.report["model_calls"], 0)
        self.assertIn("runtime.py", self.report["source_sha256"])
        self.assertIn("adapters.py", self.report["source_sha256"])
        self.assertIn("contracts.py", self.report["source_sha256"])
        self.assertIn("run_fault_matrix.py", self.report["source_sha256"])
        self.assertTrue(self.report["not_tested"])
        json.dumps(self.report)

    def test_cli_writes_json_and_rejects_invalid_case(self):
        script = Path(__file__).resolve().parents[1] / "run_fault_matrix.py"
        with tempfile.TemporaryDirectory() as directory:
            output = Path(directory) / "matrix.json"
            process = subprocess.run([sys.executable, str(script), "--output", str(output),
                                      "--adapter", "files", "--case", "normal"],
                                     capture_output=True, text=True)
            self.assertEqual(process.returncode, 0, process.stdout + process.stderr)
            report = json.loads(output.read_text())
            self.assertEqual(report["summary"], {"total": 1, "passed": 1, "failed": 0,
                                                  "adapters": 1, "scenarios": 1})
            module = subprocess.run([sys.executable, "-m", "scripts.research.execution_contracts.run_fault_matrix",
                                     "--output", str(output), "--adapter", "files", "--case", "basis_drift"],
                                    cwd=script.parents[3], capture_output=True, text=True)
            self.assertEqual(module.returncode, 0, module.stdout + module.stderr)
            self.assertEqual(json.loads(output.read_text())["summary"]["passed"], 1)
            invalid = subprocess.run([sys.executable, str(script), "--output", str(output),
                                      "--case", "not-a-scenario"], capture_output=True, text=True)
            self.assertNotEqual(invalid.returncode, 0)


if __name__ == "__main__":
    unittest.main()
