"""Run the shipped Linux client as the desktop user, outside the container.

Docker Desktop forwards host.docker.internal to loopback. Native Docker Engine
does not. In that case use only the engine's local bridge gateway, forward to
one fixed loopback port and admit only this installation's Aide container.
The client still authenticates every request with the private bridge token.
"""
import contextlib
import fcntl
import ipaddress
import json
import os
from pathlib import Path
import re
import selectors
import signal
import socket
import socketserver
import struct
import subprocess
import sys
import threading
import time

import license_component as client


def base_dir():
    home = Path(os.environ.get('XDG_CONFIG_HOME') or Path.home() / '.config')
    if not home.is_absolute():
        raise ValueError('XDG_CONFIG_HOME must be absolute')
    return home / 'aide/pp-offline-license'


def docker(*args):
    return subprocess.check_output([os.environ.get('DOCKER_BIN') or 'docker', *args],
                                   text=True, timeout=5, stderr=subprocess.DEVNULL).strip()


def gateway():
    if docker('info', '--format', '{{.OperatingSystem}}') == 'Docker Desktop':
        return None
    network = json.loads(docker('network', 'inspect', 'bridge'))[0]
    interface = network['Options'].get('com.docker.network.bridge.name', 'docker0')
    if (network['Driver'] != 'bridge' or network['Scope'] != 'local'
            or not re.fullmatch('[A-Za-z0-9_.-]{1,15}', interface)
            or not (Path('/sys/class/net') / interface / 'bridge').is_dir()):
        raise ValueError('Local Docker bridge required')
    # SIOCGIFADDR verifies that the reported gateway belongs to this bridge.
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as probe:
        address = fcntl.ioctl(probe, 0x8915, struct.pack('256s', interface.encode()))[20:24]
    ip = ipaddress.IPv4Address(address)
    allowed = {item.get('Gateway') for item in network['IPAM']['Config']}
    if str(ip) not in allowed or ip.is_loopback or ip.is_unspecified or not ip.is_private:
        raise ValueError('Unsupported Docker bridge address')
    return str(ip)


def authorized_peer(root, address):
    try:
        ids = docker('ps', '-q', '--filter', 'label=com.docker.compose.service=aide',
                     '--filter', 'label=com.docker.compose.project.working_dir=' + str(root)).split()
        if not ids or not all(re.fullmatch('[0-9a-f]{12,64}', cid) for cid in ids):
            return False
        template = '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}'
        return address in docker('inspect', '--format', template, *ids).split()
    except (OSError, subprocess.SubprocessError):
        return False


class Forward(socketserver.BaseRequestHandler):
    def handle(self):
        if not authorized_peer(self.server.root, self.client_address[0]):
            return
        with contextlib.suppress(OSError), socket.create_connection(
                ('127.0.0.1', self.server.server_address[1]), timeout=5) as upstream:
            with selectors.DefaultSelector() as selector:
                for src, dest in [(self.request, upstream), (upstream, self.request)]:
                    src.settimeout(100)
                    selector.register(src, selectors.EVENT_READ, dest)
                while events := selector.select(100):
                    for key, _ in events:
                        data = key.fileobj.recv(65536)
                        if not data:
                            return
                        key.data.sendall(data)


class Bridge(socketserver.ThreadingTCPServer):
    daemon_threads = True
    allow_reuse_address = True

    def __init__(self, root, address, port):
        self.root = root
        self.slots = threading.BoundedSemaphore(16)
        super().__init__((address, port), Forward)

    def verify_request(self, request, address):
        return self.slots.acquire(blocking=False)

    def process_request_thread(self, request, address):
        try:
            super().process_request_thread(request, address)
        finally:
            self.slots.release()


def serve(root, base):
    program = client.COMPONENTS / client.runtime_name('linux')
    client.checked(program)
    gateway_ip = gateway()
    connection = base / 'bridge/connection.json'
    ready = base / 'supervisor.ready'
    ready.unlink(missing_ok=True)
    child = subprocess.Popen([program, '--plugins-dir', root / 'plugins', '--bundle-dir', base / 'core',
                              '--connection', connection, '--listen', '127.0.0.1:0'])
    try:
        signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
        deadline = time.monotonic() + 60
        while not client.healthy(base):
            if child.poll() is not None or time.monotonic() >= deadline:
                raise RuntimeError('Check the desktop Secret Service and license runtime')
            time.sleep(.25)
        if child.poll() is not None:
            return
        port = int(json.loads(connection.read_bytes())['endpoint'].rsplit(':', 1)[1])
        with contextlib.ExitStack() as stack:
            if gateway_ip:
                relay = stack.enter_context(Bridge(root, gateway_ip, port))
                relay.timeout = 1
            client.atomic(ready, str(port).encode(), 0o600)
            if not gateway_ip:
                child.wait()
            else:
                while child.poll() is None:
                    relay.handle_request()
    finally:
        ready.unlink(missing_ok=True)
        if child.poll() is None:
            child.terminate()
            child.wait(timeout=10)


def start(root):
    base = base_dir()
    for path in [base, base / 'bridge', base / 'core']:
        if path.is_symlink():
            raise ValueError('Refusing symlink in license configuration')
        path.mkdir(mode=0o700, exist_ok=True, parents=True)
    client.payload('linux')
    # Hand the supervisor a private, inherited lock. No PID guesses or killing
    # processes when another launcher starts or an active service is busy.
    with contextlib.ExitStack() as stack:
        def private(name):
            fd = os.open(base / name, os.O_CREAT | os.O_APPEND | os.O_WRONLY | os.O_NOFOLLOW, 0o600)
            stack.callback(os.close, fd)
            return fd

        lock = private('supervisor.lock')
        child = None
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            pass
        else:
            (base / 'supervisor.ready').unlink(missing_ok=True)
            child = subprocess.Popen([sys.executable, str(Path(__file__).resolve()), str(lock)],
                                     stdin=subprocess.DEVNULL, stdout=private('service.log'),
                                     stderr=subprocess.STDOUT, pass_fds=(lock,), start_new_session=True)
        deadline = time.monotonic() + 70
        while time.monotonic() < deadline:
            if child and child.poll() is not None:
                break
            if (base / 'supervisor.ready').is_file() and client.healthy(base):
                return
            time.sleep(.25)
        raise RuntimeError('Check the Linux Secret Service, Docker bridge and service.log')


if __name__ == '__main__':
    os.umask(0o077)
    fd = int(sys.argv[1])
    os.set_inheritable(fd, False)
    if not os.path.samestat(os.fstat(fd), (base_dir() / 'supervisor.lock').stat()):
        raise ValueError('Invalid supervisor lock')
    fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
    serve(Path(__file__).resolve().parents[1], base_dir())
