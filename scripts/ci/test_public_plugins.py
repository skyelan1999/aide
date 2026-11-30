"""A stale, incomplete, skipped or wrong-package result must block publishing."""
import copy
import hashlib
import json
import os
from pathlib import Path
import shlex
import shutil
import subprocess
import sys
import tempfile
import unittest
import zipfile
from unittest.mock import patch

import public_plugins as qa
import rc6_scope


class PublicPluginGateTests(unittest.TestCase):
    def test_docker_build_stage_can_import_release_evidence_runner(self):
        dockerfile = (qa.ROOT / 'Dockerfile').read_text()
        stage = dockerfile.split('FROM go-dependencies AS build\n', 1)[1].split('\nFROM ', 1)[0]
        with tempfile.TemporaryDirectory() as directory:
            staged = Path(directory) / 'scripts/ci'
            staged.mkdir(parents=True)
            # Exercise only what Docker's build stage actually copies, not
            # the repository from which the regular host tests are run.
            for line in stage.splitlines():
                if not line.startswith('COPY '):
                    continue
                paths = shlex.split(line)[1:]
                if Path(paths[-1]) == Path('scripts/ci'):
                    for source in paths[:-1]:
                        shutil.copyfile(qa.ROOT / source, staged / Path(source).name)
            result = subprocess.run([sys.executable, '-IB', '-c',
                "import sys; sys.path.insert(0, '.'); "
                "from public_plugins import plugin_evidence_env; "
                "print(plugin_evidence_env({'compare': 'fixture'}))"],
                cwd=staged, capture_output=True, text=True)
            self.assertEqual(result.returncode, 0, result.stderr)
            key, value = result.stdout.strip().split('=', 1)
            self.assertEqual(key, 'AIDE_PUBLIC_PLUGIN_PRIOR_EVIDENCE')
            self.assertEqual(json.loads(value), {'compare': 'fixture'})

    def test_shipped_offline_catalog_matches_the_public_lock(self):
        lock = qa.load_lock()
        shipped = json.loads((qa.ROOT / 'internal/server/plugin-market/catalog.json').read_text())
        self.assertEqual(shipped['revision'], lock['marketRevision'])
        rows = [row for row in shipped['catalog']['plugins'] if row['id'] not in lock.get('retiredPluginIds', [])]
        expected = {item['id']: item for item in lock['plugins']}
        self.assertEqual({row['id'] for row in rows}, set(expected))
        for row in rows:
            item = expected[row['id']]
            with self.subTest(plugin=row['id']):
                self.assertEqual(row['version'], item['marketVersion'])
                self.assertEqual(row['package'], item['package'])
                self.assertEqual(row['bytes'], item['bytes'])
                self.assertEqual(row['sha256'], item['sha256'])
        private = shipped['catalog'].get('privateListings', [])
        self.assertTrue(private)
        self.assertTrue(all(row.get('distribution') == 'private' and 'package' not in row
                            and 'sha256' not in row for row in private))

    def test_frozen_packages_must_match_current_catalog_identity(self):
        with tempfile.TemporaryDirectory() as directory:
            market = Path(directory)
            rows = []
            for version in ('1.0.0', '2.0.0'):
                package = 'packages/fixture/' + version + '.zip'
                path = market / package
                path.parent.mkdir(parents=True, exist_ok=True)
                with zipfile.ZipFile(path, 'w') as bundle:
                    bundle.writestr('manifest.json', json.dumps({
                        'id': 'fixture', 'version': version, 'main': 'index.js'}))
                    bundle.writestr('index.js', 'module.exports = {};')
                raw = path.read_bytes()
                rows.append({'id': 'fixture', 'version': version, 'package': package,
                             'bytes': len(raw), 'sha256': hashlib.sha256(raw).hexdigest()})
            current = rows[1]
            lock = {'plugins': [dict(current, marketVersion=current['version'])]}

            def catalog(items):
                (market / 'catalog.json').write_text(json.dumps({'plugins': items}))

            catalog([current])
            qa.inspect_packages(market, lock)
            # Both historical and current ZIPs are valid; the advertised one
            # must be the version actually selected for install/function tests.
            with self.assertRaisesRegex(ValueError, 'market version'):
                qa.inspect_packages(market, {'plugins': [dict(rows[0], marketVersion='1.0.0')]})
            for field, value in (('version', '3.0.0'), ('package', rows[0]['package']),
                                 ('bytes', current['bytes'] + 1), ('sha256', 'f' * 64)):
                with self.subTest(field=field), self.assertRaises(ValueError):
                    catalog([dict(current, **{field: value})])
                    qa.inspect_packages(market, lock)
            catalog([current, current])
            with self.assertRaisesRegex(ValueError, 'Duplicate market'):
                qa.inspect_packages(market, lock)

    def fixture(self):
        item = {'id': 'fixture', 'marketVersion': '1.0.0', 'sha256': 'a' * 64}
        lock = {'marketRevision': 'b' * 40, 'plugins': [item]}
        report = {'status': 'pass', 'commit': 'c' * 40, 'architecture': 'arm64',
                  'marketRevision': lock['marketRevision'], 'plugins': [
                      {'id': 'fixture', 'version': '1.0.0', 'sha256': item['sha256'],
                       'inspection': 'pass', 'installation': 'pass', 'function': 'pass',
                       'cases': ['actual operation with independent assertion']}]}
        return lock, report

    def test_only_exact_complete_success_is_accepted(self):
        lock, report = self.fixture()
        qa.verify_report(report, lock, 'c' * 40, 'arm64')
        for field, value in [('status', 'skip'), ('commit', 'd' * 40), ('architecture', 'amd64'),
                             ('marketRevision', 'e' * 40), ('plugins', [])]:
            with self.subTest(field=field), self.assertRaises(ValueError):
                qa.verify_report(dict(report, **{field: value}), lock, 'c' * 40, 'arm64')

    def test_installation_does_not_substitute_for_function_or_coverage(self):
        lock, original = self.fixture()
        for change in ({'function': 'not_run'}, {'function': 'skip'}, {'function': 'fail'},
                       {'cases': []}, {'sha256': 'f' * 64}, {'version': '1.0.1'}):
            report = copy.deepcopy(original)
            report['plugins'][0].update(change)
            with self.subTest(change=change), self.assertRaises(ValueError):
                qa.verify_report(report, lock)
        report = copy.deepcopy(original)
        report['plugins'].append(report['plugins'][0])
        with self.assertRaises(ValueError):
            qa.verify_report(report, lock)


    def test_rc6_requires_exact_scoped_evidence_and_unaffected_fresh_checks(self):
        lock, report = self.fixture()
        lock['marketRevision'] = report['marketRevision'] = rc6_scope.MARKET
        for id, (digest, issue) in rc6_scope.PLUGIN_EVIDENCE.items():
            lock['plugins'].append(dict(id=id, marketVersion='1.0.0', sha256=digest))
            report['plugins'].append(dict(
                id=id, version='1.0.0', sha256=digest, inspection='pass',
                installation='pass', function='prior-specialist', cases=[],
                priorEvidence=f'https://github.com/skyelan1999/aide-pkg-shop/pull/{issue}'))
        sha = report['commit']
        scope = dict(RC6_SCOPED_COMMIT=sha, GH_REPO='skyelan1999/aide',
                     GITHUB_REF='refs/heads/main', GH_EVENT_NAME='workflow_dispatch',
                     RELEASE_TAG=rc6_scope.TAG, VALIDATION_SCOPE='full')
        from datetime import datetime, timezone
        active = rc6_scope.active
        fixed = datetime(2026, 11, 29, tzinfo=timezone.utc)
        with patch.object(rc6_scope, 'active', side_effect=lambda sha: active(sha, fixed)):
            with patch.dict(os.environ, dict(RC6_SCOPED_COMMIT='')):
                with self.assertRaises(ValueError):
                    qa.verify_report(report, lock, sha, 'arm64')
            with patch.dict(os.environ, scope):
                qa.verify_report(report, lock, sha, 'arm64')
                with patch.dict(os.environ, dict(RELEASE_TAG='')):
                    qa.verify_report(report, lock, sha, 'arm64')
                for broken_env in (dict(RELEASE_TAG='v0.1.19.0-RC5'), dict(VALIDATION_SCOPE='hosts'),
                                   dict(RC6_SCOPED_COMMIT='d' * 40), dict(GITHUB_REF='refs/heads/topic')):
                    with patch.dict(os.environ, broken_env), self.assertRaises(ValueError):
                        qa.verify_report(report, lock, sha, 'arm64')
                for idx, change in ((0, {'function': 'prior-specialist'}), (1, {'function': 'pass'}),
                                    (1, {'installation': 'fail'}), (1, {'cases': ['fabricated fresh coverage']}),
                                    (1, {'priorEvidence': 'https://example.invalid/'})):
                    broken = copy.deepcopy(report)
                    broken['plugins'][idx].update(change)
                    with self.subTest(row=idx, change=change), self.assertRaises(ValueError):
                        qa.verify_report(broken, lock, sha, 'arm64')
                broken_lock = copy.deepcopy(lock)
                broken_lock['plugins'][1]['sha256'] = 'd' * 64
                with self.assertRaisesRegex(ValueError, 'does not match the exact frozen packages'):
                    qa.verify_report(report, broken_lock, sha, 'arm64')
                with self.assertRaisesRegex(ValueError, 'expired'):
                    active(sha, datetime(2026, 12, 3, tzinfo=timezone.utc))


if __name__ == '__main__':
    unittest.main()
