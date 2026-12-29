#!/usr/bin/env python3
"""Explicit source build, scoped Docker cleanup, diagnostics and delivery (#640).

POSIX entrypoints use this coordinator. Windows entrypoints use the native C++
host; no host Python or PowerShell is required there. Never executes .env.
"""
import argparse
import importlib.util
import hashlib
import json
import os
from pathlib import Path
import re
import selectors
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[1]
IMAGE_ID = re.compile(r"sha256:[a-f0-9]{64}\Z")
PROGRESS_INTERVAL = 10
CONTAINER_ID = re.compile(r"[a-f0-9]{12,64}\Z")


def build_network_module():
    spec = importlib.util.spec_from_file_location('aide_build_network', Path(__file__).with_name('build-network.py'))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class BuildFailure(RuntimeError):
    def __init__(self, code, output):
        super().__init__(f'Docker source build failed ({code}); see local launcher output')
        self.output = output


class PullProgress:
    """Watch only public BuildKit registry steps, not long compiles or extraction."""
    base = re.compile(r'^#(\d+) (?:\[[^]]+\] )?(load metadata for|FROM) '
                      r'((?:docker\.io/|docker\.m\.daocloud\.io/)?(?:library/)?'
                      r'(?:node|golang|python)(?::[\w.-]+)?(?:@sha256:[a-f0-9]{64})?)(?:\s|$)')

    def __init__(self):
        self.layers = {}
        self.pending = {}
        self.fragment = ''

    def feed(self, chunk, now):
        *lines, self.fragment = (self.fragment + chunk).split('\n')
        self.fragment = self.fragment[-4096:]
        for line in lines:
            m = self.base.match(line)
            if m:
                key, kind, ref = m.groups()
                if kind == 'FROM':
                    self.layers[key] = ref
                else:
                    self.pending[key] = (ref, now)
                continue
            step, _, detail = line.partition(' ')
            key = step.removeprefix('#')
            if detail.startswith(('DONE', 'CACHED', 'ERROR', 'CANCELED', 'extracting ')):
                self.pending.pop(key, None)
            elif key in self.layers and detail.startswith('sha256:') and ' / ' in detail:
                self.pending[key] = (self.layers[key], now)

    def stalled(self, now):
        return [ref for ref, last in self.pending.values() if now - last >= 25]


def mainland_base_arguments(output, dockerfile, arguments):
    """Map only the failed public official base, keeping its tag/digest intact."""
    if str(arguments.get('AIDE_CN_SOURCE_FALLBACK', '1')) == '0':
        return {}
    errors = '\n'.join(line for line in output.splitlines() if 'ERROR' in line or 'error:' in line)
    if not re.search(r'failed to (resolve source metadata|authorize|fetch (anonymous |oauth )?token|do request)|pull access denied|unexpected status from (HEAD|GET)', errors):
        return {}
    result = {}
    for key in ('PYTHON_BASE', 'NODE_BASE', 'GO_BASE'):
        default = re.search(r'(?m)^ARG ' + key + r'=([^\r\n ]+)', dockerfile)
        ref = str(arguments[key]) if key in arguments else (default[1] if default else '')
        mirror = 'docker.m.daocloud.io/library/'
        canonical = re.sub(r'^(docker\.io/library/|docker\.io/|library/)', '', ref.removeprefix(mirror))
        if (re.fullmatch(r'(python|node|golang)(:[A-Za-z0-9_.-]+)?(@sha256:[a-f0-9]{64})?', canonical)
                and (ref in errors or canonical in errors)):
            result[key] = canonical if ref.startswith(mirror) else mirror + canonical
    return result


def source_package(root=ROOT):
    return (root / '.git').exists() or ((root / 'go.mod').is_file() and (root / 'Dockerfile').is_file())


def version(root=ROOT):
    text = (root / 'version.md').read_text() if (root / 'version.md').is_file() else ''
    match = re.search(r'\b(\d+\.\d+\.\d+\.\d+) RC([1-9]\d*)\b', text)
    if match:
        return match[0], 'v' + match[1] + '-RC' + match[2]
    if (root / '.aide-image').is_file():
        fields = (root / '.aide-image').read_text().split()
        if len(fields) == 4 and re.fullmatch(r'v\d+\.\d+\.\d+\.\d+-RC[1-9]\d*', fields[3]):
            return fields[3][1:].replace('-RC', ' RC'), fields[3]
    raise ValueError('Version identity missing; restore version.md or the complete Release package')


def atomic_json(path, value):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    if path.is_symlink() or path.parent.is_symlink():
        raise ValueError('Launcher state must not use symlinks')
    with tempfile.NamedTemporaryFile(mode='w', dir=path.parent, delete=False) as out:
        temporary = Path(out.name)
        try:
            json.dump(value, out, indent=2)
            out.write('\n')
            out.close()
            os.replace(temporary, path)
        finally:
            temporary.unlink(missing_ok=True)


