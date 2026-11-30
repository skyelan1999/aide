#!/usr/bin/env python3
"""Native GTK/WebKitGTK window for a verified local Aide installation."""

import hashlib
import importlib.util
import json
import os
from pathlib import Path
import re
import ssl
import subprocess
import sys
import tempfile
import threading
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parent.parent


def local_uri(uri, origin):
    try:
        url, expected = urlsplit(uri), urlsplit(origin)
        return (url.scheme == 'https' and url.netloc == expected.netloc
                and url.hostname == 'localhost' and url.username is None)
    except ValueError:
        return False


def external_uri(uri, token):
    try:
        target = urlsplit(uri)
        return (target.scheme in ('http', 'https') and bool(target.hostname)
                and target.username is None and len(uri) <= 4096 and token not in uri)
    except ValueError:
        return False


UI_FIELDS = {
    'theme': ('light', 'dark', 'system'),
    'palette': ('comfort', 'green', 'professional', 'modern'),
    'language': ('zh-CN', 'en', 'system'),
    # Uploaded background files are ephemeral: do not persist their selection.
    'background': ('off', 'studio', 'modern', 'eye-comfort'),
}
UI_FLAGS = ('eyeRestReminder', 'fileLineNumbers', 'fileSyntaxHighlight', 'fileMarkdownPreview',
            'fileMarkdownOutline', 'fileMarkdownMedia', 'fileCsvPreview')
KEYBINDINGS = ('send', 'search', 'newSession', 'settings', 'focusPrompt',
               'files', 'plugins', 'trajectory', 'terminal', 'stop')
KEY_SHAPE = (r'^(?:(?:Mod|Ctrl|Meta|Alt|Shift)\+){0,5}'
             r'(?:[A-Z0-9]|Enter|Space|Comma|Period|Slash|Backslash|Semicolon|Quote|Minus|Equal|'
             r'BracketLeft|BracketRight|ArrowUp|ArrowDown|ArrowLeft|ArrowRight|Home|End|PageUp|'
             r'PageDown|F(?:[1-9]|1[0-2]))$')
PREF_WORLD = 'aide-linux-ui-preferences'


def clean_preferences(raw):
    if not isinstance(raw, dict):
        return {}
    result = {key: raw[key] for key, choices in UI_FIELDS.items()
              if raw.get(key) in choices}
    result.update({k: raw[k] for k in UI_FLAGS if type(raw.get(k)) is bool})
    bindings = raw.get('keybindings')
    if isinstance(bindings, dict):
        result['keybindings'] = {k: v for k, v in bindings.items() if k in KEYBINDINGS
                                 and isinstance(v, str) and (v == '' or re.fullmatch(KEY_SHAPE, v))}
    strength = raw.get('backgroundStrength')
    if type(strength) in (int, float) and 10 <= strength <= 50:
        result['backgroundStrength'] = round(strength)
    return result


def preferences_path():
    state = Path(os.environ.get('XDG_STATE_HOME', ''))
    if not state.is_absolute():
        state = Path.home() / '.local' / 'state'
    install = hashlib.sha256(os.fsencode(ROOT)).hexdigest()
    return state / 'aide' / 'desktop' / install / 'ui.json'


def read_preferences(path):
    try:
        with path.open('rb') as source:
            return clean_preferences(json.loads(source.read(2048)))
    except (OSError, ValueError):
        return {}


def save_preferences(path, value):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    tmp = None
    try:
        with tempfile.NamedTemporaryFile(mode='w', dir=path.parent, delete=False) as f:
            tmp = Path(f.name)
            json.dump(clean_preferences(value), f, ensure_ascii=True, allow_nan=False)
        tmp.replace(path)
    finally:
        if tmp:
            tmp.unlink(missing_ok=True)


def preference_script(origin, saved):
    # The isolated world shares the origin's Web Storage but not its JS globals.
    # Only enumerated UI values are sent; no cookies, tokens or other storage.
    return """(() => {
      if (location.origin !== %s || location.pathname !== '/' || window !== top) return;
      const key = 'aide.ui';
      const saved = %s;
      const fields = %s;
      const flags = %s;
      const keys = %s;
      const shape = new RegExp(%s);
      try {
        if (Object.keys(saved).length && !localStorage.getItem(key))
          localStorage.setItem(key, JSON.stringify({...saved, version:1, paletteVersion:3}));
      } catch (_) { return; }
      let last = '';
      function collect() {
        try {
          const ui = JSON.parse(localStorage.getItem(key) || '{}');
          const value = {};
          for (const [name, allowed] of Object.entries(fields))
            if (allowed.includes(ui[name])) value[name] = ui[name];
          for (const name of flags)
            if (typeof ui[name] === 'boolean') value[name] = ui[name];
          if (ui.keybindings && typeof ui.keybindings === 'object' && !Array.isArray(ui.keybindings)) {
            value.keybindings = {};
            for (const name of keys) {
              const binding = ui.keybindings[name];
              if (typeof binding === 'string' && (binding === '' || shape.test(binding)))
                value.keybindings[name] = binding;
            }
          }
          if (typeof ui.backgroundStrength === 'number'
              && ui.backgroundStrength >= 10 && ui.backgroundStrength <= 50)
            value.backgroundStrength = Math.round(ui.backgroundStrength);
          const next = JSON.stringify(value);
          if (next !== last) {
            window.webkit.messageHandlers.aideSaveLinuxUI.postMessage(next);
            last = next;
          }
        } catch (_) {}
      }
      addEventListener('aide:linux-ui-changed', collect);
    })();""" % (json.dumps(origin), json.dumps(saved), json.dumps(UI_FIELDS),
                   json.dumps(UI_FLAGS), json.dumps(KEYBINDINGS), json.dumps(KEY_SHAPE))


