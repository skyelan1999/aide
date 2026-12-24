"""Require a recorded, prior user authorization for isolated Aide validation."""
import argparse
import json
import os
from pathlib import Path
import re
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
ACTION = 'isolated-aide-validation'
BUILD_ACTION = 'isolated-aide-build'


def require_isolated_aide_authorization(task_id=None, *, root=ROOT, environ=None, record_use=False, actions=(ACTION,)):
    """Check the task's authorization before any isolated Aide work starts.

    Delivery may use an explicit workflow-dispatch input. Ordinary CI runs and
    environment flags alone do not authorize an isolated Aide instance.
    """
    env = os.environ if environ is None else environ
    if (env.get('GITHUB_ACTIONS') == 'true' and env.get('GITHUB_EVENT_NAME') == 'workflow_dispatch'
            and env.get('AIDE_ISOLATED_AIDE_AUTHORIZATION', '').strip()):
        return env['AIDE_ISOLATED_AIDE_AUTHORIZATION'].strip()
    task_id = task_id or env.get('AIDE_ISOLATED_AUTHORIZATION_TASK', '')
    if not re.fullmatch(r'[a-z0-9]+(?:-[a-z0-9]+)*', task_id):
        raise ValueError('Isolated Aide is blocked. Record prior user authorization in a task and set AIDE_ISOLATED_AUTHORIZATION_TASK.')
    path = root / 'docs/tasks' / (task_id + '.json')
    try:
        task = json.loads(path.read_text(encoding='utf-8'))
    except (OSError, ValueError) as exc:
        raise ValueError('Isolated Aide authorization task is unavailable') from exc
    validation = task.get('native_aide_validation') if isinstance(task, dict) else None
    if not isinstance(validation, dict):
        validation = {}
    authorization = validation.get('isolated_authorization')
    recorded_actions = validation.get('isolated_authorized_actions')
    if (not isinstance(authorization, str) or not authorization.strip() or not isinstance(recorded_actions, list)
            or not all(action in recorded_actions for action in actions)):
        raise ValueError('Isolated Aide is blocked. Record the prior user authorization and its scope: ' + ', '.join(actions))
    used = validation.get('isolated_actions_used', [])
    if not isinstance(used, list):
        used = []
    if record_use and (validation.get('isolated_used') is not True or any(action not in used for action in actions)):
        validation['isolated_used'] = True
        validation['isolated_actions_used'] = sorted(set(used).union(actions))
        fd, name = tempfile.mkstemp(prefix=path.name + '.', suffix='.tmp', dir=path.parent)
        try:
            with os.fdopen(fd, 'w', encoding='utf-8') as stream:
                json.dump(task, stream, ensure_ascii=False, indent=2)
                stream.write('\n')
            os.replace(name, path)
        finally:
            if os.path.exists(name):
                os.unlink(name)
    return authorization.strip()


def check_or_exit(*, record_use=False, actions=(ACTION,)):
    try:
        require_isolated_aide_authorization(record_use=record_use, actions=actions)
    except ValueError as exc:
        sys.exit('BLOCKED: ' + str(exc))


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--record-use', action='store_true')
    args = parser.parse_args()
    check_or_exit(record_use=args.record_use)
    print('PASS: prior isolated Aide authorization recorded')
