"""Manage the signed commercial runtime in the current macOS login session.

Only the pinned public runtime enters the desktop. The issuer, permits, device
state and encrypted product downloads always stay outside the application.
"""
import contextlib
import fcntl
import gzip
import hashlib
import http.client
import re
import json
import os
from pathlib import Path
import platform
import plistlib
import subprocess
import sys
import tempfile
import time

LABEL = 'com.skyelan.aide.pp-offline-license'
BASE = Path.home() / 'Library/Application Support/aide/pp-offline-license'
PLIST = Path.home() / 'Library/LaunchAgents' / (LABEL + '.plist')
RESOURCE = Path.home() / 'Applications/Aide.app/Contents/Resources'
DOMAIN = 'gui/' + str(os.getuid())
RUNTIMES = {
    'arm64': ('pp-core-darwin-arm64', '5cf2d969e725ff4411f9c201252312a32f48aa892eb940d765fe830a1ada983e'),
}


def checked(path, expected, compressed=False):
    if path.is_symlink() or not path.is_file() or path.stat().st_size > 64 << 20:
        return None
    with (gzip.open if compressed else open)(path, 'rb') as f:
        raw = f.read((64 << 20) + 1)
    if hashlib.sha256(raw).hexdigest() != expected:
        raise ValueError('Unexpected license component digest')
    return raw


def payload():
    spec = RUNTIMES.get(platform.machine())
    if not spec:
        return None
    name, checksum = spec
    for source in (Path(__file__).parent / 'components' / name, BASE / 'distribution' / name):
        try:
            raw = checked(source, checksum)
        except (ValueError, OSError):
            continue
        if raw:
            return raw
    embedded = RESOURCE / (name + '.gz')
    if embedded.exists():
        # Previous desktop builds may carry a different approved version.
        try:
            return checked(embedded, checksum, compressed=True)
        except (ValueError, OSError):
            return None
    return None


def atomic(path, data, mode):
    if path.is_symlink():
        raise ValueError('Refusing symlink')
    fd, temp = tempfile.mkstemp(dir=path.parent)
    try:
        with os.fdopen(fd, 'wb') as f:
            os.fchmod(fd, mode)
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        os.replace(temp, path)
    finally:
        with contextlib.suppress(FileNotFoundError):
            os.unlink(temp)


def launch(*args, required=False):
    return subprocess.run(['/bin/launchctl', *args], check=required, timeout=20,
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL).returncode == 0


def configuration(root, program, previous):
    args = previous.get('ProgramArguments', [])[1:]
    allowed = {'--compare-workspace', '--compare-reference', '--bundle-dir', '--listen', '--connection', '--plugins-dir'}
    if len(args) % 2 or any(key not in allowed for key in args[::2]):
        raise ValueError('Unrecognized configuration, keeping previous service')
    pairs = list(zip(args[::2], args[1::2]))
    bundles = Path(dict(pairs).get('--bundle-dir', BASE / 'core'))
    if BASE.resolve() not in bundles.resolve().parents:
        raise ValueError('External component directory')
    bundles.mkdir(exist_ok=True, mode=0o700)
    command = [str(program), '--bundle-dir', str(bundles), '--connection',
               str(BASE / 'bridge/connection.json'), '--listen', '127.0.0.1:0',
               '--plugins-dir', str(root / 'plugins')]
    for key, value in pairs:
        if key in ('--compare-workspace', '--compare-reference'):
            command.extend((key, value))
    return {'Label': LABEL, 'ProgramArguments': command, 'RunAtLoad': True,
            'KeepAlive': True, 'ThrottleInterval': 5, 'ProcessType': 'Background',
            'WorkingDirectory': str(BASE), 'Umask': 0o077,
            'StandardErrorPath': str(BASE / 'service-error.log'),
            'StandardOutPath': str(BASE / 'service.log')}


