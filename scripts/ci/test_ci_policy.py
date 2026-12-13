"""The lightweight daily path must never implicitly enter full publication."""
import os
import json
from pathlib import Path
import unittest
from unittest.mock import patch

import basic_go
import host_validation

ROOT = Path(__file__).resolve().parents[2]


class CIPolicyTests(unittest.TestCase):
    def test_daily_keeps_gate_without_heavy_builds(self):
        ci = (ROOT / '.github/workflows/aide-ci.yml').read_text()
        self.assertIn('needs: [quick, go]', ci)
        self.assertIn('basic_go.py', ci)
        self.assertIn('github.event_name }}-${{ github.event.pull_request.number || github.ref', ci)
        self.assertIn('cancel-in-progress: true',ci)
        self.assertIn("    branches: ['**']",ci)
        self.assertIn('  pull_request:',ci)
        self.assertNotIn('docker build', ci)
        self.assertNotIn('test_go_snapshot.py', ci)
        self.assertNotIn('launcher_clean_environment', ci)
        self.assertTrue(any(command[:2] == ['go', 'test'] and './...' in command for command in basic_go.COMMANDS))

    def test_typescript_dependencies_and_generated_assets_are_release_gates(self):
        delivery = (ROOT / '.github/workflows/aide-delivery.yml').read_text()
        source = delivery.split('  source:', 1)[1].split('  native:', 1)[0]
        native = delivery.split('  native:', 1)[1].split('  launcher:', 1)[0]
        for stage in (source, native):
            self.assertIn('npm ci --ignore-scripts --no-audit --no-fund', stage)
        self.assertLess(source.index('npm ci'), source.index('scripts/agent-route.py verify quick'))
        self.assertLess(native.index('npm ci'), native.index('scripts/ci/build_candidate.py'))

        ci = (ROOT / '.github/workflows/aide-ci.yml').read_text()
        self.assertIn('npm run build:ts', ci)
        self.assertLess(ci.index('npm run build:ts'), ci.index("git diff --exit-code -- '*.js'"))
        self.assertIn("git diff --exit-code -- '*.js' '*.cjs'", ci)
        self.assertIn("git ls-files --others --exclude-standard -- '*.js'", ci)
        self.assertIn("git ls-files --others --exclude-standard -- '*.js' '*.cjs'", ci)
        package = json.loads((ROOT / 'package.json').read_text())
        self.assertEqual(package['scripts']['typecheck'].count('tsc -p'), 8)
        self.assertEqual(package['scripts']['build:ts'].count('tsc -p'), 8)
        self.assertIn('npm run check:ts-sources', package['scripts']['typecheck'])
        self.assertIn('npm run check:ts-sources', package['scripts']['build:ts'])
        launcher = (ROOT / 'scripts/launcher.py').read_text()
        local_build = launcher.split('    def build(self):', 1)[1].split('    def owned_containers', 1)[0]
        compile_typescript = 'self.compile_typescript(node_image=arguments.get(\'NODE_BASE\'))'
        self.assertIn(compile_typescript, local_build)
        self.assertLess(local_build.index(compile_typescript), local_build.index("'source-sha'"))

    def test_delivery_is_explicit_and_every_gate_is_required(self):
        delivery = (ROOT / '.github/workflows/aide-delivery.yml').read_text()
        self.assertNotIn('workflow_run:', delivery)
        self.assertIn('workflow_dispatch:', delivery)
        for name in ('source', 'native', 'windows', 'macos', 'browser', 'launcher', 'public_plugins'):
            self.assertIn('needs.' + name + ".result == 'success'", delivery)
        for platform in ('ubuntu-24.04-arm', 'ubuntu-24.04', 'windows-2025', 'macos-15-intel'):
            self.assertIn(platform, delivery)
        self.assertIn('chromium firefox webkit', delivery)

    def test_rc6_rehearsal_verifies_assets_without_release_access(self):
        delivery = (ROOT / '.github/workflows/aide-delivery.yml').read_text()
        rehearsal, publish = delivery.split('\n  rc6_rehearsal:\n', 1)[1].split('\n  publish:\n', 1)
        self.assertIn("inputs.release_tag == ''", rehearsal)
        self.assertIn('needs: [source, native, windows, macos, browser, launcher, public_plugins]', rehearsal)
        self.assertIn('contents: read', rehearsal)
        self.assertIn('delivery_gate.py artifacts', rehearsal)
        self.assertIn('rc6-rehearsal-verified', rehearsal)
        self.assertNotIn('contents: write', rehearsal)
        self.assertNotIn('gh release', rehearsal)
        self.assertIn("needs.source.outputs.publish == 'true'", publish)

    def test_release_browser_has_real_entrypoint_and_receipt_gate(self):
        fixture = (ROOT / 'internal/server/release_browser_test.go').read_text()
        runner = (ROOT / 'scripts/browser-release-matrix.cjs').read_text()
        self.assertIn('func TestReleaseBrowserMatrix(', fixture)
        self.assertIn('httptest.NewServer(a.Handler())', fixture)
        self.assertIn("process.env.AIDE_BROWSER_DEBUG_ENGINE?[process.env.AIDE_BROWSER_DEBUG_ENGINE]:['chromium','firefox','webkit']", runner)
        self.assertIn("const expectedCases=process.env.AIDE_BROWSER_DEBUG_ENGINE?16:48", runner)
        self.assertIn("assert.equal(report.cases.length,expectedCases)", runner)
        self.assertIn("report.status='pass'", runner)
        delivery = (ROOT / '.github/workflows/aide-delivery.yml').read_text()
        self.assertNotIn('AIDE_BROWSER_DEBUG_ENGINE', delivery)
        for archived in ('release-native-transfer.yml', 'release-rc3-finish.yml'):
            workflow = (ROOT / '.github/workflows' / archived).read_text()
            self.assertNotIn('contents: write', workflow)
            self.assertNotIn('push:', workflow)
            self.assertIn('exit 1', workflow)

    def test_host_plan_retains_both_powershells_and_temporary_bridge(self):
        with patch.dict(os.environ, {'SystemRoot': 'C:/Windows'}):
            windows = host_validation.plan('windows', 'temporary')
        self.assertEqual(sum('--pwsh' in command for command in windows), 6)
        self.assertEqual(len(windows), 10)
        self.assertTrue(any('scripts/test_windows_launcher_compile.py' in command for command in windows))
        self.assertFalse(any('scripts/test_launcher_contract.py' in command for command in windows), 'POSIX launcher uses Bash/process-group contracts, Windows uses real Win32/BAT fixtures')
        macos = host_validation.plan('macos', '/tmp/isolated')
        self.assertIn(['codesign', '--verify', '--deep', '--strict', '/tmp/isolated/Aide Computer Bridge.app'], macos)
        self.assertNotIn('./scripts/xsys-review',macos[0], 'xsys-review contains no Darwin implementation')
        self.assertIn('./internal/messaging',macos[0])

    def test_host_go_requires_actual_assertions_not_only_package_or_skips(self):
        import json
        command=['go','test','-json','./cmd/fixture']
        passing=json.dumps({'Package':'aide/cmd/fixture','Test':'TestNative','Action':'pass'})
        self.assertEqual(len(host_validation.go_receipt(passing,command)),1)
        for event in ({'Package':'aide/cmd/fixture','Action':'pass'},
                      {'Package':'aide/cmd/fixture','Test':'TestNative','Action':'skip'},
                      {'Package':'aide/other','Test':'TestNative','Action':'pass'}):
            with self.subTest(event=event),self.assertRaises(ValueError):
                host_validation.go_receipt(json.dumps(event),command)


if __name__ == '__main__':
    unittest.main()
