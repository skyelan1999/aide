#!/usr/bin/env python3
"""Native GTK/WebKitGTK window for a verified local Aide installation."""

import base64
import ctypes as C
from contextlib import ExitStack
from datetime import datetime, timezone
import hashlib
from html import escape
import importlib.util
import json
import os
from pathlib import Path
import re
import secrets
import select
import signal
import ssl
import subprocess
import sys
import tempfile
import threading
from time import monotonic
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parent.parent
UPDATE_SIGNAL = signal.SIGUSR1 if sys.platform.startswith('linux') else None


def installation_desktop(proc):
    args = (proc / 'cmdline').read_bytes().split(b'\0')
    if (len(args) < 3 or any(args[2:]) or
            not re.fullmatch(r'python(?:[0-9.]+)?', Path(os.fsdecode(args[0])).name)):
        return False
    script = Path(os.fsdecode(args[1]))
    if script.name != 'linux-desktop.py':
        return False
    if not script.is_absolute():
        script = (proc / 'cwd').readlink() / script
    return script.resolve() == ROOT / 'scripts/linux-desktop.py'


def prepare_update(proc_root=Path('/proc'), timeout=90):
    """Scope to this checkout and use kernel process handles, never a raw PID."""
    with ExitStack() as handles:
        desktops = []
        for proc in proc_root.iterdir():
            if not proc.name.isdecimal():
                continue
            try:
                if proc.stat().st_uid != os.getuid() or not installation_desktop(proc):
                    continue
                if not hasattr(os, 'pidfd_open') or not hasattr(signal, 'pidfd_send_signal'):
                    raise ValueError('请先正常退出旧版 Linux Aide，再重试；新版未激活。')
                fd = os.pidfd_open(int(proc.name))
                handles.callback(os.close, fd)
                poll = select.poll()
                poll.register(fd, select.POLLIN)
                if poll.poll(0) or not installation_desktop(proc):
                    continue
                status = (proc / 'status').read_text()
                caught = re.search(r'^SigCgt:\s*([0-9a-fA-F]+)$', status, re.M)
                if not caught or not int(caught[1], 16) & (1 << (UPDATE_SIGNAL - 1)):
                    raise ValueError('旧版 Linux Aide 不支持自动退出。请先正常关闭窗口，再重试；新版未激活。')
                desktops.append((fd, poll))
            except (FileNotFoundError, ProcessLookupError):
                continue
        if not desktops:
            return
        print('正在等待旧版 Linux Aide 正常退出；如有保存提示，请在 Aide 窗口处理。', flush=True)
        deadline = monotonic() + timeout
        for fd, _ in desktops:
            try:
                signal.pidfd_send_signal(fd, UPDATE_SIGNAL)
            except ProcessLookupError:
                continue
        for _, poll in desktops:
            if not poll.poll(max(0, int((deadline - monotonic()) * 1000))):
                raise ValueError('旧版 Linux Aide 未确认退出；新版未激活。')
        for proc in proc_root.iterdir():
            if not proc.name.isdecimal():
                continue
            try:
                if proc.stat().st_uid == os.getuid() and installation_desktop(proc):
                    raise ValueError('检测到新的 Aide 窗口，请先正常退出，再重试构建。')
            except (FileNotFoundError, ProcessLookupError):
                continue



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
    'background': ('off', 'studio', 'starlink', 'eye-comfort'),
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
    transparency = raw.get('chatSurfaceTransparency')
    if type(transparency) in (int, float) and 0 <= transparency <= 85:
        result['chatSurfaceTransparency'] = round(transparency)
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
    write_private_state(path, json.dumps(clean_preferences(value), ensure_ascii=True, allow_nan=False))


def write_private_state(path, value):
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    tmp = None
    try:
        with tempfile.NamedTemporaryFile(mode='w', dir=path.parent, delete=False) as f:
            tmp = Path(f.name)
            f.write(value)
        tmp.replace(path)
    finally:
        if tmp:
            tmp.unlink(missing_ok=True)


def notification_granted(path, origin):
    try:
        with path.open('r', encoding='ascii') as source:
            return source.read(256) == origin + '\n'
    except (OSError, ValueError):
        return False


def ask_notifications(Gtk, window, callback):
    dialog = Gtk.MessageDialog(transient_for=window, modal=True, destroy_with_parent=True,
                               message_type=Gtk.MessageType.QUESTION,
                               buttons=Gtk.ButtonsType.NONE,
                               text='Allow desktop notifications? / 允许桌面通知？')
    dialog.format_secondary_text('Aide notifications may display conversation names on this desktop. / Aide 通知可能在桌面显示会话名称。')
    dialog.add_button('Not now / 暂不', Gtk.ResponseType.CANCEL)
    dialog.add_button('Allow / 允许', Gtk.ResponseType.ACCEPT)
    dialog.set_default_response(Gtk.ResponseType.CANCEL)

    def response(widget, result):
        widget.destroy()
        callback(result == Gtk.ResponseType.ACCEPT)

    dialog.connect('response', response)
    dialog.show()


def show_system_notification(Gio, GLib, body):
    # No shell, icons, actions or markup from the page. The desktop owns
    # placement, sounds, DND and retention.
    body = escape(body[:320], quote=False)
    fields = GLib.Variant('(susssasa{sv}i)', ('Aide', 0, '', 'Aide', body,
                         [], {'transient': GLib.Variant('b', True)}, 5000))

    def sent(bus, result):
        try:
            bus.call_finish(result)
        except GLib.Error:
            pass  # No notification service (e.g. headless session).

    def connected(_, result):
        try:
            bus = Gio.bus_get_finish(result)
            bus.call('org.freedesktop.Notifications', '/org/freedesktop/Notifications',
                     'org.freedesktop.Notifications', 'Notify', fields,
                     GLib.VariantType.new('(u)'), Gio.DBusCallFlags.NONE, 2000, None, sent)
        except GLib.Error:
            pass

    Gio.bus_get(Gio.BusType.SESSION, None, connected)


