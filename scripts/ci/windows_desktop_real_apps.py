#!/usr/bin/env python3
"""Exercise the native bridge against disposable Notepad and Chrome windows on hosted CI."""
import base64
from contextlib import nullcontext
import ctypes
from ctypes import wintypes
import http.server
import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import threading
import time
import urllib.error
import urllib.request

ROOT = Path(__file__).resolve().parents[2]


def wait_for(check, label, timeout=25):
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = check()
        if value:
            return value
        time.sleep(.15)
    raise RuntimeError('Timed out: ' + label)


def build_bridge(folder):
    vswhere = Path(os.environ['ProgramFiles(x86)']) / 'Microsoft Visual Studio/Installer/vswhere.exe'
    installation = subprocess.check_output([str(vswhere), '-latest', '-products', '*', '-requires',
        'Microsoft.VisualStudio.Component.VC.Tools.x86.x64', '-property', 'installationPath'], text=True).strip()
    if not installation:
        raise RuntimeError('Windows C++ compiler unavailable')
    binary = folder / 'real-apps-bridge.exe'
    command = folder / 'build.cmd'
    command.write_text('@echo off\n'
        f'call "{installation}\\Common7\\Tools\\VsDevCmd.bat" -arch=x64\n'
        'if errorlevel 1 exit /b 1\n'
        f'cl /nologo /utf-8 /std:c++17 /EHsc /DUNICODE /D_UNICODE "{ROOT / "scripts/windows_desktop_real_apps_bridge.cpp"}" '
        f'/Fe:"{binary}" /link advapi32.lib bcrypt.lib ws2_32.lib winhttp.lib shell32.lib crypt32.lib '
        'ole32.lib oleaut32.lib uuid.lib uiautomationcore.lib gdiplus.lib gdi32.lib user32.lib\n', encoding='utf-8')
    subprocess.run(['cmd.exe', '/d', '/c', str(command)], cwd=folder, check=True, timeout=90)
    return binary


