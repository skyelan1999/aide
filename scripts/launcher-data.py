#!/usr/bin/env python3
"""Atomic, verified import into launcher-owned storage; run in an isolated helper.

Only /persist is writable. Legacy mounts are read-only and never deleted.
This helper never loads application settings or prints file contents.
"""
import argparse
from contextlib import contextmanager
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import stat
import time
import uuid


def manifest(root):
    records = []
    if not root.is_dir() or root.is_symlink():
        raise RuntimeError('Legacy mount is not a real directory')
    for directory, dirs, files in os.walk(root, followlinks=False):
        for name in sorted(dirs + files):
            path = Path(directory) / name
            info = path.lstat()
            rel = path.relative_to(root).as_posix()
            mode = stat.S_IMODE(info.st_mode)
            if stat.S_ISLNK(info.st_mode):
                records.append([rel, 'link', os.readlink(path)])
            elif stat.S_ISDIR(info.st_mode):
                records.append([rel, 'dir', mode])
            elif stat.S_ISREG(info.st_mode):
                digest = hashlib.sha256()
                fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
                with os.fdopen(fd, 'rb') as source:
                    for chunk in iter(lambda: source.read(1 << 20), b''):
                        digest.update(chunk)
                    after = os.fstat(source.fileno())
                if (info.st_ino, info.st_size, info.st_mtime_ns) != (after.st_ino, after.st_size, after.st_mtime_ns):
                    raise RuntimeError('Legacy files changed during import; leave source intact and retry while idle')
                records.append([rel, 'file', mode, info.st_size, digest.hexdigest()])
            # Sockets/FIFOs/devices are transient execution objects, not portable data.
    return sorted(records)


def transient(directory, names):
    return [name for name in names if not (stat.S_ISREG((Path(directory) / name).lstat().st_mode)
            or stat.S_ISDIR((Path(directory) / name).lstat().st_mode)
            or stat.S_ISLNK((Path(directory) / name).lstat().st_mode))]


def set_owner(root, uid, gid):
    for directory, dirs, files in os.walk(root, followlinks=False):
        for name in dirs + files:
            os.chown(Path(directory) / name, uid, gid, follow_symlinks=False)
        os.chown(directory, uid, gid, follow_symlinks=False)


@contextmanager
def effective_owner(uid, gid):
    # The helper runs as root so it can read legacy data. Create destination
    # entries as the application user when the bind mount ignores chown.
    previous_uid, previous_gid = os.geteuid(), os.getegid()
    try:
        os.setegid(gid)
        os.seteuid(uid)
        yield
    finally:
        os.seteuid(previous_uid)
        os.setegid(previous_gid)


def mode_support(root):
    """Measure the destination filesystem; some Windows binds ignore chmod."""
    probe = Path(root) / ('.mode-probe-' + uuid.uuid4().hex)
    probe.mkdir()
    try:
        file = probe / 'file'
        file.touch(exist_ok=False)
        modes = []
        for path, expected in ((file, 0o600), (probe, 0o700)):
            try:
                path.chmod(expected)
                modes.append(stat.S_IMODE(path.stat().st_mode) == expected)
            except OSError:
                modes.append(False)
        return tuple(modes)
    finally:
        shutil.rmtree(probe)


def set_stage_owner(stage, uid, gid):
    try:
        os.chown(stage, uid, gid)
    except PermissionError:
        return False
    info = stage.stat()
    return (info.st_uid, info.st_gid) == (uid, gid)


def comparable_manifest(records, modes):
    # Source manifests are still compared in full before and after copying.
    # Only omit modes that the destination cannot represent.
    return [r[:2] + r[3:] if (r[1] == 'file' and not modes[0] or
            r[1] == 'dir' and not modes[1]) else r for r in records]


