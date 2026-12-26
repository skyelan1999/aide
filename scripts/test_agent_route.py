"""Regression tests for the route's deletion and release boundaries."""
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from concurrent.futures import ThreadPoolExecutor
from unittest import mock

spec = importlib.util.spec_from_file_location('route', Path(__file__).with_name('agent-route.py'))
route = importlib.util.module_from_spec(spec)
spec.loader.exec_module(route)
CONFIG = json.loads((route.ROOT / 'docs/agent/router.json').read_text())


class RouteTests(unittest.TestCase):
    def test_bundled_license_requests_include_checkout_and_native_acceptance(self):
        for text in ('加密授权组件默认编译到 Aide', '那个授权组建的', 'PP 插件授权中心',
                     'win 和 linux 的适配', 'Windows ARM64 license runtime', 'pp-core', 'license_component.py'):
            with self.subTest(text=text):
                self.assertEqual(route.select_skills(text, CONFIG)[0]['id'], 'runtime-release')
        result = subprocess.run([sys.executable, str(route.ROOT / 'scripts/agent-route.py'),
                                 'prompt', 'codex', '--request', '加密授权组件'],
                                check=True, text=True, capture_output=True)
        for required in ('scripts/license_component.py verify-all', 'Git 检出必须自带',
                         'Contents/Helpers', 'Windows 启动器内嵌 PE', 'Linux 用户会话', '授权中心 → 重新检测'):
            self.assertIn(required, result.stdout)
        self.assertFalse(any(r['id'] == 'runtime-release' for r in route.select_skills('修复文件访问权限', CONFIG)))

    def native_fixture(self, head=None):
        validation = {'status': 'pass', 'evidence': ['Native UI acceptance recorded'], 'isolated_used': False,
                      'runtime_identity': 'Daily Aide version and build fingerprint'}
        receipt = {'status': 'pass', 'task': 'test', 'fingerprint': 'abc',
                   'url': 'https://127.0.0.1:9999', 'instanceId': 'native-instance'}
        if head:
            receipt['head'] = head
        return {'id': 'test', 'native_aide_validation': validation}, receipt

    def test_snapshot_owner_outlives_its_execution_and_cleanup_deadlines(self):
        runner = route.runpy.run_path(str(route.ROOT / 'scripts/test_go_snapshot.py'))
        deadline = route.check_timeout(['python3', 'scripts/test_go_snapshot.py'])
        self.assertGreater(deadline, runner['HOST_TIMEOUT_SECONDS'] + 10)
        self.assertLessEqual(deadline, runner['HOST_TIMEOUT_SECONDS'] + 60)
        self.assertEqual(route.check_timeout(['bash', 'scripts/aide.sh', 'test']), deadline)
        # Changing the child budget must move the owner budget too.
        with mock.patch.object(route.runpy, 'run_path', return_value={'HOST_TIMEOUT_SECONDS': 1234}):
            self.assertEqual(route.check_timeout(['python3', 'scripts/test_go_snapshot.py']), 1264)
            self.assertEqual(route.check_timeout(['bash', 'scripts/aide.sh', 'test']), 1264)
        self.assertEqual(route.check_timeout(['node', 'scripts/example.test.cjs']), 600)

    def test_public_runtime_asset_gate_fails_closed(self):
        for code in (0, 1):
            with mock.patch.object(route.subprocess, 'run', return_value=mock.Mock(returncode=code)) as run:
                if code:
                    with self.assertRaises(ValueError): route.check_public_runtime_assets()
                else:
                    route.check_public_runtime_assets()
                self.assertIn('verify_prebuilt_assets.py', run.call_args.args[0][1])
                self.assertEqual(run.call_args.kwargs['timeout'], 45)
        with mock.patch.object(route.subprocess, 'run', side_effect=subprocess.TimeoutExpired('fixture', 45)):
            with self.assertRaisesRegex(ValueError, "timed out"): route.check_public_runtime_assets()

    def test_explicit_interpreter_overrides(self):
        with tempfile.TemporaryDirectory() as tmp:
            executable = Path(tmp) / 'bash.exe'
            executable.write_bytes(b'fixture')
            with mock.patch.dict('os.environ', {'AIDE_BASH': str(executable)}):
                self.assertEqual(route.resolve_check_command(['bash', '-n', 'script.sh']), [str(executable), '-n', 'script.sh'])
            with mock.patch.dict('os.environ', {'AIDE_BASH': str(executable) + '.missing'}):
                with self.assertRaises(ValueError):
                    route.resolve_check_command(['bash', '-n', 'script.sh'])
        self.assertEqual(route.resolve_check_command(['git', 'status']), ['git', 'status'])

    def test_task_path_rejects_escape(self):
        for value in ('../outside', '/tmp/a', 'a/b', 'A B', ''):
            with self.assertRaises(ValueError): route.task_path(value)

    def test_release_gate(self):
        task = {f: 'recorded' for f in ('request', 'scope', 'acceptance', 'release_authorization', 'rollback')}
        native, native_receipt = self.native_fixture()
        task.update(native)
        task['stages'] = {s: {'status': 'pass', 'summary': 'checked', 'evidence': ['record']} for s in CONFIG['stages'][:-1]}
        receipt = {'profile': 'full', 'status': 'pass', 'fingerprint': 'abc'}
        self.assertEqual(route.release_errors(task, receipt, CONFIG, 'abc', native_receipt=native_receipt), [])
        self.assertTrue(route.release_errors(task, receipt, CONFIG, 'changed', native_receipt=native_receipt))
        task['stages']['verification']['status'] = 'not_run'
        self.assertTrue(route.release_errors(task, receipt, CONFIG, 'abc', native_receipt=native_receipt))
        receipt['profile'] = 'quick'
        self.assertTrue(route.release_errors(task, receipt, CONFIG, 'abc', native_receipt=native_receipt))

    def test_release_gate_requires_same_head_as_full_verification(self):
        task = {f: 'recorded' for f in ('request', 'scope', 'acceptance', 'release_authorization', 'rollback')}
        native, native_receipt = self.native_fixture('verified-head')
        task.update(native)
        task['stages'] = {s: {'status': 'pass', 'summary': 'checked', 'evidence': ['record']} for s in CONFIG['stages'][:-1]}
        receipt = {'profile': 'full', 'status': 'pass', 'fingerprint': 'abc', 'head': 'verified-head'}
        self.assertEqual(route.release_errors(task, receipt, CONFIG, 'abc', 'verified-head', native_receipt), [])
        self.assertIn('The full verification receipt must match the current Git revision',
                      route.release_errors(task, receipt, CONFIG, 'abc', 'changed-head', native_receipt))

    def test_native_aide_gate_requires_evidence_and_prior_isolation_authorization(self):
        task, receipt = self.native_fixture('head')
        self.assertEqual(route.native_validation_errors(task, receipt, 'abc', 'head'), [])
        self.assertTrue(route.native_validation_errors(task, {}, 'abc', 'head'))
        self.assertTrue(route.native_validation_errors(task, receipt, 'changed', 'head'))
        self.assertTrue(route.native_validation_errors(task, receipt, 'abc', 'other-head'))
        task['native_aide_validation']['evidence'] = []
        self.assertTrue(route.native_validation_errors(task, receipt, 'abc', 'head'))
        task['native_aide_validation']['evidence'] = ['UI test']
        task['native_aide_validation']['isolated_used'] = True
        self.assertIn('Prior explicit authorization is required for isolated Aide use',
                      route.native_validation_errors(task, receipt, 'abc', 'head'))
        task['native_aide_validation']['isolated_authorization'] = 'User request and scope'
        self.assertTrue(route.native_validation_errors(task, receipt, 'abc', 'head'))
        task['native_aide_validation']['isolated_authorized_actions'] = [route.ACTION]
        self.assertEqual(route.native_validation_errors(task, receipt, 'abc', 'head'), [])

    def test_isolated_aide_requires_scoped_prior_authorization(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            tasks = root / 'docs/tasks'
            tasks.mkdir(parents=True)
            path = tasks / 'test.json'
            validation = {'isolated_used': False, 'isolated_authorization': '',
                          'isolated_authorized_actions': [route.ACTION]}
            path.write_text(json.dumps({'native_aide_validation': validation}))
            check = route.require_isolated_aide_authorization
            with self.assertRaisesRegex(ValueError, 'blocked'):
                check('test', root=root, environ={})
            validation['isolated_authorization'] = 'User message explicitly authorizes isolated validation'
            validation['isolated_authorized_actions'] = []
            path.write_text(json.dumps({'native_aide_validation': validation}))
            with self.assertRaisesRegex(ValueError, 'blocked'):
                check('test', root=root, environ={})
            validation['isolated_authorized_actions'] = [route.ACTION]
            path.write_text(json.dumps({'native_aide_validation': validation}))
            with self.assertRaisesRegex(ValueError, 'isolated-aide-build'):
                check('test', root=root, environ={}, actions=(route.BUILD_ACTION, route.ACTION))
            validation['isolated_authorized_actions'].append(route.BUILD_ACTION)
            path.write_text(json.dumps({'native_aide_validation': validation}))
            check('test', root=root, environ={}, record_use=True)
            self.assertTrue(json.loads(path.read_text())['native_aide_validation']['isolated_used'])
            check('test', root=root, environ={}, record_use=True, actions=(route.BUILD_ACTION, route.ACTION))
            used = json.loads(path.read_text())['native_aide_validation']['isolated_actions_used']
            self.assertEqual(set(used), {route.ACTION, route.BUILD_ACTION})
            with self.assertRaises(ValueError):
                check('../test', root=root, environ={})
            with self.assertRaises(ValueError):
                check(root=root, environ={'GITHUB_ACTIONS': 'true', 'GITHUB_EVENT_NAME': 'push',
                                          'AIDE_ISOLATED_AIDE_AUTHORIZATION': 'not a dispatch'})
            check(root=root, environ={'GITHUB_ACTIONS': 'true', 'GITHUB_EVENT_NAME': 'workflow_dispatch',
                                      'AIDE_ISOLATED_AIDE_AUTHORIZATION': 'Explicit user authorization'})

    def test_full_and_direct_isolated_checks_block_before_docker(self):
        env = {key: value for key, value in os.environ.items()
               if key not in ('GITHUB_ACTIONS', 'GITHUB_EVENT_NAME', 'AIDE_ISOLATED_AIDE_AUTHORIZATION',
                              'AIDE_ISOLATED_AUTHORIZATION_TASK')}
        for command in (['scripts/agent-route.py', 'verify', 'full'], ['scripts/test_go_snapshot.py'],
                        ['scripts/test_runtime_assets.py'], ['scripts/test_office_preview.py'],
                        ['scripts/test_optional_step.py'],
                        ['scripts/test_launcher_clean_environment.py', '--root', '/unused', '--evidence', '/unused',
                         '--allow-real-build'],
                        ['scripts/native_aide_gate.py', '--record-use'],
                        ['scripts/ci/build_candidate.py', '--arch', 'arm64', '--out', '/unused'],
                        ['scripts/ci/public_plugins.py', 'run', '--image', 'unused', '--out', '/unused']):
            with self.subTest(command=command):
                result = subprocess.run([sys.executable, *command], cwd=route.ROOT, env=env,
                                        capture_output=True, text=True, timeout=15)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('BLOCKED: Isolated Aide is blocked', result.stderr)

    def test_native_aide_probe_rejects_nonlocal_and_credentialed_urls(self):
        for url in ('http://127.0.0.1:9999', 'https://example.com', 'https://127.0.0.1@evil.example',
                    'https://user@127.0.0.1:9999', 'https://127.0.0.1:9999/path',
                    'https://127.0.0.1:9999?token=x'):
            with self.subTest(url=url), self.assertRaises(ValueError):
                route.probe_native_aide(url)

    def test_alternate_native_endpoint_requires_confirmation(self):
        task, receipt = self.native_fixture()
        alternate = 'https://127.0.0.1:9998'
        self.assertTrue(route.native_endpoint_allowed(task, route.NATIVE_AIDE_URL))
        self.assertFalse(route.native_endpoint_allowed(task, alternate))
        task['native_aide_validation']['confirmed_native_url'] = alternate
        self.assertFalse(route.native_endpoint_allowed(task, alternate))
        task['native_aide_validation']['native_endpoint_confirmation'] = 'User confirmed daily endpoint'
        self.assertTrue(route.native_endpoint_allowed(task, alternate))
        receipt['url'] = alternate
        self.assertEqual(route.native_validation_errors(task, receipt, 'abc'), [])

    def test_ci_native_source_check_requires_current_recorded_acceptance(self):
        with tempfile.TemporaryDirectory() as tmp:
            tasks = Path(tmp)
            task, receipt = self.native_fixture()
            path = tasks / 'test.json'
            path.write_text(json.dumps(task))
            self.assertIsNone(route.native_source_task(tasks, 'abc'))
            task['native_aide_validation']['native_health'] = {
                key: receipt[key] for key in ('fingerprint', 'url', 'instanceId')}
            path.write_text(json.dumps(task))
            self.assertEqual(route.native_source_task(tasks, 'abc'), 'test')
            self.assertIsNone(route.native_source_task(tasks, 'changed'))
            task['native_aide_validation']['evidence'] = []
            path.write_text(json.dumps(task))
            self.assertIsNone(route.native_source_task(tasks, 'abc'))

    def test_full_verification_requires_at_least_one_check(self):
        self.assertFalse(route.verification_passed([], 'same', 'same'))
        self.assertTrue(route.verification_passed([{'exit': 0}], 'same', 'same'))
        self.assertFalse(route.verification_passed([{'exit': 0}], 'old', 'new'))

    def test_task_creation_is_atomic_and_does_not_follow_predictable_temp_symlink(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            target = root / 'outside.json'
            target.write_text('keep')
            tasks = root / 'docs/tasks'
            tasks.mkdir(parents=True)
            destination = tasks / 'demo.json'
            (tasks / 'demo.tmp').symlink_to(target)
            route.create_json(destination, {'winner': 'first'})
            self.assertEqual(json.loads(destination.read_text()), {'winner': 'first'})
            self.assertEqual(target.read_text(), 'keep')
            self.assertTrue((tasks / 'demo.tmp').is_symlink())
            with self.assertRaises(FileExistsError):
                route.create_json(destination, {'winner': 'second'})
            self.assertEqual(json.loads(destination.read_text()), {'winner': 'first'})

    def test_concurrent_task_creators_have_one_winner(self):
        with tempfile.TemporaryDirectory() as tmp:
            destination = Path(tmp) / 'docs/tasks/race.json'
            def create(value):
                try:
                    route.create_json(destination, {'winner': value})
                    return 'created'
                except FileExistsError:
                    return 'exists'
            with ThreadPoolExecutor(max_workers=2) as pool:
                results = list(pool.map(create, ('first', 'second')))
            self.assertCountEqual(results, ['created', 'exists'])
            self.assertIn(json.loads(destination.read_text())['winner'], ('first', 'second'))

    def test_clean_deletion_refuses_parent_symlink_swap_after_enumeration(self):
        if os.open not in os.supports_dir_fd or os.unlink not in os.supports_dir_fd or not hasattr(os, 'O_NOFOLLOW'):
            self.skipTest('platform lacks directory-handle no-follow unlink')
        original = route.ROOT
        outside = None
        try:
            with tempfile.TemporaryDirectory() as tmp:
                route.ROOT = Path(tmp)
                subprocess.run(['git', 'init', '-q', tmp], check=True)
                subtree = route.ROOT / 'sub'
                subtree.mkdir()
                candidate = subtree / '.DS_Store'
                candidate.write_text('inside')
                outside = route.ROOT.parent / (route.ROOT.name + '-outside')
                outside.mkdir()
                external = outside / '.DS_Store'
                external.write_text('outside')
                found = route.candidates(CONFIG)
                selected = next(p for p in found if p.relative_to(route.ROOT).as_posix() == 'sub/.DS_Store')
                subtree.rename(route.ROOT / 'sub-original')
                subtree.symlink_to(outside, target_is_directory=True)
                with self.assertRaises(OSError):
                    route.remove_candidate(route.ROOT, selected)
                self.assertEqual(external.read_text(), 'outside')
                self.assertEqual((route.ROOT / 'sub-original/.DS_Store').read_text(), 'inside')
        finally:
            route.ROOT = original
            if outside and outside.exists():
                for child in outside.iterdir():
                    child.unlink()
                outside.rmdir()

    def test_cleanup_preserves_unknown_protected_tracked_and_symlinks(self):
        original = route.ROOT
        with tempfile.TemporaryDirectory() as tmp:
            try:
                route.ROOT = Path(tmp)
                subprocess.run(['git', 'init', '-q', tmp], check=True)
                for folder in ('src', '.data', 'tracked', 'link'):
                    (route.ROOT / folder).mkdir()
                for name in ('.DS_Store', 'src/.DS_Store', '.data/.DS_Store', 'tracked/.DS_Store', 'unknown.txt'):
                    (route.ROOT / name).write_text('keep unless metadata')
                (route.ROOT / 'link/.DS_Store').symlink_to(route.ROOT / 'unknown.txt')
                subprocess.run(['git', '-C', tmp, 'add', 'tracked/.DS_Store'], check=True)
                self.assertEqual({str(p.relative_to(route.ROOT)) for p in route.candidates(CONFIG)}, {'.DS_Store', 'src/.DS_Store'})
            finally:
                route.ROOT = original


if __name__ == '__main__': unittest.main()
