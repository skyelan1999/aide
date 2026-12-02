#!/usr/bin/env python3
"""Measure an isolated, synthetic Aide instance; never access existing data."""
import argparse
import hashlib
import http.client
import json
import os
from pathlib import Path
import socket
import ssl
import subprocess
import tempfile
import time

from importlib import import_module

prepare = import_module("prepare-workspace-drill").prepare


def snapshot(root):
    return {
        p.name: hashlib.sha256(p.read_bytes()).hexdigest()
        for p in (root / "data/sessions/active").glob("session-*.json")
    }


def elapsed(get):
    start = time.perf_counter()
    value = get()
    return round((time.perf_counter() - start) * 1000, 1), value


def run_one(binary, root, log, manifest):
    with socket.socket() as reserved:
        reserved.bind(("127.0.0.1", 0))
        port = reserved.getsockname()[1]
    env = {k: os.environ[k] for k in ("PATH", "TMPDIR", "LANG") if k in os.environ}
    env.update(
        HOME=str(root / "home"), AIDE_ADDR=f"127.0.0.1:{port}",
        AIDE_LAZY_SESSIONS="1", AIDE_WORKSPACE=str(root / "workspace"),
        AIDE_CONTEXT=str(root / "reference"), AIDE_DATA=str(root / "data"),
        AIDE_HOST_LOCAL=str(root),
    )
    cert, auth = root / "data/certs/cert.pem", root / "data/auth/access-token"
    context = ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    # This fresh self-signed cert is pinned by DER before any HTTP data or
    # authorization enters the connection. No other destination is allowed.
    context.check_hostname = False
    context.verify_mode = ssl.CERT_NONE

    def fetch(path, token=None, body=None):
        conn = http.client.HTTPSConnection("127.0.0.1", port, context=context, timeout=8)
        try:
            conn.connect()
            if conn.sock.getpeercert(binary_form=True) != ssl.PEM_cert_to_DER_cert(cert.read_text()):
                raise RuntimeError("disposable loopback TLS certificate failed pinning")
            headers = {"Authorization": "Bearer " + token} if token else {}
            if body is not None:
                headers["Content-Type"] = "application/json"
            conn.request("GET" if body is None else "PUT", path,
                         body=None if body is None else json.dumps(body), headers=headers)
            response = conn.getresponse()
            data = response.read()
            if response.status != 200:
                raise RuntimeError(f"{path} returned HTTP {response.status}: {data[:256]!r}")
            return data
        finally:
            conn.close()

    with log.open("wb") as out:
        began = time.perf_counter()
        proc = subprocess.Popen([str(binary)], cwd=root, env=env, stdout=out, stderr=out)
        try:
            while time.perf_counter() - began < 40:
                if proc.poll() is not None:
                    raise RuntimeError("isolated Aide exited during startup: " + log.read_text()[-1500:])
                if cert.is_file() and auth.is_file():
                    try:
                        fetch("/healthz")
                        break
                    except OSError:
                        pass
                time.sleep(.015)
            else:
                raise RuntimeError("isolated Aide failed to reach healthz")
            ready = round((time.perf_counter() - began) * 1000, 1)
            token = auth.read_text().strip()
            list_ms, listing = elapsed(lambda: fetch("/api/sessions", token))
            if not any(item["id"] == manifest["historySessionId"] for item in json.loads(listing)):
                raise RuntimeError("synthetic session is missing from the list")
            endpoint = "/api/sessions/" + manifest["historySessionId"]
            limit = min(12, manifest["turnsPerSession"] - 1)
            paged = endpoint + f"?limit={limit}"
            page_ms, page = elapsed(lambda: fetch(paged, token))
            oldest, latest = (manifest[k].encode() for k in ("oldestPrompt", "latestPrompt"))
            if latest not in page or oldest in page or not json.loads(page)["hasOlder"]:
                raise RuntimeError("history window returned wrong markers")
            repeat_ms, repeat = elapsed(lambda: fetch(paged, token))
            if json.loads(page) != json.loads(repeat) or oldest not in fetch(endpoint, token):
                raise RuntimeError("history reread or full-history recovery disagreed")
            switches = []
            for name in ("workspace-a", "workspace-b", "workspace-a"):
                def switch():
                    fetch("/api/workspace-config", token, {
                        "workspace": {"mode": "local", "auth": "none", "path": "/workspace/" + name},
                        "docs": {"location": "local"}, "cache": {"location": "local"},
                    })
                    entries = json.loads(fetch("/api/files?root=workspace&path=.", token))
                    found = [entry["name"] for entry in entries if entry["name"].startswith("only-workspace-")]
                    expected = "only-" + name + ".txt"
                    if found != [expected] or name.encode() not in fetch("/api/file?root=workspace&path=" + expected, token):
                        raise RuntimeError("workspace returned incorrect or stale files")
                ms, _ = elapsed(switch)
                switches.append(ms)
            return dict(readyMs=ready, listMs=list_ms, listBytes=len(listing), firstPageMs=page_ms,
                        pageBytes=len(page), repeatPageMs=repeat_ms, workspaceSwitchMs=switches)
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                proc.wait(timeout=12)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("aide_binary", type=Path, help="trusted binary built from the candidate source")
    parser.add_argument("--runs", type=int, default=3)
    args = parser.parse_args()
    binary = args.aide_binary.resolve(strict=True)
    if args.runs < 1:
        parser.error("require at least one run")
    with tempfile.TemporaryDirectory(prefix="aide-workspace-drill-") as temporary:
        work = Path(temporary).resolve()
        root = work / "fixture"
        manifest = prepare(root, 24, 64, 16384)
        (root / "home").mkdir()
        baseline = snapshot(root)
        samples = []
        for index in range(args.runs):
            sample = run_one(binary, root, work / "startup.log", manifest)
            if snapshot(root) != baseline:
                raise RuntimeError("original fixture histories changed")
            samples.append(dict(run=index + 1, **sample))
        print(json.dumps(dict(fixture=manifest, samples=samples, preservedOriginals=True,
                              uiAndSSE="not_run"), indent=2))


if __name__ == "__main__":
    main()