def copy_tree_as_owner(source, destination, uid, gid):
    """Copy without following links, creating entries as the container user.

    Windows Docker binds can ignore chown. The source stays readable by the
    root helper, including files that are private to the old container user.
    """
    source, destination = Path(source), Path(destination)
    source_fd = os.open(source, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        parent = os.open(destination.parent, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
    except OSError:
        os.close(source_fd)
        raise
    try:
        with effective_owner(uid, gid):
            os.mkdir(destination.name, 0o700, dir_fd=parent)
        target = os.open(destination.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=parent)
        try:
            def copy_directory(src_fd, dst_fd):
                with os.scandir(src_fd) as entries:
                    for entry in entries:
                        info = entry.stat(follow_symlinks=False)
                        if stat.S_ISLNK(info.st_mode):
                            link = os.readlink(entry.name, dir_fd=src_fd)
                            with effective_owner(uid, gid):
                                os.symlink(link, entry.name, dir_fd=dst_fd)
                        elif stat.S_ISDIR(info.st_mode):
                            with effective_owner(uid, gid):
                                os.mkdir(entry.name, 0o700, dir_fd=dst_fd)
                            child_src = os.open(entry.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=src_fd)
                            try:
                                child_dst = os.open(entry.name, os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW, dir_fd=dst_fd)
                                try:
                                    copy_directory(child_src, child_dst)
                                finally:
                                    os.close(child_dst)
                            finally:
                                os.close(child_src)
                        elif stat.S_ISREG(info.st_mode):
                            file_src = os.open(entry.name, os.O_RDONLY | os.O_NOFOLLOW, dir_fd=src_fd)
                            with os.fdopen(file_src, 'rb') as reader:
                                if not stat.S_ISREG(os.fstat(reader.fileno()).st_mode):
                                    raise RuntimeError('Legacy file changed type during import')
                                with effective_owner(uid, gid):
                                    file_dst = os.open(entry.name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                                                       0o600, dir_fd=dst_fd)
                                with os.fdopen(file_dst, 'wb') as writer:
                                    shutil.copyfileobj(reader, writer, 1 << 20)
                                    writer.flush()
                                    shutil.copystat(reader.fileno(), writer.fileno())
                shutil.copystat(src_fd, dst_fd)
            copy_directory(source_fd, target)
        finally:
            os.close(target)
    finally:
        os.close(parent)
        os.close(source_fd)


def mkdir_as_owner(path, uid, gid):
    parent = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        with effective_owner(uid, gid):
            os.mkdir(path.name, 0o700, dir_fd=parent)
    finally:
        os.close(parent)


def create_as_owner(path, uid, gid):
    parent = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
    try:
        with effective_owner(uid, gid):
            return os.open(path.name, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW,
                           0o600, dir_fd=parent)
    finally:
        os.close(parent)


def prepare_auth_directory(target, uid, gid, platform):
    # Compose creates all containers before health dependencies are satisfied.
    # Create only the empty directories so the CAD worker mounts only its
    # domain-separated key read-only; never give it sessions/settings or all of /data.
    for name in ('auth','cad-auth'):
        auth = Path(target) / 'data' / name
        if auth.is_symlink() or (auth.exists() and not auth.is_dir()):
            raise RuntimeError('Authentication directory is not a safe directory')
        if not auth.exists():
            if platform == 'windows' and os.geteuid() == 0 and auth.parent.stat().st_uid == uid and uid != 0:
                mkdir_as_owner(auth, uid, gid)
            else:
                auth.mkdir(mode=0o700)
        # Windows also executes this helper in Linux. Newly added private
        # directories must receive the configured container user's ownership.
        if platform in ('linux', 'windows') and (auth.stat().st_uid, auth.stat().st_gid) != (uid, gid):
            os.chown(auth, uid, gid)



def prepare_locked(root, sources, uid=1000, gid=1000, platform='linux'):
    root = Path(root)
    if root.is_symlink():
        raise RuntimeError('Persistent root cannot be a symbolic link')
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    target = root / 'storage'
    if target.is_symlink():
        raise RuntimeError('Storage cannot be a symbolic link')
    if target.exists():
        receipt = target / 'migration.json'
        if receipt.is_symlink() or not receipt.is_file():
            raise RuntimeError('Existing storage has no import receipt; refuse to merge or overwrite it')
        data = json.loads(receipt.read_text())
        if data.get('format') != 1 or data.get('status') != 'complete':
            raise RuntimeError('Invalid storage receipt; source volumes remain untouched')
        for name in ('data', 'home'):
            if (target / name).is_symlink() or not (target / name).is_dir():
                raise RuntimeError('Storage directory is missing or symbolic; refuse empty reinitialization')
        if platform in ('linux', 'windows') and (target.stat().st_uid, target.stat().st_gid) != (uid, gid):
            set_owner(target, uid, gid)
        prepare_auth_directory(target, uid, gid, platform)
        return {'status': 'existing', 'root': str(target)}
    stage = root / ('.storage-import-' + uuid.uuid4().hex)
    stage.mkdir(mode=0o700)
    modes = mode_support(stage) if platform == 'windows' else (True, True)
    owner_supported = set_stage_owner(stage, uid, gid) if platform == 'windows' else True
    windows_bind = platform == 'windows' and (not all(modes) or not owner_supported)
    if windows_bind:
        # A Windows bind may accept chown without applying it. Create the empty
        # stage as the application user if ownership cannot be changed.
        if (stage.stat().st_uid, stage.stat().st_gid) != (uid, gid):
            stage.rmdir()
            mkdir_as_owner(stage, uid, gid)
        if (stage.stat().st_uid, stage.stat().st_gid) != (uid, gid):
            raise RuntimeError('Destination cannot create files as the application user')
    proof = {'format': 1, 'status': 'complete', 'createdAt': int(time.time()), 'sources': {}}
    for name in ('data', 'home'):
        destination = stage / name
        source = sources.get(name)
        if source:
            source = Path(source)
            before = manifest(source)
            if windows_bind:
                copy_tree_as_owner(source, destination, uid, gid)
            else:
                shutil.copytree(source, destination, symlinks=True, ignore=transient)
            after = manifest(destination)
            if manifest(source) != before or comparable_manifest(after, modes) != comparable_manifest(before, modes):
                raise RuntimeError('Import checksum/mode/link comparison failed; source and staging preserved')
        else:
            if windows_bind:
                mkdir_as_owner(destination, uid, gid)
            else:
                destination.mkdir(mode=0o700)
            before = []
        destination.chmod(0o700)
        digest = hashlib.sha256(json.dumps(before, ensure_ascii=True, separators=(',', ':')).encode()).hexdigest()
        proof['sources'][name] = {'imported': bool(source), 'entries': len(before), 'manifestSHA256': digest}
    receipt = stage / 'migration.json'
    if windows_bind:
        receipt_fd = create_as_owner(receipt, uid, gid)
        output_file = os.fdopen(receipt_fd, 'w')
    else:
        output_file = receipt.open('x')
    with output_file as output:
        json.dump(proof, output, indent=2)
        output.write('\n')
        output.flush()
        os.fsync(output.fileno())
    receipt.chmod(0o600)
    # Windows launchers also run this helper inside a Linux container. Docker
    # Desktop can preserve POSIX ownership on bind mounts, including mode 0700.
    if platform in ('linux', 'windows') and not windows_bind:
        set_owner(stage, uid, gid)
    # A single rename commits both trees and their receipt together. Interrupted
    # imports remain separate staging folders; never resume by mixing old/new data.
    os.rename(stage, target)
    prepare_auth_directory(target, uid, gid, platform)
    return {'status': 'imported', 'root': str(target), 'sources': proof['sources']}


def prepare(root, sources, uid=1000, gid=1000, platform='linux'):
    root = Path(root)
    if root.is_symlink():
        raise RuntimeError('Persistent root cannot be a symbolic link')
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    fd = os.open(root / '.prepare.lock', os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, 'w') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        return prepare_locked(root, sources, uid, gid, platform)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--root', default='/persist')
    parser.add_argument('--uid', type=int, default=1000)
    parser.add_argument('--gid', type=int, default=1000)
    parser.add_argument('--platform', default='linux')
    parser.add_argument('--data')
    parser.add_argument('--home')
    parser.add_argument('--seed-home', action='store_true')
    args = parser.parse_args()
    home_source = args.home or ('/home/aide' if args.seed_home else None)
    print(json.dumps(prepare(args.root, {'data': args.data, 'home': home_source}, args.uid, args.gid, args.platform)))
