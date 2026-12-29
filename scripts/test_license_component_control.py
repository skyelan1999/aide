import hashlib
import importlib.util
import json
import os
import plistlib
import runpy
import sys
from unittest.mock import patch
from pathlib import Path
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('license-component-control.sh')


def load(name):
    spec = importlib.util.spec_from_file_location(name, SCRIPT.with_name(name + '.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


client = load('license_component')


class BundledLicenseTests(unittest.TestCase):
    def test_target_matrix_and_arch_specific_distributions(self):
        builder = runpy.run_path(str(SCRIPT.with_name('build-windows-launcher.py')))
        manifest = builder['source_manifest']()
        for arch, machine in [('amd64', 'x86_64'), ('arm64', 'aarch64')]:
            for target, platforms in [('full', ['darwin', 'linux']), ('macos', ['darwin']), ('ubuntu', ['linux'])]:
                with self.subTest(arch=arch, target=target), tempfile.TemporaryDirectory() as tmp:
                    scripts = Path(tmp) / 'scripts'
                    client.stage(scripts, target + '-' + arch)
                    self.assertTrue((scripts / 'license-component-control.sh').is_file())
                    self.assertEqual((scripts / 'license_linux.py').is_file(), 'linux' in platforms)
                    self.assertEqual({p.name for p in (scripts / 'components').iterdir()},
                                     {'NOTICE.txt'} | {client.runtime_name(system, machine) for system in platforms})
                    for system in platforms:
                        name = client.runtime_name(system, machine)
                        self.assertIn('scripts/components/' + name, manifest['files'])
                        self.assertTrue((scripts / 'components' / name).stat().st_mode & 0o100)
                        self.assertEqual(client.checked(scripts / 'components' / name), client.payload(system, arch))
            with tempfile.TemporaryDirectory() as tmp:
                (name, expected), notices = builder['license_helper'](Path(tmp), arch)
                self.assertIn('scripts/components/' + name, manifest['files'])
                self.assertIn('github.com/danieljoos/wincred', notices)
                data = (Path(tmp) / name).read_bytes()
                offset = int.from_bytes(data[60:64], 'little')
                self.assertEqual(data[offset:offset+4], b'PE\0\0')
                self.assertEqual(int.from_bytes(data[offset+4:offset+6], 'little'),
                                 0x8664 if arch == 'amd64' else 0xaa64)
                self.assertEqual(hashlib.sha256(data).hexdigest(), expected)

    def test_no_fallback_to_installed_runtime_cache_or_network(self):
        name = client.runtime_name('Darwin', 'arm64')
        with tempfile.TemporaryDirectory() as tmp, patch.object(client, 'COMPONENTS', Path(tmp) / 'components'):
            client.COMPONENTS.mkdir()
            cached = Path(tmp) / 'distribution' / name
            cached.parent.mkdir()
            cached.write_bytes((SCRIPT.parent / 'components' / name).read_bytes())
            source = client.COMPONENTS / name
            with patch.object(client, 'BASE', Path(tmp)), patch('socket.create_connection', side_effect=AssertionError):
                with self.assertRaises(ValueError):
                    client.payload('Darwin', 'arm64')
                source.write_bytes(b'version https://git-lfs.github.com/spec/v1')
                with self.assertRaisesRegex(ValueError, 'digest'):
                    client.payload('Darwin', 'arm64')
                source.unlink()
                source.symlink_to(cached)
                with self.assertRaises(ValueError):
                    client.payload('Darwin', 'arm64')
                with self.assertRaises(ValueError):
                    client.payload('Linux', 'armv7')

    def test_mac_prefers_the_signed_app_and_rejects_corrupt_helper(self):
        with tempfile.TemporaryDirectory() as tmp, patch('platform.machine', return_value='arm64'):
            app = Path(tmp) / 'Aide.app'
            helper = app / 'Contents/Helpers/pp-core-darwin-arm64'
            helper.parent.mkdir(parents=True)
            helper.write_bytes(client.payload('darwin', 'arm64'))
            helper.chmod(0o755)
            with patch('runpy.run_path', return_value={'current_app': lambda root: app,
                                                       'verified_app': lambda path: self.assertEqual(path, app)}):
                self.assertEqual(client.mac_program(Path(tmp)), helper)
                helper.write_bytes(b'tampered')
                with self.assertRaises(ValueError):
                    client.mac_program(Path(tmp))

    @unittest.skipUnless(os.name == 'posix', 'Unix bridge')
    def test_linux_stop_is_generation_and_installation_scoped(self):
        with patch.dict(sys.modules, license_component=client):
            linux = load('license_linux')
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, XDG_CONFIG_HOME=tmp):
            root = Path(tmp)
            base = linux.base_dir()
            linux.stop(root)
            base.mkdir(parents=True)
            (base / 'supervisor.lock').touch()
            (base / 'supervisor.ready').write_text('1234')
            generation = 'a' * 32
            receipt = base / 'supervisor.json'
            receipt.write_text(json.dumps(dict(root=str(root), generation=generation)))
            request = base / ('stop-' + generation)
            with patch.object(linux.fcntl, 'flock', side_effect=BlockingIOError):
                with self.assertRaisesRegex(ValueError, 'different installation'):
                    linux.stop(root / 'other')
            self.assertFalse(request.exists())
            with patch.object(linux.fcntl, 'flock', side_effect=[BlockingIOError, None]), \
                    patch.object(linux.time, 'sleep', side_effect=lambda _: self.assertTrue(request.exists())):
                linux.stop(root)
            self.assertFalse(request.exists())
            linux.stop(root)

    @unittest.skipUnless(os.name == 'posix', 'Unix bridge')
    def test_linux_private_bridge_and_peer_selection(self):
        with patch.dict(sys.modules, license_component=client):
            linux = load('license_linux')
        with tempfile.TemporaryDirectory() as tmp, patch.dict(os.environ, XDG_CONFIG_HOME=tmp):
            root = Path(tmp)
            self.assertEqual(linux.base_dir(), root / 'aide/pp-offline-license')
            with patch.object(linux, 'docker', return_value='Docker Desktop'):
                self.assertIsNone(linux.gateway())
            with patch.object(linux, 'docker', side_effect=['Linux', '[{"Options":{},"Driver":"host"}]']):
                with self.assertRaises(ValueError):
                    linux.gateway()
            with patch.object(linux, 'docker', side_effect=['a12345678900', '172.19.0.5', 'a12345678900', '172.19.0.5']) as cli:
                self.assertTrue(linux.authorized_peer(root, '172.19.0.5'))
                self.assertFalse(linux.authorized_peer(root, '172.19.0.6'))
                self.assertIn('label=com.docker.compose.project.working_dir=' + str(root), cli.call_args_list[0].args)
            (linux.base_dir() / 'bridge').mkdir(parents=True)
            scripts = root / 'source/scripts'
            scripts.mkdir(parents=True)
            control = scripts / SCRIPT.name
            control.write_bytes(SCRIPT.read_bytes())
            uname = root / 'uname'
            uname.write_text('#!/bin/sh\necho Linux\n')
            uname.chmod(0o700)
            output = subprocess.check_output(['sh', str(control), 'prepare'], text=True,
                                             env=dict(os.environ, PATH=tmp + os.pathsep + os.environ['PATH']))
            import json
            volume, = json.loads(Path(output.strip()).read_text())['services']['aide']['volumes']
            self.assertEqual(volume['source'], str(linux.base_dir() / 'bridge'))
            self.assertTrue(volume['read_only'])
            self.assertEqual(volume['target'], '/run/pp-license')


class MacLicenseRebindTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.helper = self.root / 'Aide.app/Contents/Helpers/pp-core-darwin-arm64'
        self.helper.parent.mkdir(parents=True)
        self.helper.write_bytes(b'synthetic helper')
        self.base = self.root / 'service'
        self.plist = self.root / 'service.plist'
        for name, value in [('BASE', self.base), ('PLIST', self.plist), ('LOGIN_PLIST', self.root / 'login.plist')]:
            replace = patch.object(client, name, value)
            replace.start()
            self.addCleanup(replace.stop)
        (self.base / 'bridge').mkdir(parents=True)
        (self.base / 'bridge/connection.json').write_text(json.dumps({
            'endpoint': 'http://127.0.0.1:1234', 'managedProtocol': 1, 'token': 'fixture'}))
        self.prior = client.configuration(self.root, self.helper, {})
        self.plist.write_bytes(plistlib.dumps(self.prior))
        self.launch = patch.object(client, 'launch')
        self.ctl = self.launch.start()
        self.addCleanup(self.launch.stop)
        job = patch.object(client.subprocess, 'check_output', side_effect=lambda *a, **kw:
                           'path = ' + str(self.plist if self.plist.exists() else client.LOGIN_PLIST))
        job.start()
        self.addCleanup(job.stop)

    def test_launchd_path_checks_identity_on_reopen_and_stop(self):
        canonical = self.plist.resolve()
        with patch.object(client.subprocess, 'check_output', return_value='\tpath = ' + str(canonical)):
            client.verify_mac_job('fixture', self.plist, self.prior)
        other = self.root / 'other.plist'
        other.write_bytes(self.plist.read_bytes())
        with patch.object(client.subprocess, 'check_output', return_value='path = ' + str(other)):
            with self.assertRaisesRegex(ValueError, 'registration'):
                client.activate_mac(self.root, self.helper)
            with self.assertRaisesRegex(ValueError, 'registration'):
                client.stop_mac(self.root)
        self.assertEqual([c.args[0] for c in self.ctl.call_args_list], ['print', 'print'])

    def test_stop_migrates_login_job_then_start_reuses_settings(self):
        self.plist.rename(client.LOGIN_PLIST)
        descriptor = self.base / 'bridge/connection.json'
        def launch(action, *args, **kwargs):
            if action == 'bootout':
                descriptor.unlink()
            return descriptor.exists() or action == 'bootstrap'
        self.ctl.side_effect = launch
        with patch.object(client.subprocess, 'check_output', return_value='path = ' + str(client.LOGIN_PLIST)), \
                patch.object(client, 'healthy', return_value=True):
            client.stop_mac(self.root)
            self.assertFalse(client.LOGIN_PLIST.exists())
            self.assertEqual(plistlib.loads(self.plist.read_bytes()), self.prior)
            client.stop_mac(self.root)
            client.activate_mac(self.root, self.helper)
        actions = [call.args[0] for call in self.ctl.call_args_list]
        self.assertEqual(actions.count('bootout'), 1)
        self.assertEqual(actions.count('bootstrap'), 1)

    def test_stop_rejects_foreign_job_unverified_path_and_busy_service(self):
        with self.assertRaisesRegex(ValueError, 'different installation'):
            client.stop_mac(self.root / 'another')
        with patch.object(client.subprocess, 'check_output', return_value='path = elsewhere'):
            with self.assertRaisesRegex(ValueError, 'registration'):
                client.stop_mac(self.root)
        with patch.object(client.subprocess, 'check_output', return_value='path = ' + str(self.plist)), \
                patch.object(client, 'healthy', return_value=False), \
                patch.object(client.time, 'monotonic', side_effect=[0, 61]):
            with self.assertRaisesRegex(RuntimeError, 'idle'):
                client.stop_mac(self.root)
        self.assertEqual([c.args[0] for c in self.ctl.call_args_list], ['print', 'print'])

    def test_failed_migration_preserves_login_configuration(self):
        self.plist.rename(client.LOGIN_PLIST)
        self.ctl.side_effect = [True, True, False, RuntimeError('bootstrap'), True, True]
        with patch.object(client, 'healthy', return_value=True):
            with self.assertRaisesRegex(RuntimeError, 'bootstrap'):
                client.activate_mac(self.root, self.helper)
        self.assertFalse(self.plist.exists())
        self.assertEqual(plistlib.loads(client.LOGIN_PLIST.read_bytes()), self.prior)
        self.assertEqual(self.ctl.call_args.args[-1], str(client.LOGIN_PLIST))

    def test_background_agent_migrates_only_when_idle_and_only_once(self):
        legacy = dict(self.prior, ProcessType='Background')
        self.plist.write_bytes(plistlib.dumps(legacy))
        self.ctl.side_effect = [True, True, False, True, True]
        with patch.object(client, 'healthy', side_effect=[False, True, True, True]) as probe, \
                patch.object(client.time, 'sleep'):
            client.activate_mac(self.root, self.helper)
            client.activate_mac(self.root, self.helper)
        self.assertEqual([c.kwargs.get('require_idle') for c in probe.call_args_list],
                         [True, True, None, None])
        self.assertEqual([c.args[0] for c in self.ctl.call_args_list],
                         ['print', 'bootout', 'print', 'bootstrap', 'print'])
        self.assertEqual(plistlib.loads(self.plist.read_bytes()), dict(legacy, ProcessType='Standard'))
        self.assertEqual(plistlib.loads((self.base / 'previous-service.plist').read_bytes()), legacy)

    def test_same_file_keeps_service_replaced_file_rebinds_once(self):
        with patch.object(client, 'healthy') as probe:
            client.activate_mac(self.root, self.helper)
            probe.assert_called_once_with(self.base)
            probe.reset_mock()
            self.assertEqual([c.args[0] for c in self.ctl.call_args_list], ['print'])
            self.ctl.reset_mock()
            replacement = self.root / 'replacement'
            replacement.write_bytes(self.helper.read_bytes())
            replacement.replace(self.helper)
            self.ctl.side_effect = [True, True, False, True]
            probe.side_effect = [False, True, True]
            with patch.object(client.time, 'sleep'):
                client.activate_mac(self.root, self.helper)
            self.assertEqual([c.args[0] for c in self.ctl.call_args_list],
                             ['print', 'bootout', 'print', 'bootstrap'])
            self.assertEqual([c.kwargs.get('require_idle') for c in probe.call_args_list],
                             [True, True, None])
            current = plistlib.loads(self.plist.read_bytes())
            self.assertEqual(current['ProgramArguments'], self.prior['ProgramArguments'])
            self.assertNotEqual(current['EnvironmentVariables']['AIDE_COMPONENT_FILE_ID'],
                                self.prior['EnvironmentVariables']['AIDE_COMPONENT_FILE_ID'])
            self.assertEqual(current, client.configuration(self.root, self.helper, current))
            self.assertEqual(plistlib.loads((self.base / 'previous-service.plist').read_bytes()), self.prior)

    def test_busy_service_keeps_legacy_registration_until_idle(self):
        del self.prior['EnvironmentVariables']['AIDE_COMPONENT_FILE_ID']
        self.plist.write_bytes(plistlib.dumps(self.prior))
        with patch.object(client, 'healthy', return_value=False), \
                patch.object(client.time, 'monotonic', side_effect=[0, 61]):
            with self.assertRaisesRegex(RuntimeError, 'idle'):
                client.activate_mac(self.root, self.helper)
        self.assertEqual([c.args[0] for c in self.ctl.call_args_list], ['print'])
        self.assertEqual(plistlib.loads(self.plist.read_bytes()), self.prior)

    def test_idle_probe_checks_all_running_and_waiting_calls(self):
        idle = {'running': 0, 'waiting': 0}
        with patch.object(client.http.client, 'HTTPConnection') as connect:
            response = connect.return_value.getresponse.return_value
            response.status = 200
            for other, expected in [(idle, True), ({'running': 1, 'waiting': 0}, False),
                                    ({'running': 0, 'waiting': 1}, False), ({}, False)]:
                result = {'managedProtocol': 1, 'business': {'one': idle, 'two': other}}
                response.read.return_value = json.dumps({'ok': True, 'result': result}).encode()
                self.assertTrue(client.healthy(self.base))
                self.assertEqual(client.healthy(self.base, require_idle=True), expected)


class LicenseServiceTests(unittest.TestCase):
    def test_installed_service_reopens_without_forcing_replacement(self):
        for installed, registered, fail, expected in [(False, False, False, []),
                (True, True, False, ['print', 'kickstart']),
                (True, False, False, ['print', 'bootstrap', 'kickstart']),
                (True, True, True, ['print', 'kickstart'])]:
            with self.subTest(installed=installed, registered=registered, fail=fail), tempfile.TemporaryDirectory() as tmp:
                root = Path(tmp)
                plist = root/'Library/LaunchAgents/com.skyelan.aide.pp-offline-license.plist'
                if installed:
                    plist.parent.mkdir(parents=True)
                    plist.write_text('synthetic fixture')
                (root/'uname').write_text('#!/bin/sh\necho Darwin\n'.replace('\\n','\n'))
                ctl = root/'launchctl'
                ctl.write_text('#!/bin/sh\necho "$1" >> "$FIX_LOG"\n'
                               '[ "$1" != print ] || [ "$FIX_REGISTERED" = 1 ] || exit 1\n'
                               '[ "$1" != kickstart ] || [ "$FIX_FAIL" = 0 ]\n')
                for p in (root/'uname', ctl):
                    p.chmod(0o700)
                log = root/'calls'
                fixture = root/'control.sh'
                fixture.write_text(SCRIPT.read_text().replace('$HOME', tmp))
                env = dict(os.environ, PATH=tmp+os.pathsep+os.environ['PATH'],
                           FIX_LOG=str(log), FIX_REGISTERED=str(int(registered)), FIX_FAIL=str(int(fail)))
                result = subprocess.run(['sh', str(fixture)], env=env, capture_output=True)
                self.assertEqual(log.read_text().splitlines() if log.exists() else [], expected)
                self.assertEqual(result.returncode != 0, installed and fail)



class BridgeMountTests(unittest.TestCase):
    def test_private_bridge_is_mounted_readonly_without_device_state(self):
        import json
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            home = root/'account'
            bridge = home/'Library/Application Support/aide/pp-offline-license/bridge'
            bridge.mkdir(parents=True)
            plist = home/'Library/LaunchAgents/com.skyelan.aide.pp-offline-license.plist'
            plist.parent.mkdir(parents=True)
            plist.write_text('synthetic')
            scripts = root/'source/scripts'
            scripts.mkdir(parents=True)
            script = scripts/'license-component-control.sh'
            script.write_text(SCRIPT.read_text().replace('$HOME', str(home)))
            uname = root/'uname'
            uname.write_text('#!/bin/sh\necho Darwin\n')
            uname.chmod(0o700)
            result = subprocess.run(['sh', str(script), 'prepare'], env=dict(os.environ, PATH=str(root)+os.pathsep+os.environ['PATH']), capture_output=True, text=True, check=True)
            config = json.loads(Path(result.stdout.strip()).read_text())
            mounts = config['services']['aide']['volumes']
            self.assertEqual(len(mounts), 1)
            self.assertEqual(mounts[0]['source'], str(bridge))
            self.assertEqual(mounts[0]['target'], '/run/pp-license')
            self.assertTrue(mounts[0]['read_only'])
            self.assertFalse(mounts[0]['bind']['create_host_path'])


if __name__ == '__main__':
    unittest.main()
