"""Select the pinned, redistributable client shipped with the checkout.

The issuer, device credentials, grants and encrypted product cores never enter
the source tree or the desktop build.
"""
import contextlib
import hashlib
import http.client
import json
import re
import runpy
import shutil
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
# Use launchd for supervision while Aide is open, not login auto-start.
PLIST = BASE / (LABEL + '.plist')
LOGIN_PLIST = Path.home() / 'Library/LaunchAgents' / PLIST.name
HERE = Path(__file__).resolve().parent
COMPONENTS = HERE / 'components'
RUNTIMES = {
    'pp-core-darwin-amd64': '558a99357ed11eb6f42a5d07ac066e395e2098f7c91d63d24ee9e27da156e0ea',
    'pp-core-darwin-arm64': 'a08c1d57cc96256435a1b39fb038924c3e09d8a7ae92e8dd869585c65b77d969',
    'pp-core-linux-amd64': '433d9db2bd9898910df2a86115219b698dd39f11bccee5c6e2f54ad9d1a3d005',
    'pp-core-linux-arm64': '3eddbd2c61d976e8bc4117eee98e1598186b79116ee2a83d93c2219b7d1378f0',
    'pp-core-windows-amd64.exe': 'a668344e92c4c40a54574ab06ab905b829072876635b377ed6639dc5f3a57c1d',
    'pp-core-windows-arm64.exe': 'bd3c9049d980345133ec79b2cc40bfac6ec6a5bee3cabc7359ed7162d50b4e15',
}


def runtime_name(system=None, arch=None):
    system = (system or platform.system()).lower()
    arch = (arch or platform.machine()).lower()
    system = {'ubuntu': 'linux', 'macos': 'darwin'}.get(system, system)
    arch = {'x86_64': 'amd64', 'x64': 'amd64', 'aarch64': 'arm64'}.get(arch, arch)
    name = f'pp-core-{system}-{arch}' + ('.exe' if system == 'windows' else '')
    if name not in RUNTIMES:
        raise ValueError(f'Unsupported license runtime target {system}/{arch}')
    return name


def checked(path):
    expected = RUNTIMES[path.name]
    if (path.parent.is_symlink() or path.is_symlink() or not path.is_file()
            or path.stat().st_size > 64 << 20):
        raise ValueError(f'Missing or invalid bundled runtime {path.name}')
    raw = path.read_bytes()
    if hashlib.sha256(raw).hexdigest() != expected:
        raise ValueError(f'Unexpected license runtime digest for {path.name}')
    return raw


def payload(system=None, arch=None):
    return checked(COMPONENTS / runtime_name(system, arch))


def notices():
    source = COMPONENTS / 'NOTICE.txt'
    if source.is_symlink() or not source.is_file() or not source.stat().st_size:
        raise ValueError('Missing license runtime notices')
    return source.read_bytes()


def stage(scripts, target):
    # A full/offline image identifies the CPU, not the OS of the target desktop.
    # Windows receives its runtime inside the launcher PE.
    system, arch = target.replace('/', '-').split('-', 1)
    systems = ('darwin', 'linux') if system == 'full' else (system,)
    names = [runtime_name(os_name, arch) for os_name in systems]
    directory = scripts / 'components'
    directory.mkdir(parents=True, exist_ok=True)
    if directory.is_symlink():
        raise ValueError('Refusing symlink')
    for name in names:
        atomic(directory / name, checked(COMPONENTS / name), 0o755)
    atomic(directory / 'NOTICE.txt', notices(), 0o644)
    for script in ('license_component.py', 'license-component-control.sh', 'license_linux.py'):
        if script == 'license_linux.py' and not any('linux-' in name for name in names):
            continue
        shutil.copy2(HERE / script, scripts / script)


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
    if bundles.is_symlink() or BASE.resolve() not in bundles.resolve().parents:
        raise ValueError('External component directory')
    bundles.mkdir(exist_ok=True, mode=0o700)
    command = [str(program), '--bundle-dir', str(bundles), '--connection',
               str(BASE / 'bridge/connection.json'), '--listen', '127.0.0.1:0',
               '--plugins-dir', str(root / 'plugins')]
    for key, value in pairs:
        if key in ('--compare-workspace', '--compare-reference'):
            command.extend((key, value))
    # A desktop upgrade swaps the entire .app. A process mapped to the removed
    # copy can still answer health checks but macOS may deny it access to iCloud
    # manifests. Detect replacement even when the path and pinned hash match.
    executable = program.stat()
    # The workbench waits for these calls. Background throttling also affects
    # the Keychain helper and can exhaust the caller's deadline under load.
    return {'Label': LABEL, 'ProgramArguments': command, 'RunAtLoad': True,
            'KeepAlive': True, 'ThrottleInterval': 5, 'ProcessType': 'Standard',
            'WorkingDirectory': str(BASE), 'Umask': 0o077,
            'EnvironmentVariables': {'AIDE_COMPONENT_SHA256': RUNTIMES[program.name],
                                     'AIDE_COMPONENT_FILE_ID': f'{executable.st_dev}:{executable.st_ino}'},
            'StandardErrorPath': str(BASE / 'service-error.log'),
            'StandardOutPath': str(BASE / 'service.log')}