class Launcher:
    def __init__(self, root=ROOT, dry_run=False):
        self.root = root.resolve()
        self.dry_run = dry_run
        self.scope = hashlib.sha256(os.fsencode(str(self.root))).hexdigest()[:20]
        self.builder = 'aide-' + self.scope
        self.image = 'aide:source-' + self.scope
        self.state = self.root / '.aide-data/build'
        self.receipt = self.state / 'owner.json'
        self.docker = os.environ.get('AIDE_DOCKER_BIN') or shutil.which('docker') or str(Path.home() / '.docker/bin/docker')

    def call(self, args, capture=False, check=True, timeout=180, env=None, progress=None):
        if args[1:3] == ['buildx', 'build'] and not capture:
            return self.stream_build(args, timeout)
        if progress:
            return self.capture_with_progress(args, timeout, env, progress)
        result = subprocess.run(args, cwd=self.root, env=env, text=True,
                                stdout=subprocess.PIPE if capture else None,
                                stderr=subprocess.PIPE if capture else None,
                                timeout=timeout, check=False)
        if check and result.returncode:
            raise RuntimeError(f'{Path(args[0]).name} {args[1] if len(args) > 1 else ""} failed ({result.returncode}); see local launcher output')
        return result.stdout.strip() if capture and result.returncode == 0 else result

    def stream_build(self, args, timeout):
        """Show BuildKit output live, bound diagnostics, and reap on interruption."""
        tail = ''
        progress = PullProgress()
        started = time.monotonic()
        with subprocess.Popen(args, cwd=self.root, stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, start_new_session=True) as process:
            try:
                with selectors.DefaultSelector() as reader:
                    reader.register(process.stdout, selectors.EVENT_READ)
                    while reader.get_map():
                        if time.monotonic() - started >= timeout:
                            raise subprocess.TimeoutExpired(args, timeout)
                        stalled = progress.stalled(time.monotonic())
                        if stalled:
                            diagnostic = 'ERROR: failed to resolve source metadata for ' + ' '.join(stalled) + ' (25s without progress)'
                            print(diagnostic, flush=True)
                            raise BuildFailure(124, tail + '\n' + diagnostic)
                        for key, _ in reader.select(timeout=.25):
                            chunk = os.read(key.fd, 65536)
                            if not chunk:
                                reader.unregister(key.fileobj)
                                break
                            value = chunk.decode('utf-8', errors='replace')
                            print(value, end='', flush=True)
                            progress.feed(value, time.monotonic())
                            tail = (tail + value)[-262144:]
                code = process.wait(timeout=max(.1, timeout - (time.monotonic() - started)))
            except BaseException:
                try:
                    os.killpg(process.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                process.wait()
                raise
        if code:
            raise BuildFailure(code, tail)
        return subprocess.CompletedProcess(args, code)

    def capture_with_progress(self, args, timeout, env, progress):
        """Keep slow source reads visible and reap the whole reader pipeline."""
        print(progress, file=sys.stderr, flush=True)
        started = time.monotonic()
        with subprocess.Popen(args, cwd=self.root, env=env, text=True,
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                              start_new_session=True) as process:
            try:
                while True:
                    remaining = timeout - (time.monotonic() - started)
                    if remaining <= 0:
                        raise subprocess.TimeoutExpired(args, timeout)
                    try:
                        out, err = process.communicate(timeout=min(PROGRESS_INTERVAL, remaining))
                        break
                    except subprocess.TimeoutExpired:
                        elapsed = int(time.monotonic() - started)
                        print(f'AIDE: 仍在读取源码计算指纹（{elapsed} 秒）；云盘目录可能需要下载文件。',
                              file=sys.stderr, flush=True)
            except (subprocess.TimeoutExpired, KeyboardInterrupt):
                # A shell pipeline has grandchildren; killing only bash leaves
                # shasum/xargs reading cloud files after the launcher has exited.
                try:
                    os.killpg(process.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                process.communicate()
                raise
        if process.returncode:
            if err:
                print(err.rstrip(), file=sys.stderr, flush=True)
            raise RuntimeError('Source fingerprint failed; build was not started')
        print(f'AIDE: 源码指纹计算完成（{time.monotonic() - started:.1f} 秒）。',
              file=sys.stderr, flush=True)
        return out.strip()

    def d(self, *args, **kwargs):
        return self.call([self.docker, *args], **kwargs)

    def require_source(self):
        if not source_package(self.root):
            raise ValueError('This is a Release package: build, clean and release are source-package commands')

    def validate_state(self):
        for path in (self.root / '.aide-data', self.state, self.receipt):
            if path.is_symlink():
                raise ValueError('Build state must not use symbolic links')

    def owner(self):
        self.validate_state()
        if not self.receipt.exists():
            return None
        if self.receipt.is_symlink() or self.state.is_symlink():
            raise ValueError('Build ownership receipt must not use symlinks')
        value = json.loads(self.receipt.read_text())
        if value != {'version': 1, 'scope': self.scope, 'builder': self.builder}:
            raise ValueError('Build ownership receipt does not match this installation')
        return value

    def select_build_sources(self, build, arguments):
        network = build_network_module()
        mode = os.environ.get('AIDE_BUILD_SOURCE', str(arguments.pop('AIDE_BUILD_SOURCE', 'auto')))
        if mode not in ('auto', 'standard', 'china'):
            raise ValueError('AIDE_BUILD_SOURCE must be auto, standard or china')
        print('AIDE: 编译前检测标准源与国内源（宿主和可用的 Docker 网络）…', flush=True)
        host = network.assess()
        container = None
        # Reuse an installed Python runtime so assessment does not itself need
        # to download an image from an untested source.
        candidates = [self.image, 'python:3.12-slim-bookworm']
        local = self.d('image', 'ls', '--filter', 'label=aide.runtime-profile=slim',
                       '--format', '{{.ID}}', capture=True, check=False)
        if isinstance(local, str):
            candidates += local.splitlines()[:2]
        for image in candidates:
            present = self.d('image', 'inspect', image, '--format', '{{.Id}}', capture=True, check=False)
            if not isinstance(present, str) or not IMAGE_ID.fullmatch(present.strip()):
                continue
            command = [self.docker, 'run', '--rm', '--pull=never', '--read-only',
                       '--cap-drop=ALL', '--security-opt=no-new-privileges', '--pids-limit=32',
                       '--memory=128m', '--entrypoint=python3']
            if build.get('network') and build['network'] != 'default':
                command += ['--network', build['network']]
            command += [present.strip(), '-c', Path(__file__).with_name('build-network.py').read_text()]
            try:
                result = subprocess.run(command, cwd=self.root, capture_output=True, text=True, timeout=18)
                if result.returncode == 0:
                    container = json.loads(result.stdout)
                    break
            except (OSError, ValueError, subprocess.TimeoutExpired):
                continue
        selected = network.select(host, container, mode, str(arguments.get('AIDE_CN_SOURCE_FALLBACK', '1')) != '0')
        atomic_json(self.state / 'network.json', {'version': 1, 'mode': mode, 'host': host,
                    'container': container, 'selected': selected})
        for kind, region in selected.items():
            print('AIDE: ' + kind + ' → ' + {'standard': '标准源', 'china': '国内源',
                  'unavailable': '均未探测成功，保留原配置并由实际下载校验'}[region], flush=True)
        if container is None:
            print('AIDE: 本地暂无可用于探测的 Python 容器，包源按宿主检测预选；实际容器下载仍会校验。', flush=True)
        if mode == 'auto' and str(arguments.get('AIDE_CN_SOURCE_FALLBACK', '1')) == '0':
            self.npm_fallback = False
            return arguments
        self.npm_source = selected.get('npm', 'standard')
        self.npm_fallback = str(arguments.get('AIDE_CN_SOURCE_FALLBACK', '1')) != '0'
        if selected.get('gnu') in ('standard', 'china') and not arguments.get('AIDE_GNU_SOURCE'):
            arguments['AIDE_GNU_SOURCE'] = selected['gnu']
        index = str(arguments.get('PIP_INDEX_URL', network.PIP['standard']))
        if str(arguments.get('PIP_OFFLINE', '0')) != '1' and index in network.PUBLIC_PIP:
            if selected['pip'] != 'unavailable':
                arguments['PIP_INDEX_URL'] = network.PIP[selected['pip']]
        if selected['apt'] != 'unavailable':
            arguments['AIDE_APT_SOURCE'] = selected['apt']
        dockerfile = (self.root / build.get('dockerfile', 'Dockerfile')).read_text()
        if selected['registry'] == 'china':
            for key in ('PYTHON_BASE', 'NODE_BASE', 'GO_BASE'):
                default = re.search(r'(?m)^ARG ' + key + r'=([^\r\n ]+)', dockerfile)
                ref = str(arguments.get(key, default[1] if default else ''))
                canonical = re.sub(r'^(docker\.io/library/|docker\.io/|library/)', '', ref)
                if re.fullmatch(r'(python|node|golang)(:[A-Za-z0-9_.-]+)?(@sha256:[a-f0-9]{64})?', canonical):
                    arguments[key] = 'docker.m.daocloud.io/library/' + canonical
            self.bootstrap_image = 'docker.m.daocloud.io/moby/buildkit:buildx-stable-1'
        return arguments

    def ensure_builder(self):
        self.validate_state()
        existing = self.d('buildx', 'inspect', self.builder, capture=True, check=False)
        if isinstance(existing, str):
            if not self.owner():
                raise ValueError('A builder with this name exists without this installation receipt; refusing to adopt it')
            return
        self.d('buildx', 'create', '--name', self.builder, '--driver', 'docker-container', '--driver-opt',
               'memory=4g,memory-swap=4g,cpu-period=100000,cpu-quota=200000,restart-policy=no',
               '--driver-opt', 'image=' + getattr(self, 'bootstrap_image', 'moby/buildkit:buildx-stable-1'))
        atomic_json(self.receipt, {'version': 1, 'scope': self.scope, 'builder': self.builder})

    def configure_image(self):
        path = self.root / '.env'
        if path.is_symlink():
            raise ValueError('.env must not be a symbolic link')
        text = path.read_text() if path.exists() else (self.root / '.env.example').read_text()
        for key, value in {'AIDE_IMAGE': self.image, 'AIDE_INSTALLATION_KIND': 'source'}.items():
            line = key + '=' + value
            pattern = re.compile(r'^' + key + r'=.*$', re.M)
            text = pattern.sub(line, text) if pattern.search(text) else text.rstrip() + '\n' + line + '\n'
        with tempfile.NamedTemporaryFile(mode='w', dir=self.root, prefix='.env-build-', delete=False) as out:
            temporary = Path(out.name)
            try:
                out.write(text)
                out.close()
                os.replace(temporary, path)
            finally:
                temporary.unlink(missing_ok=True)

    def recycle_build_artifacts(self, expected_image=None, builder_mode='dedicated', dependencies=()):
        """Recycle this installation's obsolete outputs after a healthy handover.

        No container/volume/global prune, forced image removal or cache-mount GC.
        Referenced images and explicitly named dependency/tool images are retained.
        """
        if self.dry_run:
            return
        self.validate_state()
        owned_builder = builder_mode == 'dedicated' and self.owner()
        candidates = self.d('ps', '-q', '--no-trunc', '--filter', 'status=running',
                            '--filter', 'label=com.docker.compose.project.working_dir=' + str(self.root),
                            '--filter', 'label=com.docker.compose.service=aide', capture=True).split()
        if len(candidates) != 1 or not CONTAINER_ID.fullmatch(candidates[0]):
            raise ValueError('Automatic recycling requires the running Aide instance')
        cid = candidates[0]
        for attempt in range(31):
            current = json.loads(self.d('inspect', cid, '--format', '{{json .}}', capture=True))
            labels = current.get('Config', {}).get('Labels', {})
            running = current.get('State', {})
            active_image = current.get('Image', '')
            owner_dir = labels.get('com.docker.compose.project.working_dir', '')
            if (not owner_dir or Path(owner_dir).resolve() != self.root
                    or not running.get('Running') or not IMAGE_ID.fullmatch(active_image)
                    or expected_image is not None and active_image != expected_image):
                raise ValueError('Automatic recycling requires the verified running image of this installation')
            health_status = running.get('Health', {}).get('Status')
            if health_status == 'healthy':
                break
            if health_status != 'starting' or attempt == 30:
                raise ValueError('Automatic recycling requires a healthy instance; health check did not pass')
            if attempt == 0:
                print('AIDE: 等待新实例健康检查完成后自动回收…', flush=True)
            time.sleep(1)
        health = json.loads(self.d('exec', cid, 'curl', '-fsSk', '--connect-timeout', '2',
                                   '--max-time', '3', 'https://127.0.0.1:8080/healthz', capture=True))
        if health.get('service') != 'aide' or health.get('status') != 'ok':
            raise ValueError('Automatic recycling health check failed')
        protected = {active_image}
        # Include exited and foreign containers: an image reference is not garbage.
        for user in self.d('ps', '-aq', '--no-trunc', capture=True).split():
            if not CONTAINER_ID.fullmatch(user):
                raise ValueError('Invalid container identity while inventorying references')
            value = json.loads(self.d('inspect', user, '--format', '{{json .}}', capture=True))
            protected.add(value.get('Image', ''))
        dependencies = set(dependencies) | {os.environ.get('AIDE_TEST_IMAGE', ''),
                                             os.environ.get('AIDE_TEST_TOOLCHAIN_IMAGE', '')}
        retained_prefixes = ('aide:dependencies-', 'aide:dependency-seed-', 'aide:sdk-seed-')
        images = set(self.d('image', 'ls', '-a', '-q', '--no-trunc',
                            '--filter', 'label=aide.installation=' + self.scope,
                            '--filter', 'label=aide.build-role=runtime', capture=True).split())
        removed, retained = [], []
        for image in sorted(images):
            if not IMAGE_ID.fullmatch(image):
                raise ValueError('Invalid scoped image identity')
            value = json.loads(self.d('image', 'inspect', image, '--format', '{{json .}}', capture=True))
            tags = value.get('RepoTags') or []
            meta = value.get('Config', {}).get('Labels', {})
            if value.get('Id') != image:
                raise ValueError('Scoped image inspection identity changed')
            if (image in protected or image in dependencies or any(t in dependencies for t in tags)
                    or meta.get('aide.installation') != self.scope
                    or meta.get('aide.build-role') != 'runtime'
                    or meta.get('aide.runtime-profile') not in ('source', 'slim') or meta.get('aide.local-base')
                    or any(t.startswith(retained_prefixes) or not t.startswith('aide:') for t in tags)):
                retained.append(image)
                continue
            # Recheck references immediately before deletion; Docker's non-forced
            # removal also refuses new container references racing this inventory.
            if self.d('ps', '-aq', '--filter', 'ancestor=' + image, capture=True):
                retained.append(image)
                continue
            for tag in tags:
                fresh = json.loads(self.d('image', 'inspect', tag, '--format', '{{json .}}', capture=True))
                if fresh.get('Id') == image:
                    self.d('image', 'rm', tag, check=False, capture=True)
            remaining = self.d('image', 'inspect', image, '--format', '{{json .}}', capture=True, check=False)
            if isinstance(remaining, str):
                # Removing tags can leave an untagged image. Target its full ID.
                self.d('image', 'rm', image, check=False, capture=True)
                remaining = self.d('image', 'inspect', image, '--format', '{{json .}}', capture=True, check=False)
            (retained if isinstance(remaining, str) else removed).append(image)
        print(f'AIDE: 自动回收过时运行镜像 {len(removed)} 个；保留当前、依赖或仍有引用的镜像 {len(retained)} 个。', flush=True)
        if owned_builder:
            # Keep recent incremental layers and all Go/download cache mounts.
            output = self.d('buildx', 'prune', '--builder', self.builder, '--force',
                            '--filter', 'type=regular', '--filter', 'until=24h',
                            '--max-used-space', '20GB', capture=True, timeout=180)
            print('AIDE: 旧构建层回收完成；近期层和编译缓存保留。' +
                  (' ' + output.splitlines()[-1] if output else ''), flush=True)
        atomic_json(self.state / 'recycle-last.json', {'version': 1, 'scope': self.scope,
                    'activeImage': active_image, 'removedImages': removed, 'retainedImages': retained,
                    'builderCacheRecycled': bool(owned_builder)})

    def try_recycle_build_artifacts(self, **kwargs):
        try:
            self.recycle_build_artifacts(**kwargs)
        except (ValueError, RuntimeError, OSError, subprocess.SubprocessError) as error:
            # A healthy build remains successful; failed recycling is visible.
            print('AIDE: 自动回收未完成，现有服务和有引用的资源保留：' + str(error), file=sys.stderr, flush=True)

    def ensure_macos_toolchain(self):
        if sys.platform != 'darwin':
            return
        xcrun = shutil.which('xcrun')
        if xcrun:
            result = subprocess.run([xcrun, '--find', 'swiftc'], text=True,
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                    timeout=30, check=False)
            if result.returncode == 0 and result.stdout.strip():
                return
        installer = shutil.which('xcode-select')
        if installer:
            try:
                subprocess.run([installer, '--install'], stdout=subprocess.DEVNULL,
                               stderr=subprocess.DEVNULL, timeout=30, check=False)
            except (OSError, subprocess.SubprocessError):
                pass
        raise RuntimeError('macOS desktop builds require Apple Command Line Tools. Finish the '
                           'system installer if it opened, then rerun build.command; otherwise '
                           'run `xcode-select --install`.')

    def ensure_docker_engine(self):
        if not (Path(self.docker).is_file() and os.access(self.docker, os.X_OK)) and not shutil.which('docker'):
            raise RuntimeError('Docker Engine with Compose and Buildx is required. Install Docker '
                               'Desktop on macOS, then rerun build.command.')
        try:
            self.d('info', capture=True, timeout=15)
            self.d('compose', 'version', capture=True, timeout=15)
            self.d('buildx', 'version', capture=True, timeout=15)
            return
        except (OSError, RuntimeError, subprocess.SubprocessError):
            pass
        if sys.platform != 'darwin' or os.environ.get('DOCKER_HOST'):
            raise RuntimeError('Docker Engine is not ready. Start the configured Docker Engine, '
                               'then rerun the build.')
        try:
            context = self.d('context', 'show', capture=True, timeout=15)
        except (OSError, RuntimeError, subprocess.SubprocessError):
            context = ''
        if context and context not in ('default', 'desktop-linux'):
            raise RuntimeError('The configured Docker context is unavailable. Start that Docker '
                               'Engine, then rerun the build.')
        opener = shutil.which('open')
        if not opener:
            raise RuntimeError('Docker Engine is not ready and macOS `open` is unavailable. '
                               'Start Docker Desktop, then rerun the build.')
        started = subprocess.run([opener, '-a', 'Docker'], text=True,
                                 stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                 timeout=30, check=False)
        if started.returncode:
            raise RuntimeError('Docker Desktop could not be opened. Install or start Docker '
                               'Desktop, then rerun build.command.')
        print('AIDE: 正在启动 Docker Desktop…', flush=True)
        deadline = time.monotonic() + 240
        while time.monotonic() < deadline:
            try:
                self.d('info', capture=True, timeout=5)
                self.d('compose', 'version', capture=True, timeout=5)
                self.d('buildx', 'version', capture=True, timeout=5)
                return
            except (OSError, RuntimeError, subprocess.SubprocessError):
                elapsed = int(240 - max(0, deadline - time.monotonic()))
                if elapsed and elapsed % 30 == 0:
                    print(f'AIDE: Docker Desktop 仍在启动（{elapsed} 秒）…', flush=True)
                time.sleep(min(1, max(0, deadline - time.monotonic())))
        raise RuntimeError('Docker Desktop did not become ready within 240 seconds. Start it '
                           'manually, then rerun build.command.')

    def npm_sources(self):
        registries = ['https://registry.npmjs.org', 'https://registry.npmmirror.com']
        if getattr(self, 'npm_source', 'standard') == 'china':
            registries.reverse()
        if not getattr(self, 'npm_fallback', True):
            registries = registries[:1]
        # Rewrite only the public host pinned in our lock. Integrity remains enforced by npm ci.
        return [['--registry=' + url, '--replace-registry-host=registry.npmmirror.com',
                 '--fetch-retries=0', '--fetch-timeout=20000'] for url in registries]

    def compile_typescript(self, node_image=None):
        node = shutil.which('node')
        npm = shutil.which('npm')
        host_node_ready = False
        if node and npm:
            try:
                result = subprocess.run([node, '--version'], text=True,
                                        stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                                        timeout=10, check=False)
                match = re.fullmatch(r'v(\d+)\.\d+\.\d+', result.stdout.strip())
                host_node_ready = result.returncode == 0 and match is not None and match[1] == '24'
            except (OSError, subprocess.SubprocessError):
                host_node_ready = False
        print('AIDE: 从 TypeScript 生成运行 JavaScript…', flush=True)
        if host_node_ready:
            if not (self.root / 'node_modules/typescript/package.json').is_file():
                cmd = [npm, 'ci', '--ignore-scripts', '--no-audit', '--no-fund']
                registry = self.call([npm, 'config', 'get', 'registry'], capture=True, timeout=10)
                if registry.rstrip('/') not in ('https://registry.npmjs.org', 'https://registry.npmmirror.com') or (self.root / '.npmrc').exists():
                    self.call(cmd, timeout=600)
                else:
                    options = self.npm_sources()
                    for i, flags in enumerate(options):
                        try:
                            self.call(cmd + flags, timeout=25)
                            break
                        except (RuntimeError, subprocess.TimeoutExpired):
                            if i + 1 == len(options):
                                raise
                            print('AIDE: npm 下载失败，切换公共源并重新校验锁文件。', flush=True)
            self.call([npm, 'run', 'build:ts'], timeout=600)
            return

        if not node_image:
            dockerfile = (self.root / 'Dockerfile').read_text()
            match = re.search(r'(?m)^ARG NODE_BASE=([^\s]+)', dockerfile)
            node_image = match[1] if match else None
        if not node_image:
            raise RuntimeError('TypeScript compilation needs host Node.js 24 and npm, or a Node '
                               '24 image configured by NODE_BASE.')

        print('AIDE: 宿主缺少可用的 Node.js 24/npm，改用 Docker Node 构建镜像…', flush=True)
        command = ['run', '--rm', '--workdir', '/workspace']
        if hasattr(os, 'getuid') and hasattr(os, 'getgid'):
            command += ['--user', f'{os.getuid()}:{os.getgid()}']
        command += [
            '--mount', f'type=bind,src={self.root},dst=/workspace',
            '--tmpfs', '/workspace/.aide-data:rw,noexec,nosuid,size=16m',
            '--tmpfs', '/workspace/.agent-state:rw,noexec,nosuid,size=16m',
            '-e', 'npm_config_cache=/tmp/aide-npm-cache',
            '-e', 'NPM_CONFIG_USERCONFIG=/dev/null',
            '-e', 'NPM_CONFIG_GLOBALCONFIG=/tmp/aide-empty-global.npmrc',
        ]
        ci = ' || '.join('npm ci --ignore-scripts --no-audit --no-fund ' + ' '.join(flags)
                         for flags in self.npm_sources())
        shell_script = (': > /tmp/aide-empty-global.npmrc\n'
                        'if [ ! -f node_modules/typescript/package.json ]; then '
                        + ci + '; fi\n'
                        'npm run build:ts')
        with tempfile.TemporaryDirectory(prefix='aide-ts-build-') as mask_dir:
            for private_name in ('.env', '.npmrc'):
                private_path = self.root / private_name
                if private_path.is_symlink():
                    raise ValueError(private_name + ' must not be a symbolic link during TypeScript compilation')
                if private_path.is_file():
                    empty_path = Path(mask_dir) / private_name
                    empty_path.touch(mode=0o600)
                    command += ['--mount', f'type=bind,src={empty_path},dst=/workspace/{private_name},readonly']
            command += [node_image, 'sh', '-ec', shell_script]
            self.d(*command, timeout=600)

    def pip_build_secrets(self, arguments):
        # Plain Compose never receives the host index; keep launcher-only overrides.
        public_index = os.environ.get("PIP_INDEX_URL")
        if public_index and not arguments.get("PIP_INDEX_URL"):
            arguments["PIP_INDEX_URL"] = public_index
        index = str(arguments.get('PIP_INDEX_URL') or 'https://pypi.org/simple/')
        try:
            parsed = urlsplit(index)
            valid = (parsed.scheme in ('http', 'https') and parsed.hostname
                     and not (parsed.username is not None or parsed.password is not None)
                     and not any(c in index for c in ('?', '#', '\\'))
                     and not any(c.isspace() or ord(c) < 32 for c in index))
        except ValueError:
            valid = False
        if not valid:
            raise ValueError('PIP_INDEX_URL accepts credential-free URLs only; use AIDE_PIP_INDEX_FILE for authenticated builds')
        configured = os.environ.get('AIDE_PIP_INDEX_FILE')
        if not configured:
            return []
        if str(arguments.get('PIP_OFFLINE', '0')) == '1':
            raise ValueError('AIDE_PIP_INDEX_FILE cannot be used together with PIP_OFFLINE=1')
        path = Path(configured).expanduser().resolve()
        if not path.is_file() or path.is_relative_to(self.root):
            raise ValueError('AIDE_PIP_INDEX_FILE must be a regular file outside the build context')
        # Avoid buildx CSV parsing ambiguity and keep the URL itself off argv.
        if any(c in str(path) for c in (',', '"', chr(10), chr(13))):
            raise ValueError('AIDE_PIP_INDEX_FILE path must not contain commas, quotes or newlines')
        arguments.pop('PIP_INDEX_URL', None)
        arguments['AIDE_PRIVATE_PIP'] = '1'
        # BuildKit excludes secrets from its cache key. Re-run these specific
        # dependency stages so a changed or revoked credential is rechecked.
        return ['--secret', f'id=aide_pip_index,src={path}',
                '--no-cache-filter', 'dev,build,runtime-base']

    def build(self):
        self.require_source()
        builder_mode = os.environ.get('AIDE_BUILDX_BUILDER', 'dedicated')
        if builder_mode not in ('dedicated', 'default'):
            raise ValueError('AIDE_BUILDX_BUILDER must be dedicated or default')
        builder = 'default' if builder_mode == 'default' else self.builder
        if self.dry_run:
            print(json.dumps({'action': 'build', 'builder': builder, 'image': self.image,
                              'steps': ['compile TypeScript sources', 'compile current source and embedded host components', 'verify image identity', 'confirm existing desktop has quit', 'activate and start']}, indent=2))
            return
        self.call([sys.executable, 'scripts/license_component.py', 'verify'])
        self.ensure_macos_toolchain()
        self.ensure_docker_engine()
        print('AIDE: 检查 Docker 和可用磁盘空间…', flush=True)
        disk_check = ['bash', '-ec', 'source scripts/resource-guard.sh; aide_check_disk build "$1"',
                      'aide-build-disk', str(self.root)]
        try:
            self.call(disk_check)
        except RuntimeError:
            print('AIDE: 磁盘预检未通过，尝试回收本安装已过时的构建产物后复查…', flush=True)
            configuration = json.loads(self.d('compose', 'config', '--format', 'json', capture=True))
            build_args = configuration['services']['aide'].get('build', {}).get('args') or {}
            self.try_recycle_build_artifacts(builder_mode=builder_mode,
                                            dependencies=[str(value) for key, value in build_args.items()
                                                          if key.endswith('_IMAGE') and value])
            self.call(disk_check)
        configuration = json.loads(self.d('compose', 'config', '--format', 'json', capture=True))
        build = configuration['services']['aide']['build']
        arguments = dict(build.get('args') or {})
        pip_secrets = self.pip_build_secrets(arguments)
        arguments = self.select_build_sources(build, arguments)
        self.compile_typescript(node_image=arguments.get('NODE_BASE'))
        if pip_secrets:
            arguments.pop('PIP_INDEX_URL', None)
        source = self.call(['bash', 'scripts/aide.sh', 'source-sha'], capture=True, timeout=1800,
                           progress='AIDE: 正在读取源码计算构建指纹；此阶段尚未进入 Docker 编译…')
        if not re.fullmatch(r'[a-f0-9]{64}', source):
            raise ValueError('Invalid current source fingerprint')
        print('AIDE: 读取构建配置，准备' + ('Docker 默认构建器…' if builder_mode == 'default' else '专用构建器…'), flush=True)
        display, _ = version(self.root)
        commit = self.call(['git', 'rev-parse', 'HEAD'], capture=True)
        if self.call(['git', 'status', '--porcelain'], capture=True):
            # Retain the dirty marker without collapsing different source builds
            # onto one ambiguous identity. Drafts stay in place and untracked.
            commit += '-dirty.' + source
        arguments.update(AIDE_VERSION=display, AIDE_COMMIT=commit, AIDE_SRC_SHA=source, AIDE_RUNTIME_MODE='source')
        if builder_mode == 'default':
            details = self.d('buildx', 'inspect', 'default', capture=True, check=False)
            if not isinstance(details, str) or not re.search(r'(?m)^Driver:\s*docker\s*$', details):
                raise RuntimeError('Buildx default builder is not available with the docker driver; dedicated builder was not changed')
        else:
            self.ensure_builder()
        command = ['buildx', 'build', '--builder', builder, '--load', '--pull=false', '--progress=plain',
                   '--label', 'aide.installation=' + self.scope, '--label', 'aide.build-role=runtime',
                   '--file', build.get('dockerfile', 'Dockerfile'), '--tag', self.image]
        command += pip_secrets
        if build.get('network'):
            command += ['--network', build['network']]
        for key, value in sorted(arguments.items()):
            if value is not None:
                command += ['--build-arg', key + '=' + str(value)]
        print('AIDE: 准备并校验 Codex Bridge 宿主源码缓存…', flush=True)
        self.call([sys.executable, 'scripts/build-codex-host.py', '--prepare-only',
                   '--cache-dir', str(self.state / 'host-sources'),
                   '--bundle-dir', str(self.root / 'docker/host-sources')], timeout=180,
                  env=dict(os.environ, AIDE_CN_SOURCE_FALLBACK=str(arguments.get('AIDE_CN_SOURCE_FALLBACK', '1'))))
        print('AIDE: 开始 Docker 源码构建…', flush=True)
        switched = set()
        for attempt in range(4):
            try:
                self.d(*command, '.', timeout=7200)
                break
            except BuildFailure as error:
                fallback = mainland_base_arguments(error.output,
                    (self.root / build.get('dockerfile', 'Dockerfile')).read_text(), arguments)
                fallback = {k:v for k,v in fallback.items() if k not in switched}
                switched.update(fallback)
                if not fallback or attempt == 3:
                    raise
                print('AIDE: 基础镜像拉取失败，按原版本/摘要切换 Docker Hub 与 DaoCloud（每种基础镜像最多换源一次）…', flush=True)
                arguments.update(fallback)
                for key, value in sorted(fallback.items()):
                    command += ['--build-arg', key + '=' + value]
        metadata = json.loads(self.d('image', 'inspect', self.image, '--format', '{{json .}}', capture=True))
        labels = metadata.get('Config', {}).get('Labels', {})
        if (not IMAGE_ID.fullmatch(metadata.get('Id', '')) or metadata.get('Os') != 'linux'
                or metadata.get('Architecture') not in ('amd64', 'arm64')
                or labels.get('aide.runtime-profile') != 'source'
                or labels.get('aide.srcsha') != source or labels.get('aide.installation') != self.scope):
            raise ValueError('Built image identity/source/installation did not verify; existing startup configuration retained')
        # Explicit source builds refresh the Mac host before changing startup state.
        # Ordinary start only opens a previously compiled app and never invokes Swift.
        if sys.platform == 'darwin' and (self.root / 'native/macos-desktop/main.swift').is_file():
            self.call([sys.executable, 'scripts/build-macos-desktop.py', '--root', str(self.root), '--install'], timeout=600)
        elif sys.platform.startswith('linux') and (self.root / 'scripts/linux-desktop.py').is_file():
            self.call([sys.executable, 'scripts/linux-desktop.py', '--prepare-update'], timeout=95)
        self.configure_image()
        print('Source build verified; starting this installation from ' + self.image, flush=True)
        env = dict(os.environ, AIDE_IMAGE=self.image, AIDE_INSTALLATION_KIND='source')
        # The readiness budget is at most 1800s; leave room for host preparation.
        self.call(['bash', 'scripts/aide.sh', 'start-built'], env=env, timeout=2100)
        self.try_recycle_build_artifacts(expected_image=metadata['Id'], builder_mode=builder_mode,
                                        dependencies=[str(value) for key, value in arguments.items()
                                                      if key.endswith('_IMAGE') and value])

    def owned_containers(self):
        ids = self.d('ps', '-aq', '--no-trunc', '--filter', 'label=com.docker.compose.project.working_dir=' + str(self.root), capture=True)
        result = []
        for cid in ids.split():
            if not CONTAINER_ID.fullmatch(cid):
                raise ValueError('Invalid owned container identity')
            value = json.loads(self.d('inspect', cid, '--format', '{{json .}}', capture=True))
            labels = value.get('Config', {}).get('Labels', {})
            owner = labels.get('com.docker.compose.project.working_dir', '')
            if not owner or Path(owner).resolve() != self.root:
                raise ValueError('Container belongs to another installation; cleanup refused')
            result.append((cid, value))
        return result

    def stop(self):
        # Stop only components owned by this installation. Never start Docker.
        try:
            engine = self.d('info', capture=True, check=False)
            ready = isinstance(engine, str)
        except (OSError, subprocess.SubprocessError):
            ready = False
        if not ready:
            print('Docker is unavailable; container stop cannot be confirmed.', file=sys.stderr)
        errors = []
        if not self.dry_run:
            marker = self.root / '.cache/aide-manual-stop'
            marker.parent.mkdir(parents=True, exist_ok=True)
            marker.touch()
        ids = set()
        if ready:
            roots = {str(self.root)}
            logical = os.environ.get('PWD', '')
            if logical and Path(logical).resolve() == self.root:
                roots.add(logical)
            for root in sorted(roots):
                try:
                    found = self.d('ps', '-q', '--no-trunc', '--filter',
                                   'label=com.docker.compose.project.working_dir=' + root,
                                   capture=True).split()
                    if any(not CONTAINER_ID.fullmatch(cid) for cid in found):
                        raise ValueError('Invalid owned container identity')
                    ids.update(found)
                except (OSError, RuntimeError, ValueError, subprocess.SubprocessError) as error:
                    errors.append(str(error))
        if self.dry_run:
            print(json.dumps({'action': 'stop', 'root': str(self.root), 'containers': sorted(ids)}))
            if not ready or errors:
                raise RuntimeError('Docker stop could not be confirmed')
            return
        def stop_helper(args):
            try:
                self.call(args, timeout=180)
            except (OSError, RuntimeError, subprocess.SubprocessError) as error:
                errors.append(str(error))
        if (self.root / 'scripts/memory-controller.py').is_file():
            stop_helper([sys.executable, 'scripts/memory-controller.py', 'stop', '--root', str(self.root)])
        for helper in ('local-mounts-control', 'message-lan-control'):
            script = self.root / ('scripts/' + helper + '.sh')
            if script.is_file():
                stop_helper(['bash', str(script), 'stop'])
        connection = self.root / '.aide-data/storage/data/host-components/codex-bridge.json'
        if connection.is_file() and (self.root / 'scripts/codex-host-control.cjs').is_file():
            node = shutil.which('node')
            if node:
                stop_helper([node, 'scripts/codex-host-control.cjs', 'stop', '--root', str(self.root)])
            else:
                errors.append('Node.js unavailable; Codex host stop unconfirmed')
        if ready:
            for cid in sorted(ids):
                try:
                    self.d('stop', '--time', '30', cid, timeout=90)
                except (OSError, RuntimeError, subprocess.SubprocessError) as error:
                    errors.append(str(error))
        license_control = self.root / 'scripts/license-component-control.sh'
        if license_control.is_file():
            stop_helper(['bash', str(license_control), 'stop'])
        if sys.platform == 'darwin':
            for helper in ('safari-bridge-control', 'computer-bridge-control', 'headless-browser-control'):
                script = self.root / ('scripts/' + helper + '.sh')
                if script.is_file():
                    stop_helper(['bash', str(script), 'stop'])
        if errors or not ready:
            raise RuntimeError('Some owned components did not confirm stop; data retained. ' + '; '.join(errors))
        print('AIDE stopped; persistent data and images retained.')

    def clean_cache(self):
        self.d('info', capture=True)
        print('Removing unused build cache from the shared default Docker builder.')
        if self.dry_run:
            print('Dry run: docker builder prune --all --force')
            return
        self.d('builder', 'prune', '--all', '--force', timeout=900)
        print('Build cache cleared; containers, images, volumes and user files retained.')

    def docker_clean(self):
        self.d('info', capture=True)
        containers = self.owned_containers()
        self.owner()  # Validate ownership before the first mutation.
        projects = {v['Config']['Labels'].get('com.docker.compose.project') for _, v in containers}
        projects.discard(None)
        # A shared Compose project is not permission to remove a foreign root.
        for project in projects:
            for cid in self.d('ps', '-aq', '--no-trunc', '--filter', 'label=com.docker.compose.project=' + project, capture=True).split():
                if cid not in {c for c, _ in containers}:
                    raise ValueError('Compose project includes a foreign installation; cleanup refused')
        images = {v.get('Image', '') for _, v in containers}
        for image in self.d('image', 'ls', '-q', '--no-trunc', '--filter', 'label=aide.installation=' + self.scope, capture=True).split():
            images.add(image)
        if any(not IMAGE_ID.fullmatch(image) for image in images):
            raise ValueError('Invalid owned image identity')
        if self.dry_run:
            print(json.dumps({'action': 'docker_clean', 'containers': [c for c, _ in containers],
                              'candidateImages': sorted(images), 'builder': self.builder,
                              'preserve': ['persistent data', 'workspace', 'settings', 'offline archives', 'shared images']}, indent=2))
            return
        self.stop()
        for cid, _ in containers:
            self.d('container', 'rm', cid)
        for project in sorted(projects):
            networks = self.d('network', 'ls', '-q', '--filter', 'label=com.docker.compose.project=' + project, capture=True)
            for network in networks.split():
                self.d('network', 'rm', network)
        for image in sorted(images):
            users = self.d('ps', '-aq', '--filter', 'ancestor=' + image, capture=True)
            if users:
                print('Shared image retained: ' + image)
                continue
            result = self.d('image', 'rm', image, check=False)
            if result.returncode:
                print('Image has other references; retained: ' + image)
        if self.owner():
            found = self.d('buildx', 'inspect', self.builder, capture=True, check=False)
            if isinstance(found, str):
                self.d('buildx', 'rm', self.builder, timeout=180)
            self.receipt.unlink()
        print('Owned Docker environment removed; persistent data and offline packages retained.')

    def verify(self):
        report = {'package': 'source' if source_package(self.root) else 'release', 'checks': {}}
        try:
            report['version'], report['tag'] = version(self.root)
        except ValueError as error:
            report['checks']['version'] = str(error)
        dependencies = [('docker', [self.docker, 'info']), ('compose', [self.docker, 'compose', 'version']),
                        ('configuration', [self.docker, 'compose', 'config', '--quiet'])]
        if report['package'] == 'source':
            dependencies += [('git', ['git', '--version']), ('buildx', [self.docker, 'buildx', 'version'])]
        for name, args in dependencies:
            try:
                result = self.call(args, capture=True, check=False, timeout=20)
            except (OSError, subprocess.SubprocessError):
                result = None
            report['checks'][name] = 'pass' if isinstance(result, str) else 'unavailable'
        logs = sorted((self.root / '.agent-state/startup').glob('start-*.log'))
        report['startupLog'] = str(logs[-1].relative_to(self.root)) if logs else None
        report['checks']['runtime'] = 'not running'
        if report['checks']['docker'] == 'pass' and report['checks']['configuration'] == 'pass':
            cid = self.d('compose', 'ps', '--status', 'running', '-q', 'aide', capture=True, check=False)
            if isinstance(cid, str) and CONTAINER_ID.fullmatch(cid):
                health = self.d('exec', cid, 'curl', '-fsSk', '--connect-timeout', '2', '--max-time', '3', 'https://127.0.0.1:8080/healthz', capture=True, check=False)
                try:
                    body = json.loads(health) if isinstance(health, str) else {}
                    report['checks']['runtime'] = 'pass' if body.get('service') == 'aide' and body.get('status') == 'ok' else 'unhealthy'
                except ValueError:
                    report['checks']['runtime'] = 'unhealthy'
        report['buildRequired'] = report['package'] == 'source' and report['checks']['runtime'] != 'pass'
        print(json.dumps(report, ensure_ascii=False, indent=2))
        return 0 if all(value == 'pass' for value in report['checks'].values()) and 'tag' in report else 1

    def release(self):
        self.require_source()
        display, tag = version(self.root)
        if self.call(['git', 'branch', '--show-current'], capture=True) != 'main' or self.call(['git', 'status', '--porcelain'], capture=True):
            raise ValueError('release requires a clean main checkout; use the existing version.sh workflow first')
        head = self.call(['git', 'rev-parse', 'HEAD'], capture=True)
        tagged = self.call(['git', 'rev-parse', 'refs/tags/' + tag + '^{}'], capture=True)
        if head != tagged:
            raise ValueError('The existing version.sh tag must identify this main commit')
        sys.path.insert(0, str(self.root / 'scripts/ci'))
        sys.path.insert(0, str(ROOT / 'scripts'))
        from delivery_gate import release_notes
        from native_aide_gate import ACTION, BUILD_ACTION, require_isolated_aide_authorization
        release_notes(tag)
        require_isolated_aide_authorization(root=self.root, actions=(BUILD_ACTION, ACTION))
        task = os.environ.get('AIDE_ISOLATED_AUTHORIZATION_TASK', '')
        authorization_ref = ('Prior user authorization recorded in task ' + task
                             if task else 'Explicit isolated build and validation authorization supplied by the dispatching workflow')
        command = ['gh', 'workflow', 'run', 'aide-delivery.yml', '--repo', 'skyelan1999/aide', '--ref', 'main',
                   '-f', 'release_tag=' + tag, '-f', 'isolated_aide_authorization=' + authorization_ref]
        if self.dry_run:
            print(json.dumps({'action': 'release', 'version': display, 'tag': tag, 'commit': head,
                              'notes': 'docs/releases/' + tag + '.md', 'command': command}, indent=2))
            return
        remote = self.call(['git', 'ls-remote', 'origin', 'refs/heads/main', 'refs/tags/' + tag + '^{}'], capture=True)
        refs = dict(line.split()[::-1] for line in remote.splitlines())
        if refs.get('refs/heads/main') != head or refs.get('refs/tags/' + tag + '^{}') != head:
            raise ValueError('Remote main and the annotated release tag must both match the current commit')
        checks = json.loads(self.call(['gh', 'api', 'repos/skyelan1999/aide/commits/' + head + '/check-runs'], capture=True))
        if not any(c.get('name') == 'gate' and c.get('status') == 'completed' and c.get('conclusion') == 'success' for c in checks.get('check_runs', [])):
            raise ValueError('The current main commit has no successful required gate; release was not dispatched')
        self.call(command)
        print('Delivery dispatched for ' + tag + '; native builds, notes, cadence and environment approval still run in the existing workflow. Dispatch is not publication.')


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('action', choices=('build', 'clean', 'stop', 'docker_clean', 'clean-cache', 'verify', 'release'))
    parser.add_argument('--dry-run', action='store_true')
    args = parser.parse_args()
    launcher = Launcher(dry_run=args.dry_run)
    try:
        if args.action == 'clean':
            launcher.require_source()
            launcher.docker_clean()
            launcher.build()
        else:
            return getattr(launcher, args.action.replace('-', '_'))() or 0
        return 0
    except KeyboardInterrupt:
        print('AIDE: 构建已取消。', file=sys.stderr, flush=True)
        return 130
    except (ValueError, RuntimeError, OSError, subprocess.SubprocessError) as error:
        print(str(error), file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
