#!/usr/bin/env python3
"""Desktop bootstrap/ownership regressions; no real credentials or Docker used."""
import contextlib
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import plistlib
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[1]


def load(name):
    spec = importlib.util.spec_from_file_location(name.replace('-', '_'), ROOT / ('scripts/' + name + '.py'))
    value = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(value)
    return value


session = load('desktop-session')
builder = load('build-macos-desktop')


class DesktopTests(unittest.TestCase):
    @unittest.skipUnless(sys.platform == 'darwin' and shutil.which('xcrun'), 'requires macOS Swift')
    def test_computer_control_scheduler_and_capture_geometry(self):
        with tempfile.TemporaryDirectory(prefix='aide-control-scheduler-') as temporary:
            executable = str(Path(temporary) / 'control-test')
            subprocess.run(['xcrun', 'swiftc', '-swift-version', '5',
                            str(ROOT / 'native/macos-desktop/computer_control_scheduler.swift'),
                            str(ROOT / 'scripts/computer-control-scheduler-test.swift'), '-o', executable],
                           check=True, capture_output=True, timeout=90)
            result = subprocess.run([executable], check=True, capture_output=True, text=True, timeout=15)
            self.assertIn('PASS independent app lanes', result.stdout)

    @unittest.skipUnless(sys.platform == 'darwin' and shutil.which('xcrun'), 'requires macOS Swift and Security')
    def test_sealed_touchid_store_and_hardware_acl(self):
        with tempfile.TemporaryDirectory(prefix='aide-touchid-regression-') as temporary:
            executable = str(Path(temporary) / 'store-test')
            subprocess.run(['xcrun', 'swiftc', '-swift-version', '5',
                            str(ROOT / 'native/macos-desktop/biometrics.swift'),
                            str(ROOT / 'scripts/native-touchid-store-test.swift'),
                            '-o', executable], check=True, capture_output=True, timeout=90)
            result = subprocess.run([executable], check=True, capture_output=True, text=True, timeout=30)
            self.assertIn('PASS owner-only store', result.stdout)
            self.assertTrue('NOT_RUN user-approved Touch ID signature' in result.stdout
                            or 'NOT_RUN Secure Enclave hardware unavailable' in result.stdout)

    @unittest.skipUnless(sys.platform == 'darwin' and shutil.which('xcrun'), 'requires macOS Swift')
    def test_double_modifier_gesture(self):
        with tempfile.TemporaryDirectory(prefix='aide-capture-gesture-') as temporary:
            executable = str(Path(temporary) / 'gesture-test')
            subprocess.run(['xcrun', 'swiftc', str(ROOT / 'native/macos-desktop/modifier_gesture.swift'),
                            str(ROOT / 'scripts/app-capture-gesture-test.swift'), '-o', executable],
                           check=True, capture_output=True, timeout=60)
            result = subprocess.run([executable], check=True, capture_output=True, text=True, timeout=10)
            self.assertIn('PASS double-modifier', result.stdout)

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory(prefix='aide-desktop-中文 空格-')
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name).resolve()
        (self.root / 'scripts').mkdir()
        (self.root / 'scripts/aide.sh').write_text('# fixture')
        (self.root / 'compose.yaml').write_text('services: {}')
        self.cert = self.root / '.aide-data/storage/data/certs/cert.pem'
        self.cert.parent.mkdir(parents=True)
        self.cert.write_text('-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n')
        (self.root / '.aide-data/compose-project').write_text('aide-fixture\n')
        self.calls = []
        self.foreign = False
        self.bad_token = False

    def command(self, root, command):
        self.calls.append(command)
        self.assertEqual(root, self.root)
        args = command[1:]
        if args[:3] == ['compose', '--project-name', 'aide-fixture']:
            args = [args[0], *args[3:]]
        if args[:2] == ['compose', 'ps']:
            return 'a' * 64
        if args[0] == 'inspect':
            return json.dumps([{'State': {'Running': True}, 'Config': {'Labels': {
                'com.docker.compose.project.working_dir': '/foreign' if self.foreign else str(self.root)}}}])
        if args[:2] == ['compose', 'port']:
            return '0.0.0.0:9999\n[::]:9999'
        if args[0] == 'exec' and 'curl' in args:
            return json.dumps({'service': 'aide', 'status': 'ok', 'instanceId': 'fixture-instance'})
        if args[0] == 'exec' and 'sh' in args:
            return '#bad token' if self.bad_token else 'f' * 64
        raise AssertionError(command)

    def health(self, origin, certificate):
        self.assertEqual(origin, 'https://localhost:9999')
        self.assertEqual(certificate, self.cert)
        return {'service': 'aide', 'status': 'ok', 'instanceId': 'fixture-instance'}

    def test_verified_session_uses_the_current_installation_and_cert(self):
        value = session.session(self.root, command=self.command, health=self.health)
        self.assertEqual(value['origin'], 'https://localhost:9999')
        self.assertEqual(value['certificateSHA256'], hashlib.sha256(b'fake').hexdigest())
        self.assertEqual(value['token'], 'f' * 64)
        self.assertTrue(any(call[1:4] == ['compose', '--project-name', 'aide-fixture'] for call in self.calls))

    def test_invalid_compose_project_identity_is_rejected_before_docker(self):
        (self.root / '.aide-data/compose-project').write_text('../foreign\n')
        with self.assertRaisesRegex(ValueError, 'Invalid Compose identity'):
            session.session(self.root, command=self.command, health=self.health)
        self.assertEqual(self.calls, [])

    def test_sip_gateway_failure_keeps_the_verified_session(self):
        (self.root/'scripts/aide_sip_service.py').write_text('# fixture\n')
        directory=self.root/'.aide-data/sip-phone'
        directory.mkdir(parents=True)
        (directory/'config.json').write_text('{"enabled":true}')
        count=0
        def execute(command, **kwargs):
            nonlocal count
            count+=1
            if 'aide_sip_service.py' in ' '.join(command):
                raise subprocess.TimeoutExpired(command,10)
            return subprocess.CompletedProcess(command,0,'','')
        with patch.object(session.subprocess,'run',side_effect=execute):
            value=session.session(self.root,start=True,command=self.command,health=self.health)
        self.assertEqual(value['token'],'f'*64)
        self.assertEqual(count,1)  # Only the configured SIP gateway is started.

    def test_start_reuses_a_verified_running_service(self):
        with patch.object(session.subprocess, 'run', side_effect=AssertionError('must not relaunch')):
            value = session.session(self.root, start=True, command=self.command, health=self.health)
        self.assertEqual(value['origin'], 'https://localhost:9999')
        self.assertTrue(self.calls)

    def test_foreign_owner_and_identity_mismatch_never_read_token(self):
        self.foreign = True
        with self.assertRaisesRegex(ValueError, 'another installation'):
            session.session(self.root, command=self.command, health=self.health)
        self.assertFalse(any('sh' in call for call in self.calls))
        self.calls.clear()
        self.foreign = False
        with self.assertRaisesRegex(ValueError, 'identity'):
            session.session(self.root, command=self.command, health=lambda *args: {
                'service': 'aide', 'status': 'ok', 'instanceId': 'another-instance'})
        self.assertFalse(any('sh' in call for call in self.calls))

    def test_invalid_certificate_link_and_token_are_rejected(self):
        actual = self.cert.with_name('other.pem')
        self.cert.rename(actual)
        self.cert.symlink_to(actual)
        with self.assertRaisesRegex(ValueError, 'certificate'):
            session.session(self.root, command=self.command, health=self.health)
        self.cert.unlink()
        actual.rename(self.cert)
        self.bad_token = True
        with self.assertRaisesRegex(ValueError, 'token'):
            session.session(self.root, command=self.command, health=self.health)

    def test_ports_require_one_valid_mapping(self):
        for value in ('', 'localhost:9999', '0.0.0.0:0', '[::]:65536',
                      '0.0.0.0:9999\n[::]:9998', 'https://remote.test:9999'):
            with self.subTest(value=value), self.assertRaises(ValueError):
                session.published_port(value)
        self.assertEqual(session.published_port('127.0.0.1:9999\n[::1]:9999'), 9999)

    def test_system_curl_keeps_tls_and_proxy_redirect_boundaries(self):
        response = subprocess.CompletedProcess([], 0, b'{"service":"aide","status":"ok"}', b'')
        with patch.object(session.subprocess, 'run', return_value=response) as call:
            self.assertEqual(session.host_health('https://localhost:9999', self.cert)['status'], 'ok')
        command = call.call_args.args[0]
        self.assertEqual(command[:2], ['curl', '--disable'])
        for required in ('--cacert', '--proto', '=https', '--noproxy', '--max-time', '--max-filesize'):
            self.assertIn(required, command)
        for forbidden in ('-k', '--insecure', '-L', '--location'):
            self.assertNotIn(forbidden, command)
        with patch.object(session.subprocess, 'run', return_value=subprocess.CompletedProcess([], 60, b'', b'error')):
            with self.assertRaises(ValueError):
                session.host_health('https://localhost:9999', self.cert)

    def test_failed_start_is_redacted_and_does_not_query_credentials(self):
        output = 'URL #token=private-local-token\napi_key=sk-privatefixture\npassword=private-password\n'
        preflight = Mock(side_effect=RuntimeError('service not running'))
        with patch.object(session.subprocess, 'run', return_value=subprocess.CompletedProcess([], 1, output, '')) as call:
            with self.assertRaisesRegex(RuntimeError, 'startup failed'):
                session.session(self.root, start=True, command=preflight)
        log = (self.root / '.aide-data/desktop/startup.log').read_text()
        for private in ('private-local-token', 'sk-privatefixture', 'private-password'):
            self.assertNotIn(private, log)
        self.assertEqual(self.calls, [])
        preflight.assert_called_once()
        self.assertEqual(call.call_args.kwargs['env']['AIDE_OPEN_BROWSER'], '0')

    def test_app_identity_is_scoped_and_foreign_install_is_preserved(self):
        app = self.root / 'Aide.app'
        (app / 'Contents/MacOS').mkdir(parents=True)
        (app / 'Contents/MacOS/AideDesktop').write_bytes(b'fixture')
        info = {'CFBundleIdentifier': builder.bundle_id(self.root), 'AideProjectRoot': str(self.root)}
        (app / 'Contents/Info.plist').write_bytes(plistlib.dumps(info))
        self.assertTrue(builder.owned_bundle(app, self.root))
        self.assertFalse(builder.owned_bundle(app, self.root / 'other-project'))
        info['AideProjectRoot'] = '/foreign'
        (app / 'Contents/Info.plist').write_bytes(plistlib.dumps(info))
        with self.assertRaisesRegex(ValueError, 'another installation'):
            builder.install_app(app, self.root, app)
        self.assertEqual(plistlib.loads((app / 'Contents/Info.plist').read_bytes()), info)

    def test_reusing_installed_digest_still_requires_confirmed_exit(self):
        current = self.root / 'installed/Aide.app'
        built = self.root / 'compiled/Aide.app'
        for app in (current, built):
            info = app / 'Contents/Info.plist'
            info.parent.mkdir(parents=True)
            binary = app / 'Contents/MacOS/AideDesktop'
            binary.parent.mkdir()
            binary.touch()
            info.write_bytes(plistlib.dumps({
                'CFBundleIdentifier': builder.bundle_id(self.root),
                'AideProjectRoot': str(self.root), 'AideDesktopBuildDigest': 'a' * 64}))
        with patch.object(builder, 'verified_app', return_value=current), \
                patch.object(builder, 'prepare_update', side_effect=ValueError('quit refused')) as quit_old:
            with self.assertRaisesRegex(ValueError, 'quit refused'):
                builder.install_app(built, self.root, current)
            quit_old.assert_called_once_with(built)
        self.assertTrue(current.is_dir())

    def test_open_existing_never_compiles_or_installs(self):
        app = self.root / 'compiled/Aide.app'
        with patch.object(sys, 'argv', ['build-macos-desktop.py', '--root', str(self.root), '--open-existing']), \
                patch.object(builder, 'current_app', return_value=app), \
                patch.object(builder, 'compile_app', side_effect=AssertionError('must not compile')), \
                patch.object(builder, 'install_app', side_effect=AssertionError('must not install')), \
                patch.object(builder, 'verified_app', side_effect=lambda app: app), \
                patch.object(builder, 'installed_current', side_effect=lambda app, root: app), \
                patch.object(builder.subprocess, 'run') as command, contextlib.redirect_stdout(io.StringIO()):
            self.assertEqual(builder.main(), 0)
        self.assertEqual(command.call_args.args[0], ['open', '-a', str(app), '--args', '--root', str(self.root)])
        with patch.object(sys, 'argv', ['build-macos-desktop.py', '--root', str(self.root), '--open-existing']), \
                patch.object(builder, 'current_app', return_value=None), patch.object(builder.subprocess, 'run') as command:
            self.assertEqual(builder.main(), 3)
        command.assert_not_called()

    def test_recycle_preserves_running_current_foreign_and_unknown_files(self):
        builds = self.root / '.aide-data/desktop/builds'
        def fixture(digest, root=None):
            app = builds / (digest * 64) / 'Aide.app'
            (app / 'Contents/MacOS').mkdir(parents=True)
            (app / 'Contents/MacOS/AideDesktop').write_bytes(b'fixture')
            (app / 'Contents/Info.plist').write_bytes(plistlib.dumps({
                'CFBundleIdentifier': builder.bundle_id(root or self.root),
                'AideProjectRoot': str(root or self.root)}))
            return app
        current = fixture('a')
        obsolete = fixture('b')
        running = fixture('c')
        foreign = fixture('d', self.root / 'foreign')
        unknown = fixture('e')
        (unknown.parent / 'user-notes.txt').write_text('preserve')
        removed = builder.recycle_builds(self.root, current, [str(running / 'Contents/MacOS/AideDesktop')])
        self.assertEqual(removed, ['b' * 64])
        self.assertFalse(obsolete.exists())
        for preserved in (current, running, foreign, unknown):
            self.assertTrue(preserved.exists())

    def test_installed_app_survives_cache_eviction_and_failed_install_keeps_receipt(self):
        home = self.root / 'home'
        app = home / 'Applications/Aide.app'
        (app / 'Contents/MacOS').mkdir(parents=True)
        (app / 'Contents/MacOS/AideDesktop').write_bytes(b'fixture')
        digest = 'a' * 64
        info = {'CFBundleIdentifier': builder.bundle_id(self.root), 'AideProjectRoot': str(self.root), 'AideDesktopBuildDigest': digest}
        (app / 'Contents/Info.plist').write_bytes(plistlib.dumps(info))
        directory = self.root / '.aide-data/desktop'
        directory.mkdir()
        receipt = directory / 'current.json'
        receipt.write_text(json.dumps({'digest': digest}))
        original = receipt.read_bytes()
        with patch.object(Path, 'home', return_value=home):
            self.assertEqual(builder.current_app(self.root), app)
            self.assertFalse(builder.build_directory(self.root).exists())
            with patch.object(sys, 'argv', ['build-macos-desktop.py', '--root', str(self.root), '--install']), \
                    patch.object(builder, 'compile_app', return_value=app), \
                    patch.object(builder, 'verified_app', side_effect=lambda app: app), \
                    patch.object(builder, 'install_app', side_effect=OSError('fixture install failure')), \
                    contextlib.redirect_stderr(io.StringIO()):
                self.assertEqual(builder.main(), 1)
        self.assertEqual(receipt.read_bytes(), original)

    def test_receipt_traversal_and_symlinks_are_rejected(self):
        directory = self.root / '.aide-data/desktop'
        directory.mkdir()
        (directory / 'current.json').write_text('{"digest":"../../outside"}')
        with self.assertRaisesRegex(ValueError, 'identity'):
            builder.current_app(self.root)
        (directory / 'current.json').unlink()
        (directory / 'current.json').symlink_to(self.root / 'compose.yaml')
        with self.assertRaisesRegex(ValueError, 'symbolic'):
            builder.current_app(self.root)


if __name__ == '__main__':
    unittest.main()
