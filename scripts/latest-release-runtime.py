#!/usr/bin/env python3
"""Fetch and safely import the current official full Linux release package."""
from __future__ import annotations

import argparse
import http.client
import urllib.parse
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
import tarfile
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

API = "https://api.github.com/repos/skyelan1999/aide/releases?per_page=100"
ATOMGIT_API = "https://api.atomgit.com/api/v5/repos/skyelan/aide/releases?per_page=100"
ATOMGIT_DOWNLOAD = "https://atomgit.com/skyelan/aide/releases/download/"
GITHUB_DOWNLOAD = "https://github.com/skyelan1999/aide/releases/download/"
GITEE_API = "https://gitee.com/api/v5/repos/skyelan/aide/releases?per_page=100"
GITEE_DOWNLOAD = "https://gitee.com/skyelan/aide/releases/download/"
RELEASE_SOURCES = ((API, GITHUB_DOWNLOAD), (ATOMGIT_API, ATOMGIT_DOWNLOAD), (GITEE_API, GITEE_DOWNLOAD))
TAG = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(?:-RC[0-9]+)?\Z")
IMAGE = re.compile(r"aide-[A-Za-z0-9._-]+-linux-(amd64|arm64)-image\.tar\.gz\Z")
MAX_PACKAGE = 2 * 1024**3
MAX_IMAGE = 2 * 1024**3


class OfficialRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        original = urllib.parse.urlsplit(req.full_url)
        target = urllib.parse.urlsplit(newurl)
        if target.scheme != "https" or not (
                (target.netloc == original.netloc and target.path == original.path) or
                (original.netloc == "github.com" and target.netloc in
                 ("release-assets.githubusercontent.com", "objects.githubusercontent.com"))):
            raise ValueError("Refusing redirect outside the official Release sources")
        return super().redirect_request(req, fp, code, msg, headers, newurl)


def request(url: str, timeout: int = 15):
    accept = "application/json" if url in (API, ATOMGIT_API, GITEE_API) else "application/octet-stream"
    req = urllib.request.Request(url, headers={"User-Agent": "aide-startup-updater", "Accept": accept})
    return urllib.request.build_opener(OfficialRedirect()).open(req, timeout=timeout)


def release_index(endpoint):
    try:
        with request(endpoint, timeout=7) as r:
            raw = r.read(8 * 1024**2 + 1)
        if len(raw) <= 8 * 1024**2:
            result = json.loads(raw)
            if isinstance(result, list):
                return result
    except (OSError, ValueError, http.client.HTTPException):
        pass
    return []