def configure_notifications(Gio, GLib, Gtk, JavaScriptCore, WebKit2, window, manager, active_view, origin, path, is_closed):
    register = getattr(manager, 'register_script_message_handler_with_reply', None)
    if register is None or not register('aideLinuxNotify', None):
        return
    allowed = notification_granted(path, origin)
    nonce = secrets.token_hex(24)
    pending = False
    recent = []

    def dispatch(_, value, reply):
        nonlocal pending
        view = active_view()
        uri = view and view.get_uri() or ''
        js_context = value.get_context()

        def result(ok):
            reply.return_value(JavaScriptCore.Value.new_boolean(js_context, ok))

        if is_closed() or not local_uri(uri, origin) or urlsplit(uri).path != '/' or not value.is_string():
            result(False)
            return True
        try:
            raw = value.to_string()
            data = json.loads(raw) if len(raw) <= 3072 else None
        except ValueError:
            data = None
        if not isinstance(data, dict) or data.get('nonce') != nonce:
            result(False)
            return True
        if data.get('action') == 'status':
            result(allowed)
            return True
        if data.get('action') == 'request':
            if allowed or pending:
                result(allowed)
                return True
            pending = True

            def finish(confirmed):
                nonlocal allowed, pending
                pending = False
                if not confirmed or is_closed() or view != active_view() or uri != view.get_uri():
                    result(False)
                    return
                allowed = True
                try:
                    write_private_state(path, origin + '\n')
                except OSError:
                    pass  # Keep permission for this window, not the next launch.
                result(True)

            ask_notifications(Gtk, window, finish)
            return True
        body = data.get('body')
        if allowed and data.get('action') == 'show' and isinstance(body, str) and body.strip():
            now = monotonic()
            recent[:] = [previous for previous in recent if now - previous < 10]
            if len(recent) < 5:
                recent.append(now)
                # GLib strings cannot contain NUL or surrogate characters.
                clean = body[:320].replace('\x00', '').encode('utf-8', 'replace').decode('utf-8')
                show_system_notification(Gio, GLib, clean)
                result(True)
                return True
        result(False)
        return True

    manager.connect('script-message-with-reply-received::aideLinuxNotify', dispatch)
    script = """
      (() => {
        if (location.origin !== %s || location.pathname !== '/') return;
        const channel = window.webkit.messageHandlers.aideLinuxNotify;
        const nonce = %s;
        let allowed = %s;
        const send = data => document.hidden && data.action === 'request' ? Promise.resolve(false) :
          channel.postMessage(JSON.stringify({nonce, ...data}));
        // Tabs share the native grant, but each document has its own JS globals.
        const refresh = () => {
          if (!allowed && !document.hidden) send({action:'status'}).then(ok => {
            if (ok === true) allowed = true;
          }).catch(() => {});
        };
        window.addEventListener('pageshow', refresh);
        document.addEventListener('visibilitychange', refresh);
        Object.defineProperty(window, 'aideLinuxNotifications', {value: Object.freeze({
          get granted() { return allowed; },
          async request() { return allowed || (allowed = (await send({action:'request'})) === true); },
          show(body) { return allowed ? send({action:'show',body:String(body).slice(0,320)}) : Promise.resolve(false); }
        })});
      })();
    """ % (json.dumps(origin), json.dumps(nonce), json.dumps(allowed))
    manager.add_script(WebKit2.UserScript.new(
        script, WebKit2.UserContentInjectedFrames.TOP_FRAME, WebKit2.UserScriptInjectionTime.START, None, None))


