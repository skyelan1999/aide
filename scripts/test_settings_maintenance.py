"""Check the launcher operations exposed by Settings without touching Docker."""

import contextlib
import importlib.util
import io
from pathlib import Path
import sys
import unittest
from unittest.mock import call, patch

ROOT = Path(__file__).resolve().parents[1]
spec = importlib.util.spec_from_file_location('settings_launcher', ROOT / 'scripts/launcher.py')
launcher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(launcher)


class SettingsMaintenanceTests(unittest.TestCase):
    def test_clean_checks_source_before_cleanup_and_build(self):
        with patch.object(launcher, 'Launcher') as factory, patch.object(sys, 'argv', ['launcher', 'clean']):
            self.assertEqual(launcher.main(), 0)
        self.assertEqual(factory.return_value.method_calls, [
            call.require_source(), call.docker_clean(), call.build(),
        ])

    def test_clean_refuses_release_before_mutation(self):
        with (patch.object(launcher, 'Launcher') as factory,
              patch.object(sys, 'argv', ['launcher', 'clean']),
              contextlib.redirect_stderr(io.StringIO())):
            factory.return_value.require_source.side_effect = ValueError('release package')
            self.assertEqual(launcher.main(), 1)
        self.assertEqual(factory.return_value.method_calls, [call.require_source()])

    def test_verify_only_runs_diagnostics_and_preserves_exit_status(self):
        with patch.object(launcher, 'Launcher') as factory, patch.object(sys, 'argv', ['launcher', 'verify']):
            factory.return_value.verify.return_value = 1
            self.assertEqual(launcher.main(), 1)
        self.assertEqual(factory.return_value.method_calls, [call.verify()])


if __name__ == '__main__':
    unittest.main()
