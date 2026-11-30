#!/usr/bin/env python3
"""Native GTK/WebKitGTK window for a verified local Aide installation."""

import hashlib
import importlib.util
from pathlib import Path
import re
import ssl
import subprocess
import sys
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
    window.connect('destroy', lambda *_: Gtk.main_quit())
    status = Gtk.Label(label='Starting Aide…')
    status.set_line_wrap(True)
    window.add(status)
    window.show_all()
    closed = False
    failed = False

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
            if kind not in (WebKit2.PolicyDecisionType.NAVIGATION_ACTION,
                            WebKit2.PolicyDecisionType.NEW_WINDOW_ACTION):
                return False
            action = decision.get_navigation_action()
            uri = action.get_request().get_uri()
            if kind == WebKit2.PolicyDecisionType.NAVIGATION_ACTION and local_uri(uri, origin):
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