def preference_script(origin, saved):
    # The isolated world shares the origin's Web Storage but not its JS globals.
    # Only enumerated UI values are sent; no cookies, tokens or other storage.
    return """(() => {
      if (location.origin !== %s || window !== top) return;
      // Secondary pages only report their appearance, never their storage.
      addEventListener('DOMContentLoaded', () => {
        const sendTheme = () => {
          if (!document.hidden && (location.pathname === '/' || document.documentElement.dataset.theme))
            window.webkit.messageHandlers.aideSaveLinuxUI.postMessage(
              document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light');
        };
        new MutationObserver(sendTheme).observe(document.documentElement, {attributes:true, attributeFilter:['data-theme']});
        document.addEventListener('visibilitychange', sendTheme);
        sendTheme();
      }, {once:true});
      if (location.pathname !== '/') return;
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
          if (typeof ui.chatSurfaceTransparency === 'number'
              && ui.chatSurfaceTransparency >= 0 && ui.chatSurfaceTransparency <= 85)
            value.chatSurfaceTransparency = Math.round(ui.chatSurfaceTransparency);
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


# Window-only capture is intentionally unavailable through XWayland. The
# compositor owns global input permissions and foreground window selection.
def local_x11_name(name, env):
    return (env.get('XDG_SESSION_TYPE', '').lower() != 'wayland'
            and not env.get('WAYLAND_DISPLAY')
            and bool(re.fullmatch(r'(?:unix/)?:[0-9]+(?:\.[0-9]+)?', name or '')))


class CaptureGesture:
    """Only two isolated modifier press/release pairs produce a capture."""
    def __init__(self):
        self.reset()

    def reset(self):
        self.ready = False
        self.down = None
        self.first = None

    def update(self, state, now, target):
        if not self.ready or state == 'other' or not target:
            self.down = self.first = None
            self.ready = state == 'clear' and bool(target)
            return False
        if self.down and self.down[1] != target:
            self.reset()
            return False
        if self.first and (now - self.first[0] > .8 or self.first[1] != target):
            self.first = None
        if state == 'modifier':
            if self.down is None:
                self.down = (now, target)
            return False
        if self.down is None:
            return False
        short = now - self.down[0] <= .4
        self.down = None
        if not short:
            self.first = None
            return False
        if self.first:
            self.reset()  # A third tap cannot form an overlapping double tap.
            return True
        self.first = (now, target)
        return False


def capture_key_state(bitmap, codes, button_down=False):
    # A transient bitmask only: never retain, log or expose key identities.
    # Other keys/buttons merely cancel the pending gesture.
    if button_down:
        return 'other'
    bits = int.from_bytes(bitmap, 'little')
    if not bits:
        return 'clear'
    return 'modifier' if bits.bit_count() == 1 and any(bits == 1 << k for k in codes) else 'other'


def bind(lib, name, result, *args):
    fn = getattr(lib, name)
    fn.restype, fn.argtypes = result, args
    return fn


class X11CaptureDisplay:
    def __init__(self, name):
        if not local_x11_name(name, os.environ):
            raise OSError('Native X11 desktop required')
        self.x11 = C.CDLL('libX11.so.6')
        self.composite = C.CDLL('libXcomposite.so.1')
        self.P, self.U, self.I = C.c_void_p, C.c_ulong, C.c_int
        self.x = lambda n, r, *a: bind(self.x11, n, r, *a)
        P, U, I = self.P, self.U, self.I
        self.display = self.x('XOpenDisplay', P, C.c_char_p)(name.encode('ascii'))
        if not self.display:
            raise OSError('Cannot open local X11 display')
        try:
            major, minor = I(), I()
            query = bind(self.composite, 'XCompositeQueryVersion', I, P, C.POINTER(I), C.POINTER(I))
            if not query(self.display, C.byref(major), C.byref(minor)) or (major.value, minor.value) < (0, 2):
                raise OSError('X11 Composite extension unavailable')
            self.root = self.x('XDefaultRootWindow', U, P)(self.display)
            intern = self.x('XInternAtom', U, P, C.c_char_p, I)
            self.atoms = {key: intern(self.display, key.encode('ascii'), 0) for key in
                          ('_NET_ACTIVE_WINDOW', '_NET_WM_PID', '_NET_WM_NAME', 'UTF8_STRING', 'WM_NAME',
                           'WM_CLASS', '_NET_WM_WINDOW_TYPE', '_NET_WM_WINDOW_TYPE_NORMAL',
                           '_NET_WM_WINDOW_TYPE_DIALOG')}
            self.get_property = self.x('XGetWindowProperty', I, P, U, U, C.c_long, C.c_long, I, U,
                                       C.POINTER(U), C.POINTER(I), C.POINTER(U), C.POINTER(U), C.POINTER(P))
            self.free = self.x('XFree', I, P)
            self.keymap = self.x('XQueryKeymap', I, P, P)
            self.pointer = self.x('XQueryPointer', I, P, U, C.POINTER(U), C.POINTER(U),
                                  *([C.POINTER(I)] * 4), C.POINTER(C.c_uint))
            keycode = self.x('XKeysymToKeycode', C.c_ubyte, P, U)
            self.codes = {modifier: [code for symbol in symbols if (code := keycode(self.display, symbol))]
                          for modifier, symbols in {'shift': (0xffe1, 0xffe2), 'control': (0xffe3, 0xffe4)}.items()}
        except BaseException:
            self.close()
            raise

    def close(self):
        if self.display:
            self.x('XCloseDisplay', self.I, self.P)(self.display)
            self.display = None

    def prop(self, window, key, expected_type, expected_format):
        P, U, I = self.P, self.U, self.I
        out, actual, form, count, rest = P(), U(), I(), U(), U()
        try:
            rc = self.get_property(self.display, window, self.atoms[key], 0, 512, 0, expected_type,
                                   C.byref(actual), C.byref(form), C.byref(count), C.byref(rest), C.byref(out))
            if rc or actual.value != expected_type or form.value != expected_format or not out:
                return None
            if form.value == 32 and not rest.value and count.value <= 32:
                return tuple(C.cast(out, C.POINTER(U))[i] for i in range(count.value))
            if form.value == 8 and count.value <= 2048:
                return C.string_at(out, count.value)
            return None
        finally:
            if out:
                self.free(out)

    def active(self):
        value = self.prop(self.root, '_NET_ACTIVE_WINDOW', 33, 32)  # WINDOW
        return value[0] if value and len(value) == 1 and value[0] != self.root else 0

    def key_state(self, modifier):
        P, U, I = self.P, self.U, self.I
        bitmap = C.create_string_buffer(32)
        self.keymap(self.display, bitmap)
        root, child, mask = U(), U(), C.c_uint()
        values = [I() for _ in range(4)]
        self.pointer(self.display, self.root, C.byref(root), C.byref(child),
                     *(C.byref(v) for v in values), C.byref(mask))
        return capture_key_state(bitmap.raw, self.codes[modifier], mask.value & 0x1f00)

    def has_focus(self, target):
        P, U, I = self.P, self.U, self.I
        focus, revert = U(), I()
        self.x('XGetInputFocus', I, P, C.POINTER(U), C.POINTER(I))(
            self.display, C.byref(focus), C.byref(revert))
        tree = self.x('XQueryTree', I, P, U, C.POINTER(U), C.POINTER(U),
                      C.POINTER(P), C.POINTER(C.c_uint))
        for _ in range(16):
            if focus.value == target:
                return True
            if focus.value in (0, 1, self.root):
                break
            root, parent, children, count = U(), U(), P(), C.c_uint()
            ok = tree(self.display, focus, C.byref(root), C.byref(parent), C.byref(children), C.byref(count))
            if children:
                self.free(children)
            if not ok or parent.value == focus.value:
                break
            focus = parent
        return False


def x11_capture_window(display, target, own_pid):
    """Runs in a short-lived process: Xlib's protocol error handler is global."""
    x = display.x
    d, P, U, I = display.display, display.P, display.U, display.I
    if display.active() != target or not display.has_focus(target):
        raise OSError('Foreground window changed')
    pid = display.prop(target, '_NET_WM_PID', 6, 32)  # CARDINAL
    types = display.prop(target, '_NET_WM_WINDOW_TYPE', 4, 32)  # ATOM
    allowed = (display.atoms['_NET_WM_WINDOW_TYPE_NORMAL'], display.atoms['_NET_WM_WINDOW_TYPE_DIALOG'])
    if (not pid or len(pid) != 1 or pid[0] in (0, own_pid)
            or (types is not None and (not types or types[0] not in allowed))):
        raise OSError('No eligible foreground application window')

    def as_text(value):
        return (value or b'').decode('utf-8', errors='replace')[:500]

    title = as_text(display.prop(target, '_NET_WM_NAME', display.atoms['UTF8_STRING'], 8)
                    or display.prop(target, 'WM_NAME', 31, 8))
    names = (display.prop(target, 'WM_CLASS', 31, 8) or b'').split(b'\x00')
    app = as_text((names[1] if len(names) > 1 else b'') or names[0]) or 'App'
    # Obtain the application's off-screen pixmap; never sample the root or
    # the composited desktop. Temporarily request automatic compositing only
    # if the WM did not already redirect this window.
    error_seen = False
    failure = C.CFUNCTYPE(I, P, P)

    @failure
    def trap(*_):
        nonlocal error_seen
        error_seen = True
        return 0

    set_error = x('XSetErrorHandler', P, P)
    sync = x('XSync', I, P, I)
    previous = set_error(C.cast(trap, P))
    free_pixmap = x('XFreePixmap', I, P, U)
    pixmap = 0
    redirect = False
    try:
        name = bind(display.composite, 'XCompositeNameWindowPixmap', U, P, U)
        pixmap = name(d, target)
        sync(d, 0)
        if not pixmap or error_seen:
            pixmap, error_seen = 0, False
            bind(display.composite, 'XCompositeRedirectWindow', None, P, U, I)(d, target, 0)
            sync(d, 0)
            if error_seen:
                raise OSError('Window capture unavailable')
            redirect = True
            pixmap = name(d, target)
            sync(d, 0)
        if not pixmap or error_seen:
            pixmap = 0
            raise OSError('Window capture unavailable')
        class Attributes(C.Structure):
            # Exact XWindowAttributes ABI (Xlib.h), including alignment.
            _fields_ = [(key, I) for key in ('x', 'y', 'width', 'height', 'border_width', 'depth')] + [
                ('visual', P), ('root', U), ('window_class', I), ('bit_gravity', I),
                ('win_gravity', I), ('backing_store', I), ('backing_planes', U),
                ('backing_pixel', U), ('save_under', I), ('colormap', U), ('map_installed', I),
                ('map_state', I), ('all_event_masks', C.c_long), ('your_event_mask', C.c_long),
                ('do_not_propagate_mask', C.c_long), ('override_redirect', I), ('screen', P)]
        attrs = Attributes()
        geom = x('XGetGeometry', I, P, U, C.POINTER(U), C.POINTER(I), C.POINTER(I),
                 *([C.POINTER(C.c_uint)] * 4))
        root, xx, yy = U(), I(), I()
        w, h, border, depth = (C.c_uint() for _ in range(4))
        if not x('XGetWindowAttributes', I, P, U, C.POINTER(Attributes))(d, target, C.byref(attrs)):
            raise OSError('Foreground window is gone')
        if (not geom(d, pixmap, C.byref(root), C.byref(xx), C.byref(yy), C.byref(w), C.byref(h),
                     C.byref(border), C.byref(depth)) or not attrs.visual or depth.value != attrs.depth
                or attrs.map_state != 2 or attrs.window_class != 1 or attrs.override_redirect
                or min(w.value, h.value) < 2 or max(w.value, h.value) > 8192
                or w.value * h.value > 24_000_000 or error_seen):
            raise OSError('Foreground window cannot be captured safely')
        png, width, height = capture_x11_pixmap(d, pixmap, attrs.visual, w.value, h.value)
        if error_seen or display.active() != target or not display.has_focus(target):
            raise OSError('Foreground window changed')
        return dict(imageBase64=base64.b64encode(png).decode('ascii'), app=app,
                    bundleId='', windowTitle=title, capturedAt=datetime.now(timezone.utc).isoformat(),
                    pixelWidth=width, pixelHeight=height)
    finally:
        if pixmap:
            free_pixmap(d, pixmap)
        if redirect:
            bind(display.composite, 'XCompositeUnredirectWindow', None, P, U, I)(d, target, 0)
        sync(d, 0)
        set_error(previous)


