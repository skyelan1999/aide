"""Offline smoke tests. No trial dataset, model, AIDE session or credentials."""
import asyncio
import base64
import contextlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

from aide_terminal_bench import (AgentContext, HarborCommandBroker, PendingReview,
                                TerminalBenchAideAgent, compact_output)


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
    def test_limits(self):
        self.assertEqual(compact_output("short"), "short")
        self.assertIn("[Harbor omitted", compact_output("A" * 50000))
        self.assertIn("[Harbor omitted", compact_output(("A" * 76 + "\n") * 200))
        s = compact_output("line.\n" * 100000 + "last_error")
        self.assertTrue(s.endswith("last_error"))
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

    async def test_session(self):
        # Exercise the real agent polling and finally blocks with a scripted API.
        for case in ("done", "old_server", "cancel", "wrong_mode", "fail"):
            api_calls = []
            with tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                (root / "auth").mkdir()
                (root / "auth/access-token").write_text("fixture")
                class Agent(TerminalBenchAideAgent):
                    def _get_env(self, key):
                        return {"AIDE_DATA_DIR": tmp}.get(key)

                    async def _api(self, method, path, payload=None):
                        api_calls.append((method, path))
                        if method == "POST" and path == "/api/sessions":
                            return {"id": "s"}
                        if path == "/api/auth/verify":
                            return {"approvalGrant": "fixture"}
                        if method == "PUT" and path.endswith("terminal-bench-bridge"):
                            return {"ok": True, "sessionId": "s", "protocol": 1 if case == "old_server" else 2}
                        if method == "POST" and path.endswith("/runs"):
                            assert set(payload["allowedTools"]) == {"run_shell", "read_file", "write_file", "view_image"}
                            assert payload["networkAccess"] == "disabled"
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
                expectation = (contextlib.nullcontext() if case == "done" else
                               self.assertRaises(asyncio.CancelledError if case == "cancel" else RuntimeError))
                with patch("aide_terminal_bench._password", return_value="fixture"), expectation:
                    await agent.run("Write a plain text note", LocalFixture(), ctx)
                self.assertEqual(api_calls[-1], ("DELETE", "/api/sessions/s/terminal-bench-bridge"))
                self.assertEqual(any(p.endswith("/cancel") for m,p in api_calls), case in ("cancel","wrong_mode"))
                self.assertEqual(any(p.endswith("/runs") for m,p in api_calls), case != "old_server")
                if case in ("done", "fail"):
                    self.assertEqual(ctx.n_input_tokens, 4)
                    self.assertEqual(ctx.metadata["bridge"]["writes_verified"], 0)

    @unittest.skipUnless(os.getenv("AIDE_OFFLINE_DOCKER") == "1", "set AIDE_OFFLINE_DOCKER=1 for the networkless fixture")
    async def test_broker_container(self):
        env = LocalFixture()
        env.container = (await asyncio.to_thread(subprocess.check_output,
            ["docker", "run", "--rm", "--pull=never", "--network", "none", "-d", "-w", "/app",
             "golang:1.26", "sleep", "180"], text=True)).strip()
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
        path="/app/note ' one.txt"
        missing=await request("read",path=path)
        self.assertEqual(missing["Version"],"missing",missing.get("Error"))
        content="literal $(echo hi) 文本\n"
        first=await request("write",path=path,content=content,version="missing")
        self.assertEqual(first["Content"],content)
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
