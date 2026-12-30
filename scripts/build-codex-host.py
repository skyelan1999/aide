#!/usr/bin/env python3
"""Build pinned public host components; runtime never downloads source.

Prepare on the host with --prepare-only to avoid container network dependency.
Every local, cached or downloaded archive is checked against the source lock.
"""
import argparse
import hashlib
import http.client
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import urllib.error
import urllib.request

MAX_SOURCE = 32 << 20
ATOMGIT = 'https://atomgit.com/skyelan/aide-pkg-CodexBridge.git'


def source_lock(pin):
    lock = json.loads(pathlib.Path(pin).read_text())
    if not isinstance(lock, dict):
        raise ValueError('Invalid source lock')
    for key, pattern in (("commit", r"[a-f0-9]{40}"), ("sha256", r"[a-f0-9]{64}"), ("version", r"\d+\.\d+\.\d+")):
        if not isinstance(lock.get(key), str) or not re.fullmatch(pattern, lock[key]):
            raise ValueError("Invalid source lock")
    if 'tarSha256' in lock and not (isinstance(lock['tarSha256'], str) and re.fullmatch('[a-f0-9]{64}', lock['tarSha256'])):
        raise ValueError('Invalid source lock')
    return lock


def archive_digest(lock, path):
    if 'tarSha256' in lock and pathlib.Path(path).suffix == '.tar':
        return lock['tarSha256']
    return lock['sha256']


def archive_name(lock, digest):
    return digest + ('.tar.gz' if digest == lock['sha256'] else '.tar')


def checked_archive(path, digest):
    path = pathlib.Path(path)
    if path.is_symlink():
        raise ValueError("Source archive must not be a symbolic link")
    size, checksum = 0, hashlib.sha256()
    with path.open('rb') as source:
        while True:
            chunk = source.read(1 << 20)
            if not chunk:
                break
            size += len(chunk)
            if size > MAX_SOURCE:
                raise ValueError("Source archive too large")
            checksum.update(chunk)
    if checksum.hexdigest() != digest:
        raise ValueError("Source checksum mismatch")
    return path


def cache_directory(path):
    path = pathlib.Path(path)
    if path.is_symlink():
        raise ValueError("Source cache directory must not be a symbolic link")
    path.mkdir(parents=True, exist_ok=True)
    return path


def verified_copy(source, destination, digest):
    destination = pathlib.Path(destination)
    directory = cache_directory(destination.parent)
    if destination.is_symlink():
        raise ValueError("Source archive destination must not be a symbolic link")
    with tempfile.NamedTemporaryFile(dir=directory, prefix='.source-', suffix='.tar.gz', delete=False) as out:
        temporary = pathlib.Path(out.name)
    try:
        with pathlib.Path(source).open('rb') as src, temporary.open('wb') as dst:
            size = 0
            while True:
                chunk = src.read(1 << 20)
                if not chunk:
                    break
                size += len(chunk)
                if size > MAX_SOURCE:
                    raise ValueError('Source archive too large')
                dst.write(chunk)
        checked_archive(temporary, digest)
        os.replace(temporary, destination)
    finally:
        temporary.unlink(missing_ok=True)
    return destination


def download_atomgit(commit, target):
    # AtomGit's public archive page can return HTML. Fetch only the pinned
    # commit into a disposable bare repository, without a checkout or prompts.
    env = {k: v for k, v in os.environ.items() if not k.startswith('GIT_')}
    env.update(GIT_TERMINAL_PROMPT='0', GIT_CONFIG_NOSYSTEM='1', GIT_CONFIG_GLOBAL=os.devnull,
               GCM_INTERACTIVE='Never')
    with tempfile.TemporaryDirectory(prefix='aide-bridge-') as repo:
        def git(*args, timeout=3, output=subprocess.DEVNULL):
            subprocess.run(['git', '-c', 'credential.helper=', '-c', 'http.followRedirects=false',
                            '-c', 'http.lowSpeedTime=15', '-c', 'http.lowSpeedLimit=1024', *args],
                           cwd=repo, env=env, timeout=timeout, check=True, stdin=subprocess.DEVNULL,
                           stdout=output, stderr=subprocess.DEVNULL)

        git('init', '-q', '--bare')
        git('fetch', '--depth=1', '--no-tags', '--no-recurse-submodules', ATOMGIT, commit, timeout=22)
        with target.open('wb') as out:
            git('archive', '--format=tar', f'--prefix=aide-pkg-CodexBridge-{commit}/', commit, output=out)


