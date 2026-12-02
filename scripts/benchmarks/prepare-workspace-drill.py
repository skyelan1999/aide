#!/usr/bin/env python3
"""Create a deterministic synthetic Aide corpus in a newly-created directory."""
import argparse
import hashlib
import json
from pathlib import Path


STAMP = "2026-01-01T00:00:00Z"
FIXTURE_VERSION = 1


def prepare(root, sessions, turns, message_bytes):
    if sessions < 1 or turns < 2 or message_bytes < 1:
        raise ValueError("require at least one session, two turns, and one byte per answer")
    root.mkdir(mode=0o700)  # Never write into an existing or symlinked target.
    session_dir = root / "data" / "sessions" / "active"
    session_dir.mkdir(parents=True)
    for name in ("workspace/workspace-a", "workspace/workspace-b", "reference"):
        target = root / name
        target.mkdir(parents=True)
        (target / f"only-{target.name}.txt").write_text(target.name + "\n", encoding="utf-8")

    manifest = {
        "version": FIXTURE_VERSION, "sessions": sessions, "turnsPerSession": turns,
        "answerBodyBytes": message_bytes, "historyBytes": 0,
        "oldestPrompt": "history-000001-000001", "latestPrompt": f"history-000001-{turns:06}",
        "historySessionId": "drill000001",
    }
    fingerprint = hashlib.sha256()
    line = "Synthetic navigation telemetry is deterministically replayed.\n"
    body = (line * (1 + message_bytes // len(line)))[:message_bytes]
    for number in range(1, sessions + 1):
        sid = f"drill{number:06}"
        filename = session_dir / f"session-{sid}.json"
        header = dict(id=sid, title=f"Drill history {number:06}", number=number, created=STAMP, updated=STAMP)
        fingerprint.update(filename.name.encode() + b"\0")
        with filename.open("xb") as f:
            def write(text):
                data = text.encode()
                f.write(data)
                manifest["historyBytes"] += len(data)
                fingerprint.update(data)

            write(json.dumps(header, separators=(",", ":"))[:-1] + ',"messages":[')
            for turn in range(1, turns + 1):
                marker = f"history-{number:06}-{turn:06}"
                if turn != 1:
                    write(",")
                write(json.dumps({"role": "user", "content": marker}, separators=(",", ":")))
                write(",")
                write(json.dumps({"role": "assistant", "content": f"receipt-{marker}"}, separators=(",", ":")))
            write('],"runs":[')
            for turn in range(1, turns + 1):
                marker = f"history-{number:06}-{turn:06}"
                if turn != 1:
                    write(",")
                run = {"id": f"r-{number:06}-{turn:06}", "mode": "chat", "prompt": marker, "status": "completed",
                       "created": STAMP, "steps": [{"name": "chat", "status": "completed", "content": body}]}
                write(json.dumps(run, separators=(",", ":")))
            write("]}\n")

    manifest["corpusSha256"] = fingerprint.hexdigest()
    (root / "fixture.json").write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
    return manifest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("new_directory", type=Path)
    parser.add_argument("--sessions", type=int, default=24)
    parser.add_argument("--turns", type=int, default=64)
    parser.add_argument("--message-bytes", type=int, default=16384)
    args = parser.parse_args()
    print(json.dumps(prepare(args.new_directory, args.sessions, args.turns, args.message_bytes), indent=2))


if __name__ == "__main__":
    main()
