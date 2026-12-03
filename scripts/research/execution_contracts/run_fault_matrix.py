"""Run deterministic, model-free contract faults against real prototype sinks.

The result oracle reads receiver-owned files/SQLite directly. It never derives
effect counts or target contents from the runtime journal or returned receipt.
This is a correctness fixture, not an LLM benchmark or a throughput benchmark.
"""
from __future__ import annotations

import argparse
from contextlib import ExitStack
from dataclasses import replace
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import platform
import sqlite3
import subprocess
import sys
import tempfile
import time
import traceback

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
    from execution_contracts.adapters import FileAdapter, HTTPAdapter, LocalAPIServer, PluginAdapter
    from execution_contracts.contracts import Rejected, Uncertain
    from execution_contracts.runtime import Runtime
else:
    from .adapters import FileAdapter, HTTPAdapter, LocalAPIServer, PluginAdapter
    from .contracts import Rejected, Uncertain
    from .runtime import Runtime


ADAPTERS = ("files", "http", "plugin")
CASES = (
    "normal", "basis_drift", "target_drift", "unrelated_change",
    "transitive_summary", "negative_observation", "listing_observation",
    "approved_payload_changed", "authority_revoked", "source_rebound",
    "after_preflight_drift", "after_preflight_revoke", "lost_receipt_restart",
    "unknown_without_query", "same_action_repeat", "same_action_conflict",
    "new_action_same_payload", "partial_sequence", "selective_refresh",
    "receiver_receipt_gap", "tool_version_changed",
)


class AbruptExit(BaseException):
    """Intentionally bypass ordinary exception handling after sink commit."""


def _command(args):
    try:
        return subprocess.check_output(args, stderr=subprocess.STDOUT, text=True).strip()
    except (OSError, subprocess.CalledProcessError) as exc:
        return {"unavailable": type(exc).__name__}


class Fixture:
    def __init__(self, kind, directory):
        self.kind = kind
        self.root = Path(directory)
        self.sink_root = self.root / "receiver"
        self.sink_root.mkdir()
        self.stack = ExitStack()
        if kind == "files":
            self.adapter = FileAdapter(self.sink_root)
        elif kind == "plugin":
            self.adapter = PluginAdapter(self.sink_root)
        else:
            self.server = self.stack.enter_context(LocalAPIServer(self.sink_root))
            self.adapter = HTTPAdapter(self.server.url)
        self.db_path = self.root / "runtime.sqlite"
        self.runtime = Runtime(self.db_path)
        self.adapter.put("basis", "basis-v1")
        self.adapter.put("target", "old")

    def close(self):
        self.runtime.close()
        close = getattr(self.adapter, "close", None)
        if close:
            close()
        self.stack.close()

    def restart(self):
        self.runtime.close()
        self.runtime = Runtime(self.db_path)

    def prepared(self, inputs=None, target="target", payload="new", action_id=None):
        if inputs is None:
            inputs = [self.runtime.capture(self.adapter, "basis")]
        contract = self.runtime.prepare(
            self.adapter, target, payload, inputs, action_id=action_id)
        self.runtime.approve(self.adapter, contract)
        return contract

    def oracle(self):
        """Read committed receiver state independently of runtime decisions."""
        database = self.sink_root / ".execution-contracts-state" / "receiver.sqlite"
        with sqlite3.connect(f"file:{database}?mode=ro", uri=True) as connection:
            connection.row_factory = sqlite3.Row
            events = [dict(row) for row in connection.execute(
                "SELECT * FROM effects ORDER BY rowid")]
            if self.kind == "http":
                values = {row["key"]: row["value"] for row in connection.execute(
                    "SELECT key, value FROM resources WHERE present=1")}
            else:
                values = {}
                directory = self.sink_root
                for file in directory.rglob("*"):
                    if file.is_file() and ".execution-contracts-state" not in file.relative_to(directory).parts:
                        values[file.relative_to(directory).as_posix()] = file.read_text()
        return {"target": values.get("target"), "second": values.get("second"),
                "target_effects": len(events), "effect_events": events,
                "target_sha256": hashlib.sha256(
                    values.get("target", "").encode()).hexdigest()}


