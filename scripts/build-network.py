#!/usr/bin/env python3
"""Bounded public repository probes, usable on the host and inside Docker."""
import concurrent.futures
import hashlib
import http.client
import os
from pathlib import Path
import tempfile
import json
import re
import urllib.parse
import sys
import time
import urllib.error
import urllib.request

ENDPOINTS = {
    'standard': {
        'registry': 'https://registry-1.docker.io/v2/library/python/manifests/3.12-slim-bookworm',
        'npm': 'https://registry.npmjs.org/typescript/-/typescript-5.9.3.tgz',
        'gnu': 'https://ftp.gnu.org/gnu/libredwg/libredwg-0.14.tar.xz',
        'pip': 'https://pypi.org/simple/pypdf/',
        'apt': 'https://deb.debian.org/debian/dists/bookworm/InRelease',
    },
    'china': {
        'registry': 'https://docker.m.daocloud.io/v2/library/python/manifests/3.12-slim-bookworm',
        'npm': 'https://registry.npmmirror.com/typescript/-/typescript-5.9.3.tgz',
        'gnu': 'https://mirrors.tuna.tsinghua.edu.cn/gnu/libredwg/libredwg-0.14.tar.xz',
        'pip': 'https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple/pypdf/',
        'apt': 'https://mirrors.tuna.tsinghua.edu.cn/debian/dists/bookworm/InRelease',
    },
}
PIP = {'standard': 'https://pypi.org/simple/', 'china': 'https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple/'}
PUBLIC_PIP = {
    PIP['standard'], PIP['china'], 'https://mirrors.aliyun.com/pypi/simple/',
    'https://pypi.tuna.tsinghua.edu.cn/simple/', 'https://mirrors.huaweicloud.com/repository/pypi/simple/',
}
PROBE_SAMPLE_BYTES = 65536


def prefer_faster_mirror(kind, standard, china):
    """Use the lower latency for comparable, verified responses. Ties stay upstream."""
    a = float(standard.get('seconds') or 0)
    b = float(china.get('seconds') or 0)
    return bool(standard.get('ok') and china.get('ok') and 0 < b < a)


def probe(kind, url):
    started = time.monotonic()
    try:
        request = urllib.request.Request(url, headers={'User-Agent': 'Aide-build-preflight/1',
            'Accept': 'application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json'},
            method='HEAD' if kind == 'registry' else 'GET')
        if kind in ('npm', 'gnu', 'zip', 'bz2'):
            request.add_header('Range', 'bytes=0-%d' % (PROBE_SAMPLE_BYTES - 1))
            request.add_header('Accept', 'application/octet-stream')
        with urllib.request.urlopen(request, timeout=6) as response:
            body = response.read(PROBE_SAMPLE_BYTES)
            signature = {'npm': b'\x1f\x8b', 'gnu': b'\xfd7zXZ\x00', 'zip': b'PK\x03\x04', 'bz2': b'BZh'}.get(kind)
            if signature and (not body.startswith(signature) or len(body) < PROBE_SAMPLE_BYTES):
                raise ValueError('invalid archive sample')
            if kind == 'apt' and b'BEGIN PGP SIGNED MESSAGE' not in body:
                raise ValueError('invalid Debian release response')
            if kind == 'pip' and b'<a ' not in body.lower():
                raise ValueError('invalid package index response')
            if kind == 'registry' and not re.fullmatch(r'sha256:[a-f0-9]{64}', response.headers.get('Docker-Content-Digest', '')):
                raise ValueError('invalid registry response')
        return {'ok': True, 'seconds': round(time.monotonic() - started, 5), 'bytes': len(body)}
    except urllib.error.HTTPError as error:
        if kind == 'registry' and error.code == 401:
            return authenticated_manifest(request, error.headers.get('WWW-Authenticate', ''), started)
        return {'ok': False, 'error': 'HTTP ' + str(error.code)}
    except (OSError, ValueError, http.client.HTTPException) as error:
        return {'ok': False, 'error': type(error).__name__}


def authenticated_manifest(request, challenge, started):
    fields = dict(re.findall(r'(realm|service|scope)="([^"]+)"', challenge))
    realm = urllib.parse.urlsplit(fields.get('realm', ''))
    registry = urllib.parse.urlsplit(request.full_url).hostname
    if (not challenge.lower().startswith('bearer ') or realm.scheme != 'https' or
            realm.hostname not in ('auth.docker.io', 'm.daocloud.io', registry) or realm.username or realm.password):
        return {'ok': False, 'error': 'unsupported registry authentication'}
    try:
        url = fields['realm'] + '?' + urllib.parse.urlencode({k: v for k, v in fields.items() if k != 'realm'})
        with urllib.request.urlopen(url, timeout=6) as response:
            token = json.loads(response.read(65536)).get('token')
        if not isinstance(token, str) or not token:
            raise ValueError('missing registry token')
        request.add_header('Authorization', 'Bearer ' + token)
        with urllib.request.urlopen(request, timeout=6) as response:
            digest = response.headers.get('Docker-Content-Digest', '')
            if not re.fullmatch(r'sha256:[a-f0-9]{64}', digest):
                raise ValueError('missing manifest digest')
        return {'ok': True, 'seconds': round(time.monotonic() - started, 5)}
    except (OSError, ValueError, http.client.HTTPException) as error:
        return {'ok': False, 'error': type(error).__name__}


