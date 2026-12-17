#!/usr/bin/env python3
"""Exercise native WebView2 capture delivery against a disposable Aide server.

Requires Playwright for Python and a built desktop-smoke.exe. The server must
be disposable: this creates two sessions and uploads two test attachments.
"""
import argparse
import base64
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import socket
import subprocess
import tempfile
import time
import urllib.request


@contextmanager
def temporary_profile():
    root = Path(tempfile.mkdtemp(prefix='aide-capture-draft-'))
    try:
        yield root
    finally:
        # WebView2 may keep profile files open briefly after the host exits.
        deadline = time.monotonic() + 30
        while True:
            try:
                shutil.rmtree(root)
                break
            except FileNotFoundError:
                if not root.exists(): break
            except OSError:
                if time.monotonic() >= deadline:
                    raise RuntimeError('WebView2 profile remains locked: ' + str(root))
            time.sleep(.5)


def until(check, label, seconds=45):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        try:
            value = check()
            if value:
                return value
        except Exception:
            pass
        time.sleep(.15)
    raise RuntimeError('Timeout: ' + label)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--isolated', action='store_true', required=True, help='Confirm the Aide server is disposable')
    for name in ('origin', 'certificate', 'token-file', 'capture', 'host', 'loader'):
        parser.add_argument('--' + name, required=True)
    parser.add_argument('--report', type=Path)
    args = parser.parse_args()
    if os.name != 'nt' or not re.fullmatch(r'https://localhost:[0-9]{1,5}', args.origin):
        raise SystemExit('Requires Windows and an isolated HTTPS localhost origin')
    payload = json.loads(Path(args.capture).read_text(encoding='utf-8'))
    if payload.get('windowTitle') != 'Aide capture native smoke fixture' or not payload.get('app', '').endswith('.exe'):
        raise RuntimeError('Unexpected native fixture identity')
    png = base64.b64decode(payload['imageBase64'], validate=True)
    if not png.startswith(b'\x89PNG\r\n\x1a\n'):
        raise RuntimeError('Invalid native PNG')
    token = Path(args.token_file).read_text(encoding='utf-8').strip()
    if len(token) < 32:
        raise RuntimeError('Invalid isolated access token')

    from playwright.sync_api import sync_playwright
    with temporary_profile() as root:
        control = root / 'control'; control.mkdir()
        with socket.socket() as reservation:
            reservation.bind(('127.0.0.1', 0)); debug = reservation.getsockname()[1]
        env = os.environ.copy()
        env['AIDE_CAPTURE_DRAFT_TEST'] = '1'
        env['WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS'] = '--remote-debugging-port=' + str(debug)
        with (root / 'host.log').open('w') as log:
            host = subprocess.Popen([str(Path(args.host).resolve()), '--capture-draft-host', args.origin,
                str(Path(args.certificate).resolve()), str(root / 'profile'), str(Path(args.loader).resolve()), str(control)],
                env=env, stdout=log, stderr=subprocess.STDOUT, creationflags=subprocess.CREATE_NO_WINDOW)
            def send(number, ticket):
                message = control / f'message-{number}.json'
                pending = control / 'pending.tmp'
                pending.write_text(json.dumps({'aideAppCapture': {**payload, 'ticket': ticket}}), encoding='utf-8')
                pending.replace(message)
                until(lambda: (control / f'posted-{number}').exists(), 'native WebView2 message')

            try:
                def debug_ready():
                    if host.poll() is not None:
                        raise SystemExit('Native test host exited: ' + str(host.returncode) + '\n' +
                            (root / 'host.log').read_text(encoding='utf-8', errors='replace')[-2000:])
                    with urllib.request.urlopen(f'http://127.0.0.1:{debug}/json/version', timeout=1) as response:
                        return response.status == 200
                until(debug_ready, 'private WebView2')
                with sync_playwright() as playwright:
                    browser = playwright.chromium.connect_over_cdp(f'http://127.0.0.1:{debug}')
                    page = browser.contexts[0].pages[0]
                    until(lambda: page.evaluate('(origin)=>location.origin===origin', args.origin), 'isolated Aide origin')
                    page.evaluate('(token)=>localStorage.setItem("aide-token",token)', token)
                    page.evaluate('location.reload()')
                    until(lambda: page.evaluate("typeof AideDesktopCapture==='object'&&!!state.config?.workspaceId&&!document.querySelector('dialog[open]')"), 'active Aide workbench')
                    sessions = page.evaluate('''async()=>{
                      const make=async title=>{const r=await fetch('/api/sessions',{method:'POST',headers:{Authorization:'Bearer '+state.token,'Content-Type':'application/json'},body:JSON.stringify({title})});if(r.status!==201)throw Error('session '+r.status);return (await r.json()).id;};
                      return [await make('Native capture acceptance A'),await make('Native capture acceptance B')];
                    }''')
                    page.evaluate('(id)=>selectSession(id)', sessions[0])
                    until(lambda: page.evaluate('(id)=>state.session?.id===id&&!state.pendingSessionId', sessions[0]), 'first session')
                    page.evaluate('''()=>{
                      window.__captureAudit={results:[],posts:[]};
                      const receive=AideDesktopCapture.receive, original=window.fetch;
                      AideDesktopCapture.receive=async function(){const v=await receive.apply(this,arguments);window.__captureAudit.results.push(v);return v;};
                      window.fetch=function(input,init){if((init?.method||input?.method||'GET').toUpperCase()==='POST')window.__captureAudit.posts.push(new URL(input?.url||input,location.href).pathname);return original.apply(this,arguments);};
                    }''')
                    ticket = page.evaluate('()=>AideDesktopCapture.prepare()')
                    if not ticket: raise RuntimeError('No active draft ticket')
                    send(1, ticket)
                    until(lambda: page.evaluate('()=>window.__captureAudit.results.length===1'), 'native draft delivery')
                    first = page.evaluate('''async()=>{
                      const paths=state.attachments.map(a=>a.path);
                      const raw=async path=>{const q=new URLSearchParams({root:'workspace',path});const r=await fetch('/api/file/raw?'+q,{headers:{Authorization:'Bearer '+state.token}});if(!r.ok)throw Error('raw '+r.status);return r;};
                      const png=await (await raw(paths.find(p=>p.endsWith('.png')))).arrayBuffer();
                      const hash=Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',png)),b=>b.toString(16).padStart(2,'0')).join('');
                      const context=await (await raw(paths.find(p=>p.endsWith('-context.txt')))).json();
                      return {session:state.session.id,paths,hash,context,audit:window.__captureAudit,submitting:state.submitting,prompt:document.querySelector('#prompt').value};
                    }''')
                    digest = hashlib.sha256(png).hexdigest()
                    if (first['session'] != sessions[0] or len(first['paths']) != 2 or first['hash'] != digest or
                        first['audit'] != {'results': [True], 'posts': ['/api/file/upload'] * 2} or first['submitting'] or first['prompt'] or
                        any(first['context'].get(key) != payload.get(key) for key in ('app', 'windowTitle', 'capturedAt', 'pixelWidth', 'pixelHeight'))):
                        raise RuntimeError('Native payload did not reach the active draft unchanged')
                    send(2, ticket)
                    until(lambda: page.evaluate('()=>window.__captureAudit.results.length===2'), 'one-use ticket rejection')
                    second = page.evaluate('()=>AideDesktopCapture.prepare()')
                    if not second: raise RuntimeError('No second ticket')
                    page.evaluate('(id)=>selectSession(id)', sessions[1])
                    until(lambda: page.evaluate('(id)=>state.session?.id===id&&!state.pendingSessionId', sessions[1]), 'second session')
                    send(3, second)
                    until(lambda: page.evaluate('()=>window.__captureAudit.results.length===3'), 'stale session rejection')
                    final = page.evaluate('()=>({session:state.session.id,count:state.attachments.length,audit:window.__captureAudit,submitting:state.submitting})')
                    if (final['session'] != sessions[1] or final['count'] or final['submitting'] or
                        final['audit'] != {'results': [True, False, False], 'posts': ['/api/file/upload'] * 2}):
                        raise RuntimeError('Native payload crossed the session boundary')
                    for session in sessions:
                        response = page.evaluate('''async id=>{const r=await fetch('/api/sessions/'+id,{headers:{Authorization:'Bearer '+state.token}});if(!r.ok)throw Error('session read');return r.json();}''', session)
                        if response.get('messages') or response.get('runs'):
                            raise RuntimeError('A session was sent')
                    report = {'ok': True, 'nativeForegroundFixture': True, 'nativeWebViewMessage': True,
                        'activeDraftAttachments': 2, 'pngSHA256': digest, 'contextMatched': True,
                        'oneUseTicket': True, 'switchRejected': True, 'sessionsHaveNoMessagesOrRuns': True}
                    if args.report:
                        args.report.write_text(json.dumps(report, indent=2) + '\n', encoding='utf-8')
                    print(json.dumps(report), flush=True)
            finally:
                (control / 'stop').touch()
                try: host.wait(timeout=10)
                except subprocess.TimeoutExpired: host.terminate(); host.wait(timeout=5)


if __name__ == '__main__':
    main()
