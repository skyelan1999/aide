#!/usr/bin/env bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"
MODE="${1:-start}"
PID_FILE="$ROOT/.cache/aide-headless-browser.pid"
LOG_FILE="$ROOT/.cache/aide-headless-browser.log"
if [[ "${AIDE_BRIDGE_LOCKED:-}" != "$PID_FILE" ]]; then
  exec python3 "$ROOT/scripts/bridge-lifecycle-lock.py" "$PID_FILE" "$0" "$@"
fi

# A copied PID file can refer to another installation running the same script.
owns_headless_bridge() {
  local pid="$1" command cwd
  [[ "$pid" =~ ^[1-9][0-9]*$ ]] || return 1
  command="$(ps -ww -p "$pid" -o command= 2>/dev/null)" || return 1
  [[ "$command" == "node scripts/headless-browser-bridge.js" || "$command" == */"node scripts/headless-browser-bridge.js" ]] || return 1
  if [[ -d "/proc/$pid/cwd" ]]; then
    cwd="/proc/$pid/cwd"
  else
    cwd="$(lsof -a -p "$pid" -d cwd -Fn 2>/dev/null | sed -n 's/^n//p')" || return 1
  fi
  [[ "$cwd" -ef "$ROOT" ]]
}

stop_owned_bridge() {
  owns_headless_bridge "$1" || { echo 'Cannot verify headless bridge ownership. No process stopped.' >&2; return 1; }
  kill -TERM "$1" || return 1
  for _ in {1..50}; do
    if ! kill -0 "$1" 2>/dev/null || [[ "$(ps -p "$1" -o stat= 2>/dev/null)" == Z* ]]; then
      rm -f "$PID_FILE"
      return 0
    fi
    sleep 0.1
  done
  echo 'Headless browser did not exit in time. Restart deferred.' >&2
  return 1
}

# 3 indicates an authenticated idle bridge with old code, including versions
# predating sourceDigest. Never retire an unverified or busy service.
check_headless_bridge() {
  TOKEN="$TOKEN" EXPECTED_PID="$1" EXPECTED_DIGEST="$SOURCE_DIGEST" node -e '
    fetch("http://127.0.0.1:17779/healthz", {headers:{authorization:"Bearer "+process.env.TOKEN},
      redirect:"error", signal:AbortSignal.timeout(3000)}).then(async r=>{
      const x=await r.json();
      if (!(r.ok && x.ok && x.service==="aide-headless-browser" && x.browserReady===true &&
            x.pid===Number(process.env.EXPECTED_PID))) process.exit(1);
      if (x.sourceDigest === process.env.EXPECTED_DIGEST) process.exit(0);
      process.exit(x.busy ? 4 : 3);
    }).catch(()=>process.exit(1))' 2>/dev/null
}

case "$MODE" in
  install)
    npm ci --prefix scripts/browser-runtime --ignore-scripts --no-audit --no-fund
    PLAYWRIGHT_BROWSERS_PATH="${HOME}/Library/Caches/aide-browser-binaries" node scripts/browser-runtime/node_modules/playwright/cli.js install chromium --only-shell
    ;;
  start)
    [[ -f scripts/browser-runtime/node_modules/playwright/package.json ]] || { echo 'Run bash scripts/headless-browser-control.sh install first.' >&2; exit 2; }
    TOKEN="$(awk -F= '$1 == "AIDE_BROWSER_BRIDGE_TOKEN" { sub(/^[^=]*=/, ""); print; exit }' .env)"
    [[ ${#TOKEN} -ge 32 ]] || { echo 'Browser bridge token is not configured.' >&2; exit 2; }
    mkdir -p .cache
    SOURCE_DIGEST="$(node -e 'const fs=require("node:fs");process.stdout.write(require("node:crypto").createHash("sha256").update(fs.readFileSync("scripts/headless-browser-bridge.js")).update(fs.readFileSync("scripts/browser-url-policy.cjs")).digest("hex"))')"
    if [[ -s "$PID_FILE" ]]; then
      OLD_PID="$(cat "$PID_FILE")"
      if [[ "$OLD_PID" =~ ^[1-9][0-9]*$ ]] && kill -0 "$OLD_PID" 2>/dev/null; then
        owns_headless_bridge "$OLD_PID" || { echo 'Headless browser PID ownership unclear. Restart deferred.' >&2; exit 1; }
        if check_headless_bridge "$OLD_PID"; then
          echo "Headless browser already running (PID ${OLD_PID})."; exit 0
        else
          case "$?" in
            3) echo 'Updating idle headless browser bridge.'; stop_owned_bridge "$OLD_PID" ;;
            4) echo 'Headless browser busy. Retry start when idle to apply the update.' >&2; exit 1 ;;
            *) echo 'Cannot verify headless browser health. Restart deferred.' >&2; exit 1 ;;
          esac
        fi
      fi
    fi
    CHILD_PID="$(AIDE_BROWSER_BRIDGE_TOKEN="$TOKEN" node -e 'const fs=require("node:fs"); const fd=fs.openSync(process.argv[2],"a"); const child=require("node:child_process").spawn(process.execPath,[process.argv[1]],{detached:true,stdio:["ignore",fd,fd],env:process.env}); child.unref(); fs.closeSync(fd); process.stdout.write(String(child.pid));' scripts/headless-browser-bridge.js "$LOG_FILE")"
    echo "$CHILD_PID" > "$PID_FILE"
    for _ in {1..30}; do
      if check_headless_bridge "$CHILD_PID"; then
        echo "Headless Chromium ready on 17779 (PID ${CHILD_PID})."; exit 0
      fi
      kill -0 "$CHILD_PID" 2>/dev/null || break
      sleep 0.2
    done
    if kill -0 "$CHILD_PID" 2>/dev/null; then stop_owned_bridge "$CHILD_PID"; else rm -f "$PID_FILE"; fi
    echo "Headless browser failed; check ${LOG_FILE}." >&2; exit 1
    ;;
  stop)
    if [[ -s "$PID_FILE" ]]; then
      PID="$(cat "$PID_FILE")"
      if [[ "$PID" =~ ^[1-9][0-9]*$ ]] && kill -0 "$PID" 2>/dev/null; then stop_owned_bridge "$PID"; else rm -f "$PID_FILE"; fi
    fi
    ;;
  *) echo "Usage: $0 {install|start|stop}" >&2; exit 2 ;;
esac
