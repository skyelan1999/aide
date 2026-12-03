"""Persisted conservative provenance for explicitly supplied input nodes.

This prototype captures deterministic inputs, not hidden model/provider state.
No semantic dependency pruning is performed: summaries inherit every parent.
"""
import json
import uuid
from .contracts import Observation, Rejected, canonical


class EvidenceGraph:
    def __init__(self, db):
        self.db = db
        db.execute("CREATE TABLE IF NOT EXISTS evidence (id TEXT PRIMARY KEY, kind TEXT NOT NULL, parents TEXT NOT NULL, observations TEXT NOT NULL, output TEXT NOT NULL, valid INTEGER NOT NULL)")
        db.commit()

    def _get(self, node_id):
        row = self.db.execute("SELECT kind, parents, observations, output, valid FROM evidence WHERE id=?", (node_id,)).fetchone()
        if row is None:
            raise Rejected("missing_evidence")
        return {"kind": row[0], "parents": json.loads(row[1]),
                "observations": [Observation.from_dict(x) for x in json.loads(row[2])],
                "output": json.loads(row[3]), "valid": bool(row[4])}

    def observations(self, ids):
        found = {}
        for node_id in ids:
            node = self._get(node_id)
            if not node["valid"]:
                raise Rejected("stale_evidence")
            for observation in node["observations"]:
                key = (observation.adapter_id, observation.kind, observation.key)
                if key in found and found[key] != observation:
                    raise Rejected("conflicting_evidence")
                found[key] = observation
        return tuple(found[k] for k in sorted(found))

    def add(self, kind, parents, observations, output):
        node_id = uuid.uuid4().hex
        from dataclasses import asdict
        with self.db:
            self.db.execute("INSERT INTO evidence VALUES (?,?,?,?,?,1)",
                            (node_id, kind, canonical(list(parents)),
                             canonical([asdict(o) for o in observations]), canonical(output)))
        return node_id

    def derive(self, ids, output, kind="summary"):
        ids = tuple(ids)
        if not ids:
            raise Rejected("missing_evidence")
        return self.add(kind, ids, self.observations(ids), output)

    def refresh(self, adapter):
        invalidated = []
        # Flattened inherited observations implement transitive invalidation.
        for (node_id,) in self.db.execute("SELECT id FROM evidence WHERE valid=1").fetchall():
            node = self._get(node_id)
            for old in node["observations"]:
                if old.adapter_id != adapter.adapter_id:
                    continue
                try:
                    current = adapter.observe(old.key, kind=old.kind)
                except Exception:
                    current = None
                if current != old:
                    invalidated.append(node_id)
                    break
        with self.db:
            self.db.executemany("UPDATE evidence SET valid=0 WHERE id=?", [(n,) for n in invalidated])
        return invalidated