def downloadable_uri(uri, origin):
    if not isinstance(uri, str):
        return False
    if uri.startswith('blob:'):
        return local_uri(uri[5:], origin)
    return local_uri(uri, origin)


def download_name(name):
    leaf = re.split(r'[/\\]', name or '')[-1]
    leaf = re.sub(r'[\x00-\x1f\x7f]', '', leaf).strip()
    return leaf[:180] if leaf not in ('', '.', '..') else 'aide-download'


def choose_download(Gtk, window, suggested):
    dialog = Gtk.FileChooserNative.new('Save Aide download / 保存 Aide 下载', window,
                                       Gtk.FileChooserAction.SAVE, 'Save / 保存', 'Cancel / 取消')
    dialog.set_local_only(True)
    dialog.set_current_name(download_name(suggested))
    try:
        return dialog.get_filename() if dialog.run() == Gtk.ResponseType.ACCEPT else None
    finally:
        dialog.destroy()


def matching_certificate(pem, expected):
    try:
        return hashlib.sha256(ssl.PEM_cert_to_DER_cert(pem)).hexdigest() == expected
    except (TypeError, ValueError, AttributeError):
        return False


def session_info():
    spec = importlib.util.spec_from_file_location('aide_desktop_session', ROOT / 'scripts/desktop-session.py')
    helper = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(helper)
    data = helper.session(ROOT, start=True)
    if (not re.fullmatch(r'https://localhost:[1-9][0-9]{0,4}', data['origin'])
            or not re.fullmatch(r'[A-Za-z0-9_.-]{16,512}', data['token'])
            or not re.fullmatch(r'[a-f0-9]{64}', data['certificateSHA256'])):
        raise ValueError('Invalid local desktop session')
    return data