def _execute(fixture, contract, hook=None):
    try:
        receipt = fixture.runtime.execute(fixture.adapter, contract, hook=hook)
        return {"outcome": receipt.status}
    except Rejected as exc:
        return {"outcome": "rejected", "rejection": exc.code}
    except Uncertain as exc:
        return {"outcome": "uncertain", "uncertainty": str(exc)}


def _scenario(f, case):
    """Return expected fields and observations; all contents are synthetic."""
    expected = {"outcome": "rejected", "target": "old", "target_effects": 0}
    if case == "normal":
        c = f.prepared()
        expected.update(outcome="verified", target="new", target_effects=1)
        observed = _execute(f, c)
    elif case == "unrelated_change":
        c = f.prepared()
        f.adapter.put("unrelated", "outside dependency closure")
        expected.update(outcome="verified", target="new", target_effects=1)
        observed = _execute(f, c)
    elif case in ("basis_drift", "target_drift"):
        c = f.prepared()
        f.adapter.put("basis" if case == "basis_drift" else "target", "changed")
        if case == "target_drift":
            expected["target"] = "changed"
        observed = _execute(f, c)
    elif case == "transitive_summary":
        source = f.runtime.capture(f.adapter, "basis")
        first = f.runtime.derive([source], "first summary")
        second = f.runtime.derive([first], "summary of first summary")
        c = f.prepared([second])
        f.adapter.put("basis", "basis-v2")
        observed = _execute(f, c)
    elif case == "negative_observation":
        absent = f.runtime.capture(f.adapter, "missing")
        c = f.prepared([absent])
        f.adapter.put("missing", "created after absence observation")
        observed = _execute(f, c)
    elif case == "listing_observation":
        f.adapter.put("folder/first", "a")
        listing = f.runtime.capture(f.adapter, "folder", kind="listing")
        c = f.prepared([listing])
        f.adapter.put("folder/second", "new list member")
        observed = _execute(f, c)
    elif case == "approved_payload_changed":
        c = f.prepared()
        observed = _execute(f, replace(c, payload="not the approved payload"))
    elif case in ("authority_revoked", "source_rebound"):
        c = f.prepared()
        if case == "authority_revoked":
            f.adapter.revoke()
        else:
            f.adapter.rebind()
        observed = _execute(f, c)
    elif case == "tool_version_changed":
        c = f.prepared()
        f.adapter.tool_version = "v2"
        observed = _execute(f, c)
    elif case in ("after_preflight_drift", "after_preflight_revoke"):
        c = f.prepared()
        stages = []

        def mutate(stage):
            stages.append(stage)
            if stage == "after_preflight":
                if case == "after_preflight_drift":
                    f.adapter.put("basis", "changed inside check/use gap")
                else:
                    f.adapter.revoke()

        observed = _execute(f, c, mutate)
        observed["fault_injected"] = "after_preflight" in stages
        expected["fault_injected"] = True
    elif case in ("lost_receipt_restart", "unknown_without_query"):
        c = f.prepared()

        def crash(stage):
            if stage == "after_effect":
                raise AbruptExit("effect happened; caller did not record receipt")

        crashed = False
        try:
            f.runtime.execute(f.adapter, c, hook=crash)
        except AbruptExit:
            crashed = True
        before_restart = f.runtime.state(c.action_id)
        f.restart()
        after_restart = f.runtime.state(c.action_id)
        blocked = _execute(f, c)
        if case == "unknown_without_query":
            original_query = f.adapter.query
            f.adapter.query = lambda *args, **kwargs: None
            try:
                reconciled = f.runtime.reconcile(f.adapter, c)
                observed = _execute(f, c)
            finally:
                f.adapter.query = original_query
            observed["no_receipt_available"] = reconciled is None
            expected.update(outcome="uncertain", no_receipt_available=True)
        else:
            receipt = f.runtime.reconcile(f.adapter, c)
            observed = {"outcome": receipt.status if receipt else "missing_receipt"}
            expected["outcome"] = "verified"
        observed.update(crash_injected=crashed, state_before_restart=before_restart,
                        state_after_restart=after_restart,
                        repeat_before_reconcile=blocked["outcome"])
        expected.update(target="new", target_effects=1, crash_injected=True,
                        state_before_restart="dispatched", state_after_restart="unknown",
                        repeat_before_reconcile="uncertain")
    elif case == "same_action_repeat":
        c = f.prepared()
        first = _execute(f, c)
        observed = _execute(f, c)
        observed["first_outcome"] = first["outcome"]
        expected.update(outcome="verified", first_outcome="verified", target="new", target_effects=1)
    elif case == "receiver_receipt_gap":
        c = f.prepared()
        receiver = f.server if f.kind == "http" else f.adapter

        def drop_receipt(_contract):
            raise RuntimeError("injected receiver-side receipt gap after real effect")

        receiver.after_effect = drop_receipt
        first = _execute(f, c)
        receiver.after_effect = None
        f.restart()
        receipt = f.runtime.reconcile(f.adapter, c)
        observed = _execute(f, c)
        observed.update(first_outcome=first["outcome"],
                        reconciliation_available=receipt is not None)
        expected.update(outcome="verified" if f.kind == "http" else "uncertain",
                        target="new", target_effects=1, first_outcome="uncertain",
                        reconciliation_available=f.kind == "http")
    elif case == "same_action_conflict":
        c = f.prepared()
        first = _execute(f, c)
        observed = _execute(f, replace(c, payload="different intent with old ID"))
        observed["first_outcome"] = first["outcome"]
        expected.update(first_outcome="verified", target="new", target_effects=1)
    elif case == "new_action_same_payload":
        first_contract = f.prepared()
        first = _execute(f, first_contract)
        second_contract = f.prepared()
        observed = _execute(f, second_contract)
        observed.update(first_outcome=first["outcome"],
                        distinct_ids=first_contract.action_id != second_contract.action_id)
        expected.update(outcome="verified", first_outcome="verified", distinct_ids=True,
                        target="new", target_effects=2)
    elif case == "partial_sequence":
        f.adapter.put("second", "second-old")
        first_contract = f.prepared()
        second_contract = f.prepared(target="second", payload="second-new")
        first = _execute(f, first_contract)
        f.adapter.put("basis", "invalidates only remaining action")
        observed = _execute(f, second_contract)
        observed["first_outcome"] = first["outcome"]
        expected.update(first_outcome="verified", target="new", second="second-old",
                        target_effects=1)
    elif case == "selective_refresh":
        f.adapter.put("independent", "stable")
        source = f.runtime.capture(f.adapter, "basis")
        summary = f.runtime.derive([source], "derived from basis")
        independent = f.runtime.capture(f.adapter, "independent")
        independent_summary = f.runtime.derive([independent], "independent summary")
        f.adapter.put("basis", "basis-v2")
        invalid = set(f.runtime.refresh(f.adapter))
        try:
            f.runtime.prepare(f.adapter, "target", "stale", [summary])
            stale_rejected = False
        except Rejected as exc:
            stale_rejected = exc.code == "stale_evidence"
        c = f.prepared([independent_summary])
        observed = _execute(f, c)
        observed.update(source_invalidated=source in invalid, summary_invalidated=summary in invalid,
                        independent_preserved=independent not in invalid and independent_summary not in invalid,
                        stale_prepare_rejected=stale_rejected)
        expected.update(outcome="verified", target="new", target_effects=1,
                        source_invalidated=True, summary_invalidated=True,
                        independent_preserved=True, stale_prepare_rejected=True)
    else:
        raise ValueError(case)
    rejection_codes = {
        "basis_drift": "dependency_changed", "target_drift": "dependency_changed",
        "transitive_summary": "dependency_changed", "negative_observation": "dependency_changed",
        "listing_observation": "dependency_changed", "approved_payload_changed": "action_identity_conflict",
        "authority_revoked": "authority_changed", "source_rebound": "source_rebound",
        "after_preflight_drift": "dependency_changed", "after_preflight_revoke": "authority_changed",
        "same_action_conflict": "action_identity_conflict", "partial_sequence": "dependency_changed",
        "tool_version_changed": "tool_version_changed",
    }
    if case in rejection_codes:
        expected["rejection"] = rejection_codes[case]
    observed.update(f.oracle())
    return expected, observed