def download_source(lock, destination):
    repository = 'skyelan1999/aide-pkg-CodexBridge'
    commit = lock['commit']
    candidates = ['https://codeload.github.com/%s/tar.gz/%s' % (repository, commit)]
    if os.environ.get('AIDE_CN_SOURCE_FALLBACK') != '0':
        if 'tarSha256' in lock:
            candidates.append(ATOMGIT)
        candidates.append('https://gitee.com/skyelan/aide-pkg-CodexBridge/repository/archive/%s.tar.gz' % commit)
    if ATOMGIT not in candidates:
        candidates.append('https://github.com/%s/archive/%s.tar.gz' % (repository, commit))
    for attempt, url in enumerate(candidates, 1):
        with tempfile.NamedTemporaryFile(dir=destination.parent, prefix='.source-', suffix='.tar.gz', delete=False) as out:
            temporary = pathlib.Path(out.name)
        try:
            digest = lock['tarSha256'] if url == ATOMGIT else lock['sha256']
            target = destination.with_name(archive_name(lock, digest))
            if url == ATOMGIT:
                download_atomgit(commit, temporary)
            # The Gitee archive can return HTML to urllib. Prefer curl without user config.
            elif url.startswith('https://gitee.com/') and shutil.which('curl'):
                subprocess.run(['curl', '-q', '--fail', '--silent', '--show-error', '--location',
                                '--proto', '=https', '--proto-redir', '=https',
                                '--max-filesize', str(MAX_SOURCE), '--connect-timeout', '8',
                                '--max-time', '24', '--output', str(temporary), url],
                               check=True, timeout=26)
            else:
                with urllib.request.urlopen(url, timeout=15) as response, temporary.open('wb') as out:
                    size = 0
                    while True:
                        chunk = response.read(1 << 16)
                        if not chunk:
                            break
                        size += len(chunk)
                        if size > MAX_SOURCE:
                            raise ValueError('Source archive too large')
                        out.write(chunk)
            checked_archive(temporary, digest)
            print('Codex Bridge source verified from ' + url.split('/')[2], file=sys.stderr, flush=True)
            os.replace(temporary, target)
            return target
        except (OSError, ValueError, http.client.HTTPException, subprocess.SubprocessError) as failure:
            if attempt == len(candidates):
                if isinstance(failure, ValueError):
                    raise
                detail = 'HTTP %d' % failure.code if isinstance(failure, urllib.error.HTTPError) else type(failure).__name__
                raise RuntimeError('Cannot download pinned Codex Bridge source after %d attempts (%s); check network or provide --archive.' % (attempt, detail)) from failure
            print('Codex Bridge source unavailable or unverifiable; trying next official source.', file=sys.stderr, flush=True)
        finally:
            temporary.unlink(missing_ok=True)


def prepare_source(lock, archive=None, cache_dir=None, bundle_dir=None):
    if archive:
        return checked_archive(archive, archive_digest(lock, archive))
    digests = [lock['sha256']]
    if 'tarSha256' in lock:
        digests.append(lock['tarSha256'])
    if bundle_dir:
        for digest in digests:
            bundled = pathlib.Path(bundle_dir) / archive_name(lock, digest)
            if bundled.exists() or bundled.is_symlink():
                return checked_archive(bundled, digest)
    cache = cache_directory(cache_dir or pathlib.Path.home() / '.cache/aide/codex-host-sources')
    for digest in digests:
        source = cache / archive_name(lock, digest)
        if source.is_symlink():
            raise ValueError('Source cache entry must not be a symbolic link')
        if source.exists():
            try:
                return checked_archive(source, digest)
            except ValueError:
                print('Codex Bridge source cache failed checksum/size validation; trying verified alternatives.', file=sys.stderr, flush=True)
    return download_source(lock, cache / archive_name(lock, lock['sha256']))


