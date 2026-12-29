#!/usr/bin/env python3
"""Test Linux desktop policy without requiring the user's graphical session."""

import base64
import ctypes as C
import hashlib
import json
import os
import select
import signal
import sys
import stat
import struct
import importlib.util
from pathlib import Path
import ssl
import subprocess
import tempfile
import unittest
import zlib
from unittest.mock import patch

SCRIPTS = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location('aide_linux_desktop', SCRIPTS / 'linux-desktop.py')
DESKTOP = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(DESKTOP)


class LinuxDesktopTests(unittest.TestCase):
    ORIGIN = 'https://localhost:8097'

    def test_logical_viewport_and_per_page_zoom(self):
        self.assertEqual(DESKTOP.desktop_size(1920, 1080), ((1440, 960), (720, 540)))
        self.assertEqual(DESKTOP.desktop_size(1440, 900), ((1380, 830), (720, 540)))
        self.assertEqual(DESKTOP.desktop_size(640, 480), ((640, 480), (640, 480)))
        self.assertEqual([DESKTOP.page_zoom(level, step) for level, step in
                          [(1, 1), (1, -1), (2, 1), (0.5, -1), (1.9, 0)]],
                         [1.1, 0.9, 2.0, 0.5, 1.0])

    @unittest.skipUnless(hasattr(os, 'pidfd_open') and hasattr(signal, 'pidfd_send_signal'), 'Linux pidfd required')
    def test_update_requests_only_owned_cooperative_desktop_exit(self):
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            def spawn(folder, behavior):
                script = root / folder / 'scripts/linux-desktop.py'
                script.parent.mkdir(parents=True)
                script.write_text('import signal, time\n' + behavior +
                                  '\nprint("ready", flush=True)\nwhile True: time.sleep(1)\n')
                process = subprocess.Popen([sys.executable, str(script)], stdout=subprocess.PIPE, text=True)
                def clean():
                    if process.poll() is None:
                        process.terminate()
                    process.wait(timeout=3)
                    process.stdout.close()
                self.addCleanup(clean)
                self.assertTrue(select.select([process.stdout], [], [], 3)[0])
                self.assertEqual(process.stdout.readline().strip(), 'ready')
                return script.parent.parent, process
            owned, desktop = spawn('owned', 'signal.signal(signal.SIGUSR1, lambda *_: exit(0))')
            _, foreign = spawn('other', 'signal.signal(signal.SIGUSR1, lambda *_: exit(0))')
            legacy, old = spawn('legacy', '# no cooperative signal handler')
            blocked, busy = spawn('busy', 'signal.signal(signal.SIGUSR1, lambda *_: None)')
            with patch.object(DESKTOP, 'ROOT', owned):
                DESKTOP.prepare_update(timeout=3)
            self.assertEqual(desktop.wait(timeout=3), 0)
            self.assertIsNone(foreign.poll())
            with patch.object(DESKTOP, 'ROOT', legacy), self.assertRaisesRegex(ValueError, '不支持自动退出'):
                DESKTOP.prepare_update(timeout=1)
            self.assertIsNone(old.poll())
            with patch.object(DESKTOP, 'ROOT', blocked), self.assertRaisesRegex(ValueError, '未确认退出'):
                DESKTOP.prepare_update(timeout=0.1)
            self.assertIsNone(busy.poll())

    def test_only_exact_loopback_https_origin_stays_embedded(self):
        self.assertTrue(DESKTOP.local_uri(self.ORIGIN + '/workbench#plugin=compare', self.ORIGIN))
        for uri in ('http://localhost:8097/', 'https://localhost:8098/', 'https://localhost.evil.test:8097/',
                    'https://localhost:8097@evil.test/', 'https://guest@localhost:8097/', 'https://[bad'):
            self.assertFalse(DESKTOP.local_uri(uri, self.ORIGIN), uri)

    def test_external_navigation_does_not_export_local_credentials(self):
        token = 'fake-local-workspace-secret'
        self.assertTrue(DESKTOP.external_uri('https://platform.openai.com/settings/organization/billing/overview', token))
        for uri in ('file:///etc/passwd', 'javascript:alert(1)', 'https://user:pass@example.net/',
                    'https://example.net/#token=' + token, 'https://[bad'):
            self.assertFalse(DESKTOP.external_uri(uri, token), uri)

    def test_tls_fingerprint_is_exact(self):
        with tempfile.TemporaryDirectory() as temp:
            cert = Path(temp) / 'cert.pem'
            subprocess.run(['openssl', 'req', '-new', '-x509', '-nodes', '-newkey', 'rsa:2048',
                            '-subj', '/CN=localhost', '-keyout', str(Path(temp) / 'key.pem'),
                            '-out', str(cert), '-days', '1'], check=True, capture_output=True)
            pem = cert.read_text()
            digest = hashlib.sha256(ssl.PEM_cert_to_DER_cert(pem)).hexdigest()
            self.assertTrue(DESKTOP.matching_certificate(pem, digest))
            self.assertFalse(DESKTOP.matching_certificate(pem, '0' * 64))
            self.assertFalse(DESKTOP.matching_certificate('not a certificate', digest))

    def test_private_preference_roundtrip_drops_credentials_and_unknown_fields(self):
        with tempfile.TemporaryDirectory() as temp:
            p = Path(temp) / 'install' / 'ui.json'
            DESKTOP.save_preferences(p, {'theme': 'dark', 'language': 'en', 'palette': 'professional',
                                         'background': 'local', 'backgroundStrength': 22.4,
                                         'token': 'not-a-preference', 'apiKey': 'omit',
                                         'fileLineNumbers': False, 'keybindings': {
                                             'settings': 'Ctrl+Comma', 'files': '',
                                             'send': 'not-a-key-token', 'other': 'Ctrl+A'}})
            expected = {'theme': 'dark', 'language': 'en', 'palette': 'professional', 'backgroundStrength': 22,
                        'fileLineNumbers': False, 'keybindings': {'settings': 'Ctrl+Comma', 'files': ''}}
            self.assertEqual(json.loads(p.read_text()), expected)
            self.assertEqual(DESKTOP.read_preferences(p), expected)
            self.assertEqual(stat.S_IMODE(p.stat().st_mode), 0o600)
            self.assertEqual(DESKTOP.clean_preferences({'theme': ['dark'], 'backgroundStrength': True}), {})
            p.write_bytes(b'corrupted')
            self.assertEqual(DESKTOP.read_preferences(p), {})

    def test_downloads_require_exact_source_and_safe_suggested_name(self):
        for uri in (self.ORIGIN + '/export', 'blob:' + self.ORIGIN + '/fake-id'):
            self.assertTrue(DESKTOP.downloadable_uri(uri, self.ORIGIN))
        for uri in ('blob:https://example.test/id', 'blob:null/id', 'data:text/plain,hi',
                    'https://localhost:8098/other', 'https://localhost:8097@evil.test/download'):
            self.assertFalse(DESKTOP.downloadable_uri(uri, self.ORIGIN))
        self.assertEqual(DESKTOP.download_name('../aide-backup.json'), 'aide-backup.json')
        self.assertEqual(DESKTOP.download_name('..'), 'aide-download')
        self.assertEqual(DESKTOP.download_name('C:\\folder\\report.json'), 'report.json')

    def test_native_capture_refuses_remote_and_wayland_displays(self):
        for local in (':1', ':0.0', 'unix/:42'):
            self.assertTrue(DESKTOP.local_x11_name(local, {'XDG_SESSION_TYPE': 'x11'}))
        for remote in ('', 'example.test:1', 'localhost:10', '/tmp/x.sock', ':1/suffix'):
            self.assertFalse(DESKTOP.local_x11_name(remote, {}))
        self.assertFalse(DESKTOP.local_x11_name(':1', {'XDG_SESSION_TYPE': 'wayland'}))
        self.assertFalse(DESKTOP.local_x11_name(':1', {'WAYLAND_DISPLAY': 'wayland-0'}))

    def test_capture_preferences_are_opt_in_and_sanitized(self):
        with tempfile.TemporaryDirectory() as temp:
            p = Path(temp) / 'state' / 'capture.json'
            self.assertEqual(DESKTOP.read_capture_preferences(p), (False, 'shift'))
            DESKTOP.write_private_state(p, '{"enabled":true,"modifier":"control"}')
            self.assertEqual(DESKTOP.read_capture_preferences(p), (True, 'control'))
            self.assertEqual(stat.S_IMODE(p.stat().st_mode), 0o600)
            for invalid in ('{}', '{"enabled":1,"modifier":"shift"}',
                            '{"enabled":true,"modifier":"command"}', '"bad"'):
                p.write_text(invalid)
                self.assertEqual(DESKTOP.read_capture_preferences(p), (False, 'shift'))

    def test_modifier_double_tap_requires_two_isolated_short_presses(self):
        for events, expected in (
                ('clear modifier clear modifier clear', 1),
                ('clear modifier clear modifier clear clear modifier clear', 1),
                ('clear modifier other clear modifier clear', 0),
                ('clear modifier clear other clear modifier clear', 0),
                ('modifier clear modifier clear', 0)):
            gesture = DESKTOP.CaptureGesture()
            accepted = sum(gesture.update(state, i / 10, 10)
                           for i, state in enumerate(events.split()))
            self.assertEqual(accepted, expected, events)
        gesture = DESKTOP.CaptureGesture()
        for state, at, target in [('clear', 0, 1), ('modifier', .1, 1), ('clear', .65, 1),
                                  ('modifier', .75, 1), ('clear', .8, 1),
                                  ('modifier', 1.9, 1), ('clear', 2, 1),
                                  ('modifier', 2.1, 2), ('clear', 2.2, 2)]:
            self.assertFalse(gesture.update(state, at, target), (state, at, target))

    def test_ignored_keys_are_not_retained_by_the_gesture(self):
        for bits, buttons, expected in [(0, 0, 'clear'), (0, 1, 'other'),
                                        (1 << 50, 0, 'modifier'),
                                        (1 << 62, 0, 'modifier'),
                                        ((1 << 50) | (1 << 62), 0, 'other'),
                                        ((1 << 50) | (1 << 45), 0, 'other'),
                                        (1 << 37, 0, 'other')]:
            self.assertEqual(DESKTOP.capture_key_state(bits.to_bytes(32, 'little'), [50, 62], bool(buttons)),
                             expected)

    @unittest.skipUnless(os.environ.get('AIDE_TEST_ISOLATED_X11') == '1',
                         'requires xvfb-run and an explicit isolated-display opt-in')
    def test_x11_capture_never_reads_an_overlapping_window_or_the_desktop(self):
        # Run only in a disposable Xvfb session, never on a real/user display.
        # This emulates the relevant WM properties without an external WM.
        name = os.environ['DISPLAY']
        target_display = DESKTOP.X11CaptureDisplay(name)
        self.addCleanup(target_display.close)
        d, x = target_display.display, target_display.x
        P, U, I, UI = C.c_void_p, C.c_ulong, C.c_int, C.c_uint
        create = x('XCreateSimpleWindow', U, P, U, I, I, UI, UI, UI, U, U)
        map_window = x('XMapWindow', I, P, U)
        sync = x('XSync', I, P, I)
        focus = x('XSetInputFocus', I, P, U, I, U)
        change = x('XChangeProperty', I, P, U, U, U, I, I, P, I)
        redirect = DESKTOP.bind(target_display.composite, 'XCompositeRedirectWindow', None, P, U, I)
        root = target_display.root
        red = create(d, root, 40, 40, 100, 50, 0, 0, 0xff0000)
        blue = create(d, root, 30, 30, 80, 50, 0, 0, 0xff)
        for window in (red, blue):
            map_window(d, window)
        redirect(d, red, 0)
        x('XClearWindow', I, P, U)(d, red)
        intern = x('XInternAtom', U, P, C.c_char_p, I)
        atoms = target_display.atoms

        def prop(win, key, kind, value):
            if isinstance(value, bytes):
                change(d, win, atoms[key], kind, 8, 0, C.c_char_p(value), len(value))
            else:
                data = U(value)
                change(d, win, atoms[key], kind, 32, 0, C.byref(data), 1)

        prop(red, '_NET_WM_PID', 6, os.getpid())
        prop(red, '_NET_WM_NAME', intern(d, b'UTF8_STRING', 0), b'Aide X11 capture fixture')
        prop(red, 'WM_CLASS', 31, b'fixture\0TestApp\0')
        prop(red, '_NET_WM_WINDOW_TYPE', 4, atoms['_NET_WM_WINDOW_TYPE_NORMAL'])
        prop(root, '_NET_ACTIVE_WINDOW', 33, red)
        focus(d, red, 0, 0)
        sync(d, 0)

        with self.assertRaises(subprocess.CalledProcessError):
            DESKTOP.x11_capture_subprocess(name, red, os.getpid())
        result = DESKTOP.x11_capture_subprocess(name, red, os.getpid() + 1)
        self.assertEqual((result['pixelWidth'], result['pixelHeight']), (100, 50))
        self.assertEqual((result['app'], result['windowTitle']), ('TestApp', 'Aide X11 capture fixture'))
        png = base64.b64decode(result['imageBase64'], validate=True)
        self.assertEqual(png[:8], b'\x89PNG\r\n\x1a\n')
        offset, data = 8, bytearray()
        while offset < len(png):
            n, kind = struct.unpack_from('>I4s', png, offset)
            if kind == b'IDAT':
                data.extend(png[offset+8:offset+8+n])
            offset += n + 12
        # First pixel of row one has no left/above predictor. Despite the
        # overlapping blue window, the selected window starts with pure red.
        self.assertEqual(zlib.decompress(data)[1:4], b'\xff\x00\x00')

        # A stale EWMH active property alone must not authorize the capture.
        focus(d, blue, 0, 0)
        sync(d, 0)
        with self.assertRaises(subprocess.CalledProcessError):
            DESKTOP.x11_capture_subprocess(name, red, os.getpid() + 1)

    def test_help_runs_without_gtk_or_docker(self):
        result = subprocess.run(['bash', str(SCRIPTS.parent / 'desktop.sh'), '--help'],
                                text=True, capture_output=True, check=True)
        self.assertIn('bash start.sh', result.stdout)


if __name__ == '__main__':
    unittest.main()
