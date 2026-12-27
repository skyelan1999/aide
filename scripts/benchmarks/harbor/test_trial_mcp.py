"""Offline MCP protocol and authorization checks. No Docker or live services."""
import asyncio
import io
import json
import sys
import unittest
from pathlib import Path
from types import SimpleNamespace as NS
from unittest.mock import patch

from aide_terminal_bench import HarborCommandBroker, PROTOCOL, TerminalBenchAideAgent
from trial_mcp import TrialMCP, _network_ip
from trial_mcp_client import event, post_path


def server(url="http://playwright-mcp:3080/sse", **extra):
    return NS(**{"url": url, "name": "playwright", "transport": "sse",
                 "command": None, "args": [], "headers": {}, **extra})


def environment(*servers):
    return NS(task_env_config=NS(mcp_servers=list(servers)),
              network_policy=NS(network_mode=NS(value="public"), allowed_hosts=[]))


class TrialMCPTest(unittest.IsolatedAsyncioTestCase):
    def test_declarations(self):
        self.assertTrue(TerminalBenchAideAgent.capabilities.mcp_servers)
        self.assertFalse(TerminalBenchAideAgent.capabilities.mcp_http_headers)
        self.assertEqual(TrialMCP(environment(), []).prompt(), "")
        for svc in (server("http://localhost:3080/sse"), server("http://host.docker.internal:3080/sse"),
                    server("http://127.0.0.1:3000/sse"), server("http://user:pass@workspace:3000/sse"),
                    server("http://workspace:3080/sse?k=token"), server(transport="stdio"),
                    server(headers={"Authorization": "Bearer secret"}), server(name="bad,server")):
            with self.assertRaises(ValueError):
                TrialMCP(environment(svc), [svc])
        env = environment(server())
        with self.assertRaises(ValueError):
            TrialMCP(env, [server("http://other:3080/sse")])
        env.network_policy.network_mode.value = "no-network"
        with self.assertRaises(ValueError):
            TrialMCP(env, [server()])
        env.network_policy.network_mode.value = "allowlist"
        with self.assertRaises(ValueError):
            TrialMCP(env, [server()])
        env.network_policy.allowed_hosts.append("playwright-mcp")
        self.assertEqual(TrialMCP(env, [server()]).names, ["playwright"])

    def test_origin_and_network(self):
        for endpoint in ("http://evil.com/x", "//localhost/", "/x\nFoo: bad", "https://side:1234/x"):
            with self.assertRaises(ValueError):
                post_path(endpoint, "side:1234")
        self.assertEqual(post_path("http://side:1234/x?k=1", "side:1234"), "/x?k=1")
        self.assertEqual(event(io.BytesIO(b":ping\n\nevent: endpoint\ndata: /m\n\n")), ("endpoint", "/m"))
        def net(ip, identifier="project"):
            return {"trial": {"NetworkID": identifier, "IPAddress": ip, "Gateway": "172.18.0.1"}}
        main = net("172.18.0.2")
        self.assertEqual(_network_ip(main, net("172.18.0.3")), "172.18.0.3")
        for other in (net("172.18.0.1"), main, net("127.0.0.1"), net("169.254.169.254"),
                      net("172.18.0.3", "foreign")):
            with self.assertRaises(ValueError):
                _network_ip(main, other)

    async def test_refuse_injection(self):
        for payload in ({"server": "other"}, {"server": "playwright", "url": "http://localhost"},
                        {"server": "playwright", "tool": "browser_snapshot"}):
            client = TrialMCP(environment(server()), [server()])
            with patch("trial_mcp._start_client") as start:
                self.assertIn("error", await client.dispatch(payload, 2))
                start.assert_not_called()
        client = TrialMCP(environment(server()), [server()])
        for args in ({"url": "file:///tmp/secret"}, {"url": "http://127.0.0.1/"},
                     {"url": "http://host.docker.internal/"}, {"filename": "/outside"}):
            with self.assertRaises(ValueError):
                await client._check_args(args)

    async def test_discover_invoke_revoke(self):
        methods, clients = [], []
        stream_closed = asyncio.Event()
        stream = None

        async def handler(reader, writer):
            nonlocal stream
            try:
                request = await reader.readuntil(b"\r\n\r\n")
                if request.startswith(b"GET /sse "):
                    stream = writer
                    writer.write(b"HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\n\r\n"
                                 b"event: endpoint\ndata: /messages?sessionId=sse-test\n\n")
                    await writer.drain()
                    await reader.read()
                    stream_closed.set()
                    return
                self.assertTrue(request.startswith(b"POST /messages?sessionId=sse-test "))
                headers = dict(line.split(b": ", 1) for line in request.split(b"\r\n") if b": " in line)
                self.assertNotIn(b"Authorization", headers)
                msg = json.loads(await reader.readexactly(int(headers[b"Content-Length"])))
                methods.append(msg["method"])
                writer.write(b"HTTP/1.1 202 Accepted\r\nContent-Length: 0\r\n\r\n")
                await writer.drain()
                if msg["method"] == "notifications/initialized":
                    return
                if msg["method"] == "initialize":
                    result = {"protocolVersion": "2024-11-05", "capabilities": {"tools": {}}}
                elif msg["method"] == "tools/list":
                    result = {"tools": [{"name": name, "inputSchema": {"type": "object"}}
                                        for name in ["browser_snapshot", "browser_run_code"]]}
                else:
                    self.assertEqual(msg["params"], {"name": "browser_snapshot", "arguments": {}})
                    result = {"content": [{"type": "text", "text": "ok"}, {"type": "image", "data": "binary"}]}
                wire = json.dumps({"jsonrpc": "2.0", "id": msg["id"], "result": result})
                stream.write(("event: message\ndata: " + wire + "\n\n").encode())
                await stream.drain()
            finally:
                writer.close()
                await writer.wait_closed()

        fixture = await asyncio.start_server(handler, "127.0.0.1", 0)
        async with fixture:
            async def simulated_main(env, url):
                port = fixture.sockets[0].getsockname()[1]
                process = await asyncio.create_subprocess_exec(
                    sys.executable, "-I", "-S", "-B", str(Path(__file__).with_name("trial_mcp_client.py")),
                    "127.0.0.1", f"fixture:{port}", "/sse", stdin=asyncio.subprocess.PIPE,
                    stdout=asyncio.subprocess.PIPE)
                clients.append(process)
                return process

            env = environment(server())
            client = TrialMCP(env, [server()])
            broker = HarborCommandBroker(env, "session", "test-only", mcp=client)
            broker.bind_run("run")
            request = {"op": "mcp", "runId": "run", "sessionId": "session", "timeoutSec": 4, "protocol": PROTOCOL}
            try:
                with patch("trial_mcp._start_client", simulated_main):
                    with self.assertRaises(ValueError):
                        await broker._dispatch({**request, "runId": "different"})
                    names = await broker._dispatch(request)
                    self.assertEqual(json.loads(names["output"])["servers"], ["playwright"])
                    request["server"] = "playwright"
                    listing = await broker._dispatch(request)
                    tools = json.loads(listing["output"])["tools"]
                    self.assertEqual([t["name"] for t in tools], ["browser_snapshot"])
                    reply = await broker._dispatch({**request, "tool": "browser_snapshot", "arguments": {}})
                    self.assertEqual(json.loads(reply["output"]), {"text": "ok", "isError": False})
                    self.assertEqual(methods, ["initialize", "notifications/initialized", "tools/list", "tools/call"])
                    self.assertEqual(len(clients), 1)
            finally:
                await broker.close()
            await asyncio.wait_for(stream_closed.wait(), 2)
            self.assertEqual(clients[0].returncode, 0)
            with self.assertRaises(ValueError):
                await broker._dispatch(request)


if __name__ == "__main__":
    unittest.main()
