"""Managed research sinks, not a production sandbox or cross-resource transaction.

File writes are serialized only among adapters in this Python process. A file
rename and the SQLite receipt cannot commit atomically: pending records remain
unknown after a crash, even if the current bytes match the intended payload.
The HTTP service owns all state and can validate and commit in one transaction.
"""
import contextlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tempfile
import threading
from urllib.parse import urlparse
import uuid

from .contracts import Contract, Observation, Receipt, Rejected, Uncertain, canonical, digest

_LOCKS = {}
_LOCKS_GUARD = threading.Lock()
_STATE = ".execution-contracts-state"


def _lock_for(path):
    with _LOCKS_GUARD:
        return _LOCKS.setdefault(str(path), threading.RLock())


def _key(key, listing=False):
    if not isinstance(key, str) or not key or "\\" in key or "\x00" in key:
        raise Rejected("invalid_key")
    if listing and key == ".":
        return key
    parts = key.split("/")
    if key.startswith("/") or any(p in ("", ".", "..", _STATE) for p in parts):
        raise Rejected("invalid_key")
    return key


class _Store:
    def __init__(self, root, adapter_id, files=False):
        self.root = Path(root).resolve()
        self.root.mkdir(parents=True, exist_ok=True)
        self.state = self.root / _STATE
        self.state.mkdir(exist_ok=True)
        self.db = self.state / "receiver.sqlite"
        self.lock = _lock_for(self.db)
        self.adapter_id = adapter_id
        self.files = files
        self.after_effect = None
        with self.lock, self._tx() as db:
            db.executescript("""
                CREATE TABLE IF NOT EXISTS meta(name TEXT PRIMARY KEY, value TEXT NOT NULL);
                CREATE TABLE IF NOT EXISTS resources(key TEXT PRIMARY KEY, value TEXT,
                    version INTEGER NOT NULL, present INTEGER NOT NULL);
                CREATE TABLE IF NOT EXISTS listing_versions(key TEXT PRIMARY KEY,
                    digest TEXT NOT NULL, version INTEGER NOT NULL);
                CREATE TABLE IF NOT EXISTS grants(action_id TEXT PRIMARY KEY, digest TEXT NOT NULL);
                CREATE TABLE IF NOT EXISTS actions(action_id TEXT PRIMARY KEY, digest TEXT NOT NULL,
                    status TEXT NOT NULL, receipt TEXT);
                CREATE TABLE IF NOT EXISTS effects(id INTEGER PRIMARY KEY AUTOINCREMENT,
                    action_id TEXT NOT NULL, target TEXT NOT NULL, payload_digest TEXT NOT NULL);
            """)
            for name, value in (("adapter_id", adapter_id), ("authority_epoch", "1"),
                                ("source_epoch", "1"), ("tool_version", "v1")):
                db.execute("INSERT OR IGNORE INTO meta VALUES (?,?)", (name, value))
            if self._meta(db, "adapter_id") != adapter_id:
                raise Rejected("adapter_identity_mismatch")

    @contextlib.contextmanager
    def _tx(self):
        db = sqlite3.connect(str(self.db), timeout=10, isolation_level=None)
        db.execute("PRAGMA busy_timeout=10000")
        db.execute("PRAGMA synchronous=FULL")
        try:
            db.execute("BEGIN IMMEDIATE")
            yield db
            if db.in_transaction:
                db.execute("COMMIT")
        except BaseException:
            if db.in_transaction:
                db.execute("ROLLBACK")
            raise
        finally:
            db.close()

    @staticmethod
    def _meta(db, name):
        return db.execute("SELECT value FROM meta WHERE name=?", (name,)).fetchone()[0]

    def metadata(self):
        with self.lock, self._tx() as db:
            return {name: self._meta(db, name) for name in
                    ("adapter_id", "authority_epoch", "source_epoch", "tool_version")}

    @property
    def authority_epoch(self):
        return int(self.metadata()["authority_epoch"])

    @property
    def source_epoch(self):
        return int(self.metadata()["source_epoch"])

    @property
    def tool_version(self):
        return self.metadata()["tool_version"]

    @tool_version.setter
    def tool_version(self, value):
        if not isinstance(value, str) or not value:
            raise Rejected("invalid_tool_version")
        with self.lock, self._tx() as db:
            db.execute("UPDATE meta SET value=? WHERE name='tool_version'", (value,))

    def _path(self, key):
        _key(key)
        p = self.root
        for component in key.split("/"):
            p = p / component
            if p.is_symlink():
                raise Rejected("symlink_unsupported")
        return p

    def _value(self, db, key):
        _key(key)
        row = db.execute("SELECT value,version,present FROM resources WHERE key=?", (key,)).fetchone()
        if self.files:
            p = self._path(key)
            if p.exists() and not p.is_file():
                raise Rejected("not_regular_file")
            value = p.read_bytes().decode("utf-8") if p.exists() else None
            version = row[1] if row else 0
            if row and (row[0] != value or bool(row[2]) != (value is not None)):
                # Detect visible out-of-band changes, but cannot detect external ABA.
                version += 1
            if row is None or version != row[1]:
                db.execute("INSERT OR REPLACE INTO resources VALUES (?,?,?,?)",
                           (key, value, version, int(value is not None)))
            return value, version
        return (row[0] if row and row[2] else None, row[1] if row else 0)

    def _listing(self, db, key):
        _key(key, listing=True)
        prefix = "" if key == "." else key + "/"
        if self.files:
            base = self.root if key == "." else self._path(key)
            if base.exists() and not base.is_dir():
                raise Rejected("not_directory")
            names = []
            if base.exists():
                for directory, dirs, files in os.walk(str(base), followlinks=False):
                    dirs[:] = [d for d in dirs if d != _STATE]
                    for name in dirs + files:
                        if (Path(directory) / name).is_symlink():
                            raise Rejected("symlink_unsupported")
                    names.extend((Path(directory) / f).relative_to(self.root).as_posix()
                                 for f in files)
            names.sort()
        else:
            names = sorted(row[0] for row in db.execute("SELECT key FROM resources WHERE present=1")
                           if row[0].startswith(prefix))
        value = canonical(names)
        current = digest(value)
        row = db.execute("SELECT digest,version FROM listing_versions WHERE key=?", (key,)).fetchone()
        version = 0 if row is None else row[1] + (row[0] != current)
        db.execute("INSERT OR REPLACE INTO listing_versions VALUES (?,?,?)", (key, current, version))
        return value, version

    def _observe(self, db, key, kind="value"):
        if kind not in ("value", "listing"):
            raise Rejected("unsupported_observation_kind")
        value, version = self._listing(db, key) if kind == "listing" else self._value(db, key)
        return Observation(self.adapter_id, int(self._meta(db, "source_epoch")), key,
                           version, digest(value), value is not None, kind)

    def observe(self, key, kind="value"):
        with self.lock, self._tx() as db:
            return self._observe(db, key, kind)

    def read(self, key):
        with self.lock, self._tx() as db:
            return self._value(db, key)[0]

    def _write_file(self, key, value):
        p = self._path(key)
        if value is None:
            if p.exists():
                p.unlink()
            return
        p.parent.mkdir(parents=True, exist_ok=True)
        # Recheck lexical path components, still not a lock against external writers.
        p = self._path(key)
        fd, tmp = tempfile.mkstemp(prefix=".contract-write-", dir=str(p.parent))
        try:
            with os.fdopen(fd, "w", encoding="utf-8", newline="") as f:
                f.write(value)
                f.flush()
                os.fsync(f.fileno())
            os.replace(tmp, str(p))
        finally:
            if os.path.exists(tmp):
                os.unlink(tmp)

    def _set(self, db, key, value):
        _, version = self._value(db, key)
        if self.files:
            self._write_file(key, value)
        db.execute("INSERT OR REPLACE INTO resources VALUES (?,?,?,?)",
                   (key, value, version + 1, int(value is not None)))
        # Refresh observed listings now, so managed delete/recreate ABA is visible.
        for (listing,) in list(db.execute("SELECT key FROM listing_versions")):
            self._listing(db, listing)

    def put(self, key, value):
        if value is not None and not isinstance(value, str):
            raise Rejected("invalid_value")
        with self.lock, self._tx() as db:
            self._set(db, key, value)

    def approve(self, contract):
        contract.validate()
        with self.lock, self._tx() as db:
            self._validate(db, contract, grant=False)
            row = db.execute("SELECT digest FROM grants WHERE action_id=?", (contract.action_id,)).fetchone()
            if row and row[0] != contract.fingerprint:
                raise Rejected("action_id_conflict")
            db.execute("INSERT OR IGNORE INTO grants VALUES (?,?)", (contract.action_id, contract.fingerprint))

    def _validate(self, db, contract, grant=True):
        contract.validate()
        _key(contract.target)
        if contract.adapter_id != self.adapter_id:
            raise Rejected("adapter_identity_mismatch")
        if contract.authority_epoch != int(self._meta(db, "authority_epoch")):
            raise Rejected("authority_changed")
        if contract.tool_version != self._meta(db, "tool_version"):
            raise Rejected("tool_version_changed")
        for observation in contract.observations:
            current = self._observe(db, observation.key, observation.kind)
            if current.source_epoch != observation.source_epoch:
                raise Rejected("source_rebound")
            if current != observation:
                raise Rejected("dependency_changed")
        if grant:
            row = db.execute("SELECT digest FROM grants WHERE action_id=?", (contract.action_id,)).fetchone()
            if not row or row[0] != contract.fingerprint:
                raise Rejected("grant_missing")

    def preflight(self, contract):
        with self.lock, self._tx() as db:
            self._validate(db, contract)
        return True

    def _existing(self, db, action_id, contract_digest):
        row = db.execute("SELECT digest,status,receipt FROM actions WHERE action_id=?", (action_id,)).fetchone()
        if row is None:
            return None
        if row[0] != contract_digest:
            raise Rejected("action_id_conflict")
        if row[1] != "verified":
            raise Uncertain("pending_effect")
        return Receipt.from_dict(json.loads(row[2]))

    def commit(self, contract):
        contract.validate()
        with self.lock:
            with self._tx() as db:
                existing = self._existing(db, contract.action_id, contract.fingerprint)
                if existing:
                    return existing
                self._validate(db, contract)
                receipt = Receipt(contract.action_id, contract.fingerprint, "verified", contract.target,
                                  digest(contract.payload), str(uuid.uuid4()))
                if self.files:
                    # Persist pending BEFORE crossing the filesystem side-effect boundary.
                    db.execute("INSERT INTO actions VALUES (?,?,?,NULL)",
                               (contract.action_id, contract.fingerprint, "pending"))
                else:
                    self._set(db, contract.target, contract.payload)
                    db.execute("INSERT INTO effects(action_id,target,payload_digest) VALUES (?,?,?)",
                               (contract.action_id, contract.target, digest(contract.payload)))
                    db.execute("INSERT INTO actions VALUES (?,?,?,?)",
                               (contract.action_id, contract.fingerprint, "verified", canonical(receipt.to_dict())))
            if not self.files:
                if self.after_effect:
                    try:
                        self.after_effect(contract)
                    except Exception as exc:
                        # Even a hook named Rejected cannot undo the committed effect.
                        raise Uncertain("committed_receipt_unavailable") from exc
                return receipt
            try:
                with self._tx() as db:
                    # The local lock excludes all cooperating FileAdapter writers.
                    self._validate(db, contract)
                    self._set(db, contract.target, contract.payload)
                    db.execute("INSERT INTO effects(action_id,target,payload_digest) VALUES (?,?,?)",
                               (contract.action_id, contract.target, digest(contract.payload)))
                if self.after_effect:
                    self.after_effect(contract)
                with self._tx() as db:
                    if self._value(db, contract.target)[0] != contract.payload:
                        raise Uncertain("postcondition_changed")
                    db.execute("UPDATE actions SET status='verified',receipt=? WHERE action_id=?",
                               (canonical(receipt.to_dict()), contract.action_id))
                return receipt
            except Exception as exc:
                # A pending file action is never retried or inferred successful from bytes.
                raise Uncertain("file_effect_or_receipt_uncertain: " + str(exc)) from exc

    def query(self, action_id, contract_digest):
        with self.lock, self._tx() as db:
            try:
                return self._existing(db, action_id, contract_digest)
            except Uncertain:
                return None

    def revoke(self):
        with self.lock, self._tx() as db:
            db.execute("UPDATE meta SET value=CAST(value AS INTEGER)+1 WHERE name='authority_epoch'")

    def rebind(self):
        with self.lock, self._tx() as db:
            db.execute("UPDATE meta SET value=CAST(value AS INTEGER)+1 WHERE name='source_epoch'")

    def oracle_effect_count(self, action_id=None):
        """Target-side test oracle; never use this to resolve runtime uncertainty.

        API effects are transactional. File counts cover completed write phases;
        an OS crash between rename and this counter remains an explicit boundary.
        """
        with self.lock, self._tx() as db:
            if action_id is None:
                return db.execute("SELECT COUNT(*) FROM effects").fetchone()[0]
            return db.execute("SELECT COUNT(*) FROM effects WHERE action_id=?", (action_id,)).fetchone()[0]

    def close(self):
        pass  # Connections are scoped to each operation.


