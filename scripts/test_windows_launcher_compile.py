#!/usr/bin/env python3
"""Compile and self-test the real Win32 launcher with the existing Windows SDK.

Resource declarations are placeholders for this isolated test only. The temporary
executable is never installed or published and cannot provide host helpers.
"""
import os
import importlib.util
import argparse
from pathlib import Path
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--native-only', action='store_true', help='compile/link the real launcher and run its native self-test without the separate CMD proxy fixtures')
    args = parser.parse_args()
    if os.name != 'nt':
        raise SystemExit('NOT_RUN: Windows SDK compiler required')
    vswhere = Path(os.environ['ProgramFiles(x86)']) / 'Microsoft Visual Studio/Installer/vswhere.exe'
    installation = subprocess.check_output([str(vswhere), '-latest', '-products', '*',
        '-requires', 'Microsoft.VisualStudio.Component.VC.Tools.x86.x64', '-property', 'installationPath'], text=True).strip()
    if not installation:
        raise SystemExit('Windows C++ compiler unavailable')
    with tempfile.TemporaryDirectory(prefix='aide-native-syntax-') as temporary:
        folder = Path(temporary)
        # Reuse the production builder's fixed official SDK and hash verifier.
        spec = importlib.util.spec_from_file_location('aide_windows_builder', ROOT / 'scripts/build-windows-launcher.py')
        builder = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(builder)
        sdk = builder.webview_sdk(folder, 'amd64')
        # Native MSVC has the real Windows SDK EventToken.h. The production
        # Linux cross-build's lower-case MinGW compatibility shim is unnecessary.
        with zipfile.ZipFile(folder / ('webview2-' + builder.WEBVIEW2_VERSION + '.nupkg')) as package:
            (sdk / 'WebView2.h').write_bytes(package.read('build/native/include/WebView2.h'))
        (sdk / 'eventtoken.h').unlink()
        sources = '\n'.join(p.read_text(encoding='utf-8') for p in (ROOT / 'native/windows-launcher').glob('*') if p.suffix in ('.cpp', '.hpp'))
        declarations = ['#pragma once', '#define AIDE_LAN_BRIDGE_PROTOCOL_VERSION 1', '#define AIDE_LAN_REMOTE_ACCESS_PROTOCOL_VERSION 1']
        declarations += [f'inline const char* {name}="";' for name in sorted(set(re.findall(r'\bembedded_[a-z_0-9]+\b', sources)))]
        declarations += [f'extern "C" const unsigned char {name}[]={{0}};' for name in sorted(set(re.findall(r'\baide_(?:local_mounts|message_lan|webview_loader|license_runtime)_(?:begin|end)\b', sources)))]
        (folder / 'embedded.hpp').write_text('\n'.join(declarations), encoding='utf-8')
        command = folder / 'check.cmd'
        command.write_text('@echo off\ncall "' + installation + '\\Common7\\Tools\\VsDevCmd.bat" -arch=x64\n'
            'if errorlevel 1 exit /b 1\ncl /nologo /utf-8 /std:c++17 /EHsc /DUNICODE /D_UNICODE /I"' + str(folder) + '" /I"' + str(sdk) + '" "' + str(ROOT / 'native/windows-launcher/main.cpp') + '" "' + str(ROOT / 'native/windows-launcher/third_party/miniz/miniz_tinfl.c') + '" /Fe:launcher-test.exe /link advapi32.lib bcrypt.lib ws2_32.lib shell32.lib ole32.lib oleaut32.lib uuid.lib uiautomationcore.lib winhttp.lib iphlpapi.lib user32.lib comctl32.lib crypt32.lib gdi32.lib gdiplus.lib dwmapi.lib\n'
            'if errorlevel 1 exit /b 1\nlauncher-test.exe --self-test\n')
        subprocess.run(['cmd.exe', '/d', '/c', str(command)], check=True, cwd=folder)
        binary = folder / 'launcher-test.exe'
        viewer = subprocess.check_output([str(binary), '--windows-terminal-viewer-contract'], text=True, timeout=10)
        assert viewer.strip() == 'aide-windows-terminal-viewer=1', 'Native graphics launcher contract missing'
        lifecycle = subprocess.check_output([str(binary), '--windows-license-lifecycle-contract'], text=True, timeout=10)
        assert lifecycle.strip() == 'aide-windows-license-lifecycle=1'
        maintenance = subprocess.check_output([str(binary), '--maintenance-contract'], text=True, timeout=10)
        assert maintenance.strip() == 'aide-maintenance=2', 'Native maintenance contract missing'
        source_update = subprocess.check_output([str(binary), '--source-update-contract'], text=True, timeout=10)
        assert source_update.strip() == 'aide-source-update=1', 'Native source update contract missing'
        for source in (False, True):
            root = folder / ('source fixture' if source else 'release fixture')
            root.mkdir()
            if source:
                (root / '.git').mkdir()
            for action in ('start', 'stop', 'build', 'clean', 'docker_clean', 'release', 'verify'):
                result = subprocess.run([str(binary), action, '--root', str(root), '--dry-run'],
                    cwd=folder, input='', capture_output=True, text=True, timeout=15)
                allowed = source or action in ('start', 'stop', 'docker_clean', 'verify')
                assert (result.returncode == 0) == allowed, (source, action, result.stdout, result.stderr)
                assert not (root / '.aide-data').exists(), 'dry run mutated launcher state'
                if allowed:
                    assert 'Dry run:' in result.stdout
        if not args.native_only:
            from test_windows_bat_entrypoints import check
            check(binary, folder, installation)
    suffix = '; CMD proxy fixtures not run' if args.native_only else ''
    print('PASS real Win32 launcher compile/link and native self-test; fixture executable removed' + suffix)


if __name__ == '__main__':
    main()
