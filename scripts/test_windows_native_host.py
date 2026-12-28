#!/usr/bin/env python3
"""Run the production native host transaction core on the existing host compiler.

This does not establish Windows process, ACL, service or Docker Desktop behavior.
"""
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def check_lifecycle_parity():
    native = (ROOT / 'native/windows-launcher/main.cpp').read_text()
    lifecycle = (ROOT / 'native/windows-launcher/lifecycle_commands.hpp').read_text()
    required = {
        'desktop token validator': 'bool desktopTokenValid(',
        'desktop fail-closed token use': 'if(!desktopTokenValid(token))throw std::runtime_error',
        'Docker CPU validation': 'data.value("NCPU",uint64_t(0))',
        'Docker resource report': 'Docker budget: ',
        'native self-test token coverage': 'Desktop access-token validation failed',
        'native self-test dirty identity coverage': 'Dirty source identity validation failed',
    }
    missing = [name for name, marker in required.items() if marker not in native]
    if 'commit=sourceCommitIdentity(commit,sourceDirty,source);' not in lifecycle:
        missing.append('dirty source identity')
    if 'result["buildRequired"]' not in lifecycle:
        missing.append('verify buildRequired parity')
    if missing:
        raise SystemExit('Windows lifecycle parity regression: ' + ', '.join(missing))
    print('PASS Windows/POSIX token, source identity, resource and verify parity guards')


def main():
    check_lifecycle_parity()
    compiler = shutil.which('c++')
    if not compiler:
        raise SystemExit('NOT_RUN: an existing C++ compiler is required')
    with tempfile.TemporaryDirectory(prefix='aide-native-host-') as directory:
        executable = Path(directory) / 'host-core'
        subprocess.run([compiler, '-std=c++17', '-O2', str(ROOT / 'scripts/native_host_portable.cpp'),
                        '-o', str(executable)], check=True)
        subprocess.run([str(executable)], check=True, timeout=30)
        license_test = Path(directory) / 'license-runtime-state'
        subprocess.run([compiler, '-std=c++17', '-O2',
                        str(ROOT / 'native/windows-launcher/license_runtime_state_test.cpp'),
                        '-o', str(license_test)], check=True)
        subprocess.run([str(license_test)], check=True, timeout=30)
        print('PASS Windows license runtime identity and retirement decisions')


if __name__ == '__main__':
    main()