def main():
    if os.name != 'nt' or os.getenv('GITHUB_ACTIONS') != 'true' or os.getenv('RUNNER_ENVIRONMENT') != 'github-hosted':
        raise SystemExit('NOT_RUN: requires a disposable GitHub-hosted Windows runner')
    user = ctypes.WinDLL('user32', use_last_error=True)
    enum_callback = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)
    user.EnumWindows.argtypes = [enum_callback, wintypes.LPARAM]
    user.IsWindowVisible.argtypes = [wintypes.HWND]
    user.GetWindowTextLengthW.argtypes = [wintypes.HWND]
    user.GetWindowTextW.argtypes = [wintypes.HWND, wintypes.LPWSTR, ctypes.c_int]
    user.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
    user.GetForegroundWindow.restype = wintypes.HWND
    user.SetForegroundWindow.argtypes = [wintypes.HWND]
    user.ShowWindow.argtypes = [wintypes.HWND, ctypes.c_int]
    user.PostMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, wintypes.LPARAM]
    user.GetClientRect.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.RECT)]
    user.ClientToScreen.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.POINT)]

    def title(hwnd):
        buf = ctypes.create_unicode_buffer(min(4096, user.GetWindowTextLengthW(hwnd) + 1))
        user.GetWindowTextW(hwnd, buf, len(buf))
        return buf.value

    def find(fragment):
        found = []
        @enum_callback
        def visit(hwnd, _):
            if user.IsWindowVisible(hwnd) and fragment in title(hwnd):
                found.append(hwnd)
            return True
        user.EnumWindows(visit, 0)
        return found[0] if len(found) == 1 else None

    def process_windows(pid):
        found = []
        @enum_callback
        def visit(hwnd, _):
            owner = wintypes.DWORD()
            user.GetWindowThreadProcessId(hwnd, ctypes.byref(owner))
            if owner.value == pid and user.IsWindowVisible(hwnd): found.append(hwnd)
            return True
        user.EnumWindows(visit, 0)
        return found

    def chrome_executable():
        roots = [os.environ.get(name) for name in ('LOCALAPPDATA', 'ProgramFiles', 'ProgramFiles(x86)')]
        paths = [Path(root) / 'Google/Chrome/Application/chrome.exe' for root in roots if root]
        if shutil.which('chrome.exe'): paths.insert(0, Path(shutil.which('chrome.exe')))
        return next((path for path in paths if path.is_file()), None)

    def focus(hwnd):
        user.ShowWindow(hwnd, 9)  # Restore only the window created by this test.
        user.SetForegroundWindow(hwnd)
        wait_for(lambda: user.GetForegroundWindow() == hwnd, 'test window foreground', 8)

    def bounds(hwnd):
        rect = wintypes.RECT(); origin = wintypes.POINT()
        if not user.GetClientRect(hwnd, ctypes.byref(rect)) or not user.ClientToScreen(hwnd, ctypes.byref(origin)):
            raise RuntimeError('Cannot read test window bounds')
        return origin.x, origin.y, rect.right - rect.left, rect.bottom - rect.top

    checks = []
    tag = secrets.token_hex(6)
    token = secrets.token_hex(32)
    class Page(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            done = self.path == '/done'
            label = ('Aide Browser Done ' if done else 'Aide Browser Acceptance ') + tag
            data = (f'<!doctype html><title>{label}</title><h1>{label}</h1>'
                    '<a href="/done">Aide Browser Test Link</a>').encode()
            self.send_response(200); self.send_header('Content-Type', 'text/html; charset=utf-8')
            self.send_header('Content-Length', str(len(data))); self.end_headers(); self.wfile.write(data)
        def log_message(self, *args):
            pass

    server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Page)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    bridge = notepad = chrome = None
    windows = []
    temporary = tempfile.TemporaryDirectory(prefix='aide-real-apps-')
    try:
        with nullcontext(temporary.name) as temp:
            folder = Path(temp)
            binary = build_bridge(folder)
            chrome_profile = folder / 'chrome-profile'
            env = os.environ.copy(); env['AIDE_ACCEPTANCE_BRIDGE_TOKEN'] = token
            env['AIDE_ACCEPTANCE_CHROME_PROFILE'] = str(chrome_profile)
            bridge = subprocess.Popen([str(binary)], stdin=subprocess.PIPE, stdout=subprocess.PIPE,
                stderr=subprocess.PIPE, env=env, creationflags=subprocess.CREATE_NO_WINDOW)

            def api(route, data=None, allow_error=False):
                body = None if data is None else json.dumps(data).encode()
                req = urllib.request.Request('http://127.0.0.1:17778' + route, data=body,
                    headers={'Authorization': 'Bearer ' + token, 'Content-Type': 'application/json'})
                try:
                    with urllib.request.urlopen(req, timeout=15) as response:
                        return response.status, json.load(response)
                except urllib.error.HTTPError as error:
                    result = json.load(error)
                    if allow_error: return error.code, result
                    raise RuntimeError(route + ': ' + str(result.get('error', error.code))) from error
                except urllib.error.URLError:
                    if route == '/healthz' and bridge.poll() is None: return None, {}
                    raise

            wait_for(lambda: api('/healthz')[0] == 200, 'native bridge startup')
            health = api('/healthz')[1]
            if not health.get('desktopAvailable'):
                raise RuntimeError('NOT_RUN: hosted Windows input desktop unavailable')
            checks.append('Interactive Windows desktop and native bridge available')

            note = folder / ('Aide-Notepad-' + tag + '.txt')
            note.write_text('Aide isolated Notepad acceptance\n' * 100, encoding='utf-8')
            notepad = subprocess.Popen([str(Path(os.environ['WINDIR']) / 'System32/notepad.exe'), str(note)])
            note_window = wait_for(lambda: find(note.stem), 'Notepad window'); windows.append(note_window)
            focus(note_window)

            def target(hwnd, selector):
                status, resolved = api('/v1/resolve-app', {'app': selector})
                pid = wintypes.DWORD(); user.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
                if status != 200 or resolved.get('pid') != pid.value:
                    raise RuntimeError('Resolved app does not match the test window')
                return {'allowedApps': [resolved['app']], 'expectedPid': pid.value,
                        'expectedAppRule': resolved['rule'], 'approved': True}

            note_target = target(note_window, title(note_window))
            inspected = {}
            def editable_note():
                nonlocal inspected
                _, inspected = api('/v1/inspect', note_target)
                return any(item.get('role') in ('AXTextField', 'AXTextArea') for item in inspected.get('controls', []))
            try: wait_for(editable_note, 'Notepad editable control', 20)
            except RuntimeError as error:
                controls = [(item.get('role'), item.get('nativeControlType'), item.get('focused', False))
                            for item in inspected.get('controls', [])]
                raise RuntimeError('Notepad editable control missing; controls=' + repr(controls[:60])) from error
            checks.append('Real Notepad UI Automation exposed an editable control')
            _, snapshot = api('/v1/snapshot', note_target)
            if not base64.b64decode(snapshot['imageBase64']).startswith(b'\x89PNG\r\n\x1a\n'):
                raise RuntimeError('Notepad snapshot is not PNG')
            note_target['expectedWindowId'] = snapshot['windowId']
            x, y, width, height = bounds(note_window)
            if width < 100 or height < 100: raise RuntimeError('Notepad window too small')
            point = {'x': x + width // 3, 'y': y + height // 2}
            editor = next(item for item in inspected['controls'] if item.get('role') in ('AXTextField', 'AXTextArea') and 'rect' in item)
            if len(editor.get('valueHash', '')) != 64: raise RuntimeError('Notepad editable value hash unavailable')
            editor_point = {'x': editor['x'], 'y': editor['y']}
            status, _ = api('/v1/click', {**note_target, **editor_point,
                'expectedControl': {**editor, 'label': 'stale control'}}, True)
            if status == 200: raise RuntimeError('Changed accessibility control was accepted')
            status, _ = api('/v1/type', {**note_target, 'text': 'stale input',
                'expectedControl': {**editor, 'valueHash': '0' * 64}}, True)
            if status == 200: raise RuntimeError('Changed editable value was accepted')
            status, _ = api('/v1/click', {**note_target, **editor_point, 'focusOnly': True}, True)
            if status == 200: raise RuntimeError('Background virtual focus was accepted on Windows')
            api('/v1/click', {**note_target, **editor_point, 'expectedControl': editor})
            api('/v1/click', {**note_target, **point})
            api('/v1/drag', {**note_target, **point, 'toX': x + width // 2,
                             'toY': y + height // 2, 'durationMs': 150})
            api('/v1/scroll', {**note_target, **point, 'deltaX': 0, 'deltaY': 120})
            api('/v1/key', {**note_target, 'key': 'CTRL+END'})
            api('/v1/type', {**note_target, 'text': 'AIDE_NATIVE_INPUT_OK'})
            api('/v1/key', {**note_target, 'key': 'CTRL+S'})
            def saved():
                raw = note.read_bytes()
                text = raw.decode('utf-16' if raw.startswith((b'\xff\xfe', b'\xfe\xff')) else 'utf-8-sig', errors='replace')
                return 'AIDE_NATIVE_INPUT_OK' in text
            wait_for(saved, 'Notepad saved actual input')
            _, after = api('/v1/inspect', note_target)
            if not any(item.get('valueHash') and item['valueHash'] != editor['valueHash']
                       for item in after['controls'] if item.get('role') == editor.get('role') and item.get('rect') == editor.get('rect')):
                raise RuntimeError('Notepad editable value hash did not change')
            status, _ = api('/v1/click', {**note_target, **point, 'expectedPid': note_target['expectedPid'] + 1}, True)
            if status == 200: raise RuntimeError('Stale app authorization was accepted')
            checks.append('Notepad snapshot, click, drag, scroll, key, type, save and stale-target denial passed')
            pointer = api('/healthz')[1]
            if not pointer.get('virtualPointers') or not pointer.get('controllers'):
                raise RuntimeError('Virtual pointer was not reported')
            wait_for(lambda: not api('/healthz')[1].get('controllers'), 'virtual pointer dismissal', 8)
            checks.append('Virtual pointer reported and dismissed')

            # Start a private Chrome profile first so a first-run dialog or profile
            # initialization cannot race the bridge's new-window request.
            executable = chrome_executable()
            if not executable: raise RuntimeError('Google Chrome is not installed on the hosted runner')
            chrome = subprocess.Popen([str(executable), '--user-data-dir=' + str(chrome_profile),
                '--no-first-run', '--no-default-browser-check', '--disable-background-mode',
                '--disable-background-networking', '--disable-component-update', '--disable-sync',
                '--disable-extensions', '--remote-debugging-port=0', 'about:blank'],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            def chrome_ready():
                if chrome.poll() is not None: raise RuntimeError('Private Chrome exited before startup')
                active = chrome_profile / 'DevToolsActivePort'
                if not active.exists(): return False
                try:
                    port = int(active.read_text(encoding='utf-8').splitlines()[0])
                    with urllib.request.urlopen(f'http://127.0.0.1:{port}/json/version', timeout=1) as response:
                        return response.status == 200
                except (OSError, ValueError, IndexError): return False
            wait_for(chrome_ready, 'private Chrome startup', 45)
            url = 'http://127.0.0.1:' + str(server.server_port) + '/start'
            _, opened = api('/v1/open-browser', {'browser': 'Chrome', 'url': url, 'approved': True})
            if not opened.get('opened'): raise RuntimeError('Chrome was not launched')
            try: chrome_window = wait_for(lambda: find('Aide Browser Acceptance ' + tag), 'Chrome test page', 40)
            except RuntimeError as error:
                titles = [title(hwnd) for hwnd in process_windows(chrome.pid)]
                raise RuntimeError('Chrome test page missing; private windows=' + repr(titles[:10])) from error
            windows.append(chrome_window); focus(chrome_window)
            browser_target = target(chrome_window, title(chrome_window))
            browser_tree = {}
            def browser_links():
                nonlocal browser_tree
                _, browser_tree = api('/v1/inspect', browser_target)
                return [item for item in browser_tree.get('controls', [])
                        if item.get('role') == 'AXLink' and item.get('label') == 'Aide Browser Test Link' and 'x' in item]
            try: links = wait_for(browser_links, 'Chrome accessibility link', 20)
            except RuntimeError as error:
                roles = sorted({item.get('role', '') for item in browser_tree.get('controls', [])})
                raise RuntimeError('Chrome test link absent from UI Automation; roles=' + repr(roles)) from error
            if not links: raise RuntimeError('Chrome test link absent from UI Automation')
            link = links[0]
            api('/v1/click', {**browser_target, 'x': link['x'], 'y': link['y'],
                'expectedWindowId': chrome_window, 'expectedControl': link})
            wait_for(lambda: find('Aide Browser Done ' + tag), 'Chrome link navigation')
            checks.append('Chrome opened the local page; UI Automation link targeting and navigation passed')
            report = ROOT / '.agent-state/windows-desktop/real-apps.json'
            report.parent.mkdir(parents=True, exist_ok=True)
            report.write_text(json.dumps({'ok': True, 'checks': checks}, indent=2), encoding='utf-8')
            print(json.dumps({'ok': True, 'checks': checks}), flush=True)
    finally:
        for hwnd in reversed(windows): user.PostMessageW(hwnd, 0x0010, 0, 0)
        if chrome and chrome.poll() is None:
            for hwnd in process_windows(chrome.pid): user.PostMessageW(hwnd, 0x0010, 0, 0)
            try: chrome.wait(timeout=10)
            except subprocess.TimeoutExpired: chrome.terminate(); chrome.wait(timeout=5)
        if notepad and notepad.poll() is None:
            try: notepad.wait(timeout=3)
            except subprocess.TimeoutExpired: notepad.terminate(); notepad.wait(timeout=3)
        if bridge and bridge.poll() is None:
            try: bridge.communicate(b'stop\n', timeout=10)
            except subprocess.TimeoutExpired: bridge.terminate(); bridge.wait(timeout=5)
        server.shutdown(); server.server_close()
        # Chrome can retain its profile files briefly after the test window closes.
        deadline = time.monotonic() + 30
        while True:
            try:
                temporary.cleanup()
                break
            except OSError:
                if time.monotonic() >= deadline:
                    print('WARN: disposable Chrome profile remains locked on the hosted runner', flush=True)
                    break
                time.sleep(.5)


if __name__ == '__main__':
    main()
