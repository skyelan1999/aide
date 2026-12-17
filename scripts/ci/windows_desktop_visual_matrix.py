#!/usr/bin/env python3
"""Capture actual native chrome before/after on a hosted Windows desktop."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
# Baseline named in issue #925, before the Windows chrome refinements.
BASELINE = 'ba46ce28e9502d697321667b24de8d27d2d6d426'


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--compile-only', action='store_true')
    args = parser.parse_args()
    if os.name != 'nt' or (not args.compile_only and
            (os.getenv('GITHUB_ACTIONS') != 'true' or os.getenv('RUNNER_ENVIRONMENT') != 'github-hosted')):
        raise SystemExit('NOT_RUN: requires a disposable GitHub-hosted Windows desktop')
    vswhere = Path(os.environ['ProgramFiles(x86)']) / 'Microsoft Visual Studio/Installer/vswhere.exe'
    installation = subprocess.check_output([str(vswhere), '-latest', '-products', '*', '-requires',
        'Microsoft.VisualStudio.Component.VC.Tools.x86.x64', '-property', 'installationPath'], text=True).strip()
    if not installation:
        raise RuntimeError('Windows C++ compiler unavailable')
    with tempfile.TemporaryDirectory(prefix='aide-chrome-matrix-') as temp:
        folder = Path(temp)
        checkout = ROOT / '.agent-state/windows-chrome-baseline'
        if checkout.exists():
            actual = subprocess.check_output(['git', 'rev-parse', 'HEAD'], cwd=checkout, text=True).strip()
            if actual != BASELINE: raise RuntimeError('Unexpected baseline checkout')
            header = (checkout / 'native/windows-launcher/desktop_chrome.hpp').read_bytes()
        else:
            header = subprocess.check_output(['git', 'show', BASELINE + ':native/windows-launcher/desktop_chrome.hpp'], cwd=ROOT)
        (folder / 'desktop_chrome.hpp').write_bytes(header)
        source = ROOT / 'scripts/windows_desktop_visual_matrix.cpp'
        current = ROOT / 'native/windows-launcher'
        command = folder / 'build.cmd'
        common = 'cl /nologo /utf-8 /std:c++17 /EHsc /DUNICODE /D_UNICODE '
        libs = '/link comctl32.lib dwmapi.lib gdi32.lib user32.lib'
        command.write_text('@echo off\n'
            f'call "{installation}\\Common7\\Tools\\VsDevCmd.bat" -arch=x64\n'
            'if errorlevel 1 exit /b 1\n'
            f'{common}/DAIDE_VISUAL_BEFORE /I"{folder}" "{source}" /Fe:"{folder / "before.exe"}" {libs}\n'
            'if errorlevel 1 exit /b 1\n'
            f'{common}/I"{current}" "{source}" /Fe:"{folder / "after.exe"}" {libs}\n'
            'if errorlevel 1 exit /b 1\n', encoding='utf-8')
        subprocess.run(['cmd.exe', '/d', '/c', str(command)], cwd=folder, check=True, timeout=120)
        if args.compile_only:
            print('PASS: baseline and current chrome fixtures compiled; screenshots NOT_RUN')
            return
        output = ROOT / '.agent-state/windows-desktop/visual-matrix'
        output.mkdir(parents=True, exist_ok=True)
        icon = ROOT / 'native/windows-launcher/resources/aide.ico'
        files = []
        for version in ('before', 'after'):
            destination = output / version
            destination.mkdir(exist_ok=True)
            subprocess.run([str(folder / (version + '.exe')), str(destination), str(icon)],
                check=True, timeout=120, creationflags=subprocess.CREATE_NO_WINDOW)
            shots = sorted(destination.glob('*.bmp'))
            if len(shots) != 24:
                raise RuntimeError(f'{version}: expected 24 screenshots, got {len(shots)}')
            files.extend({'file': str(p.relative_to(output)).replace('\\', '/'),
                          'sha256': hashlib.sha256(p.read_bytes()).hexdigest()} for p in shots)
        (output / 'report.json').write_text(json.dumps({'ok': True, 'baseline': BASELINE,
            'dpi': '96/144/192 simulated WM_DPICHANGED; native Windows chrome', 'files': files}, indent=2), encoding='utf-8')
        print('PASS: 48 native chrome screenshots captured')


if __name__ == '__main__':
    main()
