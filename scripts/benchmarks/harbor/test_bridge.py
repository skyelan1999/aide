"""Offline smoke tests. No trial dataset, model, AIDE session or credentials."""
import asyncio
import base64
import contextlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import urllib.error
import unittest
from unittest.mock import AsyncMock, patch

import aide_terminal_bench

from aide_terminal_bench import (MAX_RANGE_TEXT, PYTHON_PROBE_GUIDANCE, TASK_TIMEOUT_SECONDS, TASK_TOKEN_BUDGET, TASK_MAX_TURNS, AgentContext,
                                HarborCommandBroker, PendingReview, SessionStatusReadRecovery,
                                TerminalBenchAideAgent, compact_output,
                                is_retryable_session_status_error)


class LocalFixture:
    _host_mounts = [{"target": "/app/bound", "read_only": False}]
    environment_dir = "/fixture"
    network_policy = None

    async def exec(self, command, timeout_sec):
        result = await asyncio.to_thread(subprocess.run,
            ["docker", "exec", self.container, "sh", "-c", command],
            capture_output=True, timeout=timeout_sec, text=True)
        return SimpleNamespace(stdout=result.stdout, stderr=result.stderr,
                               return_code=result.returncode)

    async def upload_file(self, local, dest):
        await asyncio.to_thread(subprocess.run, ["docker", "cp", str(local),
                                f"{self.container}:{dest}"], check=True)


