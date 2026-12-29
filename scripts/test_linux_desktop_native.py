#!/usr/bin/env python3
"""Real GTK/WebKitGTK smoke under Xvfb using only an isolated HTTPS fixture."""
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib import util
from pathlib import Path
import hashlib
import json
import ssl
import subprocess
import tempfile
import threading
import sys

from gi import require_version
require_version('Gtk', '3.0')
require_version('Gdk', '3.0')
from gi.repository import Gdk, Gio, GLib, Gtk


def main():
    mode = sys.argv[1]
    assert mode in ('valid', 'mismatch', 'settings', 'notifications', 'tabs', 'frame')
    sys.argv[1:] = []
    spec = util.spec_from_file_location('desktop', Path(__file__).with_name('linux-desktop.py'))
    desktop = util.module_from_spec(spec)
    spec.loader.exec_module(desktop)
    observed_request = threading.Event()
    observed_ready = threading.Event()
    rejected = []
    current_phase = ['write']
    seen = []
    selected_names = []
    settings_init = Path(__file__).resolve().parent.parent / 'internal/server/web/settings-init.js'
    token = 'fake-fixture-token-12345'
    permissions = []
    notices = []
    consent_calls = []

    def stop():
        Gtk.main_quit()
        return False

    class Fixture(BaseHTTPRequestHandler):
        def do_GET(self):
            observed_request.set()
            if mode in ('tabs', 'frame'):
                self.respond(b"""<!doctype html><meta charset=utf-8>
                    <button style="width:90vw;height:70vh" onclick="launch()">new</button>
                    <textarea id="prompt"></textarea><script>
                    function launch() {
                      const child = window.open('/#pluginWorkbench=demo&workspace=local', '_blank');
                      if (child) child.opener = null;
                    }
                    if (location.hash.startsWith('#pluginWorkbench')) {
                      document.documentElement.dataset.theme = 'dark';
                      document.title = localStorage.getItem('demo') === 'shared' ? 'Project' : 'Missing';
                      document.querySelector('#prompt').remove();
                      window.unsaved = true;
                      window.addEventListener('aide:before-close', e => { if (window.unsaved) e.preventDefault(); });
                    } else {
                      document.title = 'Workspace';
                      localStorage.setItem('demo','shared');
                    }
                    </script>""", 'text/html')
                return
            if self.path == '/ready':
                observed_ready.set()
                GLib.idle_add(stop)
            if mode == 'notifications':
                if self.path.startswith('/permission/'):
                    permissions.append(self.path.removeprefix('/permission/'))
                    self.respond(b'OK', 'text/plain')
                    return
                # Use the same bridge and permission state as the message center.
                self.respond(b'''<!doctype html><meta charset=utf-8>
                    <button style="display:block;width:100vw;height:100vh;margin:0" onclick="testNotification()">Request</button><script>
                    async function testNotification(){
                      const bridge = window.aideLinuxNotifications;
                      const granted = bridge.granted || await bridge.request();
                      if (granted) await bridge.show('<unsafe>& preview');
                      await fetch('/permission/' + (granted ? 'granted' : 'denied'));
                    }
                    </script>''', 'text/html')
                return
            if mode == 'settings':
                if self.path == '/prefs-confirmed':
                    seen.append('prefs-confirmed')
                    self.respond(b'OK', 'text/plain')
                    return
                if self.path == '/settings-init.js':
                    self.respond(settings_init.read_bytes(), 'application/javascript')
                    return
                if self.path == '/fixture.json':
                    self.respond(b'{"export":"http"}', 'application/octet-stream', 'fixture.json')
                    return
                body = (b'<!doctype html><meta charset=utf-8><script src="/settings-init.js"></script>'
                        b'<a id="dl" href="/fixture.json" download>export</a><script>')
                if current_phase[0] == 'write':
                    body += b"""window.aideUI.set('theme', 'dark');window.aideUI.set('language','en');
                        window.aideUI.set('keybindings',{settings:'Ctrl+Comma'});window.aideUI.set('fileLineNumbers',false);
                        setTimeout(()=>document.getElementById('dl').click(),150);"""
                else:
                    body += b"""if (window.aideUI.get('theme') === 'dark' && window.aideUI.get('language') === 'en'
                         && window.aideUI.get('keybindings')?.settings === 'Ctrl+Comma' && window.aideUI.get('fileLineNumbers') === false)
                         fetch('/prefs-confirmed');
                         setTimeout(()=>{const a=document.createElement('a');
                         a.download='fixture-blob.json';a.href=URL.createObjectURL(new Blob(['{"export":"blob"}']));
                         document.body.append(a);a.click();},150);"""
                self.respond(body+b'</script>', 'text/html')
                return
            body = (b'<!doctype html><meta charset=utf-8><title>Aide fixture</title>'
                    + f"<script>if(location.hash==='#token={token}')fetch('/ready')</script>".encode())
            self.respond(body, 'text/html')

        def respond(self, body, content_type, attachment=None):
            self.send_response(200)
            self.send_header('Content-Type', content_type)
            if attachment:
                self.send_header('Content-Disposition', f'attachment; filename="{attachment}"')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with tempfile.TemporaryDirectory() as tmp:
        cert, key = Path(tmp) / 'cert.pem', Path(tmp) / 'key.pem'
        subprocess.run(['openssl', 'req', '-new', '-x509', '-newkey', 'rsa:2048', '-nodes',
                        '-days', '1', '-subj', '/CN=localhost', '-addext', 'subjectAltName=DNS:localhost',
                        '-keyout', str(key), '-out', str(cert)], check=True, capture_output=True)
        with ThreadingHTTPServer(('127.0.0.1', 0), Fixture) as server:
            context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
            context.load_cert_chain(cert, key)
            server.socket = context.wrap_socket(server.socket, server_side=True)
            threading.Thread(target=server.serve_forever, daemon=True).start()
            digest = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
            desktop.session_info = lambda: {'origin': f'https://localhost:{server.server_port}',
                                            'token': token,
                                            'certificateSHA256': digest if mode != 'mismatch' else '0' * 64}

            def finish_on_error():
                if any(isinstance(child, Gtk.Label) and 'identity verification failed' in child.get_text()
                       for window in Gtk.Window.list_toplevels() for child in window.get_children()):
                    rejected.append(True)
                    return stop()
                return True

            def click_widget(widget, x=None, y=None, double=False):
                window = widget.get_toplevel()
                _, left, top = window.get_window().get_origin()
                ox, oy = widget.translate_coordinates(window, 0, 0)
                scale = window.get_scale_factor()
                px = (left + ox + (widget.get_allocated_width() // 2 if x is None else x)) * scale
                py = (top + oy + (widget.get_allocated_height() // 2 if y is None else y)) * scale
                args = ['--repeat', '2', '--delay', '65'] if double else []
                subprocess.run(['xdotool', 'mousemove', str(px), str(py), 'click', *args, '1'], check=True)

            def check_caption(window):
                bar = window.get_titlebar()
                assert bar and bar.get_allocated_height() == 32
                lights, title = bar.get_children()
                assert title.get_text() == window.get_title()
                assert title.translate_coordinates(bar, 0, 0)[0] == 84
                buttons = lights.get_children()
                assert [b.get_name() for b in buttons] == ['aide-close', 'aide-minimize', 'aide-zoom']
                for button, x in zip(buttons, (9, 32, 55)):
                    assert button.get_accessible().get_name()
                    assert button.translate_coordinates(bar, 0, 0) == (x, 9)
                    assert (button.get_allocated_width(), button.get_allocated_height()) == (14, 14)
                return buttons

            if mode == 'frame':
                # This test needs a window manager, unlike the TLS fixtures.
                desktop.preferences_path = lambda: Path(tmp) / 'private' / 'ui.json'
                steps = []

                def exercise_frame():
                    window = next((w for w in Gtk.Window.list_toplevels()
                                   if isinstance(w.get_child(), Gtk.Notebook)), None)
                    if not window or window.get_title() != 'Workspace':
                        return True
                    phase = len(steps)
                    state = window.get_window().get_state()
                    full = bool(state & Gdk.WindowState.FULLSCREEN)
                    hidden = bool(state & Gdk.WindowState.ICONIFIED)
                    bar = window.get_titlebar()
                    page = window.get_child().get_nth_page(0)
                    style = window.get_style_context()
                    if phase == 0 and window.is_active():
                        check_caption(window)
                        assert not style.has_class('dark')
                        page.run_javascript("document.documentElement.dataset.theme='dark'", None, None, None)
                    elif phase == 1 and style.has_class('dark'):
                        page.run_javascript("document.documentElement.dataset.theme='light'", None, None, None)
                    elif phase == 2 and not style.has_class('dark'):
                        click_widget(check_caption(window)[2])
                    elif phase == 3 and full and not bar.get_mapped():
                        subprocess.run(['xdotool', 'key', 'Escape'], check=True)
                    elif phase == 4 and not full and bar.get_mapped():
                        click_widget(bar, x=208+phase*42, double=True)
                    elif phase == 5 and window.is_maximized():
                        click_widget(bar, x=208+phase*42, double=True)
                    elif phase == 6 and not window.is_maximized():
                        click_widget(check_caption(window)[1])
                    elif phase == 7 and hidden:
                        assert style.has_class('inactive')
                        window.deiconify()
                        window.present()
                    elif phase == 8 and not hidden and window.is_active():
                        assert not style.has_class('inactive')
                        # Standalone pages share the frame but do not own UI persistence.
                        page.load_uri(f'https://localhost:{server.server_port}/starmap.html?channel=test')
                    elif phase == 9 and '/starmap.html?' in page.get_uri() and not page.is_loading():
                        page.run_javascript("document.documentElement.dataset.theme='dark'", None, None, None)
                    elif phase == 10 and style.has_class('dark'):
                        subprocess.run(['xdotool', 'key', 'F11'], check=True)
                    elif phase == 11 and full:
                        subprocess.run(['xdotool', 'key', 'F11'], check=True)
                    elif phase == 12 and not full and bar.get_mapped():
                        click_widget(check_caption(window)[0])
                    else:
                        return True
                    steps.append(phase)
                    return phase != 12

                # Keep successive double-click gestures outside the GTK multi-click interval.
                GLib.timeout_add(720, exercise_frame)
                GLib.timeout_add_seconds(22, stop)
                assert desktop.main() == 0
                assert steps == list(range(13)) and not any(
                    w.get_visible() for w in Gtk.Window.list_toplevels()), steps
                print('PASS GTK title, geometry, live theme, focus, full screen, Escape, F11, maximize, restore, minimize, close')
                return

            if mode == 'tabs':
                desktop.preferences_path = lambda: Path(tmp) / 'private' / 'ui.json'
                steps = []

                def exercise():
                    window = next((w for w in Gtk.Window.list_toplevels()
                                   if isinstance(w.get_child(), Gtk.Notebook)), None)
                    if not window:
                        return True
                    book = window.get_child()
                    active = book.get_nth_page(book.get_current_page())
                    if not active or active.is_loading():
                        return True
                    phase = len(steps)

                    def press(key):
                        subprocess.run(['xdotool', 'key', '--clearmodifiers', key], check=True)

                    if phase == 0 and window.get_title() == 'Workspace':
                        assert not book.get_show_tabs()
                        assert active.get_allocated_height() == book.get_allocated_height()
                        assert active.get_allocated_width() == book.get_allocated_width()
                        check_caption(window)
                        click_widget(active, 120, 120)
                    elif phase == 1 and window.get_title() == 'Project' and book.get_show_tabs() and book.get_style_context().has_class('dark'):
                        assert book.get_n_pages() == 2
                        assert active.get_context() == book.get_nth_page(0).get_context()
                        assert active.get_user_content_manager() == book.get_nth_page(0).get_user_content_manager()
                        assert 32 <= book.get_allocated_height()-active.get_allocated_height() <= 40
                        press('ctrl+equal')
                    elif phase == 2 and active.get_zoom_level() == 1.1:
                        press('ctrl+Tab')
                    elif (phase == 3 and window.get_title() == 'Workspace'
                          and not book.get_style_context().has_class('dark')):
                        assert active.get_zoom_level() == 1
                        click_widget(check_caption(window)[0])
                    elif phase in (4, 6):
                        dialog = next((w for w in Gtk.Window.list_toplevels()
                                       if isinstance(w, Gtk.MessageDialog) and w.get_visible()), None)
                        if not dialog:
                            return True
                        assert book.get_n_pages() == 2
                        assert window.get_title() == ('Project' if phase == 4 else 'Draft')
                        dialog.response(Gtk.ResponseType.OK)
                        if phase == 4:
                            active.run_javascript("window.unsaved=false;const draft=document.createElement('textarea');"
                                                  "draft.id='prompt';draft.value='draft';document.body.append(draft);"
                                                  "document.title='Draft'", None, None, None)
                        else:
                            active.run_javascript("document.querySelector('#prompt').value='';document.title='Clean'",
                                                  None, None, None)
                    elif phase == 5 and window.get_title() == 'Draft':
                        press('ctrl+r')
                    elif phase == 7 and window.get_title() == 'Clean':
                        press('ctrl+w')
                    elif (phase == 8 and book.get_n_pages() == 1 and not book.get_show_tabs()
                          and active.get_allocated_height() == book.get_allocated_height()):
                        assert window.get_title() == 'Workspace'
                        press('ctrl+t')
                    elif phase == 9 and book.get_n_pages() == 2 and active.get_title() == 'Workspace':
                        window.close()
                        steps.append(phase)
                        return False
                    else:
                        return True
                    steps.append(phase)
                    return True

                GLib.timeout_add(175, exercise)
                GLib.timeout_add_seconds(15, stop)
                assert desktop.main() == 0
                assert steps == list(range(10)) and not any(
                    w.get_visible() for w in Gtk.Window.list_toplevels()), steps
                print('PASS GTK/WebKitGTK viewport, popup, theme, zoom, switching and draft-safe close')
                return

            if mode == 'notifications':
                prefs = Path(tmp) / 'private' / 'ui.json'
                desktop.preferences_path = lambda: prefs
                grant = prefs.with_name('notification-origin')
                origin = desktop.session_info()['origin']

                def respond_to_dialog():
                    for window in Gtk.Window.list_toplevels():
                        if isinstance(window, Gtk.MessageDialog) and window.get_visible():
                            consent_calls.append(current_phase[0])
                            window.response(Gtk.ResponseType.ACCEPT if current_phase[0] == 'allow'
                                            else Gtk.ResponseType.CANCEL)
                    return True

                bus = Gio.bus_get_sync(Gio.BusType.SESSION, None)
                xml = '''<node><interface name="org.freedesktop.Notifications">
                  <method name="Notify"><arg type="s"/><arg type="u"/><arg type="s"/>
                  <arg type="s"/><arg type="s"/><arg type="as"/><arg type="a{sv}"/>
                  <arg type="i"/><arg type="u" direction="out"/></method></interface></node>'''
                iface = Gio.DBusNodeInfo.new_for_xml(xml)

                def record(_connection, _sender, _path, _iface, _method, params, invocation):
                    notices.append(params.unpack())
                    invocation.return_value(GLib.Variant('(u)', (len(notices),)))

                object_id = bus.register_object('/org/freedesktop/Notifications',
                                                iface.interfaces[0], record, None, None)
                result = bus.call_sync('org.freedesktop.DBus', '/org/freedesktop/DBus',
                                       'org.freedesktop.DBus', 'RequestName',
                                       GLib.Variant('(su)', ('org.freedesktop.Notifications', 4)),
                                       GLib.VariantType.new('(u)'), Gio.DBusCallFlags.NONE, 2000, None)
                assert result.unpack() == (1,), result

                checked_new_tab = []

                def await_notice():
                    expected = {'deny': (1, 0), 'allow': (2, 1), 'restore': (3, 2),
                                'wrong-origin': (4, 2)}[current_phase[0]]
                    if (len(permissions), len(notices)) != expected:
                        return True
                    for window in Gtk.Window.list_toplevels():
                        if not isinstance(window.get_child(), Gtk.Notebook):
                            continue
                        if current_phase[0] == 'allow':
                            book = window.get_child()
                            if not checked_new_tab:
                                subprocess.run(['xdotool', 'key', '--clearmodifiers', 'ctrl+t'], check=True)
                                checked_new_tab.append('opening')
                                return True
                            if book.get_n_pages() != 2:
                                return True
                            if window.get_title() != 'Grant retained':
                                page = book.get_nth_page(book.get_current_page())
                                page.run_javascript("if(window.aideLinuxNotifications?.granted)document.title='Grant retained'",
                                                    None, None, None)
                                return True
                            checked_new_tab.append('granted')
                        window.destroy()
                        return False
                    return True

                def click_fixture():
                    for window in Gtk.Window.list_toplevels():
                        child = window.get_child()
                        if isinstance(child, Gtk.Notebook):
                            child = child.get_nth_page(child.get_current_page())
                        if child and hasattr(child, 'is_loading') and not child.is_loading() and child.get_uri():
                            click_widget(child, 80, 80)
                            return False
                    return True

                for phase in ('deny', 'allow', 'restore', 'wrong-origin'):
                    current_phase[0] = phase
                    if phase == 'wrong-origin':
                        grant.write_text('https://localhost:1\n', encoding='ascii')
                    dialog_tick = GLib.timeout_add(100, respond_to_dialog)
                    click = GLib.timeout_add(500, click_fixture)
                    tick = GLib.timeout_add(100, await_notice)
                    stop_task = GLib.timeout_add_seconds(8, stop)
                    assert desktop.main() == 0
                    for source in (dialog_tick, click, tick, stop_task):
                        if GLib.MainContext.default().find_source_by_id(source):
                            GLib.source_remove(source)
                    for window in Gtk.Window.list_toplevels():
                        if window.get_title() == 'Aide · AI Workspace':
                            window.destroy()
                    if phase == 'deny':
                        assert not grant.exists()
                    if phase == 'allow':
                        assert desktop.notification_granted(grant, origin), (permissions, consent_calls, notices)
                assert checked_new_tab == ['opening', 'granted'], checked_new_tab
                assert permissions == ['denied', 'granted', 'granted', 'denied'], permissions
                assert consent_calls == ['deny', 'allow', 'wrong-origin'], consent_calls
                assert len(notices) == 2, notices
                for app, replaced, icon, title, body, actions, hints, timeout in notices:
                    assert (app, replaced, icon, title, body, actions, hints, timeout) == (
                        'Aide', 0, '', 'Aide', '&lt;unsafe&gt;&amp; preview', [], {'transient': True}, 5000)
                bus.unregister_object(object_id)
                print('PASS GTK/WebKitGTK notification consent, persistence and D-Bus delivery')
                return

            if mode == 'settings':
                prefs = Path(tmp) / 'private' / 'ui.json'
                download = Path(tmp) / 'test-export.json'
                desktop.preferences_path = lambda: prefs

                def select(_, __, name):
                    selected_names.append(name)
                    return str(download) if current_phase[0] == 'write' else None

                desktop.choose_download = select
                def await_done():
                    if current_phase[0] == 'write':
                        if (not prefs.exists() or not download.exists() or
                                download.read_bytes() != b'{"export":"http"}'):
                            return True
                    elif not (seen and 'fixture-blob.json' in selected_names):
                        return True
                    for window in Gtk.Window.list_toplevels():
                        if window.get_title() == 'Aide · AI Workspace':
                            window.destroy()
                            return False
                    return True

                for phase in ('write', 'restore'):
                    current_phase[0] = phase
                    tick = GLib.timeout_add(100, await_done)
                    stop_task = GLib.timeout_add_seconds(12, stop)
                    assert desktop.main() == 0
                    if GLib.MainContext.default().find_source_by_id(tick):
                        GLib.source_remove(tick)
                    if GLib.MainContext.default().find_source_by_id(stop_task):
                        GLib.source_remove(stop_task)
                    for window in Gtk.Window.list_toplevels():
                        if window.get_title() == 'Aide · AI Workspace':
                            window.destroy()
                assert json.loads(prefs.read_text()) == {'theme':'dark','language':'en',
                    'palette':'modern','background':'studio','backgroundStrength':22,'chatSurfaceTransparency':0,
                    'keybindings':{'settings':'Ctrl+Comma'},'fileLineNumbers':False}
                assert download.read_bytes() == b'{"export":"http"}'
                assert seen == ['prefs-confirmed']
                assert selected_names == ['fixture.json', 'fixture-blob.json'], selected_names
                assert not (Path(tmp) / 'fixture-blob.json').exists()
                print('PASS GTK/WebKitGTK settings reopen, HTTP download save and Blob download cancel')
                return

            if mode == 'mismatch':
                GLib.timeout_add(100, finish_on_error)
            GLib.timeout_add_seconds(15, stop)
            result = desktop.main()
            server.shutdown()
            actual = (result, observed_request.is_set(), observed_ready.is_set(), bool(rejected))
            expected = (0, True, True, False) if mode == 'valid' else (1, False, False, True)
            assert actual == expected, actual
    print(f'PASS GTK/WebKitGTK native HTTPS smoke: {mode}')


if __name__ == '__main__':
    main()
