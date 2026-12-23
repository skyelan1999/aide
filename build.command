#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

# A Finder launch may inherit neither a shell toolchain nor Docker Desktop's
# CLI path. Install Apple's supported compiler tools interactively before the
# Python coordinator is started; the user reruns this command when installation
# finishes.
if [[ "$(uname -s)" == Darwin ]]; then
  if ! xcrun --find swiftc >/dev/null 2>&1; then
    xcode-select --install >/dev/null 2>&1 || true
    echo 'AIDE: 请完成 Apple Command Line Tools 安装，然后重新运行 build.command。' >&2
    exit 1
  fi
  if ! command -v docker >/dev/null 2>&1; then
    for docker_bin in "$HOME/.docker/bin" "/Applications/Docker.app/Contents/Resources/bin"; do
      if [[ -x "$docker_bin/docker" ]]; then export PATH="$docker_bin:$PATH"; break; fi
    done
  fi
fi

if ! command -v python3 >/dev/null 2>&1 || ! python3 -c 'import sys; raise SystemExit(sys.version_info < (3, 9))'; then
  echo 'AIDE: 源码构建需要 Python 3.9 或更新版本。安装后重新运行 build.command。' >&2
  exit 1
fi

# The native host can be compiled before Docker is installed.
if [[ "${1:-}" == --desktop-only ]]; then
  if [[ $# -ne 1 ]]; then
    echo 'AIDE: --desktop-only does not accept additional arguments.' >&2
    exit 2
  fi
  if [[ "$(uname -s)" != Darwin ]]; then
    echo 'AIDE: --desktop-only requires macOS.' >&2
    exit 1
  fi
  exec python3 scripts/build-macos-desktop.py --root "$PWD"
fi

# Compile the Mac host first, even on a new machine without Docker. The
# complete build can then reuse the compiled host through the launcher.
if [[ "$(uname -s)" == Darwin ]]; then
  python3 scripts/build-macos-desktop.py --root "$PWD"
fi

exec bash scripts/aide.sh build "$@"
