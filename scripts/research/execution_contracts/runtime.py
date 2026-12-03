"""Single-owner deterministic runtime with a durable caller-side action ledger.

Sink receipts remain distinct from this ledger. An interrupted dispatch is
unknown until the sink supplies a matching durable receipt; it is not retried.
"""
import json
import sqlite3
import uuid
import fcntl
from .contracts import Contract, Receipt, Rejected, Uncertain, canonical
from .graph import EvidenceGraph


class Runtime:
    def __init__(self, db_path):
        # This prototype supports one active caller per ledger (POSIX).
        # Do not reinterpret another live caller's dispatch as crash recovery.
        self._lock = open(str(db_path) + ".lock", "a+b")
        try:
            fcntl.flock(self._lock.fileno(), fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError:
            self._lock.close()
            raise Rejected("runtime_already_open")
        self.db = sqlite3.connect(str(db_path), timeout=30)
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.execute("PRAGMA synchronous=FULL")
        self.db.execute("CREATE TABLE IF NOT EXISTS actions (id TEXT PRIMARY KEY, digest TEXT NOT NULL, contract TEXT NOT NULL, state TEXT NOT NULL, receipt TEXT, reason TEXT)")
        # A caller restart cannot infer whether a dispatched request committed.
        with self.db:
            self.db.execute("UPDATE actions SET state='unknown', reason='caller_restart' WHERE state='dispatched'")
        self.graph = EvidenceGraph(self.db)

    def close(self):
        self.db.close()
        self._lock.close()

    def capture(self, adapter, key, kind="value"):
        # Double observation avoids labeling a separately read value with an
        # older version. Versions/identity are supplied by the trusted adapter.
        before = adapter.observe(key, kind=kind)
        output = adapter.read(key) if kind == "value" else before.digest
        after = adapter.observe(key, kind=kind)
        if before != after:
            raise Rejected("observation_race")
        return self.graph.add("observation", (), (before,), output)

    def derive(self, input_ids, output, kind="summary"):
        return self.graph.derive(input_ids, output, kind)

    def refresh(self, adapter):
        return self.graph.refresh(adapter)

    def prepare(self, adapter, target, payload, input_ids, action_id=None):
        observations = list(self.graph.observations(tuple(input_ids)))
        current = adapter.observe(target)
        previous = [o for o in observations if (o.adapter_id, o.kind, o.key) == (adapter.adapter_id, "value", target)]
        if previous and previous[0] != current:
            raise Rejected("conflicting_evidence")
        if not previous:
            observations.append(current)
        contract = Contract(action_id or uuid.uuid4().hex, adapter.adapter_id, target, payload,
                            tuple(sorted(observations, key=lambda o: (o.adapter_id, o.kind, o.key))),
                            adapter.authority_epoch, adapter.tool_version)
        contract.validate()
        self._unresolved_equivalent(contract)
        existing = self.db.execute("SELECT digest FROM actions WHERE id=?", (contract.action_id,)).fetchone()
        if existing:
            if existing[0] != contract.fingerprint:
                raise Rejected("action_identity_conflict")
            return contract
        with self.db:
            self.db.execute("INSERT INTO actions VALUES (?,?,?,'prepared',NULL,NULL)",
                            (contract.action_id, contract.fingerprint, canonical(contract.to_dict())))
        return contract

    def _unresolved_equivalent(self, contract):
        # A new occurrence ID is not a way around an unresolved dispatch. This
        # is bounded exact-operation matching, not general semantic equivalence.
        for action_id, raw in self.db.execute(
                "SELECT id,contract FROM actions WHERE state IN ('unknown','dispatched')"):
            if action_id == contract.action_id:
                continue
            old = Contract.from_dict(json.loads(raw))
            if (old.adapter_id, old.target, old.payload) == (
                    contract.adapter_id, contract.target, contract.payload):
                raise Uncertain("equivalent_operation_unresolved")

    def _row(self, contract):
        contract.validate()
        row = self.db.execute("SELECT digest,state,receipt FROM actions WHERE id=?", (contract.action_id,)).fetchone()
        if row is None:
            raise Rejected("unregistered_action")
        if row[0] != contract.fingerprint:
            raise Rejected("action_identity_conflict")
        return row

    def state(self, action_id):
        row = self.db.execute("SELECT state FROM actions WHERE id=?", (action_id,)).fetchone()
        return row[0] if row else None

    def contract(self, action_id):
        row = self.db.execute("SELECT contract FROM actions WHERE id=?", (action_id,)).fetchone()
        if row is None:
            raise Rejected("unregistered_action")
        return Contract.from_dict(json.loads(row[0]))

    def _state(self, contract, state, reason=None, receipt=None):
        with self.db:
            self.db.execute("UPDATE actions SET state=?,reason=?,receipt=? WHERE id=? AND digest=?",
                            (state, reason, canonical(receipt.to_dict()) if receipt else None,
                             contract.action_id, contract.fingerprint))

    def approve(self, adapter, contract):
        row = self._row(contract)
        if row[1] != "prepared":
            raise Rejected("invalid_approval_state")
        if adapter.adapter_id != contract.adapter_id:
            raise Rejected("adapter_mismatch")
        adapter.approve(contract)
        self._state(contract, "approved")

    def execute(self, adapter, contract, hook=None):
        row = self._row(contract)
        if adapter.adapter_id != contract.adapter_id:
            raise Rejected("adapter_mismatch")
        if row[1] == "verified":
            receipt = Receipt.from_dict(json.loads(row[2]))
            receipt.verify(contract)
            return receipt
        if row[1] in ("dispatched", "unknown"):
            raise Uncertain("unresolved_action_cannot_retry")
        if row[1] != "approved":
            raise Rejected("action_not_approved")
        self._unresolved_equivalent(contract)
        try:
            adapter.preflight(contract)
        except Rejected as exc:
            self._state(contract, "rejected", exc.code)
            raise
        if hook:
            hook("after_preflight")
            hook("before_dispatch")
        with self.db:
            changed = self.db.execute("UPDATE actions SET state='dispatched' WHERE id=? AND digest=? AND state='approved'",
                                      (contract.action_id, contract.fingerprint)).rowcount
        if changed != 1:
            raise Uncertain("action_already_claimed")
        try:
            receipt = adapter.commit(contract)
        except Rejected as exc:
            self._state(contract, "rejected", exc.code)
            raise
        except Exception as exc:
            self._state(contract, "unknown", type(exc).__name__)
            raise Uncertain("dispatch_outcome_unknown") from exc
        # An injected BaseException leaves dispatched durable, like an abrupt
        # caller exit. A real os._exit subprocess test exercises this too.
        if hook:
            try:
                hook("after_effect")
            except Exception as exc:
                self._state(contract, "unknown", "post_effect_exception")
                raise Uncertain("post_effect_exception") from exc
        try:
            receipt.verify(contract)
        except Exception:
            self._state(contract, "unknown", "receipt_mismatch")
            raise
        self._state(contract, "verified", receipt=receipt)
        return receipt

    def reconcile(self, adapter, contract):
        row = self._row(contract)
        if adapter.adapter_id != contract.adapter_id:
            raise Rejected("adapter_mismatch")
        if row[1] == "verified":
            receipt = Receipt.from_dict(json.loads(row[2]))
            receipt.verify(contract)
            return receipt
        if row[1] not in ("unknown", "dispatched"):
            return None
        self._state(contract, "unknown", "reconciliation_pending")
        try:
            receipt = adapter.query(contract.action_id, contract.fingerprint)
        except Exception:
            return None
        if receipt is None:
            return None
        receipt.verify(contract)
        self._state(contract, "verified", receipt=receipt)
        return receipt
