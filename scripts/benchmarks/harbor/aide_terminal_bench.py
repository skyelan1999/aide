from __future__ import annotations

import asyncio
import base64
import getpass
import hashlib
import json
import re
import secrets
import ssl
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path, PurePosixPath
from typing import Any

from harbor.agents.base import BaseAgent
from harbor.environments.base import BaseEnvironment
from harbor.models.agent.context import AgentContext, ModelUsage

_PASSWORD: str | None = None


def _harbor_scope_summary(environment: BaseEnvironment) -> str:
    raw_mounts = getattr(environment, "_host_mounts", []) or []
    mount_descriptions = []
    for mount in raw_mounts:
        if not isinstance(mount, dict):
            continue
        target = str(mount.get("target", "")).strip()
        if target:
            access = "read-only" if mount.get("read_only") else "read/write"
            mount_descriptions.append(f"{target} ({access})")
    network = getattr(environment, "network_policy", None)
    network_mode = getattr(getattr(network, "network_mode", None), "value", "unspecified")
    allowed_hosts = list(getattr(network, "allowed_hosts", []) or [])
    if network_mode == "allowlist":
        network_text = f"allowlist: {', '.join(str(host) for host in allowed_hosts) or '(empty)'}"
    else:
        network_text = network_mode
    mounts_text = ", ".join(sorted(mount_descriptions)) or "no host bind mounts declared"
    return (
        "\nHarbor environment scope facts for this trial (host source paths omitted): "
        f"environment={type(environment).__name__}; declared bind mount targets: {mounts_text}; "
        f"network policy: {network_text}. Commands run by environment.exec execute in this trial's main task container."
    )


def _aide_network_access(environment: BaseEnvironment) -> str:
    network = getattr(environment, "network_policy", None)
    mode = getattr(getattr(network, "network_mode", None), "value", "no-network")
    return "disabled" if mode in {"no-network", "unspecified", None} else "enabled"


def _password() -> str:
    global _PASSWORD
    if _PASSWORD is None:
        _PASSWORD = getpass.getpass("AIDE 本机会话授权密码（输入不回显）: ")
        if not _PASSWORD:
            raise RuntimeError("未输入 AIDE 会话授权密码")
    return _PASSWORD


PROTOCOL = 2
MAX_TEXT = 32 * 1024
MAX_RANGE_TEXT = 12 * 1024
MAX_OUTPUT = 12 * 1024
TASK_TIMEOUT_SECONDS = 28_700
TASK_TOKEN_BUDGET = 8_000_000
ACTIVE = {"running", "queued", "awaiting_approval", "awaiting_clarification"}
TERMINAL = {"completed", "failed", "cancelled", "canceled", "stopped", "interrupted", "paused"}


def compact_output(value: str) -> str:
    if not value:
        return ""
    raw = value.encode("utf-8", "replace")
    if b"\0" in raw:
        return f"[Harbor omitted binary-like output, {len(raw)} bytes. Inspect file metadata or request a small textual summary.]"
    # Long nucleotide strings are task data, not encoded file dumps. Replace
    # just the sequence so surrounding coordinates and diagnostics remain
    # useful to the model while the potentially huge payload stays bounded.
    def omit_dna(match: re.Match[bytes]) -> bytes:
        sequence = match.group(0)
        if len(set(sequence.upper())) < 3:
            return sequence
        return f"[Harbor omitted DNA sequence, {len(sequence)} bases]".encode("ascii")

    compacted, dna_runs = re.subn(rb"[ACGTNacgtn]{1536,}", omit_dna, raw)
    if dna_runs:
        raw = compacted
    # Do not recycle image/file dumps into every later model request.
    if re.search(rb"[A-Za-z0-9+/]{1536,}", raw) or (
        len(raw) > 2048 and re.fullmatch(rb"[A-Za-z0-9+/=\s]+", raw) and
        sum(len(line) in (64, 76, 80) for line in raw.splitlines()) >= 20
    ):
        return f"[Harbor omitted binary/base64-like output, {len(raw)} bytes. Inspect file metadata or request a small textual summary.]"
    if len(raw) <= MAX_OUTPUT:
        return raw.decode("utf-8", "replace") if dna_runs else value
    return (raw[:8192].decode("utf-8", "ignore") +
            f"\n[Harbor omitted middle of {len(raw)} bytes. Narrow the query.]\n" +
            raw[-3072:].decode("utf-8", "ignore"))


