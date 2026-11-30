#!/usr/bin/env bash
# Linux native workspace. start.sh remains the standard browser entry point.
set -euo pipefail
cd "$(dirname "$0")"
export COMPOSE_FILE="${COMPOSE_FILE:-compose.yaml}"
exec "${AIDE_LINUX_DESKTOP_PYTHON:-/usr/bin/python3}" scripts/linux-desktop.py "$@"
