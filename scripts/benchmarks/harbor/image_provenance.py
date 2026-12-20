"""Compare scoped toolchain ELF digests with the exact local Docker image.

No image is pulled or started. A match is evidence of byte equality at the
time of inspection only. It does not authenticate the publisher or authorize
execution, and says nothing about dependencies, configuration, or later changes.
"""
from __future__ import annotations

import hashlib
import re
import subprocess
import tarfile
import threading
import time
import uuid

MAX_TOOLCHAIN_BYTES = 256 << 20
IMAGE_ID = re.compile(r"sha256:[0-9a-f]{64}")
CONTAINER_ID = re.compile(r"[0-9a-f]{12,64}")
DIGEST = re.compile(r"[0-9a-f]{64}")


def _run(engine, args, env, timeout=20):
    return subprocess.run([*engine, *args], env=env, stdin=subprocess.DEVNULL,
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                          check=True, timeout=timeout).stdout.decode("ascii").strip()


def _image_digest(engine, container, path, env, timeout=20):
    """Hash one regular ELF from Docker's archive without extracting it."""
    proc = subprocess.Popen([*engine, "cp", container + ":" + path, "-"], env=env,
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.DEVNULL)
    timer = threading.Timer(timeout, proc.kill)
    timer.daemon = True
    timer.start()
    try:
        with tarfile.open(fileobj=proc.stdout, mode="r|") as archive:
            member = archive.next()
            if (member is None or not member.isfile() or
                    member.name != path.rsplit("/", 1)[-1] or
                    not 4 <= member.size <= MAX_TOOLCHAIN_BYTES):
                return None
            content = archive.extractfile(member)
            head = content.read(4)
            if head != b"\x7fELF":
                return None
            digest = hashlib.sha256(head)
            remaining = member.size - len(head)
            while remaining:
                chunk = content.read(min(1 << 20, remaining))
                if not chunk:
                    return None
                digest.update(chunk)
                remaining -= len(chunk)
            if archive.next() is not None:
                return None
        proc.stdout.close()
        if proc.wait(timeout=2) != 0:
            return None
        return digest.hexdigest()
    finally:
        timer.cancel()
        if proc.stdout:
            proc.stdout.close()
        if proc.poll() is None:
            proc.kill()
        proc.wait()


def compare_image_tools(engine, container_id, entries, env, cache, allowed_path):
    """Add image evidence to already-scoped, independently hashed entries.

    The caller must bind container_id to the current Harbor main service.
    Failure leaves entries without image evidence. cache is per trial and
    contains only immutable image/path digests, never runtime digests.
    """
    if not isinstance(container_id, str) or not CONTAINER_ID.fullmatch(container_id):
        return
    candidates = []
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        entry.pop("ImageBaseline", None)
        if entry.get("Error") or not entry.get("Regular") or entry.get("Format") != "ELF":
            continue
        path, digest = entry.get("Resolved", ""), entry.get("SHA256", "")
        # Reuse the same strict scope enforced by the broker before invoking us.
        if isinstance(path, str) and allowed_path(path) and isinstance(digest, str) and DIGEST.fullmatch(digest):
            candidates.append((entry, path, digest))
    if not candidates or len(candidates) > 4:
        return
    name = "aide-image-evidence-" + uuid.uuid4().hex
    created = False
    deadline = time.monotonic() + 22

    def remaining(limit):
        budget = deadline - time.monotonic()
        if budget <= 0:
            raise TimeoutError("image evidence deadline exceeded")
        return min(limit, budget)

    def run(args):
        return _run(engine, args, env, timeout=remaining(8))

    try:
        image = run(["inspect", "--type", "container", "--format", "{{.Image}}", container_id])
        if not IMAGE_ID.fullmatch(image):
            return
        volumes = run(["image", "inspect", "--format", "{{json .Config.Volumes}}", image])
        if volumes not in ("null", "{}"):
            return
        for entry, path, live_digest in candidates:
            key = (image, path)
            if key not in cache:
                if not created:
                    created = True  # Also clean up if create succeeds but its response is lost.
                    result = run(["create", "--pull=never", "--name", name,
                                           "--network", "none", "--read-only",
                                           "--entrypoint", "/bin/false", image])
                    if not CONTAINER_ID.fullmatch(result):
                        return
                original = _image_digest(engine, name, path, env, timeout=remaining(15))
                if original:
                    cache[key] = original
            else:
                original = cache[key]
            if original:
                entry["ImageBaseline"] = {
                    "ImageID": image,
                    "Status": "match" if original == live_digest else "different",
                }
    except (OSError, ValueError, UnicodeError, subprocess.SubprocessError, tarfile.TarError):
        return
    finally:
        if created:
            try:
                _run(engine, ["rm", "-v", name], env, timeout=5)
            except (OSError, ValueError, UnicodeError, subprocess.SubprocessError):
                pass
