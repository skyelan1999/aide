#!/usr/bin/env python3
"""Real GTK/WebKitGTK smoke under Xvfb using only an isolated HTTPS fixture."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib import util
from pathlib import Path
import hashlib
import json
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
    assert mode in ('valid', 'mismatch', 'settings')
    sys.argv[1:] = []
    spec = util.spec_from_file_location('desktop', Path(__file__).with_name('linux-desktop.py'))
    desktop = util.module_from_spec(spec)
    spec.loader.exec_module(desktop)
    observed_request = threading.Event()
    observed_ready = threading.Event()
    rejected = []
    current_phase = ['write']
    seen = []
    selected_names = []
    settings_init = Path(__file__).resolve().parent.parent / 'internal/server/web/settings-init.js'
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
            if mode == 'settings':
                if self.path == '/prefs-confirmed':
                    seen.append('prefs-confirmed')
                    self.respond(b'OK', 'text/plain')
                    return
                if self.path == '/settings-init.js':
                    self.respond(settings_init.read_bytes(), 'application/javascript')
                    return
                if self.path == '/fixture.json':
                    self.respond(b'{"export":"http"}', 'application/octet-stream', 'fixture.json')
                    return
                body = (b'<!doctype html><meta charset=utf-8><script src="/settings-init.js"></script>'
                        b'<a id="dl" href="/fixture.json" download>export</a><script>')
                if current_phase[0] == 'write':
                    body += b"""window.aideUI.set('theme', 'dark');window.aideUI.set('language','en');
                        window.aideUI.set('keybindings',{settings:'Ctrl+Comma'});window.aideUI.set('fileLineNumbers',false);
                        setTimeout(()=>document.getElementById('dl').click(),150);"""
                else:
                    body += b"""if (window.aideUI.get('theme') === 'dark' && window.aideUI.get('language') === 'en'
                         && window.aideUI.get('keybindings')?.settings === 'Ctrl+Comma' && window.aideUI.get('fileLineNumbers') === false)
                         fetch('/prefs-confirmed');
                         setTimeout(()=>{const a=document.createElement('a');
                         a.download='fixture-blob.json';a.href=URL.createObjectURL(new Blob(['{"export":"blob"}']));
                         document.body.append(a);a.click();},150);"""
                self.respond(body+b'</script>', 'text/html')
                return
            body = (b'<!doctype html><meta charset=utf-8><title>Aide fixture</title>'
                    + f"<script>if(location.hash==='#token={token}')fetch('/ready')</script>".encode())
            self.respond(body, 'text/html')

        def respond(self, body, content_type, attachment=None):
            self.send_response(200)
            self.send_header('Content-Type', content_type)
            if attachment:
                self.send_header('Content-Disposition', f'attachment; filename="{attachment}"')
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
                                            'certificateSHA256': digest if mode != 'mismatch' else '0' * 64}

            def finish_on_error():
                if any(isinstance(child, Gtk.Label) and 'identity verification failed' in child.get_text()
                       for window in Gtk.Window.list_toplevels() for child in window.get_children()):
                    rejected.append(True)
                    return stop()
                return True

            if mode == 'settings':
                prefs = Path(tmp) / 'private' / 'ui.json'
                download = Path(tmp) / 'test-export.json'
                desktop.preferences_path = lambda: prefs

                def select(_, __, name):
                    selected_names.append(name)
                    return str(download) if current_phase[0] == 'write' else None

                desktop.choose_download = select
                def await_done():
                    if current_phase[0] == 'write':
                        if (not prefs.exists() or not download.exists() or
                                download.read_bytes() != b'{"export":"http"}'):
                            return True
                    elif not (seen and 'fixture-blob.json' in selected_names):
                        return True
                    for window in Gtk.Window.list_toplevels():
                        if window.get_title() == 'Aide · AI Workspace':
                            window.destroy()
                            return False
                    return True

                for phase in ('write', 'restore'):
                    current_phase[0] = phase
                    tick = GLib.timeout_add(100, await_done)
                    stop_task = GLib.timeout_add_seconds(12, stop)
                    assert desktop.main() == 0
                    if GLib.MainContext.default().find_source_by_id(tick):
                        GLib.source_remove(tick)
                    if GLib.MainContext.default().find_source_by_id(stop_task):
                        GLib.source_remove(stop_task)
                    for window in Gtk.Window.list_toplevels():
                        if window.get_title() == 'Aide · AI Workspace':
                            window.destroy()
                assert json.loads(prefs.read_text()) == {'theme':'dark','language':'en',
                    'palette':'modern','background':'studio','backgroundStrength':22,
                    'keybindings':{'settings':'Ctrl+Comma'},'fileLineNumbers':False}
                assert download.read_bytes() == b'{"export":"http"}'
                assert seen == ['prefs-confirmed']
                assert selected_names == ['fixture.json', 'fixture-blob.json'], selected_names
                assert not (Path(tmp) / 'fixture-blob.json').exists()
                print('PASS GTK/WebKitGTK settings reopen, HTTP download save and Blob download cancel')
                return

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