def capture_x11_pixmap(display, pixmap, visual, width, height):
    cairo = C.CDLL('libcairo.so.2')
    f = lambda n, r, *a: bind(cairo, 'cairo_' + n, r, *a)
    P, I, D, U = C.c_void_p, C.c_int, C.c_double, C.c_ulong
    source = f('xlib_surface_create', P, P, U, P, I, I)(display, pixmap, visual, width, height)
    scale = min(1, 2560 / max(width, height))
    w, h = max(1, int(width * scale)), max(1, int(height * scale))
    image = f('image_surface_create', P, I, I, I)(0, w, h)  # ARGB32
    cr = f('create', P, P)(image)
    try:
        f('scale', None, P, D, D)(cr, scale, scale)
        f('set_operator', None, P, I)(cr, 1)  # SOURCE
        f('set_source_surface', None, P, P, D, D)(cr, source, 0, 0)
        f('paint', None, P)(cr)
        if f('status', I, P)(cr):
            raise OSError('X11 window rendering failed')
        contents = bytearray()
        writer = C.CFUNCTYPE(I, P, P, C.c_uint)

        @writer
        def write(_, data, size):
            if len(contents) + size > 16 * 1024 * 1024:
                return 11  # CAIRO_STATUS_WRITE_ERROR
            contents.extend(C.string_at(data, size))
            return 0

        if f('surface_write_to_png_stream', I, P, writer, P)(image, write, None):
            raise OSError('PNG encoding failed or capture exceeds its size limit')
        return contents, w, h
    finally:
        f('destroy', None, P)(cr)
        destroy = f('surface_destroy', None, P)
        destroy(image)
        destroy(source)


def x11_capture_subprocess(name, target, own_pid):
    # Keep image bytes in memory only. No external screenshot tools or root
    # captures; the child exits on X protocol/transport failure.
    command = ('import runpy,sys,json; m=runpy.run_path(sys.argv[1]); '
               'd=m["X11CaptureDisplay"](sys.argv[2]); '
               'print(json.dumps(m["x11_capture_window"](d,int(sys.argv[3]),int(sys.argv[4]))))')
    result = subprocess.run([sys.executable, '-I', '-c', command, str(Path(__file__).resolve()),
                             name, str(target), str(own_pid)], stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=5, check=True)
    return json.loads(result.stdout) if len(result.stdout) <= 24 * 1024 * 1024 else None


def read_capture_preferences(path):
    try:
        with path.open('rb') as source:
            value = json.loads(source.read(512))
        if (isinstance(value, dict) and type(value.get('enabled')) is bool
                and value.get('modifier') in ('shift', 'control')):
            return value['enabled'], value['modifier']
    except (OSError, ValueError):
        pass
    return False, 'shift'