class TestBridge(unittest.IsolatedAsyncioTestCase):
    def test_python_probe_guidance_distinguishes_startup_from_bytecode(self):
        self.assertIn("python3 -I -S -B", PYTHON_PROBE_GUIDANCE)
        self.assertIn("-S 通常也会使已安装的第三方包不可用", PYTHON_PROBE_GUIDANCE)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            marker = root / "marker"
            (root / "sitecustomize.py").write_text(
                'import os\nopen(os.environ["PROBE_MARKER"], "w").write("loaded")\n')
            env = dict(os.environ, PYTHONPATH=tmp, PROBE_MARKER=str(marker))
            subprocess.run([sys.executable, "-B", "-c", "pass"], env=env, check=True, capture_output=True)
            self.assertTrue(marker.exists())
            marker.unlink()
            subprocess.run([sys.executable, "-I", "-S", "-B", "-c", "pass"], env=env, check=True, capture_output=True)
            self.assertFalse(marker.exists())

    def test_bench_bridge_host_and_url(self):
        host = aide_terminal_bench._bench_bridge_host
        url = aide_terminal_bench._bench_bridge_url
        self.assertEqual(host(None), "host.docker.internal")
        self.assertEqual(url(host(None), 12345), "http://host.docker.internal:12345/execute")
        self.assertEqual(url(host("127.0.0.1"), 12345), "http://127.0.0.1:12345/execute")
        for value in ("", "localhost", "127.1", "127.0.0.2", "example.org", "127.0.0.1:12345"):
            with self.subTest(host=value), self.assertRaises(RuntimeError):
                host(value)
        for port in (0, 80, 65536, "12345", True):
            with self.subTest(port=port), self.assertRaises(RuntimeError):
                url("127.0.0.1", port)

    def test_benchmark_limits(self):
        limit = aide_terminal_bench._bench_limit
        self.assertEqual(limit(None, TASK_TOKEN_BUDGET, 0, 10_000_000, "tokens"), 8_000_000)
        self.assertEqual(limit("0", TASK_TOKEN_BUDGET, 0, 10_000_000, "tokens"), 0)
        self.assertEqual(limit("480", TASK_MAX_TURNS, 1, 10_000, "turns"), 480)
        for value in ("-1", "10000001", "abc", "", "1.5"):
            with self.assertRaises(RuntimeError):
                limit(value, TASK_TOKEN_BUDGET, 0, 10_000_000, "tokens")
        with self.assertRaises(RuntimeError):
            limit("0", TASK_MAX_TURNS, 1, 10_000, "turns")

    def test_guard_path_allows_workspace_but_keeps_trial_boundaries(self):
        env = SimpleNamespace(_host_mounts=[
            {"target": "/app/bound", "read_only": False},
            {"target": "/workspace/host", "read_only": False},
        ])
        broker = HarborCommandBroker(env, "s", "test-only")

        for path in ("/app/source.py", "/output/result.txt", "/workspace/dispatch", "/results/output.json"):
            broker._guard_path(path)
        for path in ("/workspace2/dispatch", "/workspace/.secret", "/workspace/../app/source.py",
                     "/results/../app/source.py", "/results/.hidden.json",
                     "/workspace/host/input.txt", "/app/bound/source.py"):
            with self.subTest(path=path), self.assertRaises(ValueError):
                broker._guard_path(path)

    def test_shared_input_is_read_only_and_not_a_host_mount(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/shared/host"}]), "s", "test-only")
        for operation in ("read", "image"):
            broker._guard_path("/shared/project/README.md", operation)
            for path in ("/shared/host/file", "/shared/.env", "/shared/../app/file",
                         "/shared/project/id_ed25519", "/shared/project/key.pem"):
                with self.subTest(operation=operation, path=path), self.assertRaises(ValueError):
                    broker._guard_path(path, operation)
        for operation in (None, "write", "preview_edit", "path_metadata"):
            with self.subTest(operation=operation), self.assertRaises(ValueError):
                broker._guard_path("/shared/project/README.md", operation)

    async def test_harbor_skills_are_discoverable_and_read_only(self):
        class SkillEnvironment:
            _host_mounts = []

            async def is_dir(self, path):
                self.root = path
                return True

            async def exec(self, command, timeout_sec):
                self.command = command
                return SimpleNamespace(
                    stdout=("/app/site/.agents/skills/data-cleaning/SKILL.md\n"
                            "/app/site/.agents/skills/visualization/SKILL.md\n"),
                    return_code=0,
                )

        agent = object.__new__(TerminalBenchAideAgent)
        agent.skills_dir = "/app/site/.agents/skills"
        environment = SkillEnvironment()
        root, skills = await agent._discover_skills(environment)

        self.assertTrue(TerminalBenchAideAgent.capabilities.skills)
        self.assertEqual(root, "/app/site/.agents/skills")
        self.assertEqual([skill["name"] for skill in skills], ["data-cleaning", "visualization"])
        self.assertIn("/app/site/.agents/skills/data-cleaning/SKILL.md", agent._skills_prompt(skills))
        self.assertIn("只能作为参考", agent._skills_prompt(skills))
        self.assertIn("find /app/site/.agents/skills", environment.command)

        broker = HarborCommandBroker(environment, "s", "test-only", skills_root=root)
        broker._guard_path("/app/site/.agents/skills/data-cleaning/SKILL.md", "read")
        for path, operation in (
            ("/app/site/.agents/skills/data-cleaning/SKILL.md", "write"),
            ("/app/site/.agents/skills/data-cleaning/SKILL.md", "image"),
            ("/app/site/.agents/skills-elsewhere/data-cleaning/SKILL.md", "read"),
            ("/app/site/.agents/skills/.hidden/SKILL.md", "read"),
            ("/app/site/.agents/skills/../app/source.py", "read"),
            ("/app/site/.agents/skills", "read"),
            ("/app/site/.agents/skills/data-cleaning/other.md", "read"),
            ("/app/site/.agents/skills/data-cleaning/nested/SKILL.md", "read"),
            ("/app/other/.agents/skills/data-cleaning/SKILL.md", "read"),
        ):
            with self.subTest(path=path, operation=operation), self.assertRaises(ValueError):
                broker._guard_path(path, operation)

        mounted = SkillEnvironment()
        mounted._host_mounts = [{"target": "/app/site/.agents/skills", "read_only": True}]
        mounted_broker = HarborCommandBroker(mounted, "s", "test-only", skills_root=root)
        with self.assertRaisesRegex(ValueError, "bind mount blocked"):
            mounted_broker._guard_path("/app/site/.agents/skills/data-cleaning/SKILL.md", "read")

        for invalid in ("/runtime/skills", "/app/.agents/site/.agents/skills", "/app/site/.git/skills",
                        "/app/site/../site/.agents/skills", "/etc/.agents/skills"):
            with self.subTest(root=invalid):
                agent.skills_dir = invalid
                with self.assertRaises(RuntimeError):
                    await agent._discover_skills(environment)

    def test_api_get_retries_transient_local_connection_only(self):
        class Response:
            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

            def read(self, limit):
                return b'{"ok":true}'

        class FlakyOpener:
            def __init__(self, fail_count):
                self.fail_count = fail_count
                self.calls = 0

            def open(self, request, timeout):
                self.calls += 1
                if self.calls <= self.fail_count:
                    raise urllib.error.URLError("temporary local connection failure")
                return Response()

        agent = SimpleNamespace(
            _api_token="fixture",
            _get_env=lambda key: "https://127.0.0.1:8097" if key == "AIDE_API_URL" else "/tmp",
        )
        flaky = FlakyOpener(5)
        with patch("aide_terminal_bench.ssl.create_default_context"), \
             patch("aide_terminal_bench.urllib.request.build_opener", return_value=flaky), \
             patch("aide_terminal_bench.time.sleep"):
            self.assertEqual(aide_terminal_bench.TerminalBenchAideAgent._api_sync(agent, "GET", "/api/sessions/example"), {"ok": True})
        self.assertEqual(flaky.calls, 6)

        class FlakyServerOpener(FlakyOpener):
            def open(self, request, timeout):
                self.calls += 1
                if self.calls <= self.fail_count:
                    raise urllib.error.HTTPError(request.full_url, 503, "temporarily unavailable", None, None)
                return Response()

        server_error = FlakyServerOpener(1)
        with patch("aide_terminal_bench.ssl.create_default_context"), \
             patch("aide_terminal_bench.urllib.request.build_opener", return_value=server_error), \
             patch("aide_terminal_bench.time.sleep"):
            self.assertEqual(aide_terminal_bench.TerminalBenchAideAgent._api_sync(agent, "GET", "/api/sessions/example"), {"ok": True})
        self.assertEqual(server_error.calls, 2)

        post = FlakyOpener(1)
        with patch("aide_terminal_bench.ssl.create_default_context"), \
             patch("aide_terminal_bench.urllib.request.build_opener", return_value=post), \
             patch("aide_terminal_bench.time.sleep") as sleep:
            with self.assertRaisesRegex(RuntimeError, "connection failed: URLError"):
                aide_terminal_bench.TerminalBenchAideAgent._api_sync(agent, "POST", "/api/sessions/example/runs", {"prompt": "fixture"})
        self.assertEqual(post.calls, 1)
        sleep.assert_not_called()

    def test_session_status_recovery_is_limited_to_transient_gets(self):
        retryable = RuntimeError("AIDE API GET /api/sessions/example connection failed: URLError")
        self.assertTrue(is_retryable_session_status_error(retryable))
        self.assertTrue(is_retryable_session_status_error(
            RuntimeError("AIDE API GET /api/sessions/example returned HTTP 503")))
        for message in (
            "AIDE API GET /api/sessions/example returned HTTP 401",
            "AIDE API POST /api/sessions/example/runs connection failed: URLError",
            "AIDE API GET /api/sessions/example/run connection failed: URLError",
        ):
            self.assertFalse(is_retryable_session_status_error(RuntimeError(message)))

    def test_session_status_recovery_backoff_and_deadline(self):
        recovery = SessionStatusReadRecovery(grace_seconds=20)
        error = RuntimeError("AIDE API GET /api/sessions/example connection failed: URLError")
        self.assertEqual(recovery.retry_delay(error, 100), 5)
        self.assertEqual(recovery.retry_delay(error, 105), 10)
        recovery.reset()
        self.assertEqual(recovery.retry_delay(error, 500), 5)
        with self.assertRaisesRegex(RuntimeError, "connection failed: URLError"):
            recovery.retry_delay(error, 520)
        with self.assertRaisesRegex(RuntimeError, "returned HTTP 401"):
            recovery.retry_delay(RuntimeError("AIDE API GET /api/sessions/example returned HTTP 401"), 521)

    def test_limits(self):
        self.assertEqual(compact_output("short"), "short")
        self.assertIn("[Harbor omitted", compact_output("A" * 50000))
        self.assertIn("[Harbor omitted", compact_output(("A" * 76 + "\n") * 200))
        s = compact_output("line.\n" * 100000 + "last_error")
        self.assertTrue(s.endswith("last_error"))
        self.assertLess(len(s.encode()), 12288)

    def test_compact_output_preserves_diagnostics_around_dna(self):
        sequence = "ACGT" * 2000
        s = compact_output(f"variant c.42del ref={sequence} status=checked")
        self.assertIn("variant c.42del", s)
        self.assertIn("[Harbor omitted DNA sequence, 8000 bases]", s)
        self.assertIn("status=checked", s)
        self.assertNotIn("binary/base64-like", s)
        self.assertLess(len(s.encode()), 12288)

    def test_review(self):
        pending = PendingReview()
        r = {"status": "awaiting_clarification", "pendingQuestion": {"approvalRound": "1"}}
        pending.check(r, 0)
        r["approvalReviews"] = [{"status": "reviewing"}]
        pending.check(r, 60)
        with self.assertRaises(TimeoutError):
            pending.check(r, 121)
        r["pendingQuestion"]["approvalRound"] = "2"
        pending.check(r, 122)
        pending.check({"status": "running"}, 123)
        pending.check(r, 300)

    def test_review_waits_for_server_shell_review_timeout(self):
        pending = PendingReview()
        run = {
            "status": "awaiting_clarification",
            "pendingQuestion": {"approvalKind": "shell", "approvalRound": "1"},
            "approvalReviews": [{"kind": "shell", "status": "reviewing", "at": "start"}],
        }
        pending.check(run, 0)
        pending.check(run, 120)
        pending.check(run, 239)
        with self.assertRaisesRegex(TimeoutError, "240s"):
            pending.check(run, 240)

    def test_review_waits_for_server_file_review_timeout(self):
        pending = PendingReview()
        run = {
            "status": "awaiting_clarification",
            "pendingQuestion": {"approvalKind": "files", "approvalRound": "1"},
            "approvalReviews": [{"kind": "files", "status": "reviewing", "at": "start"}],
        }
        pending.check(run, 0)
        pending.check(run, 17 * 60)
        with self.assertRaisesRegex(TimeoutError, "1080s"):
            pending.check(run, 18 * 60)

    def test_review_never_auto_confirms_manual_approval(self):
        pending = PendingReview()
        run = {
            "status": "awaiting_clarification",
            "pendingQuestion": {"approvalKind": "shell", "approvalRound": "1"},
            "approvalReviews": [{"kind": "shell", "status": "manual", "at": "start"}],
        }
        with self.assertRaisesRegex(TimeoutError, "requires manual approval"):
            pending.check(run, 0)

    async def test_bounded_file_ranges_are_validated_before_helper_upload(self):
        class NoExecEnvironment:
            _host_mounts = []
            async def exec(self, command, timeout_sec):
                raise AssertionError("invalid range reached the trial")

        broker = HarborCommandBroker(NoExecEnvironment(), "s", "test-only")
        broker.bind_run("r")
        invalid = [
            {"op": "read", "path": "/app/source.py", "offset": 0},
            {"op": "read", "path": "/app/source.py", "limit": 10},
            {"op": "read", "path": "/app/source.py", "offset": True, "limit": 10},
            {"op": "read", "path": "/app/source.py", "offset": 0, "limit": 513},
            {"op": "read", "path": "/app/source.py", "byteOffset": 0, "byteLimit": MAX_RANGE_TEXT + 1},
            {"op": "read", "path": "/app/source.py", "offset": 0, "limit": 1, "byteOffset": 0, "byteLimit": 1},
            {"op": "write", "path": "/app/source.py", "content": "x", "version": "v1", "offset": 0, "limit": 1},
        ]
        for value in invalid:
            with self.subTest(value=value), self.assertRaises(ValueError):
                await broker._dispatch({"sessionId": "s", "runId": "r", "protocol": 2,
                                        "timeoutSec": 45, **value})
        self.assertIsNone(broker._helper)

    async def test_bounded_file_ranges_are_forwarded_to_helper(self):
        class FakeEnvironment:
            _host_mounts = []
            def __init__(self):
                self.command = None
            async def exec(self, command, timeout_sec):
                self.command = command
                snapshot = {"Exists": True, "Version": "range:test", "Hash": "x",
                            "Content": "source line\n", "RangeKind": "lines",
                            "FileSize": 100, "NextOffset": 1, "More": True}
                return SimpleNamespace(stdout=json.dumps(snapshot), return_code=0)

        env = FakeEnvironment()
        broker = HarborCommandBroker(env, "s", "test-only")
        broker._ensure_helper = AsyncMock(return_value=("/tmp/helper", "digest"))
        broker.bind_run("r")
        result = await broker._dispatch({"sessionId": "s", "runId": "r", "protocol": 2,
                                         "timeoutSec": 45, "op": "read", "path": "/app/source.py",
                                         "offset": 4, "limit": 20})
        self.assertEqual(result["RangeKind"], "lines")
        encoded = env.command.rsplit(" ", 1)[-1].strip("'")
        forwarded = json.loads(base64.b64decode(encoded))
        self.assertEqual(forwarded, {"Op": "read", "Path": "/app/source.py", "Offset": 4, "Limit": 20})

    async def test_executable_metadata_is_scoped_and_bound_to_the_trial(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"Executables": [{"Name": "npm"}]})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10,
                "op": "executable_metadata"}
        names = ["npm", "/usr/local/bin/python3", "/home/test/.opam/switch/bin/tool"]
        result = await broker._dispatch({**base, "names": names})
        self.assertEqual(result["Executables"][0]["Name"], "npm")
        broker._run_file_helper.assert_awaited_once_with(
            {"Op": "executable_metadata", "Names": names, "BlockedRoots": []})
        for names in ([], ["../npm"], ["/etc/passwd"], [".hidden"], ["npm;id"], ["npm"] * 5,
                      ["/home/test/.ssh/bin/tool"], ["/home/test/.opam/.secret/bin/tool"]):
            with self.assertRaises(ValueError):
                await broker._dispatch({**base, "names": names})
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "runId": "other", "names": ["npm"]})
        self.assertEqual(broker._run_file_helper.await_count, 1)
        broker.environment._host_mounts = [{"target": "/usr/local/bin"}]
        await broker._dispatch({**base, "names": ["npm"]})
        self.assertEqual(broker._run_file_helper.await_args.args[0]["BlockedRoots"], ["/usr/local/bin"])
        broker.environment._host_mounts = [{"target": "/usr/../etc"}]
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "names": ["npm"]})

    async def test_managed_python_executable_is_bounded(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/opt/uv"}]), "s", "test-only")
        broker.bind_run("r")
        broker._run_file_helper = AsyncMock(return_value={"Executables": []})
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10, "op": "executable_metadata"}
        exe = "/opt/uv/python/cpython-3.12.8-linux-aarch64-gnu/bin/python3.12"
        names = [exe, "/opt/uv/python/cpython-3.12-linux-x86_64-musl/bin/python3.12"]
        await broker._dispatch({**base, "names": names})
        broker._run_file_helper.assert_awaited_once_with(
            {"Op": "executable_metadata", "Names": names, "BlockedRoots": ["/opt/uv"]})
        for bad in [exe+"1", exe+"\n", "/tmp"+exe, exe.replace("3.12.8", "3.11"),
                    exe.replace("bin/", "bin/../bin/"), exe.replace("python3.12", "python")]:
            with self.assertRaises(ValueError):
                await broker._dispatch({**base, "names": [bad]})
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "runId": "other", "names": names})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_explicit_python_venv_metadata_is_scoped(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"PythonRuntime": {"Entry": "/app/run.py"}})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10,
                "op": "python_runtime_metadata", "path": "/app/run.py"}
        await broker._dispatch({**base, "executable": "/opt/example-venv/bin/python3"})
        self.assertEqual(broker._run_file_helper.await_count, 1)
        for name in ("/tmp/python3", "/opt/../other/bin/python3", "/opt/example-venv/bin/sh",
                     "/opt/example-venv/sub/bin/python3"):
            with self.subTest(name=name), self.assertRaises(ValueError):
                await broker._dispatch({**base, "executable": name})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_python_runtime_metadata_is_scoped_to_trial(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/app/bound"}]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"PythonRuntime": {"Entry": "/app/run.py"}})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10,
                "op": "python_runtime_metadata"}
        result = await broker._dispatch({**base, "executable": "python3", "path": "/app/run.py"})
        self.assertEqual(result["PythonRuntime"]["Entry"], "/app/run.py")
        broker._run_file_helper.assert_awaited_once_with({
            "Op": "python_runtime_metadata", "Executable": "python3", "Path": "/app/run.py",
            "BlockedRoots": ["/app/bound"]})
        for exe, path in (("../python3", "/app/run.py"), ("/tmp/python3", "/app/run.py"),
                          ("python3", "/etc/run.py"), ("python3", "/app/.hidden.py"),
                          ("python3", "/app/../run.py")):
            with self.assertRaises(ValueError):
                await broker._dispatch({**base, "executable": exe, "path": path})
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "runId": "other", "executable": "python3", "path": "/app/run.py"})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_python_alias_reaches_static_runtime_inspection(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/app/bound"}]), "s", "test-only")
        broker.bind_run("r")
        # Only the file helper can establish a versioned Python 3 target.
        # A rejection there must never fall back to running the interpreter.
        broker._run_file_helper = AsyncMock(return_value={"Error": "unverified alias"})
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10}
        for op, args in (("python_runtime_metadata", {"path": "/app/check.py"}),
                         ("python_inline_runtime_metadata", {"source": "import json"})):
            for name in ("python", "/usr/bin/python", "/usr/local/bin/python"):
                with self.subTest(operation=op, alias=name):
                    req = {**base, **args, "op": op, "executable": name}
                    result = await broker._dispatch(req)
                    self.assertEqual(result, {"Error": "unverified alias"})
                    broker._run_file_helper.assert_awaited_once_with({
                        "Op": op, "Executable": name, "BlockedRoots": ["/app/bound"],
                        **{k.title(): v for k, v in args.items()}})
                    broker._run_file_helper.reset_mock()
            for bad in ("python2", "python3.", "python3.100", "python3.٣", "./python",
                        "/app/python", "/usr/local/bin/../bin/python", "/tmp/python"):
                with self.assertRaises(ValueError):
                    await broker._dispatch({**base, **args, "op": op, "executable": bad})
            broker._run_file_helper.assert_not_awaited()

    async def test_python_inline_metadata_is_scoped_and_bounded(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/app/bound"}]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"PythonRuntime": {"Entry": "-c"}})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10,
                "op": "python_inline_runtime_metadata"}
        source = "import example; print(example.__version__)"
        result = await broker._dispatch({**base, "executable": "python3", "source": source})
        self.assertEqual(result["PythonRuntime"]["Entry"], "-c")
        broker._run_file_helper.assert_awaited_once_with({
            "Op": "python_inline_runtime_metadata", "Executable": "python3", "Source": source,
            "BlockedRoots": ["/app/bound"]})
        for exe, invalid in (("/tmp/python3", source), ("../python3", source), ("python3", ""),
                             ("python3", "a\nb"), ("python3", "a\0b"), ("python3", "x" * 8193)):
            with self.assertRaises(ValueError):
                await broker._dispatch({**base, "executable": exe, "source": invalid})
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "runId": "other", "executable": "python3", "source": source})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_path_metadata_is_scoped_to_trial_paths(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/app/bound"}]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"Paths": [{"Type": "regular"}]})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10, "op": "path_metadata"}
        paths = ["/app/input.src", "/output/result.bin"]
        await broker._dispatch({**base, "paths": paths})
        broker._run_file_helper.assert_awaited_once_with(
            {"Op": "path_metadata", "Paths": paths, "BlockedRoots": ["/app/bound"]})
        for invalid in ([], ["/etc/passwd"], ["/app/.env"], ["/app/id_rsa"], ["/app/secret.key"],
                        ["/app/../etc/passwd"], ["/app/bound/input"], ["/app/a", "/app/a"],
                        ["/app/a"] * 17):
            with self.subTest(paths=invalid), self.assertRaises(ValueError):
                await broker._dispatch({**base, "paths": invalid})
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "runId": "other", "paths": paths})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_path_metadata_can_inspect_workspace_roots_only(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[{"target": "/output"}]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"Paths": []})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10, "op": "path_metadata"}
        paths = ["/app/bin/tool", "/app/bin", "/app", "/workspace", "/results"]
        await broker._dispatch({**base, "paths": paths})
        broker._run_file_helper.assert_awaited_once_with(
            {"Op": "path_metadata", "Paths": paths, "BlockedRoots": ["/output"]})
        for invalid in (["/output"], ["/output/file"], ["/"], ["/app/../etc"], ["/app/.env"]):
            with self.subTest(paths=invalid), self.assertRaises(ValueError):
                await broker._dispatch({**base, "paths": invalid})
        for op in ("read", "write", "image"):
            with self.subTest(op=op), self.assertRaises(ValueError):
                broker._guard_path("/app", op)
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_coq_auxiliary_metadata_is_bound_and_mount_scoped(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[]), "s", "test-only")
        broker._run_file_helper = AsyncMock(return_value={"Paths": []})
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 10, "op": "path_metadata"}
        paths = ["/app/Proof.v", "/app/Proof.vo", "/app/.Proof.aux", "/app/.lia.cache", "/app/.nia.cache"]
        await broker._dispatch({**base, "paths": paths})
        broker._run_file_helper.assert_awaited_once_with(
            {"Op": "path_metadata", "Paths": paths, "BlockedRoots": []})
        for invalid in (["/app/.Proof.aux"], ["/app/Other.v", "/app/.Proof.aux"],
                        ["/app/Proof.v", "/app/.env"], ["/app/Proof.v", "/app/.other.cache"],
                        ["/app/Proof.v", "/app/.hidden/.Proof.aux"], ["/app/.lia.cache"]):
            with self.subTest(paths=invalid), self.assertRaises(ValueError):
                await broker._dispatch({**base, "paths": invalid})
        broker.environment._host_mounts = [{"target": "/app/.Proof.aux"}]
        with self.assertRaises(ValueError):
            await broker._dispatch({**base, "paths": paths})
        self.assertEqual(broker._run_file_helper.await_count, 1)

    async def test_file_helper_failures_stay_in_band_and_never_retry_writes(self):
        class BrokenEnvironment:
            _host_mounts = []

            async def exec(self, command, timeout_sec):
                raise RuntimeError("private engine detail")

        broker = HarborCommandBroker(BrokenEnvironment(), "s", "test-only")
        broker._ensure_helper = AsyncMock(return_value=("/tmp/helper", "digest"))
        broker.bind_run("r")
        base = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 45,
                "path": "/app/source.py"}

        read = await broker._dispatch({**base, "op": "read"})
        self.assertIn("Error", read)
        self.assertIn("one short read-only probe", read["Error"])
        self.assertNotIn("private engine detail", read["Error"])

        write = await broker._dispatch({**base, "op": "write", "version": "fixture-version",
                                        "content": "proposed content"})
        self.assertIn("Error", write)
        self.assertIn("write may have partially completed", write["Error"])
        self.assertIn("Do not repeat the write", write["Error"])
        self.assertIn("one read_file call", write["Error"])
        self.assertNotIn("private engine detail", write["Error"])

    async def test_file_reads_recover_once_from_transient_docker_timeout(self):
        class IntermittentEnvironment:
            _host_mounts = []

            def __init__(self):
                self.calls = []

            async def exec(self, command, timeout_sec):
                self.calls.append((command, timeout_sec))
                if len(self.calls) == 1:
                    raise RuntimeError(f"Command timed out after {timeout_sec} seconds")
                return SimpleNamespace(return_code=0, stdout=json.dumps({"Exists": True, "Content": "fixture"}))

        env = IntermittentEnvironment()
        broker = HarborCommandBroker(env, "s", "test-only")
        broker._ensure_helper = AsyncMock(return_value=("/tmp/helper", "digest"))
        broker.bind_run("r")
        request = {"sessionId": "s", "runId": "r", "protocol": 2, "timeoutSec": 260,
                   "path": "/app/source.py"}
        result = await broker._dispatch({**request, "op": "read"})
        self.assertEqual(result["Content"], "fixture")
        self.assertEqual(len(env.calls), 2)
        self.assertEqual(env.calls[0], env.calls[1])
        self.assertEqual(broker.stats["file_read_retries"], 1)

        env.calls.clear()
        result = await broker._dispatch({**request, "op": "write", "version": "v1", "content": "fixture"})
        self.assertIn("write may have partially completed", result["Error"])
        self.assertEqual(len(env.calls), 1)
        self.assertEqual(broker.stats["file_read_retries"], 1)

    async def test_file_helper_timeout_is_reported_without_http_failure(self):
        class SlowEnvironment:
            _host_mounts = []

            async def exec(self, command, timeout_sec):
                await asyncio.sleep(0.05)
                raise TimeoutError()

        broker = HarborCommandBroker(SlowEnvironment(), "s", "test-only")
        broker._ensure_helper = AsyncMock(return_value=("/tmp/helper", "digest"))
        broker.bind_run("r")
        result = await broker._dispatch({
            "sessionId": "s", "runId": "r", "protocol": 2,
            "timeoutSec": 1, "op": "write", "path": "/app/source.py",
            "version": "fixture-version", "content": "proposed content",
        })
        self.assertIn("Error", result)
        self.assertIn("Do not repeat the write", result["Error"])

    async def test_dispatch_reports_harbor_command_timeout(self):
        class TimeoutEnvironment:
            async def exec(self, command, timeout_sec):
                raise RuntimeError(f"Command timed out after {timeout_sec} seconds")

        broker = HarborCommandBroker(TimeoutEnvironment(), "s", "test-only")
        broker.bind_run("r")
        result = await broker._dispatch({
            "sessionId": "s", "runId": "r", "protocol": 2,
            "timeoutSec": 15, "op": "shell", "command": "python3 analyze.py",
        })
        self.assertEqual(result["return_code"], 124)
        self.assertIn("timed out after 15s", result["stderr"])

    async def test_dispatch_sanitizes_unknown_harbor_execution_error(self):
        class BrokenEnvironment:
            async def exec(self, command, timeout_sec):
                raise RuntimeError("private engine detail")

        broker = HarborCommandBroker(BrokenEnvironment(), "s", "test-only")
        broker.bind_run("r")
        result = await broker._dispatch({
            "sessionId": "s", "runId": "r", "protocol": 2,
            "timeoutSec": 15, "op": "shell", "command": "python3 analyze.py",
        })
        self.assertEqual(result["return_code"], 125)
        self.assertIn("completion may be partial", result["stderr"])
        self.assertIn("one short read-only probe", result["stderr"])
        self.assertNotIn("private engine detail", result["stderr"])

    async def test_session(self):
        # Exercise the real agent polling and finally blocks with a scripted API.
        for case in ("done", "limits", "old_server", "cancel", "wrong_mode", "fail"):
            api_calls = []
            model_selections = []
            run_payloads = []
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                (root / "auth").mkdir()
                (root / "auth/access-token").write_text("fixture")
                class Agent(TerminalBenchAideAgent):
                    def _get_env(self, key):
                        if case == "limits" and key == "AIDE_TERMINAL_BENCH_TOKEN_BUDGET":
                            return "0"
                        if case == "limits" and key == "AIDE_TERMINAL_BENCH_MAX_TURNS":
                            return "480"
                        return {
                            "AIDE_DATA_DIR": tmp,
                            "AIDE_TERMINAL_BENCH_MODEL": "gpt-6-luna",
                            "AIDE_TERMINAL_BENCH_REASONING_EFFORT": "max",
                        }.get(key)

                    async def _api(self, method, path, payload=None):
                        api_calls.append((method, path))
                        if method == "POST" and path == "/api/terminal-bench/preflight":
                            return {**payload, "protocol": 2, "enabled": True, "maxCommandSeconds": 300,
                                    "maxReadParallelism": 10, "tools": dict.fromkeys(
                                        ["run_shell", "read_file", "search_text", "write_file", "view_image"], True)}
                        if method == "PUT" and path.endswith("/model-selection"):
                            model_selections.append(payload)
                            return {}
                        if method == "POST" and path == "/api/sessions":
                            return {"id": "s"}
                        if path == "/api/auth/verify":
                            return {"approvalGrant": "fixture"}
                        if method == "PUT" and path.endswith("terminal-bench-bridge"):
                            return {"ok": True, "sessionId": "s", "protocol": 1 if case == "old_server" else 2}
                        if method == "POST" and path.endswith("/runs"):
                            run_payloads.append(payload)
                            assert set(payload["allowedTools"]) == {"run_shell", "read_file", "search_text", "write_file", "view_image"}
                            assert payload["benchReadParallelism"] == 1 and payload["parallelism"] == 1
                            assert payload["benchModel"] == "gpt-6-luna" and payload["benchEffort"] == "max"
                            assert payload["networkAccess"] == "disabled"
                            assert "遇到 PNG/JPEG 必须用 view_image 查看" in payload["prompt"]
                            assert "没有对应回执时不得声称已尝试" in payload["prompt"]
                            assert "若 read_file 因权限或二进制格式无法读取预编译程序" in payload["prompt"]
                            assert "仅在任务要求不覆盖时使用排他创建" in payload["prompt"]
                            assert "任务授权范围内必要的更新、替换或清理" in payload["prompt"]
                            assert "不得用 shell 或其他方式绕过写入拒绝" in payload["prompt"]
                            assert "只有原题明确要求对该指定二进制做黑盒行为测试时" in payload["prompt"]
                            assert "type -P python3" in payload["prompt"]
                            assert "它不执行被查询程序" in payload["prompt"]
                            assert "nextOffset/nextByteOffset" in payload["prompt"]
                            assert "先在心中列出简短步骤，不调用单独的计划工具" in payload["prompt"]
                            assert "下一步直接执行有依据的任务操作" in payload["prompt"]
                            assert "不要只重写计划" in payload["prompt"]
                            assert "先用 read_file 补齐该证据，再重新评估一次" in payload["prompt"]
                            assert "题目要求完整套件时运行完整回归" in payload["prompt"]
                            assert "若测试命令被审批拒绝，视为未执行" in payload["prompt"]
                            assert "最终答复的每项通过结论" in payload["prompt"]
                            assert "按需补读相关代码" in payload["prompt"]
                            assert "初始勘察最多用 30 次" not in payload["prompt"]
                            assert "最多再读 3 个" not in payload["prompt"]
                            return {"id": "r", "status": "running"}
                        if method == "GET":
                            if case == "cancel":
                                raise asyncio.CancelledError()
                            status = {"fail": "failed", "wrong_mode": "running"}.get(case, "completed")
                            return {"terminalBenchBridgeRequired": True,
                                    "approvalMode": "manual" if case == "wrong_mode" else "assisted_auto",
                                    "runs": [{"id": "r", "status": status, "usage": {"prompt": 4, "completion": 2}}]}
                        return {}
                agent = object.__new__(Agent)
                ctx = AgentContext()
                expectation = (contextlib.nullcontext() if case in ("done", "limits") else
                               self.assertRaises(asyncio.CancelledError if case == "cancel" else RuntimeError))
                with patch("aide_terminal_bench._password", return_value="fixture"), expectation:
                    await agent.run("Write a plain text note", LocalFixture(), ctx)
                self.assertEqual(api_calls[-1], ("DELETE", "/api/sessions/s/terminal-bench-bridge"))
                self.assertEqual(any(p.endswith("/cancel") for m,p in api_calls), case in ("cancel","wrong_mode"))
                self.assertEqual(any(p.endswith("/runs") for m,p in api_calls), case != "old_server")
                if case != "old_server":
                    self.assertEqual(run_payloads[0]["timeoutSec"], TASK_TIMEOUT_SECONDS)
                    self.assertEqual(run_payloads[0]["maxTurns"], 480 if case == "limits" else TASK_MAX_TURNS)
                    self.assertEqual(run_payloads[0]["maxTokens"], 0 if case == "limits" else TASK_TOKEN_BUDGET)
                self.assertEqual(model_selections, [{
                    "strategy": "auto", "profile": "default", "model": "gpt-6-luna",
                    "reasoningEffort": "max", "revision": 0,
                }])
                if case in ("done", "limits", "fail"):
                    self.assertEqual(ctx.n_input_tokens, 4)
                    self.assertEqual(ctx.metadata["bridge"]["writes_verified"], 0)
                    self.assertEqual(ctx.metadata["model"], "gpt-6-luna")
                    self.assertEqual(ctx.metadata["reasoning_effort"], "max")
                    self.assertEqual(ctx.metadata["token_budget"], 0 if case == "limits" else TASK_TOKEN_BUDGET)
                    self.assertEqual(ctx.metadata["max_turns"], 480 if case == "limits" else TASK_MAX_TURNS)
                    self.assertIn("gpt-6-luna", ctx.model_usage)

    @unittest.skipUnless(os.getenv("AIDE_OFFLINE_DOCKER") == "1", "set AIDE_OFFLINE_DOCKER=1 for the networkless fixture")
    async def test_broker_container(self):
        env = LocalFixture()
        env.container = (await asyncio.to_thread(subprocess.check_output,
            ["docker", "run", "--rm", "--pull=never", "--network", "none", "-d", "-w", "/app",
             os.getenv("AIDE_OFFLINE_DOCKER_IMAGE", "golang:1.26"), "sleep", "180"], text=True)).strip()
        self.addAsyncCleanup(asyncio.to_thread, subprocess.run, ["docker", "stop", "-t", "1", env.container],
                             check=True, capture_output=True)
        b = HarborCommandBroker(env, "s", "test-only")
        port = await b.start()
        self.addAsyncCleanup(b.close)
        async def request(op, token="test-only", expected=200, **values):
            body = json.dumps({"sessionId":"s", "runId":"r", "timeoutSec":45, "protocol":2,
                               "op":op, **values}).encode()
            reader, writer = await asyncio.open_connection("127.0.0.1",port)
            writer.write((f"POST /execute HTTP/1.1\r\nAuthorization: Bearer {token}\r\n"
                          f"Content-Length: {len(body)}\r\n\r\n").encode() + body)
            await writer.drain()
            raw = await reader.read()
            writer.close()
            await writer.wait_closed()
            h, data = raw.split(b"\r\n\r\n",1)
            self.assertEqual(int(h.split()[1]), expected, data[:180])
            return json.loads(data)
        race = asyncio.create_task(request("shell", command="pwd"))
        await asyncio.sleep(.05)
        self.assertFalse(race.done())
        b.bind_run("r")
        self.assertEqual((await race)["stdout"].strip(),"/app")
        with self.assertRaises(RuntimeError):
            b.bind_run("other")
        await request("read", path="/app/file.txt", token="invalid", expected=401)
        await request("read", path="/app/file.txt", runId="other", expected=401)
        await request("read", path="/app/file.txt", sessionId="other", expected=401)
        await request("read", path="/app/bound/file.txt", expected=400)
        await request("read", path="/app/../local/dbg/file.txt", expected=400)
        await request("shell", command="pwd", protocol=1, expected=400)
        roots = await request("path_metadata", paths=["/app", "/app/file.txt"])
        self.assertEqual([(x["Path"], x["Type"]) for x in roots["Paths"]],
                         [("/app", "directory"), ("/app/file.txt", "missing")], roots)
        await request("read", path="/app", expected=400)
        await request("path_metadata", paths=["/app/bound"], expected=400)
        meta = await request("executable_metadata", names=["ls"])
        self.assertEqual(meta["Executables"][0]["Format"], "ELF", meta)
        self.assertTrue(meta["Executables"][0]["Parents"])
        await request("executable_metadata", names=["/etc/passwd"], expected=400)
        path="/app/note ' one.txt"
        missing=await request("read",path=path)
        self.assertEqual(missing["Version"],"missing",missing.get("Error"))
        content="literal $(echo hi) 文本\n"
        first=await request("write",path=path,content=content,version="missing")
        self.assertEqual(first["Content"],content)
        meta = await request("path_metadata", paths=[path, "/app/absent.txt"])
        self.assertEqual([p["Type"] for p in meta["Paths"]], ["regular", "missing"], meta)
        self.assertEqual(meta["Paths"][0]["Links"], 1)
        await request("path_metadata", paths=["/app/bound/file.txt"], expected=400)
        coq_meta = await request("path_metadata", paths=["/app/Proof.v", "/app/.Proof.aux", "/app/.lia.cache"])
        self.assertEqual([p["Type"] for p in coq_meta["Paths"]], ["missing", "missing", "missing"], coq_meta)
        await request("path_metadata", paths=["/app/Proof.v", "/app/.Other.aux"], expected=400)
        await request("read", path="/app/.Proof.aux", expected=400)
        self.assertEqual(first,await request("read",path=path))
        second=await request("write",path=path,content="next",version=first["Version"])
        self.assertEqual(second["Content"],"next")
        stale=await request("write",path=path,content="stale",version=first["Version"])
        self.assertTrue(stale["Error"])
        self.assertEqual((await request("read",path=path))["Content"],"next")
        self.assertEqual(b.stats["writes_verified"],2)
        with tempfile.TemporaryDirectory() as temp:
            png = Path(temp) / "test.png"
            data = base64.b64decode("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
            png.write_bytes(data)
            await env.upload_file(png, "/app/test.png")
            img = await request("image", path="/app/test.png")
            self.assertEqual(base64.b64decode(img["Image"]),data)
            self.assertTrue((await request("read", path="/app/test.png"))["Error"])
            self.assertEqual(b.stats["images"],1)
        await b.close()
        self.assertIsNone(b.run_id)
        with self.assertRaises(OSError):
            await asyncio.open_connection("127.0.0.1",port)

if __name__=="__main__":
    unittest.main()
