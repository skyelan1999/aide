#!/usr/bin/env python3
"""Compile and run a native foreground-window capture smoke test on Windows."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--output', type=Path, help='Save the isolated synthetic foreground payload for integration checks')
    args = parser.parse_args()
    if os.name != "nt":
        raise SystemExit("NOT_RUN: Windows desktop required")
    program_files = Path(os.environ["ProgramFiles(x86)"])
    vswhere = program_files / "Microsoft Visual Studio/Installer/vswhere.exe"
    installation = subprocess.check_output([
        str(vswhere), "-latest", "-products", "*", "-requires",
        "Microsoft.VisualStudio.Component.VC.Tools.x86.x64", "-property", "installationPath",
    ], text=True).strip()
    if not installation:
        raise SystemExit("Windows C++ compiler unavailable")

    with tempfile.TemporaryDirectory(prefix="aide-windows-capture-") as temporary:
        folder = Path(temporary)
        executable = folder / "windows-desktop-capture-smoke.exe"
        command = folder / "run.cmd"
        output = args.output.resolve() if args.output else None
        if output and output.exists():
            raise SystemExit('Capture output already exists; choose a new path')
        argument = f' --capture-output "{output}"' if output else ''
        command.write_text(
            "@echo off\n"
            f'call "{installation}\\Common7\\Tools\\VsDevCmd.bat" -arch=x64\n'
            "if errorlevel 1 exit /b 1\n"
            f'cl /nologo /utf-8 /std:c++17 /EHsc /DUNICODE /D_UNICODE "{ROOT / "scripts/windows_desktop_capture_smoke.cpp"}" '
            f'/Fe:"{executable}" /link advapi32.lib bcrypt.lib ws2_32.lib winhttp.lib shell32.lib crypt32.lib '
            "ole32.lib oleaut32.lib uuid.lib uiautomationcore.lib gdiplus.lib gdi32.lib user32.lib dwmapi.lib comctl32.lib\n"
            "if errorlevel 1 exit /b 1\n"
            f'"{executable}"{argument}\n',
            encoding="utf-8",
        )
        subprocess.run(["cmd.exe", "/d", "/c", str(command)], cwd=folder, check=True, timeout=90)
        if output:
            payload = json.loads(output.read_text(encoding='utf-8'))
            if not payload.get('imageBase64') or payload.get('windowTitle') != 'Aide capture native smoke fixture':
                raise RuntimeError('Native foreground capture evidence is missing or invalid')


if __name__ == "__main__":
    main()