def configure_capture(Gdk, GLib, Gtk, JavaScriptCore, WebKit2, window, manager, tabs, active_view,
                      origin, path, is_closed):
    register = getattr(manager, 'register_script_message_handler_with_reply', None)
    if (register is None or not hasattr(WebKit2.WebView, 'call_async_javascript_function')
            or not register('aideLinuxCapture', None)):
        return
    gdk = Gdk.Display.get_default()
    name = gdk.get_name() if gdk else ''
    x11 = None
    unsupported_reason = 'x11-required'
    # Check both the actual GTK backend and the containing desktop session.
    # Forcing GDK_BACKEND=x11 within Wayland does not opt into X11 capture.
    if gdk and gdk.__gtype__.name == 'GdkX11Display' and local_x11_name(name, os.environ):
        try:
            x11 = X11CaptureDisplay(name)
            unsupported_reason = ''
        except OSError:
            unsupported_reason = 'x11-capture-unavailable'
    enabled, modifier = read_capture_preferences(path)
    nonce = secrets.token_hex(24)
    consent_pending = False
    last_result = ''
    events, triggers = 0, 0
    gesture = CaptureGesture()
    monitor = None
    generation = 0
    busy = False
    last_state = 'clear'

    def same_page(view):
        if view is None or view != active_view():
            return False
        uri = view.get_uri() or ''
        return not is_closed() and local_uri(uri, origin) and urlsplit(uri).path == '/'

    def status():
        return dict(platform='linux', supported=x11 is not None, unsupportedReason=unsupported_reason,
                    enabled=enabled and x11 is not None, modifier=modifier, accessibility=x11 is not None,
                    screenRecording=x11 is not None, listening=monitor is not None,
                    lastResult=last_result, modifierEvents=events, triggerCount=triggers)

    def capture(target):
        nonlocal busy, last_result
        view = active_view()

        def call(script, arguments, callback):
            view.call_async_javascript_function(script, -1, arguments, None, None, None, callback, None)

        if busy or not enabled or not same_page(view) or window.is_active():
            return
        original = view.get_uri()
        epoch = generation
        busy = True
        last_result = 'Capturing'

        def valid():
            return (enabled and generation == epoch and same_page(view) and view.get_uri() == original)

        def completed(result):
            nonlocal busy, last_result
            if not result or not valid():
                busy = False
                last_result = 'Capture cancelled or foreground changed'
                return False
            payload, timestamp = result
            # Rise only after capturing the foreground; `present()` is best
            # effort subject to the window manager’s focus-stealing policy.
            window.deiconify()
            window.present_with_time(timestamp)

            def attached(source, reply, *_):
                nonlocal busy, last_result
                busy = False
                try:
                    value = source.call_async_javascript_function_finish(reply)
                    accepted = value.is_boolean() and value.to_boolean()
                except (AttributeError, GLib.Error):
                    accepted = False
                last_result = 'Attached' if accepted else 'Capture draft was not accepted'

            args = GLib.Variant('a{sv}', {'payloadJSON': GLib.Variant('s', json.dumps(payload))})
            call("return await window.AideDesktopCapture?.receive(JSON.parse(payloadJSON))", args, attached)
            return False

        def prepared(source, reply, *_):
            nonlocal busy, last_result
            try:
                value = source.call_async_javascript_function_finish(reply)
                ticket = value.to_string() if value.is_string() else ''
            except (AttributeError, GLib.Error):
                ticket = ''
            if not valid() or not re.fullmatch(r'[0-9a-f-]{36}', ticket):
                busy = False
                last_result = 'Unlock Aide and open a workspace before capturing'
                return
            # The worker independently rechecks focus before and after reading
            # the pixmap. It receives no origin, preferences, ticket or token.
            # X server time prevents focus-stealing prevention from treating
            # this deliberate gesture as an un-timestamped programmatic raise.
            # A timestamp query itself need not change focus.
            timestamp = Gdk.CURRENT_TIME
            if window.get_window() is not None:
                try:
                    from gi.repository import GdkX11
                    timestamp = GdkX11.x11_get_server_time(window.get_window())
                except (ImportError, TypeError, GLib.Error):
                    pass

            def collect():
                try:
                    payload = x11_capture_subprocess(name, target, os.getpid())
                    if payload:
                        payload['ticket'] = ticket
                except (OSError, ValueError, subprocess.SubprocessError):
                    payload = None
                GLib.idle_add(completed, (payload, timestamp) if payload else None)

            threading.Thread(target=collect, daemon=True).start()

        call('return window.AideDesktopCapture?.prepare() ?? null', None, prepared)

    def check_keys():
        nonlocal monitor, last_state, events, triggers
        if is_closed() or not enabled or x11 is None:
            monitor = None
            gesture.reset()
            return False
        state = x11.key_state(modifier)
        # Only transitions start/complete a press. While a press is held,
        # also recheck the target even without a key change.
        if state != last_state or gesture.down or not gesture.ready:
            if state != last_state:
                events += 1
                last_state = state
            target = x11.active()
            if gesture.update(state, monotonic(), target):
                triggers += 1
                capture(target)
        return True

    def restart():
        nonlocal monitor, last_state, generation
        generation += 1
        if monitor:
            GLib.source_remove(monitor)
            monitor = None
        last_state = 'clear'
        gesture.reset()
        if enabled and x11 is not None:
            monitor = GLib.timeout_add(16, check_keys)

    def close(*_):
        nonlocal monitor
        if monitor:
            GLib.source_remove(monitor)
            monitor = None
        if x11:
            x11.close()

    def write_config(proposed_enabled, proposed_modifier):
        nonlocal enabled, modifier, last_result
        write_private_state(path, json.dumps(dict(enabled=proposed_enabled, modifier=proposed_modifier)))
        enabled, modifier = proposed_enabled, proposed_modifier
        last_result = ''
        restart()

    def dispatch(_, value, reply):
        nonlocal consent_pending
        view = active_view()
        ctx = value.get_context()

        def respond(answer):
            reply.return_value(JavaScriptCore.Value.new_string(ctx, json.dumps(answer)))

        if not same_page(view) or not value.is_string():
            respond(dict(error='Capture scope rejected'))
            return True
        try:
            raw = value.to_string()
            req = json.loads(raw) if len(raw) <= 768 else None
        except ValueError:
            req = None
        if not isinstance(req, dict) or req.get('nonce') != nonce:
            respond(dict(error='Capture scope rejected'))
            return True
        action = req.get('action')
        if action in ('status', 'permissions') and set(req) == {'nonce', 'action'}:
            respond(status())
            return True
        if (action != 'configure' or set(req) != {'nonce', 'action', 'enabled', 'modifier'}
                or type(req['enabled']) is not bool or req['modifier'] not in ('shift', 'control')
                or not window.is_active() or consent_pending or x11 is None):
            respond(dict(error='Capture settings rejected'))
            return True
        if req['enabled'] and not enabled:
            consent_pending = True
            dialog = Gtk.MessageDialog(transient_for=window, modal=True, destroy_with_parent=True,
                                       message_type=Gtk.MessageType.QUESTION, buttons=Gtk.ButtonsType.NONE,
                                       text='Enable the desktop capture shortcut? / 启用全局截屏快捷键？')
            dialog.format_secondary_text('Aide listens for the selected modifier across native X11, and only adds '
                                         'the foreground window to the draft after a double tap. Nothing is sent. / '
                                         'Aide 仅在双击修饰键时，将前台窗口加入草稿，不会发送。')
            dialog.add_button('Cancel / 取消', Gtk.ResponseType.CANCEL)
            dialog.add_button('Enable / 启用', Gtk.ResponseType.ACCEPT)
            dialog.set_default_response(Gtk.ResponseType.CANCEL)

            def finish(widget, *result):
                nonlocal consent_pending
                consent_pending = False
                if not result:  # the host closed the dialog before input
                    respond(status())
                    return
                if result[0] == Gtk.ResponseType.ACCEPT and same_page(view):
                    try:
                        write_config(True, req['modifier'])
                    except OSError:
                        respond(dict(error='Capture settings could not be saved'))
                    else:
                        respond(status())
                else:
                    respond(status())
                widget.destroy()

            dialog.connect('response', finish)
            dialog.connect('destroy', lambda widget: consent_pending and finish(widget))
            dialog.show()
            return True
        try:
            write_config(req['enabled'], req['modifier'])
        except OSError:
            respond(dict(error='Capture settings could not be saved'))
        else:
            respond(status())
        return True

    manager.connect('script-message-with-reply-received::aideLinuxCapture', dispatch)
    # The bridge is only injected on the exact verified workbench page, not in
    # a plugin or discarded navigation. There is intentionally no capture IPC.
    script = """(() => {
      if (window !== top || location.origin !== %s || location.pathname !== '/') return;
      const channel = window.webkit.messageHandlers.aideLinuxCapture, nonce = %s;
      const send = async body => document.hidden ? {error:'Capture scope rejected'} :
        JSON.parse(await channel.postMessage(JSON.stringify({...body, nonce})));
      Object.defineProperty(window, 'AideNativeCapture', {value: send});
    })();""" % (json.dumps(origin), json.dumps(nonce))
    manager.add_script(WebKit2.UserScript.new(script, WebKit2.UserContentInjectedFrames.TOP_FRAME,
                                              WebKit2.UserScriptInjectionTime.START, None, None))
    # A related popup inherits its opener's WebKit message channels. Keep
    # a single X11 listener and invalidate outstanding work on every switch.
    tabs.connect('switch-page', lambda *_: restart())
    window.connect('destroy', close)
    restart()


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


def desktop_size(width, height):
    # GDK work areas and WebKit allocations are already in logical pixels.
    minimum = min(720, width), min(540, height)
    initial = max(minimum[0], min(1440, width - 60)), max(minimum[1], min(960, height - 70))
    return initial, minimum


def page_zoom(level, step):
    return min(20, max(5, round(level * 10) + step)) / 10 if step else 1.0


def toggle_fullscreen(Gdk, window):
    if window.get_window().get_state() & Gdk.WindowState.FULLSCREEN:
        window.unfullscreen()
    else:
        window.fullscreen()


def set_dark(window, tabs, dark):
    for widget in (window, tabs):
        context = widget.get_style_context()
        if dark:
            context.add_class('dark')
        else:
            context.remove_class('dark')


