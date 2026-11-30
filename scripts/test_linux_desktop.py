#!/usr/bin/env python3
"""Test Linux desktop policy without requiring the user's graphical session."""

import hashlib
import json
import stat
import importlib.util
from pathlib import Path
import ssl
import subprocess
import tempfile
import unittest

SCRIPTS = Path(__file__).resolve().parent
SPEC = importlib.util.spec_from_file_location('aide_linux_desktop', SCRIPTS / 'linux-desktop.py')
DESKTOP = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(DESKTOP)


class LinuxDesktopTests(unittest.TestCase):
    ORIGIN = 'https://localhost:8097'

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

    def test_help_runs_without_gtk_or_docker(self):
        result = subprocess.run(['bash', str(SCRIPTS.parent / 'desktop.sh'), '--help'],
                                text=True, capture_output=True, check=True)
        self.assertIn('bash start.sh', result.stdout)


if __name__ == '__main__':
    unittest.main()