def healthy():
    try:
        bridge = json.loads((BASE / 'bridge/connection.json').read_bytes())
        endpoint = re.fullmatch(r'http://127\.0\.0\.1:([0-9]{1,5})', bridge.get('endpoint', ''))
        if not endpoint or bridge.get('managedProtocol') != 1 or not bridge.get('token'):
            return False
        conn = http.client.HTTPConnection('127.0.0.1', int(endpoint[1]), timeout=3)
        try:
            conn.request('POST', '/v1/license/health', b'{}',
                         {'Authorization': 'Bearer ' + bridge['token'], 'Content-Type': 'application/json'})
            res = conn.getresponse()
            reply = json.loads(res.read(8192))
            return (res.status == 200 and reply.get('ok') is True and
                    reply.get('result', {}).get('managedProtocol') == 1)
        finally:
            conn.close()
    except (OSError, ValueError, http.client.HTTPException):
        return False


def install(root, data):
    name, checksum = RUNTIMES[platform.machine()]
    program = BASE / 'managed' / checksum / name
    for path in [BASE / 'bridge', BASE / 'managed', program.parent, PLIST.parent]:
        if path.is_symlink():
            raise ValueError('Refusing symlink')
        path.mkdir(mode=0o700, exist_ok=True)
    if PLIST.is_symlink() or program.is_symlink():
        raise ValueError('Refusing symlink')
    old = PLIST.read_bytes() if PLIST.exists() else None
    prior = plistlib.loads(old) if old else {}
    if prior and prior.get('Label') != LABEL:
        raise ValueError('Unexpected LaunchAgent')
    spec = configuration(root, program, prior)
    if not program.is_file() or hashlib.sha256(program.read_bytes()).hexdigest() != checksum:
        atomic(program, data, 0o700)
    service = DOMAIN + '/' + LABEL
    registered = launch('print', service)
    if prior == spec and registered and (BASE / 'bridge/connection.json').is_file():
        # A busy service may decline a status check while it is processing
        # licensed work. launchd handles recovery without killing live calls.
        return
    if old and prior != spec:
        atomic(BASE / 'previous-service.plist', old, 0o600)
    if registered:
        launch('bootout', service, required=True)
    try:
        # Never change credentials or permits. Only the old process's short-lived
        # connection descriptor is removed, after launchd has unregistered it.
        for _ in range(50):
            if not launch('print', service):
                break
            time.sleep(.1)
        else:
            raise RuntimeError('Service stop timed out')
        for _ in range(50):
            if not (BASE / 'runtime.lock').exists() or (BASE / 'runtime.lock/managed').is_dir():
                break
            time.sleep(.1)
        else:
            raise RuntimeError('Legacy service still holds the device lock')
        atomic(PLIST, plistlib.dumps(spec), 0o600)
        launch('bootstrap', DOMAIN, str(PLIST), required=True)
        # A cold application may be loading several legacy encrypted cores.
        # Use a wall-clock deadline and a cheap, authenticated readiness probe.
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            if healthy():
                return
            time.sleep(.3)
        raise RuntimeError('Runtime not ready')
    except BaseException:
        launch('bootout', service)
        if old:
            atomic(PLIST, old, 0o600)
            if registered:
                launch('bootstrap', DOMAIN, str(PLIST))
        else:
            PLIST.unlink(missing_ok=True)
        raise


def main():
    if sys.platform != 'darwin' or platform.machine() not in RUNTIMES:
        return
    data = payload()
    if not data:
        return
    if len(sys.argv) == 3 and sys.argv[1] == 'stage':
        dest = Path(sys.argv[2]) / 'components'
        dest.mkdir(exist_ok=True)
        atomic(dest / RUNTIMES[platform.machine()][0], data, 0o700)
        return
    if BASE.is_symlink() or (BASE / '.installer.lock').is_symlink():
        raise ValueError('Refusing symlink')
    BASE.mkdir(mode=0o700, exist_ok=True, parents=True)
    with (BASE / '.installer.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        install(Path(__file__).resolve().parents[1], data)


if __name__ == '__main__':
    try:
        main()
    except Exception as exc:
        print('Aide 授权组件更新未完成，已保留原有授权。', type(exc).__name__, file=sys.stderr)
        sys.exit(1)