def desktop_frame(Gtk, Gdk, Pango, window):
    # GtkWindow owns resizing, move/drag, the titlebar menu and double-click.
    # Only the contents of its client-side titlebar are custom.
    screen = window.get_screen()
    window.set_name('aide-window')
    if screen.is_composited() and screen.get_rgba_visual():
        window.set_visual(screen.get_rgba_visual())
        window.get_style_context().add_class('transparent-resize')
    bar = Gtk.Box()
    bar.set_name('aide-caption')
    bar.set_direction(Gtk.TextDirection.LTR)
    lights = Gtk.Box(spacing=9)
    lights.set_name('aide-lights')
    lights.set_valign(Gtk.Align.CENTER)
    lights.set_margin_start(9)
    bar.pack_start(lights, False, False, 0)

    def hover(button, _previous):
        # Reveal the entire group together, including keyboard navigation.
        group = lights.get_style_context()
        if any(b.get_state_flags() & Gtk.StateFlags.PRELIGHT for b in lights.get_children()):
            group.add_class('hot')
        else:
            group.remove_class('hot')

    def control(name, label, glyph, callback):
        button = Gtk.Button(label=glyph)
        button.set_name('aide-' + name)
        button.get_accessible().set_name(label)
        button.set_tooltip_text(label)
        button.set_focus_on_click(False)
        button.connect('clicked', callback)
        button.connect('state-flags-changed', hover)
        lights.pack_start(button, False, False, 0)
        return button

    def zoom(_):
        if Gtk.get_current_event_state()[1] & Gdk.ModifierType.MOD1_MASK:
            (window.unmaximize if window.is_maximized() else window.maximize)()
        else:
            toggle_fullscreen(Gdk, window)

    control('close', '关闭窗口 / Close', '×', lambda _: window.close())
    control('minimize', '最小化 / Minimize', '−', lambda _: window.iconify())
    green = control('zoom', '全屏 / Full screen · Alt + 单击最大化或还原', '', zoom)
    title = Gtk.Label(xalign=0)
    title.set_name('aide-caption-title')
    title.set_ellipsize(Pango.EllipsizeMode.END)
    title.set_margin_start(15)
    title.set_margin_end(12)
    title.set_text(window.get_title())
    window.connect('notify::title', lambda win, _: title.set_text(win.get_title()))
    bar.pack_start(title, True, True, 0)
    window.set_titlebar(bar)
    bar.show_all()

    def sync_focus(win, *_):
        # Some X11 window managers never propagate GTK's :backdrop state.
        style = win.get_style_context()
        if win.is_active():
            style.remove_class('inactive')
        else:
            style.add_class('inactive')

    window.connect('notify::is-active', sync_focus)
    sync_focus(window)

    def update_zoom_hint(_, event):
        if event.keyval in (Gdk.KEY_Alt_L, Gdk.KEY_Alt_R):
            if event.type == Gdk.EventType.KEY_PRESS:
                green.get_style_context().add_class('alternate')
            else:
                green.get_style_context().remove_class('alternate')
        return False

    window.connect('key-press-event', update_zoom_hint)
    window.connect('key-release-event', update_zoom_hint)
    window.connect('focus-out-event', lambda *_: green.get_style_context().remove_class('alternate'))


def desktop_styles(Gtk, window):
    # Respect the desktop's native high-contrast controls.
    theme = os.environ.get('GTK_THEME') or Gtk.Settings.get_default().get_property('gtk-theme-name')
    if 'highcontrast' in theme.lower():
        return False
    provider = Gtk.CssProvider()
    provider.load_from_data(b"""
      #aide-window.solid-csd decoration {
        border-radius: 14px; background: #efeff0; margin: 0; padding: 0;
        border: 1px solid #d3d3d7; box-shadow: none;
      }
      #aide-window.solid-csd.dark decoration { background: #29292b; border-color: #47474b; }
      #aide-window.solid-csd.transparent-resize decoration {
        border: 0; background: none; border-radius: 14px;
        box-shadow: 0 2px 3px rgba(0,0,0,.26);
      }
      #aide-window.csd decoration {
        border-radius: 14px;
        box-shadow: 0 10px 28px 2px rgba(0,0,0,.20), 0 0 0 1px rgba(0,0,0,.16);
      }
      #aide-window.csd decoration:backdrop {
        box-shadow: 0 4px 12px rgba(0,0,0,.12), 0 0 0 1px rgba(0,0,0,.12);
      }
      #aide-window { border-radius: 14px; }
      #aide-caption {
        min-height: 32px; margin: 0; padding: 0; border: 0; border-radius: 14px 14px 0 0;
        background: #efeff0; color: #37373b; box-shadow: inset 0 -1px rgba(0,0,0,.09);
      }
      #aide-window.inactive #aide-caption { background: #fff; color: #bdbdbf; }
      #aide-window.dark #aide-caption { background: #29292b; color: #e6e6eb; box-shadow: inset 0 -1px rgba(255,255,255,.12); }
      #aide-window.dark.inactive #aide-caption { background: #1e1e1e; color: #49494b; }
      #aide-window.maximized decoration, #aide-window.fullscreen decoration,
      #aide-window.maximized #aide-caption, #aide-window.tiled #aide-caption { border-radius: 0; }
      #aide-window.maximized, #aide-window.fullscreen, #aide-window.tiled { border-radius: 0; }
      #aide-window.background.maximized decoration, #aide-window.background.fullscreen decoration,
      #aide-window.background.tiled decoration { box-shadow: none; border-radius: 0; border: none; }
      #aide-caption-title { font: 600 14px sans-serif; color: inherit; text-shadow: none; }
      #aide-lights button {
        margin: 0; padding: 0; min-height: 14px; min-width: 14px;
        border: none; border-radius: 50%; color: transparent;
        box-shadow: inset 0 0 0 1px rgba(0,0,0,.07), inset 0 -2px 2px rgba(255,255,255,.13);
        outline-offset: 1px; text-shadow: none; transition: none;
      }
      #aide-lights button label { font: bold 11px sans-serif; color: inherit; text-shadow: none; }
      #aide-close { background: #ff5f57; }
      #aide-minimize { background: #febc2e; }
      #aide-zoom { background: #28c840; }
      #aide-window.inactive #aide-lights:not(.hot) button { background: #efeff1; }
      #aide-window.dark.inactive #aide-lights:not(.hot) button { background: #434345; }
      #aide-lights.hot button, #aide-lights button:focus { color: rgba(0,0,0,.68); }
      #aide-lights.hot #aide-zoom, #aide-zoom:focus {
        background-image: linear-gradient(to bottom right, #0c5d20 49%, transparent 51%),
                          linear-gradient(to top left, #0c5d20 49%, transparent 51%);
        background-size: 5px 5px; background-position: 3px 3px, 6px 6px; background-repeat: no-repeat;
      }
      #aide-lights.hot #aide-zoom.alternate, #aide-zoom.alternate:focus {
        background-image: linear-gradient(#0c5d20, #0c5d20), linear-gradient(#0c5d20, #0c5d20);
        background-size: 8px 2px, 2px 8px; background-position: center;
      }
      #aide-lights button:active { box-shadow: inset 0 0 0 9px rgba(0,0,0,.22); }

      #aide-tabs { padding: 0; border: 0; }
      #aide-tabs > header { padding: 4px 4px 3px; margin: 0; min-height: 28px;
        background: #e9e9eb; color: #5c5c62; border: 0; border-bottom: 1px solid #d8d8dc; box-shadow: none; }
      #aide-tabs > header tabs { margin: 0; padding: 0; }
      #aide-tabs > header tab { margin: 0 2px; padding: 0 3px 0 27px; min-height: 28px;
        min-width: 74px; border: 0; border-radius: 12px; box-shadow: none;
        background: transparent; color: #5c5c62; font: 12px sans-serif; }
      #aide-tabs > header tab:checked { background: #fafafa; color: #1d1d1f; }
      #aide-tabs.dark > header { background: #252528; color: #b7b7be; border-color: #424245; }
      #aide-tabs.dark > header tab { color: #b7b7be; }
      #aide-tabs.dark > header tab:checked { background: #48484c; color: #ffffff; }
      #aide-tabs > header button { min-width: 24px; min-height: 24px; padding: 0; margin: 0;
        color: inherit; border: 0; background: transparent; box-shadow: none; border-radius: 8px; }
      #aide-tabs > header button:hover { background: alpha(currentColor, .12); }
      #aide-tabs > header tab button { opacity: 0; }
      #aide-tabs > header tab:hover button, #aide-tabs > header tab button:focus { opacity: 1; }
    """)
    screen = window.get_screen()
    Gtk.StyleContext.add_provider_for_screen(screen, provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)
    window.connect('destroy', lambda *_: Gtk.StyleContext.remove_provider_for_screen(screen, provider))
    return True


