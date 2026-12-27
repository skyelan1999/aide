import tempfile
import unittest
from pathlib import Path

from aide_terminal_bench import (
    AgentContext, TerminalBenchAideAgent, _bench_failure, _bench_approval_counts,
)


class TrialAccounting(unittest.IsolatedAsyncioTestCase):
    async def test_model_and_effort_disagreement_before_any_request(self):
        with tempfile.TemporaryDirectory() as tmp:
            for model, effort, extra in (
                (None, None, {}),
                ("flash-1017", "max", {"AIDE_TERMINAL_BENCH_MODEL": "flash-1214"}),
                ("flash-1214", "max", {"AIDE_TERMINAL_BENCH_REASONING_EFFORT": "high"}),
            ):
                agent = TerminalBenchAideAgent(logs_dir=Path(tmp), model_name=model,
                                                reasoning_effort=effort, extra_env=extra,
                                                skip_model_parsing=True)
                agent._get_env = extra.get
                with self.assertRaises(ValueError):
                    await agent.run("test", None, AgentContext())

    def test_model_failures_redacted_and_separate(self):
        for code, name in [(429, "ApiRateLimitError"), (503, "ApiOverloadedError"),
                           (500, "ApiInternalServerError"), (400, "RuntimeError")]:
            failure = _bench_failure("failed", f"模型 API 返回 HTTP {code}：sensitive")
            self.assertEqual(type(failure).__name__, name)
            self.assertNotIn("sensitive", str(failure))
        self.assertIs(type(_bench_failure("failed", "shell: 模型 API 返回 HTTP 429")), RuntimeError)

    def test_merge_persisted_and_evicted_approvals(self):
        run = {"benchMetrics": {"priorApprovals": {"approved": 81, "manual": 1}},
               "approvalReviews": [{"status": "approved"}] * 48 + [{"status": "declined"}] * 2}
        counts = _bench_approval_counts(run)
        self.assertEqual(counts, {"approved": 129, "declined": 2, "manual": 1, "aborted": 0})
