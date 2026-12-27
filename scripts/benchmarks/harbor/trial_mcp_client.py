"""Credential-free SSE client. Executed only inside the Harbor main container."""
import http.client
import json
import signal
import sys
from urllib.parse import urlsplit


def event(stream):
    """Read one bounded SSE event. Comments and blank keepalives are harmless."""
    kind, parts, remaining = "message", [], 2 << 20
    while remaining > 0:
        raw = stream.readline(remaining + 1)
        remaining -= len(raw)
        if not raw or remaining < 0:
            break
        line = raw.decode("utf-8").rstrip("\r\n")
        if not line:
            if parts:
                return kind, "\n".join(parts)
            kind = "message"
            continue
        key, _, value = line.partition(":")
        if key == "event":
            kind = value.strip()
        elif key == "data":
            parts.append(value.removeprefix(" "))
    raise ValueError("Incomplete or oversized SSE event")


def post_path(data, authority):
    # SSE servers announce a per-session POST endpoint. Never follow a server
    # redirect, send arbitrary headers or switch origins to post the arguments.
    if not data.isascii() or any(ord(c) <= 32 or c == "\\" for c in data):
        raise ValueError("Invalid endpoint")
    url = urlsplit(data)
    if ((url.scheme or url.netloc) and (url.scheme != "http" or url.netloc != authority)
            or url.fragment or not url.path.startswith("/") or url.path.startswith("//")):
        raise ValueError("Out-of-scope endpoint")
    return url.path + ("?" + url.query if url.query else "")


class Client:
    def __init__(self, address, authority, path):
        self.address, self.headers = address, {"Host": authority}
        self.http = self.connection()
        self.http.request("GET", path, headers={**self.headers, "Accept": "text/event-stream"})
        self.stream = self.http.getresponse()
        if self.stream.status != 200 or self.stream.headers.get_content_type() != "text/event-stream":
            raise ValueError("Not SSE")
        kind, data = event(self.stream)
        if kind != "endpoint":
            raise ValueError("Missing SSE endpoint")
        self.path = post_path(data, authority)
        self.seq = 0
        init = self.rpc("initialize", {
            "protocolVersion": "2024-11-05", "capabilities": {},
            "clientInfo": {"name": "aide-trial", "version": "1"},
        })
        if "tools" not in init.get("capabilities", {}) or init.get("protocolVersion") != "2024-11-05":
            raise ValueError("Unsupported SSE protocol")
        self.rpc("notifications/initialized", {}, notify=True)

    def connection(self):
        return http.client.HTTPConnection(*self.address, timeout=45)

    def rpc(self, method, params, notify=False):
        body = {"jsonrpc": "2.0", "method": method, "params": params}
        if not notify:
            self.seq += 1
            body["id"] = self.seq
        post = self.connection()
        try:
            post.request("POST", self.path, json.dumps(body).encode(),
                         {**self.headers, "Content-Type": "application/json"})
            if post.getresponse().status not in (200, 202, 204):
                raise ValueError("POST refused")
        finally:
            post.close()
        if notify:
            return None
        for _ in range(64):
            kind, data = event(self.stream)
            if kind != "message":
                continue
            message = json.loads(data)
            if message.get("jsonrpc") != "2.0":
                raise ValueError("Invalid RPC")
            if "id" not in message and message.get("method", "").startswith("notifications/"):
                continue
            if type(message.get("id")) is not int or message["id"] != self.seq or "method" in message:
                raise ValueError("Unexpected RPC")
            if "error" in message or not isinstance(message.get("result"), dict):
                raise ValueError("MCP method failed")
            return message["result"]
        raise ValueError("Too many notifications")

    def tools(self):
        items, request = [], {}
        for _ in range(8):
            page = self.rpc("tools/list", request)
            for tool in page["tools"]:
                items.append({k: tool[k] for k in ("name", "inputSchema")})
                if len(items) > 128:
                    raise ValueError("Too many tools")
            cursor = page.get("nextCursor")
            if not cursor:
                return {"tools": items}
            request = {"cursor": cursor}
        raise ValueError("Too many pages")

    def call(self, name, arguments):
        result = self.rpc("tools/call", {"name": name, "arguments": arguments})
        # Never return binary bodies, URI resources, endpoint tokens or _meta.
        text = [item["text"] for item in result.get("content", []) if item.get("type") == "text"]
        output = {"isError": bool(result.get("isError")), "text": "\n".join(text)}
        if not text and "structuredContent" in result:
            output["structuredContent"] = result["structuredContent"]
        elif not text:
            output["omitted"] = "No text result. Binary and resource responses are omitted."
        return output

    def close(self):
        self.stream.close()
        self.http.close()


def serve():
    ip, authority, path = sys.argv[1:]
    signal.alarm(50)
    client = Client((ip, int(authority.rsplit(":", 1)[1])), authority, path)
    try:
        signal.alarm(0)
        for line in sys.stdin.buffer:
            signal.alarm(50)
            request = json.loads(line)
            if "tool" in request:
                data = client.call(request["tool"], request["arguments"])
            else:
                data = client.tools()
            wire = json.dumps(data, ensure_ascii=False, separators=(",", ":"))
            if len(wire.encode()) > 64 << 10:
                if "text" not in data:
                    raise ValueError("Result too large")
                wire = json.dumps({"isError": data["isError"], "text": data["text"][:12000],
                                   "truncated": True}, ensure_ascii=False)
            print(wire, flush=True)
            signal.alarm(0)
    finally:
        client.close()


if __name__ == "__main__":
    serve()