def latest_full(arch):
    def version(tag):
        base, _, rc = tag[1:].partition("-RC")
        return (*map(int, base.split(".")), not rc, int(rc or 0))

    # Pin the first usable index. All fallback URLs share its filename and digest.
    for index, (endpoint, root) in enumerate(RELEASE_SOURCES):
        candidates = {}
        releases = release_index(endpoint)
        for item in releases:
            if not isinstance(item, dict) or item.get("draft"):
                continue
            tag = item.get("tag_name")
            if not isinstance(tag, str) or not TAG.fullmatch(tag) or len(tag) > 80:
                continue
            if not item.get("published_at") and not (root != GITHUB_DOWNLOAD and item.get("created_at")):
                continue
            name = f"aide-{tag}-full-linux-{arch}.zip"
            url = f"{root}{tag}/{name}"
            assets = item.get("assets")
            if not isinstance(assets, list):
                continue
            matches = [a for a in assets if isinstance(a, dict) and a.get("name") == name]
            if len(matches) != 1 or matches[0].get("browser_download_url") != url:
                continue
            digest = matches[0].get("digest") or ""
            if not isinstance(digest, str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
                continue
            candidates[tag] = (name, digest[7:], url)
        if candidates:
            tag = max(candidates, key=version)
            name, digest, url = candidates[tag]
            urls = [url] + [f"{mirror}{tag}/{name}" for _, mirror in RELEASE_SOURCES[index + 1:]]
            return tag, name, digest, urls
    raise ValueError(f"No verified official full Release for linux/{arch}")


def download_package(urls, package, expected):
    partial = package.with_suffix(package.suffix + ".partial")
    for url in urls:
        partial.unlink(missing_ok=True)
        try:
            with request(url) as r, partial.open("xb") as out:
                total = 0
                while True:
                    block = r.read(1024 * 1024)
                    if not block:
                        break
                    total += len(block)
                    if total > MAX_PACKAGE:
                        raise ValueError("Release package exceeds 2 GiB")
                    out.write(block)
            if sha256(partial) != expected:
                raise ValueError("Official Release SHA256 mismatch")
            os.replace(partial, package)
            return
        except (OSError, ValueError, http.client.HTTPException):
            partial.unlink(missing_ok=True)
            if url == urls[-1]:
                raise


def sha256(path: Path) -> str:
    h = hashlib.sha256()
    with path.open("rb") as f:
        for block in iter(lambda: f.read(1024 * 1024), b""):
            h.update(block)
    return h.hexdigest()


def inspect(docker: str, ref: str) -> dict | None:
    p = subprocess.run([docker, "image", "inspect", ref], text=True, capture_output=True)
    if p.returncode:
        return None
    try:
        return json.loads(p.stdout)[0]
    except (ValueError, IndexError):
        return None


def safe_zip(zf: zipfile.ZipFile):
    infos = zf.infolist()
    if len(infos) > 10000 or sum(x.file_size for x in infos) > 4 * 1024**3:
        raise ValueError("Release ZIP exceeds safe extraction limits")
    for info in infos:
        p = Path(info.filename)
        mode = (info.external_attr >> 16) & 0o170000
        if p.is_absolute() or ".." in p.parts or mode == 0o120000:
            raise ValueError("Release ZIP contains an unsafe path or link")
    bad = zf.testzip()
    if bad:
        raise ValueError("Release ZIP CRC check failed")


def prepare(args):
    arch = args.platform.removeprefix("linux/")
    if args.platform not in ("linux/amd64", "linux/arm64"):
        raise ValueError("Unsupported Docker platform")
    tag, name, expected, urls = latest_full(arch)
    current = inspect(args.docker, args.target)
    state_path = Path(args.state)
    try:
        state = json.loads(state_path.read_text())
    except (OSError, ValueError):
        state = {}
    if state.get("tag") == tag and state.get("imageId") and current and current.get("Id") == state["imageId"]:
        print(f"{tag}|{state['imageId']}||unchanged")
        return

    cache = Path(args.cache)
    cache.mkdir(parents=True, exist_ok=True)
    package = cache / name
    if not package.exists() or sha256(package) != expected:
        print(f"Downloading official Aide runtime {tag} ({args.platform})", file=sys.stderr)
        download_package(urls, package, expected)

    with zipfile.ZipFile(package) as zf:
        safe_zip(zf)
        roots = {Path(n).parts[0] for n in zf.namelist() if Path(n).parts}
        if len(roots) != 1:
            raise ValueError("Full package must contain exactly one root directory")
        root = roots.pop()
        manifest_name = f"{root}/docker-images/manifest.json"
        sums_name = f"{root}/docker-images/SHA256SUMS"
        manifest = json.loads(zf.read(manifest_name))
        if (manifest.get("format") != "aide-update-package" or manifest.get("version") != 1
                or manifest.get("releaseTag") != tag or manifest.get("platform") != args.platform):
            raise ValueError("Release image manifest does not match the selected Release/platform")
        image_name = manifest.get("imageArchive", "")
        if not IMAGE.fullmatch(image_name) or image_name != f"aide-{tag}-linux-{arch}-image.tar.gz":
            raise ValueError("Release image archive name is invalid")
        if not isinstance(manifest.get("imageId"), str) or not re.fullmatch(r"sha256:[0-9a-f]{64}", manifest["imageId"]):
            raise ValueError("Release image ID is invalid")
        image_path = f"{root}/docker-images/{image_name}"
        info = zf.getinfo(image_path)
        if info.file_size <= 0 or info.file_size > MAX_IMAGE:
            raise ValueError("Release image archive size is invalid")
        sums = zf.read(sums_name).decode("ascii")
        matches = [line.split() for line in sums.splitlines() if line.split() and line.split()[-1] == image_name]
        if len(matches) != 1 or len(matches[0]) != 2 or not re.fullmatch(r"[0-9a-f]{64}", matches[0][0]):
            raise ValueError("Release image SHA256SUMS is invalid")
        expected_image = matches[0][0]
        with tempfile.NamedTemporaryFile(prefix="aide-release-image-", suffix=".tar.gz", delete=False) as f:
            image_tmp = Path(f.name)
            h = hashlib.sha256()
            with zf.open(image_path) as src:
                for block in iter(lambda: src.read(1024 * 1024), b""):
                    h.update(block)
                    f.write(block)
        if h.hexdigest() != expected_image:
            image_tmp.unlink(missing_ok=True)
            raise ValueError("Release image archive SHA256 mismatch")

    image_cache = cache / "current-image.tar.gz"
    os.replace(image_tmp, image_cache)
    # Docker Desktop may expose an OCI manifest ID instead of the archive's
    # config ID. Bind the canonical receipt to the verified config bytes.
    expected_config = None
    config_digest = manifest['imageId'].split(':')[1]
    with tarfile.open(image_cache, 'r|gz') as archive:
        for member in archive:
            if member.name in (config_digest + '.json', 'blobs/sha256/' + config_digest):
                if not member.isfile() or member.size > 1024 * 1024:
                    raise ValueError('Invalid image config member')
                data = archive.extractfile(member).read()
                if hashlib.sha256(data).hexdigest() != config_digest:
                    raise ValueError('Image config identity mismatch')
                expected_config = json.loads(data)
                break
    if expected_config is None:
        raise ValueError('Verified archive has no matching image config')
    loaded = subprocess.run([args.docker, "image", "load", "--input", str(image_cache)], text=True, capture_output=True)
    if loaded.returncode:
        raise RuntimeError("Docker image load failed: " + (loaded.stderr[-1200:] or loaded.stdout[-1200:]))
    image = inspect(args.docker, manifest["imageId"])
    if not image:
        receipts = set(re.findall(r'^Loaded image(?: ID)?: ([A-Za-z0-9][A-Za-z0-9._:/@-]*)\s*$', loaded.stdout, re.MULTILINE))
        if len(receipts) == 1:
            image = inspect(args.docker, receipts.pop())
    if not image:
        raise ValueError("Loaded Release image ID could not be inspected")
    config = image.get("Config", {})
    labels = config.get("Labels") or {}
    actual_platform = f"{image.get('Os')}/{image.get('Architecture')}"
    src = labels.get("aide.srcsha", "")
    expected_labels = expected_config.get('config', {}).get('Labels') or {}
    if (actual_platform != args.platform or not re.fullmatch(r"[0-9a-f]{64}", src)
            or labels != expected_labels
            or not (labels.get('aide.cad-runtime') == '8.0.1.1.0' or
                    (labels.get('aide.runtime-profile') == 'slim' and not labels.get('aide.cad-runtime')))):
        raise ValueError("Loaded image platform or runtime identity is invalid")
    canonical = image.get('Id', '')
    if not re.fullmatch(r'sha256:[0-9a-f]{64}', canonical):
        raise ValueError('Invalid canonical Docker image ID')
    previous = current.get("Id", "") if current else ""
    if previous and previous != canonical:
        rollback = f"aide:rollback-start-{hashlib.sha256(previous.encode()).hexdigest()[:16]}"
        subprocess.run([args.docker, "image", "tag", previous, rollback], check=True)
    subprocess.run([args.docker, "image", "tag", canonical, args.target], check=True)
    print(f"{tag}|{canonical}|{previous}|updated")


def commit(args):
    if not TAG.fullmatch(args.tag) or not re.fullmatch(r"sha256:[0-9a-f]{64}", args.image_id):
        raise ValueError("Invalid activation receipt")
    path = Path(args.state)
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_suffix(".tmp")
    tmp.write_text(json.dumps({"tag": args.tag, "imageId": args.image_id}, separators=(",", ":")) + "\n")
    os.replace(tmp, path)
    for package in Path(args.cache).glob(f"aide-{args.tag}-full-linux-*.zip"):
        package.unlink(missing_ok=True)


def main():
    p = argparse.ArgumentParser()
    sub = p.add_subparsers(dest="command", required=True)
    q = sub.add_parser("prepare")
    for flag in ("docker", "platform", "target", "cache", "state"):
        q.add_argument("--" + flag, required=True)
    q.set_defaults(func=prepare)
    q = sub.add_parser("commit")
    q.add_argument("--tag", required=True); q.add_argument("--image-id", required=True); q.add_argument("--state", required=True)
    q.add_argument("--cache", required=True)
    q.set_defaults(func=commit)
    args = p.parse_args()
    try:
        args.func(args)
    except (OSError, ValueError, RuntimeError, http.client.HTTPException, urllib.error.URLError, zipfile.BadZipFile, subprocess.CalledProcessError) as exc:
        print(f"Latest Release runtime unavailable: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