def build(pin, out, archive=None, cache_dir=None, bundle_dir='docker/host-sources'):
    lock = source_lock(pin)
    version = lock['version']
    archive = prepare_source(lock, archive, cache_dir, bundle_dir)
    digest = archive_digest(lock, archive)
    with tempfile.TemporaryDirectory(prefix='codex-host-build-') as tmp:
        tmp = pathlib.Path(tmp)
        # Extract only our private, verified copy, not a mutable shared cache file.
        source = verified_copy(archive, tmp / archive_name(lock, digest), digest)
        root=tmp/'source';root.mkdir();size=0
        with tarfile.open(source) as tar:
            for member in tar:
                relative=pathlib.PurePosixPath(member.name)
                if relative.is_absolute() or '..' in relative.parts or not (member.isfile() or member.isdir()):raise ValueError('Unsafe source archive')
                if len(relative.parts)<2:continue
                dest=root.joinpath(*relative.parts[1:]);size+=member.size
                if size>128<<20:raise ValueError('Expanded source too large')
                if member.isdir():dest.mkdir(parents=True,exist_ok=True)
                else:
                    dest.parent.mkdir(parents=True,exist_ok=True)
                    with tar.extractfile(member) as src,dest.open('wb') as dst:shutil.copyfileobj(src,dst)
        manifest=json.loads((root/'manifest.json').read_text())
        if manifest['version']!=version:raise ValueError('Version mismatch')
        subprocess.run(['node','scripts/build.cjs'],cwd=root,check=True)
        subprocess.run(['python3','scripts/package-codex-bridge.py','--out','dist'],cwd=root,check=True)
        shutil.copyfile(root/'dist'/('codex-bridge-'+version+'.zip'),root/'cmd/host-manager/payload.zip')
        out=pathlib.Path(out);out.mkdir(parents=True,exist_ok=True);sums=[]
        for platform in ('darwin','linux','windows'):
            for arch in ('amd64','arm64'):
                name='codex-bridge-'+platform+'-'+arch+('.exe' if platform=='windows' else '')
                destination=(out/name).resolve()
                flags='-s -w'+(' -H=windowsgui' if platform=='windows' else '')
                subprocess.run(['go','build','-trimpath','-ldflags',flags,'-o',str(destination),'.'],cwd=root/'cmd/host-manager',env={**os.environ,'CGO_ENABLED':'0','GOOS':platform,'GOARCH':arch,'GOWORK':'off'},check=True)
                sums.append(hashlib.sha256(destination.read_bytes()).hexdigest()+'  '+name)
        (out/'SHA256SUMS').write_text('\n'.join(sums)+'\n');(out/'VERSION').write_text(version+'\n');shutil.copyfile(root/'LICENSE',out/'LICENSE-CodexBridge.txt')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--pin', default='docker/codex-host-source.json')
    parser.add_argument('--out', default='/opt/aide-host-components')
    parser.add_argument('--archive')
    parser.add_argument('--cache-dir')
    parser.add_argument('--bundle-dir', default='docker/host-sources')
    parser.add_argument('--prepare-only', action='store_true', help='Verify/download source and stage it for Docker; do not compile')
    args = parser.parse_args()
    try:
        if args.prepare_only:
            lock = source_lock(args.pin)
            source = prepare_source(lock, args.archive, args.cache_dir, args.bundle_dir)
            digest = archive_digest(lock, source)
            destination = pathlib.Path(args.bundle_dir) / archive_name(lock, digest)
            if source != destination:
                verified_copy(source, destination, digest)
            print('Codex Bridge source ready: ' + lock['commit'] + ' (SHA-256 verified)', flush=True)
        else:
            build(args.pin, args.out, args.archive, args.cache_dir, args.bundle_dir)
    except (OSError, RuntimeError, ValueError, tarfile.TarError, subprocess.CalledProcessError) as failure:
        print('Codex Bridge build: ' + str(failure), file=sys.stderr)
        return 1
    return 0


if __name__ == '__main__':
    sys.exit(main())
