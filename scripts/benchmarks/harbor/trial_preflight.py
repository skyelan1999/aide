"""Offline, declaration-only Harbor preflight. No task execution or grading."""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
from importlib.metadata import version
import json
from pathlib import Path
import subprocess
import tomllib
from types import SimpleNamespace

from harbor.agents.installed.claude_code import ClaudeCode
from harbor.models.task.config import TaskConfig
from harbor.models.task.verifier_mode import resolve_task_verifier_mode
from harbor.models.trial.config import AgentConfig, EnvironmentConfig, VerifierConfig
from harbor.trial.network_policy import resolve_trial_network_plan
from harbor.trial.trial import Trial

from aide_terminal_bench import TerminalBenchAideAgent, _aide_network_access, valid_skills_root
from trial_mcp import TrialMCP


def docker_capacity():
    # No docker run/pull, credentials, system logs or environment dump.
    fmt = ("{{.OSType}} {{.Architecture}} {{.NCPU}} {{.MemTotal}} "
           "{{range $k,$v := .Runtimes}}{{$k}},{{end}} {{json .DiscoveredDevices}}")
    line = subprocess.run(["docker", "info", "--format", fmt], check=True, timeout=10,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True).stdout
    os_type, arch, cpu, memory, runtimes, devices = line.strip().split(maxsplit=5)
    return {"os": os_type, "arch": arch, "cpus": int(cpu), "memory_bytes": int(memory),
            "nvidia_exposure": "nvidia" in (runtimes + devices).lower()}


def capability(agent, env):
    # Reuse the installed Harbor pre-start check without constructing a trial.
    if any(s.headers for s in env.mcp_servers):
        return False  # Do not resolve environment secrets in an offline check.
    stub = SimpleNamespace(
        agent=SimpleNamespace(name=agent.name, capabilities=agent.capabilities, mcp_servers=env.mcp_servers),
        config=SimpleNamespace(agent=SimpleNamespace(name=agent.name(), skills=[], mcp_servers=[])),
        agent_environment=SimpleNamespace(os=env.os), _effective_skills_dir=env.skills_dir, user_agent=None,
    )
    try:
        Trial._validate_agent_capabilities(stub)
    except (RuntimeError, ValueError):
        return False
    return True


def inspect_task(config):
    env = config.environment
    plan = resolve_trial_network_plan(
        config, AgentConfig(name=TerminalBenchAideAgent.name(), import_path="aide_terminal_bench:TerminalBenchAideAgent"),
        EnvironmentConfig(), VerifierConfig(), None, verifier_mode=resolve_task_verifier_mode(config))
    runtime = SimpleNamespace(task_env_config=env, network_policy=plan.agent_phase)
    network = _aide_network_access(runtime)
    aide_ok = capability(TerminalBenchAideAgent, env)
    try:
        binding = TrialMCP(runtime, env.mcp_servers)
        if binding.names and network != "enabled":
            aide_ok = False
    except ValueError:
        aide_ok = False
    if env.skills_dir and not valid_skills_root(env.skills_dir):
        aide_ok = False
    return aide_ok, capability(ClaudeCode, env), plan.agent_phase.network_mode.value, network


def inventory(root, capacity=None):
    files = sorted(root.glob("*/task.toml"))
    if not files:
        raise ValueError("No task.toml declarations")
    digest = hashlib.sha256()
    failures = {"aide": [], "claude_code": []}
    modes, mcp, gpu, limits = Counter(), [], [], Counter()
    skills = 0
    for f in files:
        if f.is_symlink() or f.parent.is_symlink() or not f.is_file() or f.stat().st_size > 1 << 20:
            raise ValueError("Expected a bounded, regular task declaration")
        raw = f.read_bytes()
        name = f.parent.name
        digest.update(name.encode() + b"\0" + hashlib.sha256(raw).digest())
        task = TaskConfig.model_validate(tomllib.loads(raw.decode()))
        env = task.environment
        aide_ok, claude_ok, mode, network = inspect_task(task)
        if not aide_ok:
            failures["aide"].append(name)
        if not claude_ok:
            failures["claude_code"].append(name)
        modes[mode] += 1
        skills += int(bool(env.skills_dir))
        if env.mcp_servers:
            mcp.append({"task": name, "services": [s.name for s in env.mcp_servers],
                        "agent_phase": mode, "networkAccess": network, "aide_declaration_ok": aide_ok})
        phases = [env, task.verifier.environment or env]
        if any(x.gpus for x in phases):
            gpu.append({"task": name, "gpu_types": sorted({v for x in phases for v in x.gpu_types or []})})
        if capacity:
            cpu_gap = any(x.cpus > capacity["cpus"] for x in phases)
            ram_gap = any((x.memory_mb or 0) * 1024**2 > capacity["memory_bytes"] for x in phases)
            limits["cpu_above_capacity"] += cpu_gap
            limits["memory_above_capacity"] += ram_gap
            limits["no_gpu_within_cpu_memory"] += not (cpu_gap or ram_gap or any(x.gpus for x in phases))
    return {"scope": "task.toml declarations only; no images, services, model requests or verifier executed",
            "harbor": version("harbor"), "tasks": len(files), "manifest_sha256": digest.hexdigest(),
            "declaration_failures": failures, "network_modes": dict(modes), "skills": skills, "mcp": mcp, "gpu": gpu,
            "docker": capacity, "resource_screen": dict(limits) if capacity else None}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="Local directory containing */task.toml")
    parser.add_argument("--docker", action="store_true", help="Also read Docker info, without starting any container")
    parser.add_argument("--expect-count", type=int)
    args = parser.parse_args()
    try:
        report = inventory(args.root, docker_capacity() if args.docker else None)
    except (ValueError, OSError, subprocess.SubprocessError) as exc:
        parser.error(f"Preflight failed ({type(exc).__name__}). Check declarations and optional Docker access.")
    print(json.dumps(report, indent=2, ensure_ascii=False))
    return int(any(report["declaration_failures"].values())
               or (args.expect_count is not None and report["tasks"] != args.expect_count))


if __name__ == "__main__":
    raise SystemExit(main())
