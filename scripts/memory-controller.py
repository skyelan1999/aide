#!/usr/bin/env python3
"""Dynamically resize only this installation's Aide container from the host."""

from __future__ import annotations

import argparse
import fcntl
import os
from pathlib import Path
import re
import signal
import subprocess
import sys
import time

MIB = 1024 * 1024
GIB = 1024 * MIB
STEP = 512 * MIB
MIN_LIMIT = 2 * GIB
INITIAL_LIMIT = 2 * GIB
RESERVE = 1 * GIB
GROW_AT = 0.72
SHRINK_BELOW = 0.45
SHRINK_AFTER_SECONDS = 600
POLL_SECONDS = 0.5
NO_CONTAINER_EXIT_SECONDS = 120
MIB_RE = re.compile(r"^\s*([0-9]+(?:\.[0-9]+)?)\s*([kmgt]?i?b|bytes?)\s*$", re.I)


def parse_size(value: str) -> int:
    match = MIB_RE.match(value)
    if not match:
        raise ValueError(f"unrecognized Docker memory size: {value!r}")
    number = float(match.group(1))
    unit = match.group(2).lower()
    factors = {
        "b": 1, "byte": 1, "bytes": 1,
        "kb": 1000, "kib": 1024,
        "mb": 1000**2, "mib": 1024**2,
        "gb": 1000**3, "gib": 1024**3,
        "tb": 1000**4, "tib": 1024**4,
    }
    return int(number * factors[unit])


def parse_stats_memory(value: str) -> int:
    """Parse the used side of Docker's '<used> / <limit>' stats field."""
    used = value.split("/", 1)[0].strip()
    return parse_size(used)


def memory_ceiling(host_total: int, engine_total: int) -> int:
    if host_total <= 0 or engine_total <= 0:
        raise ValueError("host and Docker Engine memory totals must be positive")
    return min(host_total, engine_total) * 80 // 100


def initial_limit(host_total: int, engine_total: int) -> int:
    """Conservative Compose limit; runtime growth remains below the same ceiling."""
    ceiling = memory_ceiling(host_total, engine_total)
    return min(INITIAL_LIMIT, ceiling) // MIB * MIB


