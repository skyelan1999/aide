"""Offline broker checks for Harbor's version-bound edits."""
import base64
import json
from types import SimpleNamespace
import unittest
from unittest.mock import AsyncMock

from aide_terminal_bench import HarborCommandBroker, MAX_RANGE_TEXT, MAX_TEXT


class TestExactEditBroker(unittest.IsolatedAsyncioTestCase):
    async def test_preview_and_write_are_distinct_and_bound(self):
        digest = "a" * 64
        responses = [
            {"Exists": True, "EditedHash": digest},
            {"Exists": True, "Content": "", "Hash": digest},
            {"Exists": True, "Content": "", "Hash": "b" * 64},
        ]
        env = SimpleNamespace(_host_mounts=[], exec=AsyncMock(side_effect=[
            SimpleNamespace(stdout=json.dumps(response), return_code=0)
            for response in responses
        ]))
        broker = HarborCommandBroker(env, "s", "fixture")
        broker._ensure_helper = AsyncMock(return_value=("/tmp/helper", "digest"))
        broker.bind_run("r")
        base = dict(sessionId="s", runId="r", protocol=2, timeoutSec=45,
                    path="/app/window.txt", version="range:test",
                    oldText="title='old'\nrows=17", content="title='湖蓝'\nrows=23")
        for operation, extra, verified in (
            ("preview_edit", {}, 0),
            ("write", {"expectedHash": digest}, 1),
            ("write", {"expectedHash": digest}, 1),
        ):
            await broker._dispatch(dict(base, op=operation, **extra))
            command = env.exec.await_args.args[0]
            self.assertNotIn("title=", command)
            data = json.loads(base64.b64decode(command.rsplit(" ", 1)[-1].strip("'")))
            self.assertEqual(data["Op"], operation)
            self.assertEqual(data["OldText"], base["oldText"])
            self.assertEqual(data["Content"], base["content"])
            self.assertEqual(data.get("ExpectedHash"), extra.get("expectedHash"))
            self.assertEqual(broker.stats["writes_verified"], verified)
        self.assertEqual(broker.stats["reads"], 1)

    async def test_malformed_edits_do_not_reach_helper(self):
        broker = HarborCommandBroker(SimpleNamespace(_host_mounts=[]), "s", "fixture")
        broker._run_file_helper = AsyncMock()
        broker.bind_run("r")
        base = dict(sessionId="s", runId="r", protocol=2, timeoutSec=45,
                    path="/app/window.txt", version="range:test",
                    op="preview_edit", oldText="old", content="new")
        for change in (
            {"oldText": ""}, {"oldText": None}, {"oldText": "x" * (MAX_RANGE_TEXT + 1)},
            {"content": "x" * (MAX_TEXT + 1)}, {"version": "missing"},
            {"op": "write"}, {"op": "write", "expectedHash": "bad"},
            {"path": "/app/.hidden"}, {"offset": 0, "limit": 2},
        ):
            with self.subTest(change=tuple(change)), self.assertRaises(ValueError):
                await broker._dispatch({**base, **change})
        broker._run_file_helper.assert_not_awaited()
