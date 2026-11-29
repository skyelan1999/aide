#!/usr/bin/env python3
"""Real GTK/WebKitGTK smoke under Xvfb using only an isolated HTTPS fixture."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib import util
from pathlib import Path
import hashlib
import ssl
import subprocess
import tempfile
import threading
import sys

from gi import require_version
require_version('Gtk', '3.0')
from gi.repository import GLib, Gtk


def main():
    mode = sys.argv[1]
    assert mode in ('valid', 'mismatch')
    sys.argv[1:] = []
    spec = util.spec_from_file_location('desktop', Path(__file__).with_name('linux-desktop.py'))
    desktop = util.module_from_spec(spec)
    spec.loader.exec_module(desktop)
    observed_request = threading.Event()
    observed_ready = threading.Event()
    rejected = []
    token = 'fake-fixture-token-12345'

    def stop():
        Gtk.main_quit()
        return False

    class Fixture(BaseHTTPRequestHandler):
        def do_GET(self):
            observed_request.set()
            if self.path == '/ready':
                observed_ready.set()
                GLib.idle_add(stop)
            body = (b'<!doctype html><meta charset=utf-8><title>Aide fixture</title>'
                    + f"<script>if(location.hash==='#token={token}')fetch('/ready')</script>".encode())
            self.send_response(200)
            self.send_header('Content-Type', 'text/html')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with tempfile.TemporaryDirectory() as tmp:
        cert, key = Path(tmp) / 'cert.pem', Path(tmp) / 'key.pem'
        subprocess.run(['openssl', 'req', '-new', '-x509', '-newkey', 'rsa:2048', '-nodes',
                        '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost',
                        '-keyout', str(key), '-out', str(cert)], check=True, capture_output=True)
        with ThreadingHTTPServer(('127.0.0.1', 0), Fixture) as server:
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(cert, key)
            server.socket = context.wrap_socket(server.socket, server_side=True)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            digest = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
            desktop.session_info = lambda: {'origin': f'https://localhost:{server.server_port}',
                                            'token': token,
                                            'certificateSHA256': digest if mode == 'valid' else '0' * 64}

            def finish_on_error():
                if any(isinstance(child, Gtk.Label) and 'identity verification failed' in child.get_text()
                       for window in Gtk.Window.list_toplevels() for child in window.get_children()):
                    rejected.append(True)
                    return stop()
                return True

            if mode == 'mismatch':
                GLib.timeout_add(100, finish_on_error)
            GLib.timeout_add_seconds(15, stop)
            result = desktop.main()
            server.shutdown()
            actual = (result, observed_request.is_set(), observed_ready.is_set(), bool(rejected))
            expected = (0, True, True, False) if mode == 'valid' else (1, False, False, True)
            assert actual == expected, actual
    print(f'PASS GTK/WebKitGTK native HTTPS smoke: {mode}')


if __name__ == '__main__':
    main()