def round_up(value: int, step: int = STEP) -> int:
    return ((value + step - 1) // step) * step


def choose_limit(current: int, used: int, ceiling: int, idle_seconds: float,
                 minimum: int = MIN_LIMIT) -> int | None:
    """Return the next cgroup limit, using headroom and a long idle hysteresis."""
    if min(current, used, ceiling) <= 0:
        return None
    # A reused container may predate the 80% policy. Lower its limit immediately
    # when current use leaves enough headroom; never request a limit below RSS.
    if current > ceiling:
        target = min(ceiling, round_up(used + RESERVE))
        return target if target < current and target >= used + STEP else None
    if used >= ceiling:
        return None
    if current < ceiling and used >= current * GROW_AT:
        needed = max(current + STEP, used + RESERVE)
        target = min(ceiling, round_up(needed))
        return target if target > current else None
    if current > minimum and used < current * SHRINK_BELOW and idle_seconds >= SHRINK_AFTER_SECONDS:
        floor = min(minimum, ceiling)
        target = min(ceiling, max(floor, round_up(used + RESERVE)))
        if target < current and target >= used + STEP:
            return target
    return None


def host_memory_total() -> int:
    if sys.platform == "darwin":
        result = subprocess.run(["sysctl", "-n", "hw.memsize"], check=True,
                                capture_output=True, text=True, timeout=5)
        value = int(result.stdout.strip())
        if value > 0:
            return value
    elif sys.platform.startswith("linux"):
        for line in Path("/proc/meminfo").read_text().splitlines():
            if line.startswith("MemTotal:"):
                return int(line.split()[1]) * 1024
    raise RuntimeError("could not determine physical host memory")


class DockerMemoryController:
    def __init__(self, root: Path, docker: str, log_path: Path):
        self.root = root
        self.docker = docker
        self.log_path = log_path
        self.stop = False
        self.idle_since: float | None = None
        self.last_failure_log = 0.0

    def log(self, message: str) -> None:
        self.log_path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        line = f"{time.strftime('%Y-%m-%dT%H:%M:%S%z')} {message[:800]}\n"
        fd = os.open(self.log_path, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
        os.chmod(self.log_path, 0o600)
        with os.fdopen(fd, "a", encoding="utf-8") as stream:
            stream.write(line)

    def command(self, args: list[str], timeout: int = 10) -> str:
        result = subprocess.run([self.docker, *args], cwd=self.root, check=True,
                                capture_output=True, text=True, timeout=timeout)
        return result.stdout.strip()

    def container_id(self) -> str:
        rows = [row.strip() for row in self.command(
            ["compose", "ps", "--status", "running", "--quiet", "aide"]
        ).splitlines() if row.strip()]
        if len(rows) != 1 or not re.fullmatch(r"[0-9a-fA-F]{12,64}", rows[0]):
            raise NoRunningAide("the owned Compose project did not identify exactly one running Aide container")
        return rows[0]

    def inspect(self, container_id: str) -> tuple[int, int]:
        value = self.command(["inspect", "--format", "{{.Config.Labels}}|{{.HostConfig.Memory}}|{{.HostConfig.MemorySwap}}", container_id])
        labels, memory, swap = value.rsplit("|", 2)
        if '"com.docker.compose.service":"aide"' not in labels and "com.docker.compose.service:aide" not in labels:
            raise RuntimeError("refusing to resize a container that is not labeled as the Aide service")
        current, swap_limit = int(memory), int(swap)
        if current <= 0:
            raise RuntimeError("the Aide container does not have a finite RAM limit")
        if swap_limit != -1:
            raise RuntimeError("the Aide container swap policy is not unlimited; refusing to rewrite it")
        return current, swap_limit

    def snapshot(self, container_id: str) -> tuple[int, int, int, int]:
        host_total = host_memory_total()
        engine_total = int(self.command(["info", "--format", "{{.MemTotal}}"], timeout=8))
        ceiling = memory_ceiling(host_total, engine_total)
        current, _ = self.inspect(container_id)
        usage = parse_stats_memory(self.command(["stats", "--no-stream", "--format", "{{.MemUsage}}", container_id], timeout=8))
        return current, usage, ceiling, min(MIN_LIMIT, ceiling)

    def reconcile(self) -> None:
        container_id = self.container_id()
        current, usage, ceiling, minimum = self.snapshot(container_id)
        now = time.monotonic()
        if usage < current * SHRINK_BELOW:
            if self.idle_since is None:
                self.idle_since = now
        else:
            self.idle_since = None
        idle = 0.0 if self.idle_since is None else now - self.idle_since
        target = choose_limit(current, usage, ceiling, idle, minimum)
        if target is None:
            if current > ceiling and time.monotonic() - self.last_failure_log >= 30:
                self.log(f"existing limit {current} exceeds ceiling {ceiling}; current usage {usage} leaves insufficient safe headroom to lower it")
                self.last_failure_log = time.monotonic()
            return
        if target > ceiling or target <= usage:
            raise RuntimeError("computed memory target violates the hard ceiling or current use")
        # Docker requires memory-swap to be sent alongside memory when resizing
        # a container whose existing swap limit is unlimited (-1).
        self.command(["update", "--memory", str(target), "--memory-swap", "-1", container_id], timeout=15)
        self.log(f"container={container_id[:12]} usage={usage} limit={current}->{target} ceiling={ceiling} idle={int(idle)}s")
        if target < current:
            self.idle_since = None

    def run(self) -> None:
        missing_since: float | None = None
        while not self.stop:
            try:
                self.reconcile()
                missing_since = None
            except NoRunningAide as error:
                if missing_since is None:
                    missing_since = time.monotonic()
                elif time.monotonic() - missing_since >= NO_CONTAINER_EXIT_SECONDS:
                    self.log("Aide container stayed stopped; memory controller exited")
                    return
                if time.monotonic() - self.last_failure_log >= 30:
                    self.log(f"Aide container is not running; retaining current limit: {error}")
                    self.last_failure_log = time.monotonic()
            except subprocess.CalledProcessError as error:
                detail = (error.stderr or error.stdout or str(error)).strip().replace("\n", " ")
                if time.monotonic() - self.last_failure_log >= 30:
                    self.log(f"Docker query/update failed; retaining current limit: {detail}")
                    self.last_failure_log = time.monotonic()
            except Exception as error:  # Keep the host service available through temporary Docker/API errors.
                if time.monotonic() - self.last_failure_log >= 30:
                    self.log(f"memory check failed; retaining current limit: {error}")
                    self.last_failure_log = time.monotonic()
            time.sleep(POLL_SECONDS)


class NoRunningAide(RuntimeError):
    """The owned Compose project currently has no running Aide service."""


def state_paths(root: Path) -> tuple[Path, Path, Path]:
    state = root / ".aide-data" / "storage" / "data" / "host-components" / "memory-budget"
    return state, state / "controller.pid", state / "controller.lock"


def process_matches(pid: int, script: Path, root: Path) -> bool:
    try:
        if sys.platform.startswith("linux"):
            command = Path(f"/proc/{pid}/cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace")
        else:
            result = subprocess.run(["ps", "-p", str(pid), "-o", "args="], capture_output=True,
                                    text=True, timeout=3, check=False)
            command = result.stdout.strip()
        return process_command_matches(command, script, root)
    except (OSError, subprocess.SubprocessError):
        return False


def process_command_matches(command: str, script: Path, root: Path) -> bool:
    """Match the controller's exact script/root pair, including paths with spaces."""
    script_text = str(script)
    root_text = str(root)
    return script_text in command and f"{script_text} run --root {root_text}" in command


def read_pid(path: Path) -> int | None:
    try:
        value = int(path.read_text().strip())
        return value if value > 1 else None
    except (OSError, ValueError):
        return None


def start(root: Path, docker: str) -> int:
    root = root.resolve(strict=True)
    state, pid_path, lock_path = state_paths(root)
    state.mkdir(parents=True, exist_ok=True, mode=0o700)
    os.chmod(state, 0o700)
    script = Path(__file__).resolve()
    with lock_path.open("a+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        pid = read_pid(pid_path)
        if pid and process_matches(pid, script, root):
            print("Aide memory controller already running")
            return 0
        pid_path.unlink(missing_ok=True)
        log_path = state / "controller.log"
        log = os.open(log_path, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o600)
        command = [sys.executable, str(script), "run", "--root", str(root), "--docker", docker]
        env_keys = (
            "PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY",
            "DOCKER_CERT_PATH", "DOCKER_CONFIG", "COMPOSE_FILE", "COMPOSE_PROJECT_NAME",
            "COMPOSE_PROFILES", "AIDE_IMAGE", "AIDE_MEMORY_LIMIT", "AIDE_PORT",
            "AIDE_WORKSPACE", "AIDE_CONTEXT", "AIDE_LOCAL_ROOT", "AIDE_RUN_UID",
            "AIDE_RUN_GID", "AIDE_INSTALLATION_KIND", "AIDE_ASSISTANT_ENGINE",
            "AIDE_GOMEMLIMIT",
        )
        env = {key: os.environ[key] for key in env_keys if key in os.environ}
        child = subprocess.Popen(command, cwd=root, stdin=subprocess.DEVNULL, stdout=log,
                                 stderr=log, start_new_session=True, close_fds=True, env=env)
        os.close(log)
        temporary = state / f"controller.pid.{os.getpid()}.tmp"
        temporary.write_text(f"{child.pid}\n")
        os.chmod(temporary, 0o600)
        os.replace(temporary, pid_path)
    print("Aide memory controller started")
    return 0


def stop(root: Path) -> int:
    root = root.resolve(strict=True)
    _, pid_path, lock_path = state_paths(root)
    lock_path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    script = Path(__file__).resolve()
    with lock_path.open("a+") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        pid = read_pid(pid_path)
        if not pid or not process_matches(pid, script, root):
            pid_path.unlink(missing_ok=True)
            print("Aide memory controller is not running")
            return 0
        os.kill(pid, signal.SIGTERM)
        deadline = time.monotonic() + 8
        while time.monotonic() < deadline and process_matches(pid, script, root):
            time.sleep(0.1)
        if process_matches(pid, script, root):
            print("Aide memory controller did not stop; leaving its PID record intact", file=sys.stderr)
            return 1
        pid_path.unlink(missing_ok=True)
    print("Aide memory controller stopped")
    return 0


def run(root: Path, docker: str) -> int:
    root = root.resolve(strict=True)
    state, pid_path, _ = state_paths(root)
    controller = DockerMemoryController(root, docker, state / "controller.log")
    signal.signal(signal.SIGTERM, lambda *_: setattr(controller, "stop", True))
    signal.signal(signal.SIGINT, lambda *_: setattr(controller, "stop", True))
    controller.log("memory controller active; Docker socket remains on the host")
    try:
        controller.run()
    finally:
        if read_pid(pid_path) == os.getpid():
            pid_path.unlink(missing_ok=True)
    return 0


def print_initial_limit(root: Path, docker: str) -> int:
    root = root.resolve(strict=True)
    engine_total = int(subprocess.run(
        [docker, "info", "--format", "{{.MemTotal}}"], cwd=root, check=True,
        capture_output=True, text=True, timeout=8
    ).stdout.strip())
    print(initial_limit(host_memory_total(), engine_total) // MIB)
    return 0


def main() -> int:
    parser = argparse.ArgumentParser()
    subparsers = parser.add_subparsers(dest="mode", required=True)
    for mode in ("start", "stop", "run", "initial"):
        command = subparsers.add_parser(mode)
        command.add_argument("--root", type=Path, required=True)
        if mode != "stop":
            command.add_argument("--docker", required=True)
    args = parser.parse_args()
    if args.mode == "start":
        return start(args.root, args.docker)
    if args.mode == "stop":
        return stop(args.root)
    if args.mode == "initial":
        return print_initial_limit(args.root, args.docker)
    return run(args.root, args.docker)


if __name__ == "__main__":
    raise SystemExit(main())