def main():
    if sys.argv[1:] in (['--help'], ['-h']):
        print('Usage: bash desktop.sh (native Linux window); bash start.sh (browser)')
        return 0
    if sys.argv[1:]:
        print('Unsupported argument; use --help.', file=sys.stderr)
        return 2
    try:
        import gi
        gi.require_version('Gtk', '3.0')
        gi.require_version('WebKit2', '4.1')
        from gi.repository import Gio, GLib, Gtk, WebKit2
    except (ImportError, ValueError):
        print('Aide requires PyGObject, GTK 3 and WebKitGTK 4.1. Use bash start.sh for the browser.', file=sys.stderr)
        return 2
    if not Gtk.init_check()[0]:
        print('A graphical Linux session is required; use bash start.sh for the browser.', file=sys.stderr)
        return 2

    window = Gtk.Window(title='Aide · AI Workspace')
    window.set_default_size(1300, 850)
    status = Gtk.Label(label='Starting Aide…')
    status.set_line_wrap(True)
    window.add(status)
    window.show_all()
    closed = False
    failed = False

    def on_destroy(*_):
        nonlocal closed
        closed = True
        Gtk.main_quit()

    window.connect('destroy', on_destroy)

    def show_failure(message):
        nonlocal failed
        if closed or failed:
            return False
        failed = True
        for child in window.get_children():
            window.remove(child)
        status.set_text(message)
        window.add(status)
        window.show_all()
        return False

    def display(data):
        if closed:
            return False
        origin = data['origin']
        entry = origin + '/#token=' + data['token']
        context = WebKit2.WebContext.new_ephemeral()
        view = WebKit2.WebView.new_with_context(context)
        pref_path = preferences_path()
        persisted = read_preferences(pref_path)
        manager = view.get_user_content_manager()
        if manager.register_script_message_handler_in_world('aideSaveLinuxUI', PREF_WORLD):
            def store_ui(_, message):
                nonlocal persisted
                if closed or not local_uri(view.get_uri() or '', origin):
                    return
                try:
                    raw = message.get_js_value().to_string()
                    if len(raw) > 1024:
                        return
                    value = clean_preferences(json.loads(raw))
                    if value != persisted:
                        save_preferences(pref_path, value)
                        persisted = value
                except (OSError, ValueError):
                    pass
            manager.connect('script-message-received::aideSaveLinuxUI', store_ui)
            manager.add_script(WebKit2.UserScript.new_for_world(
                preference_script(origin, persisted), WebKit2.UserContentInjectedFrames.TOP_FRAME,
                WebKit2.UserScriptInjectionTime.START, PREF_WORLD, None, None))

        selecting_download = False

        def started(_, download):
            owner = download.get_web_view()
            if (owner != view or not downloadable_uri(download.get_request().get_uri(), origin)):
                download.cancel()
                return

            def destination(item, name):
                nonlocal selecting_download
                response = item.get_response()
                if (closed or selecting_download or
                        (response and not downloadable_uri(response.get_uri(), origin))):
                    item.cancel()
                    return True
                selecting_download = True
                try:
                    selected = choose_download(Gtk, window, name)
                    if selected and not closed:
                        item.set_allow_overwrite(False)
                        item.set_destination(Gio.File.new_for_path(selected).get_uri())
                    else:
                        item.cancel()
                except (OSError, TypeError, ValueError, GLib.Error):
                    item.cancel()
                finally:
                    selecting_download = False
                return True

            def download_error(_, error):
                if not closed and not error.matches(WebKit2.download_error_quark(), WebKit2.DownloadError.CANCELLED_BY_USER):
                    dialog = Gtk.MessageDialog(transient_for=window, modal=True,
                                               message_type=Gtk.MessageType.WARNING,
                                               buttons=Gtk.ButtonsType.CLOSE,
                                               text='Download not saved / 下载未保存')
                    dialog.format_secondary_text('Check the folder or choose an unused filename. / 请检查保存目录，或选择一个未被占用的文件名。')
                    dialog.connect('response', lambda widget, *_: widget.destroy())
                    dialog.show()
            download.connect('decide-destination', destination)
            download.connect('failed', download_error)

        context.connect('download-started', started)
        # Keep strict certificate validation; trust only the session's checked
        # loopback leaf and only in this ephemeral WebKit context.
        accepted = False

        def retry(uri):
            if not closed:
                view.load_uri(uri)
            return False

        def tls_error(_, uri, cert, flags):
            nonlocal accepted
            if (not accepted and local_uri(uri, origin)
                    and flags == Gio.TlsCertificateFlags.UNKNOWN_CA
                    and matching_certificate(cert.get_property('certificate-pem'), data['certificateSHA256'])):
                accepted = True
                context.allow_tls_certificate_for_host(cert, 'localhost')
                GLib.idle_add(retry, uri)
            else:
                GLib.idle_add(show_failure, 'Local HTTPS identity verification failed. No connection was opened.')
            return True

        def decide(_, decision, kind):
            if kind == WebKit2.PolicyDecisionType.RESPONSE:
                uri = decision.get_response().get_uri()
                if not decision.is_mime_type_supported() and downloadable_uri(uri, origin):
                    decision.download()
                    return True
                return False
            if kind not in (WebKit2.PolicyDecisionType.NAVIGATION_ACTION,
                            WebKit2.PolicyDecisionType.NEW_WINDOW_ACTION):
                return False
            action = decision.get_navigation_action()
            uri = action.get_request().get_uri()
            if kind == WebKit2.PolicyDecisionType.NAVIGATION_ACTION and downloadable_uri(uri, origin):
                return False
            decision.ignore()
            if action.get_navigation_type() == WebKit2.NavigationType.LINK_CLICKED and action.is_user_gesture():
                if local_uri(uri, origin):
                    GLib.idle_add(retry, uri)
                elif external_uri(uri, data['token']):
                    try:
                        subprocess.Popen(['xdg-open', uri], stdin=subprocess.DEVNULL,
                                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                    except OSError:
                        status.set_text('Could not open the system browser. Check xdg-open.')
            return True

        def load_error(_, event, uri, error):
            # Policy interruptions and superseded loads do not kill the host.
            if (error.matches(WebKit2.network_error_quark(), WebKit2.NetworkError.CANCELLED)
                    or error.matches(WebKit2.policy_error_quark(), WebKit2.PolicyError.FRAME_LOAD_INTERRUPTED_BY_POLICY_CHANGE)):
                return True
            if local_uri(uri, origin):
                GLib.idle_add(show_failure, 'Could not load the local Aide workspace. Check the local service, then reopen Aide.')
            return True

        view.connect('load-failed-with-tls-errors', tls_error)
        view.connect('load-failed', load_error)
        view.connect('decide-policy', decide)
        window.remove(status)
        window.add(view)
        window.show_all()
        view.load_uri(entry)
        return False

    def start():
        try:
            data = session_info()
        except Exception:
            if not closed:
                GLib.idle_add(show_failure, 'Could not start or verify Aide. Check Docker and the local desktop startup log, then retry.')
        else:
            if not closed:
                GLib.idle_add(display, data)

    # Allow shutdown before startup completes without terminating Docker.
    threading.Thread(target=start, daemon=True).start()
    Gtk.main()
    closed = True
    return int(failed)


if __name__ == '__main__':
    raise SystemExit(main())