def main():
    if sys.argv[1:] == ['--prepare-update']:
        try:
            prepare_update()
        except (OSError, ValueError) as error:
            print(f'Aide desktop: {error}', file=sys.stderr)
            return 1
        return 0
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
        gi.require_version('JavaScriptCore', '4.1')
        from gi.repository import Gdk, Gio, GLib, Gtk, JavaScriptCore, Pango, WebKit2
    except (ImportError, ValueError):
        print('Aide requires PyGObject, GTK 3 and WebKitGTK 4.1. Use bash start.sh for the browser.', file=sys.stderr)
        return 2
    if not Gtk.init_check()[0]:
        print('A graphical Linux session is required; use bash start.sh for the browser.', file=sys.stderr)
        return 2

    window = Gtk.Window(title='Aide · AI Workspace')
    pref_path = preferences_path()
    persisted = read_preferences(pref_path)
    if desktop_styles(Gtk, window):
        desktop_frame(Gtk, Gdk, Pango, window)
    display_device = Gdk.Display.get_default()
    monitor = display_device.get_primary_monitor() or display_device.get_monitor(0)
    if monitor:
        area = monitor.get_workarea()
        initial, minimum = desktop_size(area.width, area.height)
    else:
        initial, minimum = desktop_size(1440, 1000)
    window.set_default_size(*initial)
    window.set_size_request(*minimum)
    window.set_position(Gtk.WindowPosition.CENTER)
    status = Gtk.Label(label='Starting Aide…')
    status.set_line_wrap(True)
    window.add(status)
    closed = False
    failed = False
    tabs = Gtk.Notebook()
    tabs.set_name('aide-tabs')
    tabs.set_show_border(False)
    tabs.set_show_tabs(False)
    tabs.set_scrollable(True)
    initial_theme = persisted.get('theme', 'system')
    dark_system = Gtk.Settings.get_default().get_property('gtk-application-prefer-dark-theme')
    set_dark(window, tabs, initial_theme == 'dark' or (initial_theme == 'system' and dark_system))
    close_pending = False

    def frame_key(_, event):
        # The green button is available while connecting, even if startup fails.
        if close_pending or event.state & Gtk.accelerator_get_default_mod_mask():
            return False
        if event.keyval == Gdk.KEY_F11:
            toggle_fullscreen(Gdk, window)
            return True
        if event.keyval == Gdk.KEY_Escape and window.get_window().get_state() & Gdk.WindowState.FULLSCREEN:
            window.unfullscreen()
            return True
        return False

    window.connect('key-press-event', frame_key)
    window.show_all()

    def active_view():
        return tabs.get_nth_page(tabs.get_current_page())

    def request_quit(target=None, *, reload_page=False):
        nonlocal close_pending
        if closed or close_pending:
            return True
        pending = [target] if target is not None else tabs.get_children()
        if not pending:
            window.destroy()
            return True
        close_pending = True
        tabs.set_sensitive(False)

        def inspect_next():
            pending.pop().run_javascript(
                "window.AidePluginWorkbench?.isDirty?.() !== true && !document.querySelector('#prompt')?.value?.trim()"
                " && window.dispatchEvent(new Event('aide:before-close',{cancelable:true}))",
                None, inspected, None)

        def inspected(view, result, _):
            nonlocal close_pending
            if closed:
                return
            try:
                # A failed check is not permission to discard unsaved changes.
                safe = view.run_javascript_finish(result).get_js_value().to_boolean()
            except (GLib.Error, AttributeError):
                safe = False
            if safe:
                if pending:
                    inspect_next()
                elif reload_page:
                    tabs.set_sensitive(True)
                    close_pending = False
                    target.reload()
                elif target is None or tabs.get_n_pages() == 1:
                    window.destroy()
                else:
                    target.destroy()
                    tabs.set_show_tabs(tabs.get_n_pages() > 1)
                    tabs.set_sensitive(True)
                    active_view().grab_focus()
                    close_pending = False
                return
            tabs.set_sensitive(True)
            tabs.set_current_page(tabs.page_num(view))
            dialog = Gtk.MessageDialog(transient_for=window, modal=True,
                                       message_type=Gtk.MessageType.WARNING,
                                       buttons=Gtk.ButtonsType.OK,
                                       text='请先保存或取消未保存的修改，再关闭或刷新此页面。')
            dialog.connect('response', lambda widget, *_: widget.destroy())

            def dismissed(*_):
                nonlocal close_pending
                close_pending = False

            dialog.connect('destroy', dismissed)
            dialog.show()

        inspect_next()
        return True

    def on_destroy(*_):
        nonlocal closed
        closed = True
        Gtk.main_quit()

    window.connect('destroy', on_destroy)
    window.connect('delete-event', lambda *_: request_quit())

    def show_failure(message):
        nonlocal failed
        if closed or failed:
            return False
        failed = True
        if window.get_child():
            window.remove(window.get_child())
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

        manager = WebKit2.UserContentManager()

        # WebKit paints its own surface over the bottom two GTK corners.
        # Scope the clip to this window, and remove it when the page fills a screen.
        shaped = window.get_style_context().has_class('transparent-resize')
        if shaped:
            corners = WebKit2.UserStyleSheet.new(
                'html { clip-path: inset(0 round 0 0 14px 14px) !important; }',
                WebKit2.UserContentInjectedFrames.TOP_FRAME, WebKit2.UserStyleLevel.USER, None, None)
            squared = Gdk.WindowState.MAXIMIZED | Gdk.WindowState.FULLSCREEN | Gdk.WindowState.TILED

            def sync_corners(state):
                if state & squared:
                    manager.remove_style_sheet(corners)
                else:
                    manager.add_style_sheet(corners)

            def on_state(_, event):
                if event.changed_mask & squared:
                    sync_corners(event.new_window_state)
                return False

            window.connect('window-state-event', on_state)
            sync_corners(window.get_window().get_state())

        def unavailable():
            return closed or failed or close_pending

        configure_notifications(Gio, GLib, Gtk, JavaScriptCore, WebKit2, window, manager, active_view,
                                origin, pref_path.with_name('notification-origin'), unavailable)
        configure_capture(Gdk, GLib, Gtk, JavaScriptCore, WebKit2, window, manager, tabs, active_view,
                          origin, pref_path.with_name('capture.json'), lambda: closed or failed)
        if manager.register_script_message_handler_in_world('aideSaveLinuxUI', PREF_WORLD):
            def store_ui(_, message):
                nonlocal persisted
                view = active_view()
                if closed or not view or not local_uri(view.get_uri() or '', origin):
                    return
                try:
                    raw = message.get_js_value().to_string()
                    if raw in ('dark', 'light'):
                        set_dark(window, tabs, raw == 'dark')
                        return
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
            if (not owner or tabs.page_num(owner) < 0 or not downloadable_uri(download.get_request().get_uri(), origin)):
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

        def retry(view, uri):
            if not closed and tabs.page_num(view) >= 0:
                view.load_uri(uri)
            return False

        def tls_error(view, uri, cert, flags):
            nonlocal accepted
            if (not accepted and local_uri(uri, origin)
                    and flags == Gio.TlsCertificateFlags.UNKNOWN_CA
                    and matching_certificate(cert.get_property('certificate-pem'), data['certificateSHA256'])):
                accepted = True
                context.allow_tls_certificate_for_host(cert, 'localhost')
                GLib.idle_add(retry, view, uri)
            else:
                GLib.idle_add(page_failure, view, 'Local HTTPS identity verification failed. No connection was opened.')
            return True

        def decide(view, decision, kind):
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
            if (kind == WebKit2.PolicyDecisionType.NEW_WINDOW_ACTION and
                    local_uri(uri, origin) and action.is_user_gesture()):
                decision.use()
                return True
            decision.ignore()
            if action.get_navigation_type() == WebKit2.NavigationType.LINK_CLICKED and action.is_user_gesture():
                if external_uri(uri, data['token']):
                    try:
                        subprocess.Popen(['xdg-open', uri], stdin=subprocess.DEVNULL,
                                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                    except OSError:
                        status.set_text('Could not open the system browser. Check xdg-open.')
            return True

        def load_error(view, event, uri, error):
            # Policy interruptions and superseded loads do not kill the host.
            if (error.matches(WebKit2.network_error_quark(), WebKit2.NetworkError.CANCELLED)
                    or error.matches(WebKit2.policy_error_quark(), WebKit2.PolicyError.FRAME_LOAD_INTERRUPTED_BY_POLICY_CHANGE)):
                return True
            if local_uri(uri, origin):
                GLib.idle_add(page_failure, view, 'Could not load the local Aide workspace. Check the local service, then reopen Aide.')
            return True

        def page_failure(view, message):
            if closed or tabs.page_num(view) < 0:
                return False
            if tabs.get_n_pages() == 1 and not view.get_title():
                return show_failure(message)
            # A failed popup must not tear down the other pages or their drafts.
            dialog = Gtk.MessageDialog(transient_for=window, modal=True, destroy_with_parent=True,
                                       message_type=Gtk.MessageType.ERROR,
                                       buttons=Gtk.ButtonsType.CLOSE, text=message)
            dialog.connect('response', lambda widget, *_: widget.destroy())
            dialog.show()
            return False

        def update_title(view, *_):
            label = tabs.get_tab_label(view)
            if not label:
                return
            title = (view.get_title() or 'Aide · AI Workspace')[:160]
            label.get_children()[0].set_text(title)
            label.set_tooltip_text(title)
            if view == active_view():
                window.set_title(title)

        def switched(_, view, __):
            update_title(view)
            view.grab_focus()

        def popup(opener, action):
            uri = action.get_request().get_uri()
            if (opener != active_view() or not action.is_user_gesture() or
                    not local_uri(opener.get_uri() or '', origin) or not local_uri(uri, origin)):
                return None
            return add_tab(opener)

        def add_tab(opener=None):
            if closed or close_pending or failed or tabs.get_n_pages() >= 16:
                return None
            # WebKit requires a related view for window.open(). Share one
            # manager explicitly so callbacks outlive the opener.
            if opener is None:
                view = WebKit2.WebView(web_context=context, user_content_manager=manager)
            else:
                view = WebKit2.WebView(related_view=opener, user_content_manager=manager)
            if shaped:
                view.set_background_color(Gdk.RGBA(0, 0, 0, 0))
            view.get_settings().set_zoom_text_only(False)
            view.connect('load-failed-with-tls-errors', tls_error)
            view.connect('load-failed', load_error)
            view.connect('decide-policy', decide)
            view.connect('create', popup)
            view.connect('close', lambda page: request_quit(page))
            view.connect('notify::title', update_title)
            label = Gtk.Box()
            title = Gtk.Label(label='Aide')
            title.set_ellipsize(Pango.EllipsizeMode.END)
            title.set_width_chars(1)
            label.pack_start(title, True, True, 0)
            close = Gtk.Button.new_from_icon_name('window-close-symbolic', Gtk.IconSize.MENU)
            close.set_tooltip_text('关闭标签页 / Close tab (Ctrl+W)')
            close.connect('clicked', lambda *_: request_quit(view))
            label.pack_end(close, False, False, 0)
            label.show_all()
            index = tabs.append_page(view, label)
            tabs.child_set_property(view, 'tab-expand', True)
            tabs.set_show_tabs(tabs.get_n_pages() > 1)
            view.show()
            tabs.set_current_page(index)
            view.grab_focus()
            if opener is None:
                view.load_uri(entry if index == 0 else origin + '/')
            return view

        def key_pressed(_, event):
            view = active_view()
            if not view or close_pending:
                return False
            state = event.state & Gtk.accelerator_get_default_mod_mask()
            ctrl = Gdk.ModifierType.CONTROL_MASK
            shifted = ctrl | Gdk.ModifierType.SHIFT_MASK
            key = event.keyval
            if state in (ctrl, shifted) and key in (Gdk.KEY_Tab, Gdk.KEY_ISO_Left_Tab):
                delta = -1 if state == shifted or key == Gdk.KEY_ISO_Left_Tab else 1
                tabs.set_current_page((tabs.get_current_page() + delta) % tabs.get_n_pages())
            elif state == ctrl and key == Gdk.KEY_t:
                add_tab()
            elif state == ctrl and key == Gdk.KEY_w:
                request_quit(view)
            elif (state == ctrl and key == Gdk.KEY_r) or (not state and key == Gdk.KEY_F5):
                request_quit(view, reload_page=True)
            elif state == ctrl and key == Gdk.KEY_comma:
                view.run_javascript("""
                    if (document.getElementById('lock-screen')?.hidden && !document.getElementById('login-dialog')?.open
                        && window.LockCluster?.effectiveLocked?.() !== true) document.getElementById('brand-mini')?.click();
                    else document.getElementById('lock-password')?.focus();
                """, None, None, None)
            elif state in (ctrl, shifted) and key in (Gdk.KEY_plus, Gdk.KEY_equal, Gdk.KEY_KP_Add):
                view.set_zoom_level(page_zoom(view.get_zoom_level(), 1))
            elif state == ctrl and key in (Gdk.KEY_minus, Gdk.KEY_KP_Subtract):
                view.set_zoom_level(page_zoom(view.get_zoom_level(), -1))
            elif state == ctrl and key in (Gdk.KEY_0, Gdk.KEY_KP_0):
                view.set_zoom_level(1.0)
            else:
                return False
            return True

        window.remove(status)
        window.add(tabs)
        plus = Gtk.Button.new_from_icon_name('list-add-symbolic', Gtk.IconSize.MENU)
        plus.set_tooltip_text('新建标签页 / New tab (Ctrl+T)')
        plus.connect('clicked', lambda *_: add_tab())
        tabs.set_action_widget(plus, Gtk.PackType.END)
        tabs.connect_after('switch-page', switched)
        window.connect('key-press-event', key_pressed)
        window.show_all()
        plus.show()
        add_tab()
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
    if UPDATE_SIGNAL is not None:
        GLib.unix_signal_add(GLib.PRIORITY_DEFAULT, UPDATE_SIGNAL, request_quit)
    threading.Thread(target=start, daemon=True).start()
    Gtk.main()
    closed = True
    if (ROOT / 'scripts/license_component.py').is_file():
        try:
            subprocess.run([sys.executable, 'scripts/license_component.py', 'stop'], cwd=ROOT,
                           check=True, timeout=100)
        except (OSError, subprocess.SubprocessError):
            print('Aide license service exit not confirmed.', file=sys.stderr)
    return int(failed)


if __name__ == '__main__':
    raise SystemExit(main())