class FileAdapter(_Store):
    def __init__(self, root, adapter_id="files"):
        super().__init__(root, adapter_id, files=True)


class PluginAdapter(FileAdapter):
    """Trusted fixture plugin returns a candidate; only the host writes resources."""
    def __init__(self, root, adapter_id="plugin"):
        super().__init__(root, adapter_id)
        self.plugin = Path(__file__).parent / "fixtures" / "managed_plugin.js"

    def commit(self, contract):
        contract.validate()
        # Only pure string data enter the fixture subprocess; no target paths/keys.
        try:
            with tempfile.TemporaryDirectory(prefix="contract-plugin-") as temp:
                run = subprocess.run(["node", str(self.plugin)], input=canonical({"payload": contract.payload}),
                                     text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                     cwd=temp, timeout=5, check=True)
            candidate = json.loads(run.stdout)
        except (OSError, subprocess.SubprocessError, ValueError) as exc:
            raise Rejected("plugin_candidate_failed") from exc
        if candidate != {"candidate": contract.payload, "toolVersion": contract.tool_version}:
            raise Rejected("plugin_candidate_mismatch")
        return super().commit(contract)


class LocalAPIServer:
    """Loopback-only service with durable resources, grants and receipts."""
    def __init__(self, root, adapter_id="api"):
        self.store = _Store(root, adapter_id, files=False)
        self._server = None
        self._thread = None
        self.url = None

    @property
    def after_effect(self):
        return self.store.after_effect

    @after_effect.setter
    def after_effect(self, callback):
        self.store.after_effect = callback

    def __enter__(self):
        store = self.store
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def do_POST(self):
                try:
                    length = int(self.headers.get("Content-Length", "0"))
                    if length < 0 or length > 2 * 1024 * 1024:
                        raise Rejected("request_too_large")
                    body = json.loads(self.rfile.read(length))
                    op = self.path
                    if op in ("/approve", "/preflight", "/commit"):
                        result = getattr(store, op[1:])(Contract.from_dict(body["contract"]))
                    elif op == "/observe":
                        result = store.observe(body["key"], body.get("kind", "value"))
                    elif op == "/read":
                        result = store.read(body["key"])
                    elif op == "/put":
                        result = store.put(body["key"], body["value"])
                    elif op == "/query":
                        result = store.query(body["action_id"], body["contract_digest"])
                    elif op == "/metadata":
                        result = store.metadata()
                    elif op == "/revoke":
                        result = store.revoke()
                    elif op == "/rebind":
                        result = store.rebind()
                    elif op == "/tool_version":
                        store.tool_version = body["value"]
                        result = None
                    elif op == "/oracle":
                        result = store.oracle_effect_count(body.get("action_id"))
                    else:
                        raise Rejected("unknown_endpoint")
                    if isinstance(result, Observation):
                        from dataclasses import asdict
                        result = asdict(result)
                    elif isinstance(result, Receipt):
                        result = result.to_dict()
                    self._reply(200, {"result": result})
                except Rejected as exc:
                    self._reply(409, {"rejected": exc.code})
                except Exception:
                    # Includes injected response loss AFTER the SQLite transaction.
                    self.close_connection = True

            def _reply(self, status, value):
                raw = canonical(value).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
        self._server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self._thread = threading.Thread(target=self._server.serve_forever, daemon=True)
        self._thread.start()
        self.url = "http://127.0.0.1:%d" % self._server.server_address[1]
        return self

    def __exit__(self, *args):
        self.close()

    def close(self):
        if self._server:
            self._server.shutdown()
            self._server.server_close()
            self._thread.join(timeout=5)
            self._server = None
        self.store.close()

    def oracle_effect_count(self, action_id=None):
        return self.store.oracle_effect_count(action_id)


