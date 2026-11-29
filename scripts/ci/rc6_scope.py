"""Exact RC6 disposition for full pre-tag rehearsal and official release."""
import datetime
import os
from pathlib import Path
import re
import subprocess

TAG = 'v0.1.19.0-RC6'
MARKET = '2a6c609179b0b76abb49b47cee514d365fb78016'
PLUGIN_EVIDENCE = {
    'compare': ('4402bb6e48a407cfa263dd7397655db90b345d8e5e0e0895a57adf3cc66657cb', 76),
    'pp-customer': ('efb458e126d7ba578625f9c0523fbe79bf52cd496a8cdc4034162978e181314a', 51),
    'pp-leadership': ('ab06da49b5a672a6be53c913c86a239823aabbc82910ad6820250e2881f39178', 53),
    'professional-project': ('ba2187c32bad40854bb6d5e995c06ef874aaa93b8f30888bddbe971b5f82d6f9', 53),
}


def active(commit=None, now=None):
    requested = os.environ.get('RC6_SCOPED_COMMIT', '')
    if not requested:
        return False
    scope = tuple(os.environ.get(name) for name in
                  ('GH_REPO', 'GITHUB_REF', 'GH_EVENT_NAME', 'VALIDATION_SCOPE'))
    if (scope != ('skyelan1999/aide', 'refs/heads/main', 'workflow_dispatch', 'full')
            or os.environ.get('RELEASE_TAG') not in ('', TAG)):
        raise ValueError('RC6 disposition requires full manual main validation with no tag or the exact RC6 tag')
    if commit is None:
        commit = subprocess.check_output(['git', 'rev-parse', 'HEAD'],
                                         cwd=Path(__file__).resolve().parents[2], text=True).strip()
    if not re.fullmatch(r'[0-9a-f]{40}', requested) or requested != commit:
        raise ValueError('Official RC6 disposition requires the exact checked-out commit')
    now = now or datetime.datetime.now(datetime.timezone.utc)
    if now >= datetime.datetime(2026, 12, 3, tzinfo=datetime.timezone.utc):
        raise ValueError('Official RC6 disposition expired')
    return True


def plugin_evidence(lock, commit=None):
    if not active(commit):
        return {}
    selected = {p['id']: p['sha256'] for p in lock['plugins'] if p['id'] in PLUGIN_EVIDENCE}
    if lock['marketRevision'] != MARKET or selected != {k: v[0] for k, v in PLUGIN_EVIDENCE.items()}:
        raise ValueError('RC6 commercial specialist evidence does not match the exact frozen packages')
    return {k: f'https://github.com/skyelan1999/aide-pkg-shop/pull/{v[1]}' for k, v in PLUGIN_EVIDENCE.items()}
