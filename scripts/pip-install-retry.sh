#!/bin/sh
# Retry complete installs and select a compatible public mainland index only
# after a transport failure. Explicit private indexes and offline installs stay put.
set -eu
# BuildKit injects this file only into this RUN step, never a layer or ARG.
secret_file=/run/secrets/aide_pip_index
if [ "${AIDE_PRIVATE_PIP:-0}" = 1 ] || [ -f "$secret_file" ]; then
  if [ ! -s "$secret_file" ]; then
    echo '[Aide] Authenticated Python index secret is missing or empty.' >&2
    exit 2
  fi
  index=$(cat "$secret_file")
  case "$index" in
    https://?*) ;;
    *) echo '[Aide] Authenticated Python index must use HTTPS.' >&2; exit 2 ;;
  esac
  # This wrapper is called by Docker without index flags. Never print raw
  # private pip output (including redirected URLs) or reuse the public cache.
  # Repeat only the same private index, with shared pip config disabled.
  attempt=1
  while :; do
    if PIP_INDEX_URL="$index" PIP_EXTRA_INDEX_URL= PIP_NO_INDEX= PIP_FIND_LINKS= \
      PIP_CONFIG_FILE=/dev/null PIP_NO_CACHE_DIR=1 PIP_DISABLE_PIP_VERSION_CHECK=1 \
      "$@" >/dev/null 2>&1; then
      exit 0
    else
      result=$?
    fi
    if [ "$attempt" -ge 3 ]; then
      echo '[Aide] Authenticated Python dependency installation failed; verify the secret and private index access.' >&2
      exit "$result"
    fi
    sleep 2
    attempt=$((attempt + 1))
  done
fi
log=$(mktemp)
trap 'rm -f "$log"' EXIT HUP INT TERM
index=${PIP_INDEX_URL:-https://pypi.org/simple/}
previous=
offline=0
for arg do
  [ "$previous" != index ] || index=$arg
  previous=
  case "$arg" in
    -i|--index-url) previous=index ;;
    --index-url=*) index=${arg#*=} ;;
    --no-index|--extra-index-url|--extra-index-url=*) offline=1 ;;
  esac
done
# Do not switch a private repository or mix alternate/private namespaces.
case "${index%/}" in
  https://pypi.org/simple|https://mirrors.aliyun.com/pypi/simple|https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple|https://pypi.tuna.tsinghua.edu.cn/simple|https://mirrors.huaweicloud.com/repository/pypi/simple) ;;
  *) offline=1 ;;
esac
[ -z "${PIP_EXTRA_INDEX_URL:-}" ] || offline=1
[ -z "${PIP_NO_INDEX:-}" ] || offline=1
run_install() {
  remaining=$#
  replace=0
  while [ "$remaining" -gt 0 ]; do
    arg=$1; shift; remaining=$((remaining - 1))
    if [ "$replace" = 1 ]; then arg=$index; replace=0; fi
    case "$arg" in
      -i|--index-url) replace=1 ;;
      --index-url=*) arg=--index-url=$index ;;
    esac
    set -- "$@" "$arg"
  done
  PIP_INDEX_URL=$index "$@"
}
primary=$index
attempt=1
while :; do
  if run_install "$@" >"$log" 2>&1; then cat "$log"; exit 0; else result=$?; fi
  cat "$log" >&2
  if [ "$attempt" -ge 3 ]; then
    echo '[Aide] Python dependency installation failed after 3 complete attempts. Check the configured PIP_INDEX_URL/network and retry build; no runtime was activated.' >&2
    exit "$result"
  fi
  if [ "${AIDE_CN_SOURCE_FALLBACK:-1}" != 0 ] && [ "$offline" = 0 ] && \
     grep -Eiq 'timeout|timed out|connection (reset|refused|broken|aborted)|connectionerror|newconnectionerror|name or service not known|temporary failure|network is unreachable|remote end closed|incomplete read|incompleteread|protocolerror|could not fetch URL|SSLError|proxyerror|403|429|502|503|504' "$log"; then
    case "$attempt:$primary" in
      1:https://mirrors.tuna.tsinghua.edu.cn/*|1:https://pypi.tuna.tsinghua.edu.cn/*) index=https://pypi.org/simple/ ;;
      2:*) index=https://mirrors.huaweicloud.com/repository/pypi/simple/ ;;
      *) index=https://mirrors.tuna.tsinghua.edu.cn/pypi/web/simple/ ;;
    esac
    echo "[Aide] Python download failed; switching public PyPI index ($attempt/2)." >&2
  fi
  echo "[Aide] Python dependency download/install failed; retrying the complete install ($attempt/3)." >&2
  attempt=$((attempt + 1))
  sleep 2
done