class PendingReview:
    """Allow the pre-review race and the transition after a decision, never answer."""
    def __init__(self):
        self.key = None
        self.since = 0.0

    def check(self, run: dict, now: float) -> None:
        state = run.get("status")
        if state not in ("awaiting_approval", "awaiting_clarification"):
            self.key = None
            return
        q = run.get("pendingQuestion") or {}
        if not isinstance(q, dict):
            q = {}
        reviews = run.get("approvalReviews") or []
        last = reviews[-1] if reviews else {}
        key = (state, q.get("approvalRound") or q.get("command") or last.get("at"))
        if key != self.key:
            self.key, self.since = key, now
        if now - self.since >= 120:
            reason = "approval pending" if q.get("approvalKind") or state == "awaiting_approval" else "unresolved question"
            raise TimeoutError(f"AIDE {reason} after 120s; no automatic confirmation")


class _NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class HarborCommandBroker:
    def __init__(self, environment: BaseEnvironment, session_id: str, token: str):
        self.environment = environment
        self.session_id = session_id
        self.token = token
        self.server: asyncio.AbstractServer | None = None
        self.port: int | None = None
        self.run_id: str | None = None
        self._command_lock = asyncio.Lock()
        self._ready = asyncio.Event()
        self._closed = False
        self._clients: set[asyncio.Task] = set()
        self._helper: tuple[str, str] | None = None
        self.stats = {"commands": 0, "images": 0, "reads": 0, "writes_verified": 0, "output_reductions": 0}

    def bind_run(self, run_id: str) -> None:
        if self._closed or self.run_id is not None or not run_id or len(run_id) > 128:
            raise RuntimeError("AIDE run id is invalid for the Harbor bridge")
        self.run_id = run_id
        self._ready.set()

    async def start(self) -> int:
        self.server = await asyncio.start_server(self._handle, "127.0.0.1", 0)
        sockets = self.server.sockets or []
        if not sockets:
            raise RuntimeError("无法启动本机 Harbor 命令桥接")
        self.port = int(sockets[0].getsockname()[1])
        return self.port

    async def close(self) -> None:
        self._closed = True
        self.run_id = None
        self._ready.set()
        if self.server is not None:
            self.server.close()
            await self.server.wait_closed()
            self.server = None
        clients = list(self._clients)
        for client in clients:
            client.cancel()
        await asyncio.gather(*clients, return_exceptions=True)

    def _guard_path(self, path: str) -> None:
        if not isinstance(path, str) or len(path) > 1024 or not path.startswith(("/app/", "/output/")):
            raise ValueError("outside the trial roots")
        target = PurePosixPath(path)
        if str(target) != path or any(p.startswith(".") for p in target.parts) or any(c in path for c in "\r\n\0\\"):
            raise ValueError("noncanonical or hidden path")
        mounts = getattr(self.environment, "_host_mounts", None)
        if mounts is None:
            raise ValueError("unknown trial mounts")
        for mount in mounts:
            dest = mount.get("target") if isinstance(mount, dict) else None
            if not isinstance(dest, str) or not dest.startswith("/") or ".." in PurePosixPath(dest).parts:
                raise ValueError("unknown mount")
            if target.is_relative_to(dest):
                raise ValueError("bind mount blocked")

    async def _ensure_helper(self) -> tuple[str, str]:
        if self._helper is None:
            machine = await self.environment.exec("uname -m", timeout_sec=5)
            arch = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get((machine.stdout or "").strip())
            if machine.return_code != 0 or not arch:
                raise RuntimeError("unsupported trial architecture")
            local = Path(__file__).resolve().parent / "filebridge" / ("linux-" + arch)
            digest = hashlib.sha256(local.read_bytes()).hexdigest()
            dest = "/tmp/aide-file-" + secrets.token_hex(16)
            for m in self.environment._host_mounts:
                if PurePosixPath(dest).is_relative_to(m["target"]):
                    raise RuntimeError("helper location is mounted")
            # Only the static, credential-free helper enters this trial.
            await self.environment.upload_file(local, dest)
            self._helper = dest, digest
        return self._helper

    async def _file(self, payload: dict) -> dict:
        path = payload.get("path")
        self._guard_path(path)
        data = {"Op": payload["op"], "Path": path}
        line_range = any(key in payload for key in ("offset", "limit"))
        byte_range = any(key in payload for key in ("byteOffset", "byteLimit"))
        if line_range and byte_range:
            raise ValueError("choose either line ranges or byte ranges")
        if data["Op"] == "read" and line_range:
            if not all(key in payload for key in ("offset", "limit")):
                raise ValueError("offset and limit must be provided together")
            offset, limit = payload["offset"], payload["limit"]
            if type(offset) is not int or offset < 0 or type(limit) is not int or not 1 <= limit <= 512:
                raise ValueError("invalid line range")
            data.update(Offset=offset, Limit=limit)
        elif data["Op"] == "read" and byte_range:
            if not all(key in payload for key in ("byteOffset", "byteLimit")):
                raise ValueError("byteOffset and byteLimit must be provided together")
            offset, limit = payload["byteOffset"], payload["byteLimit"]
            if (type(offset) is not int or offset < 0 or type(limit) is not int
                    or not 1 <= limit <= MAX_RANGE_TEXT):
                raise ValueError("invalid byte range")
            data.update(ByteOffset=offset, ByteLimit=limit)
        elif line_range or byte_range:
            raise ValueError("ranges are supported only by read_file")
        if data["Op"] == "write":
            content, version = payload.get("content"), payload.get("version")
            if (not isinstance(content, str) or len(content.encode()) > MAX_TEXT or "\0" in content
                    or not isinstance(version, str) or not 0 < len(version) < 256):
                raise ValueError("invalid file proposal")
            data.update(Version=version, Content=content)
        encoded = base64.b64encode(json.dumps(data, ensure_ascii=False).encode()).decode("ascii")
        if len(encoded) > 110000:
            raise ValueError("encoded proposal too large")
        dest, digest = await self._ensure_helper()
        # All interpolated fields have fixed alphabets. Never evaluate a path,
        # proposal, or trial response as shell text. Never install dependencies.
        cmd = (f"printf '%s  %s\\n' '{digest}' '{dest}' | sha256sum -c - >/dev/null"
               f" && '{dest}' '{encoded}'")
        result = await self.environment.exec(cmd, timeout_sec=20)
        limit = 6 * 1024 * 1024 if data["Op"] == "image" else 256 * 1024
        if result.return_code != 0 or not result.stdout or len(result.stdout) > limit:
            return {"Error": "trial file helper or integrity check failed"}
        snapshot = json.loads(result.stdout)
        if not isinstance(snapshot, dict):
            raise ValueError("invalid trial result")
        if not snapshot.get("Error"):
            if data["Op"] == "image" and snapshot.get("Exists"):
                self.stats["images"] += 1
            elif data["Op"] == "read":
                self.stats["reads"] += 1
            elif snapshot.get("Exists") and snapshot.get("Content") == data["Content"] and snapshot.get("Hash") == hashlib.sha256(data["Content"].encode()).hexdigest():
                self.stats["writes_verified"] += 1
        return snapshot

    async def _dispatch(self, payload: dict) -> dict:
        if self._closed or not self.run_id or payload.get("runId") != self.run_id or payload.get("sessionId") != self.session_id:
            raise ValueError("inactive bridge")
        timeout = payload.get("timeoutSec")
        if type(timeout) is not int or not 1 <= timeout <= 7200 or payload.get("protocol") != PROTOCOL:
            raise ValueError("invalid protocol or timeout")
        if payload.get("op") in {"read", "write", "image"}:
            async with asyncio.timeout(min(timeout, 45)):
                return await self._file(payload)
        command = payload.get("command")
        if payload.get("op") != "shell" or not isinstance(command, str) or not command.strip() or len(command.encode()) > 128 * 1024:
            raise ValueError("invalid command")
        self.stats["commands"] += 1
        try:
            async with asyncio.timeout(timeout + 2):
                result = await self.environment.exec(command, timeout_sec=timeout)
        except TimeoutError:
            return {"return_code": 124, "stdout": "", "stderr": f"Trial command timed out after {timeout}s"}
        except RuntimeError as exc:
            # Harbor's Docker executor reports its own command timeout as a
            # RuntimeError, rather than asyncio.TimeoutError. Preserve that
            # distinction so AIDE can shorten the computation or set a
            # realistic timeout instead of misdiagnosing the bridge as HTTP 500.
            timeout_match = re.search(r"command timed out after (\d+) seconds", str(exc), re.IGNORECASE)
            if timeout_match:
                seconds = int(timeout_match.group(1))
                return {"return_code": 124, "stdout": "", "stderr": f"Trial command timed out after {seconds}s"}
            return {
                "return_code": 125,
                "stdout": "",
                "stderr": (
                    "Harbor trial execution failed before returning a complete result "
                    f"({type(exc).__name__}); command completion may be partial. "
                    "Do not replay it. Use one short read-only probe through this bridge; "
                    "if that probe fails, stop."
                ),
            }
        except Exception as exc:
            return {
                "return_code": 125,
                "stdout": "",
                "stderr": (
                    "Harbor trial execution failed before returning a complete result "
                    f"({type(exc).__name__}); command completion may be partial. "
                    "Do not replay it. Use one short read-only probe through this bridge; "
                    "if that probe fails, stop."
                ),
            }
        response = {"return_code": int(result.return_code)}
        for stream in ("stdout", "stderr"):
            raw = getattr(result, stream) or ""
            response[stream] = compact_output(raw)
            if response[stream] != raw:
                self.stats["output_reductions"] += 1
        return response

    async def _reply(self, writer: asyncio.StreamWriter, status: int, value: dict[str, Any]) -> None:
        body = json.dumps(value, ensure_ascii=False).encode("utf-8")
        labels = {200: "OK", 400: "Bad Request", 401: "Unauthorized", 404: "Not Found", 413: "Payload Too Large", 500: "Internal Server Error"}
        head = (
            f"HTTP/1.1 {status} {labels.get(status, 'Error')}\r\n"
            "Content-Type: application/json; charset=utf-8\r\n"
            f"Content-Length: {len(body)}\r\n"
            "Connection: close\r\n\r\n"
        ).encode("ascii")
        writer.write(head + body)
        await writer.drain()

    async def _handle(self, reader: asyncio.StreamReader, writer: asyncio.StreamWriter) -> None:
        client = asyncio.current_task()
        self._clients.add(client)
        try:
            head = await asyncio.wait_for(reader.readuntil(b"\r\n\r\n"), timeout=10)
            if len(head) > 64 * 1024:
                await self._reply(writer, 413, {"error": "headers too large"})
                return
            lines = head.decode("latin-1").split("\r\n")
            request_line = lines[0].split()
            if len(request_line) != 3 or request_line[0] != "POST" or request_line[1] != "/execute":
                await self._reply(writer, 404, {"error": "not found"})
                return
            headers = {}
            for line in lines[1:]:
                if ":" in line:
                    key, value = line.split(":", 1)
                    headers[key.strip().lower()] = value.strip()
            auth = headers.get("authorization", "")
            if self._closed or not secrets.compare_digest(auth.encode(), ("Bearer " + self.token).encode()):
                await self._reply(writer, 401, {"error": "unauthorized"})
                return
            size = int(headers.get("content-length", "-1"))
            if size < 0 or size > 1024 * 1024:
                await self._reply(writer, 413, {"error": "request body too large"})
                return
            payload = json.loads(await asyncio.wait_for(reader.readexactly(size), timeout=10))
            if not isinstance(payload, dict):
                raise ValueError("invalid body")
            if payload.get("sessionId") != self.session_id:
                await self._reply(writer, 401, {"error": "wrong session"})
                return
            await asyncio.wait_for(self._ready.wait(), timeout=10)
            if self._closed or self.run_id is None or payload.get("runId") != self.run_id:
                await self._reply(writer, 401, {"error": "wrong run"})
                return
            async with self._command_lock:
                response = await self._dispatch(payload)
            await self._reply(writer, 200, response)
        except (asyncio.IncompleteReadError, asyncio.LimitOverrunError, TimeoutError, ValueError, json.JSONDecodeError):
            try:
                await self._reply(writer, 400, {"error": "invalid request"})
            except Exception:
                pass
        except Exception:
            try:
                await self._reply(writer, 500, {"error": "task container execution failed"})
            except Exception:
                pass
        finally:
            self._clients.discard(client)
            writer.close()
            try:
                await writer.wait_closed()
            except Exception:
                pass