def healthy(base=None, *, require_idle=False):
    base = base or BASE
    try:
        if (base / 'bridge').is_symlink() or (base / 'bridge/connection.json').is_symlink():
            return False
        bridge = json.loads((base / 'bridge/connection.json').read_bytes())
        endpoint = re.fullmatch(r'http://127\.0\.0\.1:([0-9]{1,5})', bridge.get('endpoint', ''))
        if not endpoint or bridge.get('managedProtocol') != 1 or not bridge.get('token'):
            return False
        conn = http.client.HTTPConnection('127.0.0.1', int(endpoint[1]), timeout=3)
        try:
            conn.request('POST', '/v1/license/health', b'{}',
                         {'Authorization': 'Bearer ' + bridge['token'], 'Content-Type': 'application/json'})
            res = conn.getresponse()
            reply = json.loads(res.read(8192))
            result = reply.get('result', {})
            if res.status != 200 or reply.get('ok') is not True or result.get('managedProtocol') != 1:
                return False
            if not require_idle:
                return True
            queues = result.get('business')
            return (isinstance(queues, dict) and bool(queues) and
                    all(q.get('running') == 0 and q.get('waiting') == 0 for q in queues.values()))
        finally:
            conn.close()
    except (OSError, ValueError, TypeError, AttributeError, http.client.HTTPException):
        return False


def mac_program(root):
    # A compiled desktop runs its sealed helper in place. The launcher ZIP
    # can also be used on a Mac without a compiled desktop.
    desktop = runpy.run_path(str(HERE / 'build-macos-desktop.py'))
    app = desktop['current_app'](root)
    if app:
        desktop['verified_app'](app)
        directory = app / 'Contents/Helpers'
    else:
        directory = COMPONENTS
    program = directory / runtime_name('darwin')
    checked(program)
    if not os.access(program, os.X_OK):
        raise ValueError('License runtime is not executable')
    return program


def mac_registration(root):
    # Migrate only this launcher's legacy auto-login job. Never unregister
    # another checkout using the same per-user device store.
    if PLIST.is_symlink() or LOGIN_PLIST.is_symlink():
        raise ValueError('Refusing symlink')
    if PLIST.exists() and LOGIN_PLIST.exists():
        raise ValueError('Multiple license service configurations')
    path = LOGIN_PLIST if LOGIN_PLIST.exists() else PLIST
    old = path.read_bytes() if path.exists() else None
    prior = plistlib.loads(old) if old else {}
    if old:
        args = prior.get('ProgramArguments', [])
        pairs = dict(zip(args[1::2], args[2::2]))
        if (prior.get('Label') != LABEL or not args or len(args) % 2 == 0
                or pairs.get('--connection') != str(BASE / 'bridge/connection.json')
                or pairs.get('--plugins-dir') != str(root / 'plugins')):
            raise ValueError('License service belongs to a different installation')
    return path, old, prior


def wait_idle(timeout=60):
    deadline = time.monotonic() + timeout
    while not healthy(BASE, require_idle=True):
        if time.monotonic() >= deadline:
            raise RuntimeError('Cannot confirm license service is idle, keeping the current process')
        time.sleep(.3)


def verify_mac_job(service, path, prior):
    if not prior:
        raise ValueError('Cannot identify license service')
    # launchd canonicalizes spelling on case-insensitive APFS volumes.
    job = subprocess.check_output(['/bin/launchctl', 'print', service], timeout=5,
                                  stderr=subprocess.DEVNULL, text=True)
    reported = next((line.strip()[7:] for line in job.splitlines()
                     if line.strip().startswith('path = ')), '')
    candidate = Path(reported)
    try:
        if (candidate.is_absolute() and not candidate.is_symlink()
                and candidate.parent.samefile(path.parent) and candidate.samefile(path)):
            return
    except OSError:
        pass
    raise ValueError('Unknown license service registration')


