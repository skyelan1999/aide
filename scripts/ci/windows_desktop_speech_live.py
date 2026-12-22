#!/usr/bin/env python3
"""Opt-in Windows desktop speech acceptance. Opens the default microphone."""
import argparse
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
import wave


def wait_for_file(path, process, seconds):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if path.exists():
            return True
        if process.poll() is not None:
            return False
        time.sleep(.1)
    return False


def microphone_active(executable):
    import winreg
    path = (r'Software\Microsoft\Windows\CurrentVersion\CapabilityAccessManager\ConsentStore'
            r'\microphone\NonPackaged' + '\\' + str(executable.resolve()).replace('\\', '#'))
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, path) as key:
            return bool(winreg.QueryValueEx(key, 'LastUsedTimeStart')[0]) and winreg.QueryValueEx(key, 'LastUsedTimeStop')[0] == 0
    except FileNotFoundError:
        return False


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--allow-microphone', action='store_true', help='Authorize this test to open the default microphone and answer its own consent dialogs')
    parser.add_argument('--artifacts', type=Path, required=True, help='Directory containing desktop-smoke.exe, fixture.exe and WebView2Loader.dll')
    parser.add_argument('--expect', action='append', required=True, help='Expected word or phrase, repeated for each required match')
    parser.add_argument('--sample', type=Path, help='Optional local PCM WAV to play through the default output')
    parser.add_argument('--seconds', type=int, default=15, help='Recording window, from 3 to 45 seconds')
    parser.add_argument('--report', type=Path, help='Optional JSON report path')
    args = parser.parse_args()
    if sys.platform != 'win32' or not args.allow_microphone:
        parser.error('Windows and --allow-microphone are required')
    if not 3 <= args.seconds <= 45 or not 1 <= len(args.expect) <= 20 or any(not x or len(x.encode()) > 128 for x in args.expect):
        parser.error('Invalid duration or expected terms')
    artifacts = args.artifacts.resolve()
    host, fixture, loader = (artifacts / name for name in ('desktop-smoke.exe', 'fixture.exe', 'WebView2Loader.dll'))
    if not all(path.is_file() for path in (host, fixture, loader)):
        parser.error('Missing Windows desktop test artifacts')
    sample = args.sample.resolve() if args.sample else None
    if sample:
        try:
            with wave.open(str(sample), 'rb') as audio:
                if audio.getcomptype() != 'NONE' or audio.getnframes() / audio.getframerate() > args.seconds - 1:
                    parser.error('Sample must be uncompressed WAV shorter than the recording window')
        except (OSError, EOFError, wave.Error) as error:
            parser.error(f'Cannot read WAV sample: {error}')

    report = {'hostSha256': hashlib.sha256(host.read_bytes()).hexdigest(),
              'input': 'default Windows microphone', 'sampleProvided': bool(sample)}
    temporary = tempfile.TemporaryDirectory(prefix='aide-speech-live-')
    base = Path(temporary.name)
    server = desktop = None
    playing = False
    try:
        config = base / 'speech-config.json'
        config.write_text(json.dumps({'expected': args.expect}), encoding='utf-8')
        ready = base / 'fixture.json'
        output = base / 'result.json'
        env = dict(os.environ, AIDE_WINDOWS_SPEECH_LIVE_CONFIG=str(config))
        with (base / 'host.log').open('wb') as log:
            server = subprocess.Popen([str(fixture), '--ready', str(ready)], stdout=subprocess.DEVNULL,
                                      stderr=subprocess.DEVNULL, creationflags=subprocess.CREATE_NO_WINDOW)
            if not wait_for_file(ready, server, 15):
                raise RuntimeError('TLS fixture did not start')
            desktop = subprocess.Popen([str(host), str(ready), str(base / 'profile'), str(loader), str(output)],
                                       env=env, stdout=log, stderr=log, creationflags=subprocess.CREATE_NO_WINDOW)
            if not wait_for_file(base / 'ready', desktop, 30):
                if output.exists():
                    report.update(json.loads(output.read_text(encoding='utf-8')))
                    raise RuntimeError(report.get('error') or 'Desktop did not start the microphone session')
                raise RuntimeError('Desktop did not start the microphone session')
            report['windowsMicrophoneActive'] = microphone_active(host)
            if sample:
                import winsound
                winsound.PlaySound(str(sample), winsound.SND_FILENAME | winsound.SND_ASYNC | winsound.SND_NODEFAULT)
                playing = True
            deadline = time.monotonic() + args.seconds
            while time.monotonic() < deadline and desktop.poll() is None:
                time.sleep(.1)
            (base / 'stop').touch()
            desktop.wait(timeout=15)
        if output.exists():
            report.update(json.loads(output.read_text(encoding='utf-8')))
        else:
            raise RuntimeError('Desktop did not write its result')
        report['ok'] = bool(report.get('ok') and report.get('windowsMicrophoneActive') and desktop.returncode == 0)
    except (OSError, RuntimeError, json.JSONDecodeError, subprocess.TimeoutExpired) as error:
        report.update(ok=False, error=str(error))
    finally:
        if playing:
            import winsound
            winsound.PlaySound(None, 0)
        for process in (desktop, server):
            if process and process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill(); process.wait(timeout=5)
        for attempt in range(25):
            try:
                temporary.cleanup()
                break
            except OSError:
                if attempt == 24:
                    report.update(ok=False, cleanupPending=True)
                else:
                    time.sleep(.2)
    body = json.dumps(report, ensure_ascii=False, indent=2)
    if args.report:
        args.report.write_text(body + '\n', encoding='utf-8')
    print(body)
    return 0 if report.get('ok') else 1


if __name__ == '__main__':
    raise SystemExit(main())
