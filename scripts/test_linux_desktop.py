#!/usr/bin/env python3
"""Test Linux desktop policy without requiring the user's graphical session."""

import hashlib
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

    def test_help_runs_without_gtk_or_docker(self):
        result = subprocess.run(['bash', str(SCRIPTS.parent / 'desktop.sh'), '--help'],
                                text=True, capture_output=True, check=True)
        self.assertIn('bash start.sh', result.stdout)


if __name__ == '__main__':
    unittest.main()
