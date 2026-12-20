#!/usr/bin/env python3
"""Compile and run the SAPI bridge session boundary without activating audio."""
from pathlib import Path
import shutil
import subprocess
import tempfile
import wave

ROOT = Path(__file__).resolve().parents[1]


def write_silent_wave(directory):
    path = Path(directory) / 'synthetic-silence.wav'
    with wave.open(str(path), 'wb') as output:
        output.setparams((1, 2, 16000, 0, 'NONE', 'not compressed'))
        output.writeframes(b'\0' * 32000)
    return path


def main():
    if shutil.which('cl.exe'):
        command = ['cl.exe', '/nologo', '/utf-8', '/EHsc', '/std:c++17',
                   str(ROOT / 'scripts/windows_speech_bridge_smoke.cpp'),
                   '/Fe:windows-speech-bridge-smoke.exe', '/link', 'ole32.lib']
        with tempfile.TemporaryDirectory(prefix='aide-sapi-smoke-') as directory:
            wave_path = write_silent_wave(directory)
            subprocess.run(command, check=True, cwd=directory)
            subprocess.run([str(Path(directory) / 'windows-speech-bridge-smoke.exe'), str(wave_path)], check=True, timeout=20)
        return

    vswhere = Path(r'C:\Program Files (x86)\Microsoft Visual Studio\Installer\vswhere.exe')
    if not vswhere.exists():
        compiler = shutil.which('g++.exe') or shutil.which('c++.exe')
        if not compiler:
            raise SystemExit('Windows MSVC or MinGW is required for the native SAPI bridge smoke test')
        with tempfile.TemporaryDirectory(prefix='aide-sapi-smoke-') as directory:
            wave_path = write_silent_wave(directory)
            output = Path(directory) / 'windows-speech-bridge-smoke.exe'
            subprocess.run([compiler, '-std=c++17', '-O2', '-static', '-municode',
                            str(ROOT / 'scripts/windows_speech_bridge_smoke.cpp'), '-o', str(output),
                            '-lole32', '-luuid', '-lwinmm'], check=True, cwd=directory)
            subprocess.run([str(output), str(wave_path)], check=True, timeout=20)
        return
    installation = subprocess.check_output(
        [str(vswhere), '-latest', '-products', '*', '-property', 'installationPath'], text=True
    ).strip()
    devcmd = Path(installation) / 'Common7/Tools/VsDevCmd.bat'
    with tempfile.TemporaryDirectory(prefix='aide-sapi-smoke-') as directory:
        write_silent_wave(directory)
        output = Path(directory) / 'windows-speech-bridge-smoke.exe'
        command_file = Path(directory) / 'run-sapi-smoke.cmd'
        command_file.write_text(
            '@echo off\n'
            f'call "{devcmd}" -arch=x64\n'
            'if errorlevel 1 exit /b 1\n'
            f'cl /nologo /utf-8 /EHsc /std:c++17 "{ROOT / "scripts/windows_speech_bridge_smoke.cpp"}" '
            f'/Fe:"{output}" /link ole32.lib\n'
            'if errorlevel 1 exit /b 1\n'
            'windows-speech-bridge-smoke.exe synthetic-silence.wav\n', encoding='utf-8'
        )
        subprocess.run(['cmd.exe', '/d', '/c', 'run-sapi-smoke.cmd'], check=True, cwd=directory, timeout=60)


if __name__ == '__main__':
    main()
