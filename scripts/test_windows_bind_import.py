#!/usr/bin/env python3
"""Exercise the launcher import on a Windows Docker Desktop bind mount.

Uses an existing Linux Aide image, a uniquely labelled volume and synthetic data.
No application service, user data or network access is required.
"""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import uuid

ROOT = Path(__file__).resolve().parents[1]
SEED = '''from pathlib import Path
root = Path('/legacy')
private = root / 'private'
private.mkdir(mode=0o700)
file = private / 'settings.json'
file.write_text('synthetic-legacy-value')
file.chmod(0o600)
(root / 'reference').symlink_to('private/settings.json')
'''
CHECK = '''import os
from pathlib import Path
root = Path('/persist/storage')
file = root / 'data/private/settings.json'
assert file.read_text() == 'synthetic-legacy-value'
assert os.readlink(root / 'data/reference') == 'private/settings.json'
assert file.stat().st_uid == os.getuid()
with file.open('r+') as stream:
    assert stream.read() == 'synthetic-legacy-value'
temporary = root / 'data/auth/synthetic-check'
temporary.write_text('synthetic')
temporary.write_text('updated')
temporary.unlink()
'''
SOURCE = '''import os
from pathlib import Path
root = Path('/legacy')
assert (root / 'private/settings.json').read_text() == 'synthetic-legacy-value'
assert os.readlink(root / 'reference') == 'private/settings.json'
'''


def docker(*args, check=True):
    return subprocess.run(['docker', *args], text=True, capture_output=True, timeout=180, check=check)


def bind(source, target, readonly=False):
    return ['--mount', f'type=bind,source={source.as_posix()},target={target}' + (',readonly' if readonly else '')]


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--image', required=True, help='Existing local Linux Aide image')
    parser.add_argument('--state-dir', type=Path, default=ROOT / '.agent-state')
    args = parser.parse_args()
    if os.name != 'nt':
        print('NOT_RUN: Windows Docker Desktop required')
        return 77
    base = args.state_dir.resolve()
    base.mkdir(parents=True, exist_ok=True)
    scratch = Path(tempfile.mkdtemp(prefix='windows-bind-import-', dir=base)).resolve()
    if scratch.parent != base or not scratch.name.startswith('windows-bind-import-'):
        raise RuntimeError('Unexpected fixture directory')
    volume = 'aide-bind-test-' + uuid.uuid4().hex
    owned = False
    success = False
    try:
        persist = scratch / 'persist'
        persist.mkdir()
        helper = scratch / 'launcher-data.py'
        shutil.copy2(ROOT / 'scripts/launcher-data.py', helper)
        info = json.loads(docker('image', 'inspect', args.image).stdout)[0]
        if info['Os'] != 'linux':
            raise RuntimeError('A local Linux Aide image is required')
        if docker('volume', 'inspect', volume, check=False).returncode == 0:
            raise RuntimeError('Fixture volume already exists')
        docker('volume', 'create', '--label', 'aide.bind-test=' + volume, volume)
        owned = True
        if docker('volume', 'inspect', '--format', '{{index .Labels "aide.bind-test"}}', volume).stdout.strip() != volume:
            raise RuntimeError('Fixture volume ownership could not be verified')
        common = ['run', '--rm', '--pull', 'never', '--network', 'none']
        legacy = ['--mount', f'type=volume,source={volume},target=/legacy']
        docker(*common, '--user', '0:0', *legacy, '--entrypoint', 'python3', args.image, '-c', SEED)
        docker(*common, '--user', '0:0', *bind(persist, '/persist'), *legacy, '--mount',
               f'type=bind,source={helper.as_posix()},target=/tool.py,readonly', '--entrypoint', 'python3',
               args.image, '/tool.py', '--platform', 'windows', '--data', '/legacy', '--seed-home')
        docker(*common, '--user', '1000:1000', *bind(persist, '/persist'), '--entrypoint', 'python3', args.image, '-c', CHECK)
        docker(*common, '--user', '0:0', *legacy, '--entrypoint', 'python3', args.image, '-c', SOURCE)
        success = True
        print('PASS: Windows bind import, content, links, application ownership and source preservation')
    finally:
        if owned:
            label = docker('volume', 'inspect', '--format', '{{index .Labels "aide.bind-test"}}', volume).stdout.strip()
            if label != volume:
                raise RuntimeError('Fixture volume ownership changed; retained')
            docker('volume', 'rm', volume)
        # Only remove the directory created above, after all containers exit.
        if success and scratch.resolve().parent == base and not scratch.is_symlink():
            shutil.rmtree(scratch)
        elif not success:
            print('Fixture evidence retained at', scratch, file=sys.stderr)
    return 0


if __name__ == '__main__':
    sys.exit(main())