class TerminalBenchAideAgent(BaseAgent):
    @staticmethod
    def name() -> str:
        return "aide-terminal-bench"

    def version(self) -> str | None:
        return "local-bridge-2"

    async def setup(self, environment: BaseEnvironment) -> None:
        # Credentials and API access stay in this local Harbor process. Nothing is
        # copied into the per-task container by setup().
        return None

    def _api_sync(self, method: str, path: str, payload: dict[str, Any] | None = None) -> Any:
        base = (self._get_env("AIDE_API_URL") or "https://127.0.0.1:8097").rstrip("/")
        url = urllib.parse.urlsplit(base)
        if url.scheme != "https" or url.hostname not in ("127.0.0.1", "localhost", "::1") or url.username or url.password or url.query or url.fragment or url.path:
            raise RuntimeError("AIDE benchmark API must be local HTTPS")
        data = None if payload is None else json.dumps(payload, ensure_ascii=False).encode("utf-8")
        headers = {"Authorization": "Bearer " + self._api_token, "Accept": "application/json"}
        if data is not None:
            headers["Content-Type"] = "application/json"
        request = urllib.request.Request(base + path, data=data, headers=headers, method=method)
        data_dir = Path(self._get_env("AIDE_DATA_DIR") or ".aide-data/storage/data").expanduser()
        context = ssl.create_default_context(cafile=str(data_dir / "certs" / "cert.pem"))
        try:
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirect(), urllib.request.HTTPSHandler(context=context))
            with opener.open(request, timeout=30) as response:
                raw = response.read(32 * 1024 * 1024 + 1)
                if len(raw) > 32 * 1024 * 1024:
                    raise ValueError("session response too large")
                return json.loads(raw) if raw else {}
        except urllib.error.HTTPError as exc:
            # Do not include request payloads or authentication material in logs.
            raise RuntimeError(f"AIDE API {method} {path} returned HTTP {exc.code}") from None
        except Exception as exc:
            raise RuntimeError(f"AIDE API {method} {path} connection failed: {type(exc).__name__}") from None

    async def _api(self, method: str, path: str, payload: dict[str, Any] | None = None) -> Any:
        return await asyncio.to_thread(self._api_sync, method, path, payload)

    async def run(self, instruction: str, environment: BaseEnvironment, context: AgentContext) -> None:
        model_name = (self._get_env("AIDE_TERMINAL_BENCH_MODEL") or "gpt-6.1-terra").strip()
        reasoning_effort = (self._get_env("AIDE_TERMINAL_BENCH_REASONING_EFFORT") or "auto").strip()
        if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}", model_name):
            raise RuntimeError("Invalid AIDE Terminal-Bench model configuration")
        if not re.fullmatch(r"[a-z][a-z0-9_-]{0,31}", reasoning_effort):
            raise RuntimeError("Invalid AIDE Terminal-Bench reasoning configuration")
        data_dir = Path(self._get_env("AIDE_DATA_DIR") or ".aide-data/storage/data").expanduser()
        token_path = data_dir / "auth" / "access-token"
        self._api_token = token_path.read_text(encoding="utf-8").strip()
        if not self._api_token:
            raise RuntimeError("AIDE 本机 API token 不可用")

        reuse_id = self._get_env("AIDE_REUSE_SESSION_ID")
        if reuse_id:
            if not re.fullmatch(r"[a-zA-Z0-9_-]{1,128}", reuse_id):
                raise RuntimeError("Invalid AIDE session ID")
            existing = await self._api("GET", f"/api/sessions/{reuse_id}")
            selection = existing.get("modelSelection") or {}
            if (existing.get("runs") or existing.get("messages") or
                    existing.get("approvalMode") != "assisted_auto" or
                    selection.get("model") != model_name or
                    selection.get("reasoningEffort") != reasoning_effort):
                raise RuntimeError("AIDE reuse session does not match the configured model, reasoning, and assisted approval")
            session_id = reuse_id
        else:
            created = await self._api(
                "POST",
                "/api/sessions",
                {"title": "Terminal-Bench 4.1 · " + Path(str(environment.environment_dir)).name},
            )
            session_id = created["id"]
        bridge_token = secrets.token_urlsafe(48)
        broker = HarborCommandBroker(environment, session_id, bridge_token)
        port = await broker.start()
        bridge_bound = False
        run_id = None
        status = ""
        latest = {}
        creation_requested = False
        started_at = time.monotonic()
        metadata: dict[str, Any] = {
            "harness": "AIDE RunDriver through local Harbor bridge",
            "model": model_name,
            "reasoning_effort": reasoning_effort,
            "bridge_protocol": PROTOCOL,
            "approval_mode": "assisted_auto",
            "token_budget": TASK_TOKEN_BUDGET,
            "score_source": "Harbor verifier only",
            "session_id": session_id,
            "bridge_scope": "one AIDE session to one Harbor task container",
            "started_at": time.time(),
        }
        context.metadata = metadata
        try:
            if not reuse_id:
                await self._api(
                    "PUT",
                    f"/api/sessions/{session_id}/model-selection",
                    {"strategy": "auto", "profile": "default", "model": model_name, "reasoningEffort": reasoning_effort, "revision": 0},
                )
                verified = await self._api(
                    "POST",
                    "/api/auth/verify",
                    {"password": _password(), "approvalSessionId": session_id, "approvalMode": "assisted_auto"},
                )
                grant = verified.get("approvalGrant")
                if not grant:
                    raise RuntimeError("AIDE 未返回当前会话的一次性辅助审批授权")
                await self._api(
                    "PUT",
                    f"/api/sessions/{session_id}/approval-mode",
                    {"mode": "assisted_auto", "grant": grant, "riskConfirmation": "我熟知并已确认风险"},
                )
            binding = await self._api(
                "PUT",
                f"/api/sessions/{session_id}/terminal-bench-bridge",
                {"url": f"http://host.docker.internal:{port}/execute", "token": bridge_token, "protocol": PROTOCOL},
            )
            bridge_bound = True
            if binding.get("protocol") != PROTOCOL or binding.get("sessionId") != session_id or binding.get("ok") is not True:
                raise RuntimeError("AIDE 未确认隔离文件协议，未启动任务")
            prompt = (
                "请在当前独立的 Harbor trial 中完成下方原始任务，只访问题目授权的资源。"
                + _harbor_scope_summary(environment)
                + "\n先确认工作目录、必要依赖、输入和输出路径。文本编辑使用 read_file 读取已有文件，再用 write_file 提交完整正文，独立复核后自动回读；单个写入文件最大 32 KiB。"
                "命令使用 run_shell，执行入口与依赖要有可复核证据。题目提供的本地程序或脚本（包括 --help）在执行前先用 read_file 读取完整入口正文；超过单次读取上限时，使用 read_file 的 offset+limit 或 byteOffset+byteLimit 按顺序分段，每段最多 12 KiB，并准确使用返回的 nextOffset/nextByteOffset 作为下一段起点，直到 more=false。若单行过长，按错误提示切换到 byteOffset/byteLimit。分段读取期间若文件版本变化，从零重读。只读分段不会授权写入。若入口加载会写文件、缓存或联网的直接依赖，再只读检查相关实现。根据实际需要设置 timeoutSec，图像使用 view_image 查看，不输出大段二进制或 Base64。"
                "先制定简短执行顺序；每个任务开始时只调用一次 update_plan。此后仅在完成真实里程碑或执行方向发生实质变化时更新；两次计划更新之间必须先调用一项与题目相关的任务工具，不要把计划更新当作进度消息。工具失败后根据具体错误改变下一步，不要只重写计划。初始勘察最多用 30 次工具调用，之后转入主要计算并尽早生成可验证结果。避免重复读取、重复目录清单和无目标探测。满足必要安全证据后执行一次最小验证，再按真实结果修正。"
                "源码阅读要聚焦：读完题目输入和程序入口后，最多再读 3 个直接相关依赖；不要递归浏览整套库。连续读取多个文件后应复用已有证据，先执行一个最小验证；仅当具体验证错误指出缺失依赖时再补读该文件。"
                "长任务只读取大型源码的必要片段并复用已验证结果，避免重复打印完整文件或长序列；先核对输入映射和命令参数，再批量处理。运行计算前估算复杂度，避免对大输入做 O(n²) 全量比对，优先使用有界、线性、哈希、索引或分块算法。Harbor 单条 run_shell 命令上限为 300 秒，通常设 120 秒；超时后先检查部分输出、缩小或优化计算，不得延长上限或原样重跑。辅助审核指出缺少具体入口/依赖证据时，先用 read_file 补齐该证据，再重新评估一次；若风险仍无法消除，应停止并报告，不要原样重试被拒命令、换工具绕过或反复探索无关文件。Python 只读探测使用 python3 -B，避免写入字节码缓存；运行任务指定的程序前先审阅实际会触达的入口与依赖初始化代码。"
                "遵守网络、依赖、授权与资源限制。审批未通过时先查清缺失证据，不得绕过审核或访问宿主与凭据。"
                "缺少必要 GPU、无法满足依赖、审批或桥接失效时，明确说明阻碍后结束。"
                "结束前核对实际产物和题目要求，运行允许的检查。不要操作评分器或声称未经验证的结果。\n\n原始任务\n"
                + instruction
            )
            creation_requested = True
            run = await self._api(
                "POST",
                f"/api/sessions/{session_id}/runs",
                {
                    "prompt": prompt,
                    "mode": "chat",
                    "parallelism": 1,
                    "allowedTools": ["run_shell", "read_file", "write_file", "view_image", "update_plan"],
                    "maxTurns": 240,
                    "maxTokens": TASK_TOKEN_BUDGET,
                    "timeoutSec": TASK_TIMEOUT_SECONDS,
                    "networkAccess": _aide_network_access(environment),
                },
            )
            run_id = run.get("id")
            if not run_id:
                raise RuntimeError("AIDE 未创建有效的 benchmark run")
            broker.bind_run(str(run_id))
            metadata["run_id"] = run_id
            metadata["run_status"] = run.get("status")
            deadline = time.monotonic() + TASK_TIMEOUT_SECONDS
            pending = PendingReview()
            while time.monotonic() < deadline:
                session = await self._api("GET", f"/api/sessions/{session_id}")
                latest = next((item for item in session.get("runs", []) if item.get("id") == run_id), {})
                status = latest.get("status", "")
                metadata["run_status"] = status or "unknown"
                if status in TERMINAL:
                    break
                if session.get("approvalMode") != "assisted_auto" or not session.get("terminalBenchBridgeRequired"):
                    raise RuntimeError("Harbor trial lost its isolated assisted-approval session")
                if status not in ACTIVE:
                    raise RuntimeError("AIDE run missing or unexpected state")
                pending.check(latest, time.monotonic())
                await asyncio.sleep(2)
            else:
                raise TimeoutError(f"AIDE Terminal-Bench run exceeded {TASK_TIMEOUT_SECONDS} seconds")
            if status != "completed":
                raise RuntimeError(f"AIDE run ended with status {status or 'unknown'}")
        finally:
            # Revoke locally before waiting for the AIDE API, even on Ctrl-C.
            await broker.close()
            cleanup_errors = []
            if creation_requested and status not in TERMINAL:
                try:
                    if not run_id:
                        session = await self._api("GET", f"/api/sessions/{session_id}")
                        runs = session.get("runs", [])
                        if len(runs) == 1 and runs[0].get("status") in ACTIVE:
                            run_id = runs[0].get("id")
                    if run_id:
                        await self._api("POST", f"/api/sessions/{session_id}/runs/{run_id}/cancel", {})
                        metadata["cancel_requested"] = True
                except Exception:
                    cleanup_errors.append("cancel")
            if bridge_bound:
                try:
                    await self._api("DELETE", f"/api/sessions/{session_id}/terminal-bench-bridge")
                except Exception:
                    cleanup_errors.append("unbind")
            metadata["bridge"] = dict(broker.stats)
            metadata["cleanup_errors"] = cleanup_errors
            metadata["approval_counts"] = {
                verdict: sum(r.get("status") == verdict for r in latest.get("approvalReviews", []))
                for verdict in ("declined", "approved", "manual", "aborted")
            }
            usage = latest.get("usage") or {}
            metadata["elapsed_seconds"] = round(time.monotonic() - started_at, 3)
            metadata["aide_usage"] = {
                "prompt_tokens": usage.get("prompt", 0),
                "completion_tokens": usage.get("completion", 0),
                "total_tokens": usage.get("total", 0),
                "estimated": usage.get("estimated", False),
            }
            metadata["tool_calls"] = len(latest.get("toolUses") or [])
            context.n_input_tokens = int(usage.get("prompt", 0) or 0)
            context.n_output_tokens = int(usage.get("completion", 0) or 0)
            context.model_usage = {
                model_name: ModelUsage(
                    n_input_tokens=context.n_input_tokens,
                    n_output_tokens=context.n_output_tokens,
                    cost_usd=None,
                )
            }
            context.metadata = metadata
            if cleanup_errors and status == "completed":
                raise RuntimeError("AIDE cleanup failed: " + ", ".join(cleanup_errors))