def stop_mac(root):
    path, old, prior = mac_registration(root)
    service = 'gui/' + str(os.getuid()) + '/' + LABEL
    if launch('print', service):
        verify_mac_job(service, path, prior)
        wait_idle()
        launch('bootout', service, required=True)
        for _ in range(100):
            if not launch('print', service) and not (BASE / 'bridge/connection.json').exists():
                break
            time.sleep(.1)
        else:
            raise RuntimeError('License service stop timed out')
    if old and path == LOGIN_PLIST:
        atomic(PLIST, old, 0o600)
        path.unlink()


def activate_mac(root, program):
    domain = 'gui/' + str(os.getuid())
    if (BASE / 'bridge').is_symlink() or program.is_symlink():
        raise ValueError('Refusing symlink')
    (BASE / 'bridge').mkdir(mode=0o700, exist_ok=True)
    path, old, prior = mac_registration(root)
    spec = configuration(root, program, prior)
    service = domain + '/' + LABEL
    registered = launch('print', service)
    if registered:
        verify_mac_job(service, path, prior)
    if registered and (BASE / 'bridge/connection.json').is_file():
        if path == PLIST and prior == spec and healthy(BASE):
            return
        # Older clients did not expose queue counters. Keep their existing
        # upgrade path, but wait for this runtime's calls before rebinding it.
        if prior.get('EnvironmentVariables', {}).get('AIDE_COMPONENT_SHA256') == RUNTIMES[program.name]:
            wait_idle()
    if old and (prior != spec or path != PLIST):
        atomic(BASE / 'previous-service.plist', old, 0o600)
    if registered:
        launch('bootout', service, required=True)
    try:
        # The client retires its own short-lived descriptor under the device
        # lock. Never remove the device lock, credentials or grants here.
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
        launch('bootstrap', domain, str(PLIST), required=True)
        # A cold application may be loading several legacy encrypted cores.
        # Use a wall-clock deadline and a cheap, authenticated readiness probe.
        deadline = time.monotonic() + 60
        while time.monotonic() < deadline:
            if healthy(BASE):
                if path == LOGIN_PLIST:
                    path.unlink()
                return
            time.sleep(.3)
        raise RuntimeError('Runtime not ready')
    except BaseException:
        launch('bootout', service)
        if not old or path != PLIST:
            PLIST.unlink(missing_ok=True)
        if old:
            atomic(path, old, 0o600)
            if registered:
                launch('bootstrap', domain, str(path))
        raise


def main():
    if sys.argv[1:] == ['verify']:
        payload()
        if sys.platform == 'linux' and not os.access(COMPONENTS / runtime_name(), os.X_OK):
            raise ValueError('The bundled Linux license runtime must be executable')
        notices()
        return
    if sys.argv[1:] == ['verify-all']:
        for name in RUNTIMES:
            checked(COMPONENTS / name)
        notices()
        return
    if len(sys.argv) == 4 and sys.argv[1] == 'stage':
        stage(Path(sys.argv[2]), sys.argv[3])
        return
    stop = sys.argv[1:] == ['stop']
    if sys.argv[1:] and not stop:
        raise ValueError('Unknown license component arguments')
    root = HERE.parent
    if sys.platform == 'linux':
        import license_linux
        (license_linux.stop if stop else license_linux.start)(root)
        return
    if sys.platform != 'darwin':
        raise ValueError('Use the native Windows launcher')
    import fcntl
    if stop and not BASE.exists():
        return
    program = None if stop else mac_program(root)
    if BASE.is_symlink() or (BASE / '.installer.lock').is_symlink():
        raise ValueError('Refusing symlink')
    BASE.mkdir(mode=0o700, exist_ok=True, parents=True)
    with (BASE / '.installer.lock').open('a') as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        if stop:
            stop_mac(root)
        else:
            activate_mac(root, program)


if __name__ == '__main__':
    try:
        main()
    except Exception as exc:
        print('Aide 内置授权组件操作未完成。', str(exc) if isinstance(exc, ValueError)
              else type(exc).__name__, file=sys.stderr)
        sys.exit(1)