class HTTPAdapter:
    def __init__(self, base_url, adapter_id="api"):
        parsed = urlparse(base_url)
        if parsed.scheme != "http" or parsed.hostname not in ("127.0.0.1", "localhost", "::1"):
            raise ValueError("research API must use loopback HTTP")
        self.host, self.port = parsed.hostname, parsed.port or 80
        self.adapter_id = adapter_id
        if self._request("metadata")["adapter_id"] != adapter_id:
            raise Rejected("adapter_identity_mismatch")

    def _request(self, op, **data):
        connection = http.client.HTTPConnection(self.host, self.port, timeout=5)
        try:
            connection.request("POST", "/" + op, body=canonical(data).encode("utf-8"),
                               headers={"Content-Type": "application/json"})
            response = connection.getresponse()
            body = json.loads(response.read())
            if "rejected" in body:
                raise Rejected(body["rejected"])
            if response.status != 200:
                raise Uncertain("http_response_unknown")
            return body["result"]
        except (OSError, http.client.HTTPException, ValueError, KeyError) as exc:
            raise Uncertain("http_outcome_unknown") from exc
        finally:
            connection.close()

    @property
    def authority_epoch(self):
        return int(self._request("metadata")["authority_epoch"])

    @property
    def source_epoch(self):
        return int(self._request("metadata")["source_epoch"])

    @property
    def tool_version(self):
        return self._request("metadata")["tool_version"]

    @tool_version.setter
    def tool_version(self, value):
        self._request("tool_version", value=value)

    def observe(self, key, kind="value"):
        return Observation.from_dict(self._request("observe", key=key, kind=kind))

    def read(self, key):
        return self._request("read", key=key)

    def put(self, key, value):
        return self._request("put", key=key, value=value)

    def approve(self, contract):
        return self._request("approve", contract=contract.to_dict())

    def preflight(self, contract):
        return self._request("preflight", contract=contract.to_dict())

    def commit(self, contract):
        return Receipt.from_dict(self._request("commit", contract=contract.to_dict()))

    def query(self, action_id, contract_digest):
        raw = self._request("query", action_id=action_id, contract_digest=contract_digest)
        return Receipt.from_dict(raw) if raw else None

    def revoke(self):
        self._request("revoke")

    def rebind(self):
        self._request("rebind")

    def oracle_effect_count(self, action_id=None):
        return self._request("oracle", action_id=action_id)

    def close(self):
        pass