def assess():
    with concurrent.futures.ThreadPoolExecutor(max_workers=2 * len(ENDPOINTS["standard"])) as pool:
        jobs = {(region, kind): pool.submit(probe, kind, url)
                for region, entries in ENDPOINTS.items() for kind, url in entries.items()}
        return {region: {kind: jobs[region, kind].result() for kind in ENDPOINTS[region]}
                for region in ENDPOINTS}


def select(host, container, mode='auto', fallback=True):
    if mode not in ('auto', 'standard', 'china'):
        raise ValueError('AIDE_BUILD_SOURCE must be auto, standard or china')
    if mode != 'auto':
        return {kind: mode for kind in ENDPOINTS['standard']}
    result = {}
    for kind in ENDPOINTS['standard']:
        if kind not in host['standard']:
            continue
        # Registry paths are consumed by the engine/BuildKit. Host probes are a
        # hint only. The exact image pull and digest verification still follow.
        network = host if kind in ('registry', 'npm') or container is None or kind not in container['standard'] else container
        standard = network['standard'][kind]
        china = network['china'][kind]
        if standard.get('ok'):
            result[kind] = 'china' if fallback and prefer_faster_mirror(kind, standard, china) else 'standard'
        elif not fallback:
            result[kind] = 'standard'
        elif china.get('ok'):
            result[kind] = 'china'
        else:
            result[kind] = 'unavailable'
    return result


def download_pinned(urls, destination, digest, kind, limit=128*1024*1024):
    """Race small samples of public build inputs, then verify one whole file at a time."""
    if not re.fullmatch(r'[a-f0-9]{64}', digest) or not urls or any(not u.startswith('https://') for u in urls):
        raise ValueError('Invalid public artifact or digest')
    urls = list(urls)
    if os.getenv('AIDE_CN_SOURCE_FALLBACK') == '0':
        urls = urls[:1]
    elif len(urls) > 1:
        with concurrent.futures.ThreadPoolExecutor(max_workers=len(urls)) as pool:
            samples = {u: pool.submit(probe, kind, u) for u in urls}
        urls.sort(key=lambda u: samples[u].result().get('seconds', float('inf')))
    invalid = False
    for url in urls:
        target = Path(destination)
        with tempfile.NamedTemporaryFile(dir=target.parent, delete=False) as file:
            tmp = Path(file.name)
        try:
            checksum = hashlib.sha256()
            req = urllib.request.Request(url, headers={'User-Agent': 'Aide-source-build/1'})
            with urllib.request.urlopen(req, timeout=15) as response, tmp.open('wb') as out:
                if not response.geturl().startswith('https://'):
                    raise ValueError('Insecure redirect')
                for chunk in iter(lambda: response.read(1024 * 1024), b''):
                    if out.tell() + len(chunk) > limit:
                        raise ValueError('Public archive too large')
                    checksum.update(chunk)
                    out.write(chunk)
            if checksum.hexdigest() != digest:
                raise ValueError('Public archive digest mismatch')
            tmp.replace(target)
            print('AIDE: verified ' + target.name + ' from ' + urllib.parse.urlsplit(url).hostname, flush=True)
            return
        except (OSError, ValueError, http.client.HTTPException) as exc:
            invalid |= isinstance(exc, ValueError)
            print('AIDE: ' + urllib.parse.urlsplit(url).hostname + ' failed (' + type(exc).__name__ + ')', file=sys.stderr)
        finally:
            tmp.unlink(missing_ok=True)
    if invalid:
        raise ValueError('No source supplied a valid SHA256-pinned archive')
    raise OSError('All public download sources unavailable')


def fetch_sherpa(name, manifest, target):
    # Only public, digest-locked Sherpa archives use this accelerator.
    # No Aide release, credential or arbitrary user URL goes through it.
    match = re.fullmatch(r'sherpa-onnx-v([0-9]+\.[0-9]+\.[0-9]+)-linux-(aarch64-shared-cpu|x64-shared)\.tar\.bz2', name)
    if not match:
        raise ValueError('Unsupported Sherpa archive name')
    sha = json.loads(Path(manifest).read_text())['archives'].get(name, '')
    src = 'https://github.com/k2-fsa/sherpa-onnx/releases/download/v' + match[1] + '/' + name
    download_pinned([src, 'https://gh-proxy.com/' + src], target, sha, 'bz2')


if __name__ == '__main__':
    if len(sys.argv) == 5 and sys.argv[1] == 'sherpa':
        try:
            fetch_sherpa(*sys.argv[2:])
        except OSError:
            sys.exit(2)  # optional TTS unavailable, preserve the offline path
    else:
        print(json.dumps(assess()))