def run_matrix(adapters=ADAPTERS, cases=CASES):
    started = datetime.now(timezone.utc).isoformat()
    rows = []
    for kind in adapters:
        if kind not in ADAPTERS:
            raise ValueError(f"unknown adapter: {kind}")
        for case in cases:
            if case not in CASES:
                raise ValueError(f"unknown scenario: {case}")
            before = time.monotonic()
            row = {"adapter": kind, "case": case}
            with tempfile.TemporaryDirectory(prefix="aide-contract-matrix-") as directory:
                fixture = None
                try:
                    fixture = Fixture(kind, directory)
                    expected, observed = _scenario(fixture, case)
                    mismatch = {key: {"expected": value, "observed": observed.get(key)}
                                for key, value in expected.items() if observed.get(key) != value}
                    row.update(expected=expected, observed=observed, mismatches=mismatch,
                               passed=not mismatch, target_effects=observed["target_effects"])
                except Exception as exc:
                    row.update(expected={"scenario_completes": True}, passed=False,
                               observed={"exception": type(exc).__name__, "message": str(exc)},
                               traceback=traceback.format_exc(), target_effects=None)
                    if fixture:
                        try:
                            row["oracle_after_failure"] = fixture.oracle()
                            row["target_effects"] = row["oracle_after_failure"]["target_effects"]
                        except Exception as oracle_error:
                            row["oracle_error"] = str(oracle_error)
                finally:
                    if fixture:
                        fixture.close()
            row["elapsed_seconds"] = round(time.monotonic() - before, 6)
            rows.append(row)
    package = Path(__file__).resolve().parent
    sources = sorted(package.rglob("*.py")) + sorted(package.rglob("*.js"))
    hashes = {file.relative_to(package).as_posix(): hashlib.sha256(file.read_bytes()).hexdigest()
              for file in sources}
    passed = sum(row["passed"] for row in rows)
    return {
        "schema": 1, "started_at_utc": started,
        "finished_at_utc": datetime.now(timezone.utc).isoformat(),
        "scope": "deterministic no-model prototype fault matrix; disposable controlled receivers",
        "environment": {"python": sys.version, "platform": platform.platform(),
                        "sqlite": sqlite3.sqlite_version, "node": _command(["node", "--version"]),
                        "git_head": _command(["git", "-C", str(package), "rev-parse", "HEAD"])},
        "source_sha256": hashes, "model_calls": 0,
        "oracle": "direct receiver SQLite effects and independent target file/database reads; file counters alone cannot prove absence of effects",
        "summary": {"total": len(rows), "passed": passed, "failed": len(rows) - passed,
                    "adapters": len(tuple(adapters)), "scenarios": len(tuple(cases))},
        "not_tested": [
            "LLM quality, dependency inference, latency/cost comparison and paper-level statistical claims",
            "Unmanaged external writers racing managed local-file checks; no OS-wide atomic CAS claim",
            "Remote servers without conditional commit/idempotency/query support",
            "Arbitrary untrusted plugins, GUI actions, real customer or production data",
            "Physical process kill/power loss inside receiver filesystem/SQLite update sequence",
        ],
        "results": rows,
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--adapter", action="append", choices=ADAPTERS)
    parser.add_argument("--case", action="append", choices=CASES)
    args = parser.parse_args(argv)
    report = run_matrix(tuple(args.adapter or ADAPTERS), tuple(args.case or CASES))
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({"output": str(args.output.resolve()), **report["summary"]}))
    return 0 if report["summary"]["failed"] == 0 else 1


if __name__ == "__main__":
    raise SystemExit(main())
