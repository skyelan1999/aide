#!/usr/bin/env bash
set -euo pipefail
PROJECT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$PROJECT_DIR"
MODE="${1:-start}"
START_BUILT=0
if [[ "$MODE" == start-built ]]; then START_BUILT=1; MODE=start; fi
# source_sha：覆盖应用与构建资源；排除启动时重写的插件能力快照。
# 哈希写进镜像 label aide.srcsha，供显式 build 和打包核对当前输入。
source_sha() {
  (
    find cmd internal vendor scripts/office legal/third_party docker/wheels docker/sherpa -type d -name node_modules -prune -o -type f ! -name '.DS_Store' ! -name '*.pyc' ! -path '*/__pycache__/*' ! -path 'plugins/surface.json' -print0
    if [[ -d native/windows-launcher ]]; then find native/windows-launcher -type f -print0; fi
    printf '%s\0' go.mod go.sum Dockerfile compose.yaml .dockerignore version.md scripts/aide.sh scripts/version.sh scripts/launcher-data.sh scripts/launcher-data.py
    for extra in scripts/components/NOTICE.txt scripts/components/pp-core-darwin-amd64 scripts/components/pp-core-darwin-arm64 scripts/components/pp-core-linux-amd64 scripts/components/pp-core-linux-arm64 scripts/components/pp-core-windows-amd64.exe scripts/components/pp-core-windows-arm64.exe; do
      if [[ -f "$extra" ]]; then printf '%s\0' "$extra"; fi
    done
    for extra in package.json package-lock.json scripts/check-ts-sources.cjs; do
      if [[ -f "$extra" ]]; then printf '%s\0' "$extra"; fi
    done
    find scripts -maxdepth 1 -type f \( -name '*.ts' -o -name 'tsconfig*.json' \) -print0
    for extra in scripts/stage-third-party-licenses.py scripts/memory-controller.py native/macos-desktop/main.swift native/macos-desktop/biometrics.swift native/macos-desktop/computer_control.swift native/macos-desktop/computer_control_scheduler.swift native/macos-desktop/computer_virtual_pointer.swift native/macos-desktop/modifier_gesture.swift native/macos-desktop/app_capture.swift desktop.command desktop.sh scripts/linux-desktop.py scripts/build-macos-desktop.py scripts/desktop-session.py scripts/render-computer-bridge-icon.swift scripts/computer-bridge-control.sh scripts/computer-bridge.js scripts/computer-bridge-linux.js scripts/native-computer-bridge.swift scripts/build-native-computer-bridge.sh build.command build.sh build.bat release.command release.sh release.bat scripts/launcher.py scripts/build-network.py scripts/license-component-control.sh scripts/license_component.py scripts/license_linux.py scripts/selfdev-ab.py scripts/pip-install-retry.sh scripts/apt-install-retry.sh scripts/install-office-preview.sh scripts/codex-host-control.cjs scripts/build-codex-host.py docker/codex-host-source.json scripts/build-dwg-converter.sh docker/libredwg/source.json docker/libredwg/README.md scripts/build-windows-launcher.py scripts/windows-launcher-asset.sh scripts/windows-entrypoint.bat scripts/windows-bootstrap.bat scripts/windows-build-source.ps1 scripts/windows-build-proxy.bat scripts/local-mounts-control.sh scripts/build-message-lan.sh Dockerfile.local docker/Dockerfile.local-base scripts/prepare-local-base.sh scripts/prebuilt-image.sh scripts/latest-release-runtime.py scripts/resource-guard.sh start.command start.sh start.bat docker/compose.offline.yaml docker/offline.env.example scripts/message-lan-control.sh scripts/aide_sip_phone.py scripts/aide_sip_members.py scripts/sip-phone-requirements.txt scripts/aide_sip_service.py scripts/install-office-engine.py scripts/run-office-engine.sh docker/office-engine/source.json docker/office-engine/NOTICE; do
      if [[ -f "$extra" ]]; then printf '%s\0' "$extra"; fi
    done
  ) | LC_ALL=C sort -z | xargs -0 shasum -a 256 2>/dev/null | shasum -a 256 | awk '{print $1}'
}
resolve_imported_image() {
  local expected="$1" platform="$2" output="$3" metadata references actual actual_platform
  metadata="$("$DOCKER_BIN" image inspect "$expected" --format '{{.Id}}|{{.Os}}/{{.Architecture}}' 2>/dev/null || true)"
  if [[ -z "$metadata" ]]; then
    # Only references emitted by this just-verified archive import are eligible.
    references="$(printf '%s\n' "$output" | sed -nE 's/^Loaded image( ID)?: ([A-Za-z0-9][A-Za-z0-9._:/@-]*)[[:space:]]*$/\2/p' | LC_ALL=C sort -u)"
    if [[ -z "$references" || "$(printf '%s\n' "$references" | wc -l | tr -d '[:space:]')" != 1 ]]; then
      echo '无法唯一确认本次已校验归档导入的镜像；活动槽未修改。' >&2; return 1
    fi
    metadata="$("$DOCKER_BIN" image inspect "$references" --format '{{.Id}}|{{.Os}}/{{.Architecture}}' 2>/dev/null || true)"
  elif [[ "${metadata%%|*}" != "$expected" ]]; then
    echo '导入的镜像身份与预期引用不匹配。' >&2; return 1
  fi
  actual="${metadata%%|*}"; actual_platform="${metadata#*|}"
  if [[ ! "$actual" =~ ^sha256:[0-9a-f]{64}$ || "$actual_platform" != "$platform" ]]; then
    echo '本次导入的 Docker 镜像身份或架构不匹配。' >&2; return 1
  fi
  printf '%s\n' "$actual"
}
record_archive_sum() {
  local archive_name checksum temporary
  archive_name="$(basename "$1")"
  checksum="$(shasum -a 256 "$1" | awk '{print $1}')"
  temporary="$(mktemp docker-images/checksums.XXXXXX)"
  if [[ -f docker-images/SHA256SUMS ]]; then awk -v name="$archive_name" '$2 != name' docker-images/SHA256SUMS > "$temporary"; fi
  printf '%s  %s\n' "$checksum" "$archive_name" >> "$temporary"
  mv "$temporary" docker-images/SHA256SUMS
}
record_prebuilt_image() {
  local platform="$1" image="$2" source="$3" archive="$4" tag="$5" checksum temporary
  local candidate=".agent-state/prebuilt-images.candidate.tsv"
  checksum="$(shasum -a 256 "$archive" | awk '{print $1}')"
  mkdir -p .agent-state
  temporary="$(mktemp .agent-state/prebuilt-images.XXXXXX)"
  if [[ -f "$candidate" ]]; then awk -v p="$platform" '$1!=p' "$candidate" > "$temporary";
  else printf '# Local candidates only; verify public Release assets before updating docker/prebuilt-images.tsv.\n' > "$temporary"; fi
  printf '%s %s %s %s https://github.com/skyelan1999/aide/releases/download/%s/%s bundle\n' "$platform" "$image" "$source" "$checksum" "$tag" "$(basename "$archive")" >> "$temporary"
  mv "$temporary" "$candidate"
  echo "候选镜像清单：${candidate}；公开附件验证通过后再更新默认下载清单。"
}
if [[ "$MODE" == source-sha ]]; then source_sha; exit; fi
# #640: source compilation and delivery have their own explicit interfaces.
case "$MODE" in
  build|clean|stop|docker_clean|clean-cache|verify|release) exec python3 scripts/launcher.py "$@" ;;
  test) exec python3 scripts/test_go_snapshot.py ;;
esac
ensure_license_service() {
  if [[ -f scripts/license-component-control.sh ]]; then
    DOCKER_BIN="${DOCKER_BIN:-}" bash scripts/license-component-control.sh start || echo "内置授权组件未就绪，请检查系统凭据服务和启动日志。" >&2
  fi
}
# Reopen the existing native desktop before any Docker or resource setup.
if [[ "$MODE" == start && "$START_BUILT" == 0 && "${AIDE_OPEN_BROWSER:-1}" != 0 && "$(uname -s)" == Darwin ]]; then
  if [[ -f scripts/build-macos-desktop.py ]] && python3 scripts/build-macos-desktop.py --root "$PROJECT_DIR" --open-running >/dev/null; then
    ensure_license_service
    echo "Aide 已在运行，已打开现有工作台。"
    exit 0
  fi
fi
# A healthy service can also be reopened when its desktop window is absent.
if [[ "$MODE" == start && "$START_BUILT" == 0 && "${AIDE_OPEN_BROWSER:-1}" != 0 && -f scripts/desktop-session.py ]]; then
  if python3 scripts/desktop-session.py --root "$PROJECT_DIR" --check-running >/dev/null 2>&1; then
    if [[ "$(uname -s)" == Darwin && -f scripts/build-macos-desktop.py ]] &&
       python3 scripts/build-macos-desktop.py --root "$PROJECT_DIR" --open-existing >/dev/null 2>&1; then
      ensure_license_service
      echo "Aide 已在运行，已打开现有工作台。"
      exit 0
    elif python3 scripts/desktop-session.py --root "$PROJECT_DIR" --open-running >/dev/null 2>&1; then
      ensure_license_service
      echo "Aide 已在运行，已打开现有工作台。"
      exit 0
    fi
  fi
fi
# Legacy environment switches cannot turn start into a compiler entrypoint.
if [[ "$MODE" == start || "$MODE" == start-image || "$MODE" == start-bundle ]]; then
  export AIDE_BUILD_FROM_SOURCE=0 AIDE_FORCE_REBUILD=0
  if [[ -e .git || ( -f go.mod && -f Dockerfile ) ]]; then export AIDE_INSTALLATION_KIND=source;
  else export AIDE_INSTALLATION_KIND=release; fi
fi
if [[ "$MODE" == start || "$MODE" == start-image || "$MODE" == start-bundle ]]; then
  source scripts/resource-guard.sh
  aide_check_disk start
  source scripts/launcher-data.sh
  launcher_env_restore
  source scripts/prebuilt-image.sh
  MODE="$(launcher_start_mode "$MODE" "${AIDE_BUILD_FROM_SOURCE:-auto}" "$PROJECT_DIR")"
fi
DOCKER_BIN="$(command -v docker || true)"
if [[ -z "$DOCKER_BIN" && -x "$HOME/.docker/bin/docker" ]]; then DOCKER_BIN="$HOME/.docker/bin/docker"; fi
if [[ -z "$DOCKER_BIN" ]]; then echo "请先安装 Docker Desktop。" >&2; exit 1; fi
if ! "$DOCKER_BIN" info >/dev/null 2>&1; then
  if [[ "$(uname -s)" == Darwin ]]; then open -a Docker; fi
  echo "等待 Docker 引擎…"
  for attempt in {1..60}; do if "$DOCKER_BIN" info >/dev/null 2>&1; then break; fi; sleep 1; done
  "$DOCKER_BIN" info >/dev/null
fi

if [[ "$MODE" == start || "$MODE" == start-image || "$MODE" == start-bundle ]]; then
  aide_check_engine_resources
  aide_configure_memory_limit "$DOCKER_BIN" "$PROJECT_DIR"
fi

# A/B restarts must address the Compose project that owns the already-running
# bundle. The launcher can be started from Finder or another shell, so inherit
# its project name from the container label instead of relying on caller env.
if [[ -f .aide-image ]]; then
  RUNNING_BUNDLE="$("$DOCKER_BIN" ps -q --filter "label=com.docker.compose.project.working_dir=$PROJECT_DIR" --filter label=com.docker.compose.service=aide | head -1)"
  if [[ -n "$RUNNING_BUNDLE" ]]; then
    RUNNING_PROJECT="$("$DOCKER_BIN" inspect --format '{{ index .Config.Labels "com.docker.compose.project" }}' "$RUNNING_BUNDLE" 2>/dev/null || true)"
    if [[ -n "$RUNNING_PROJECT" ]]; then export COMPOSE_PROJECT_NAME="$RUNNING_PROJECT"; fi
  fi
fi



# A healthy owned instance is reopened before archive imports, migration or
# package-image selection, including when a Release marker has changed.
if [[ "$MODE" == start || "$MODE" == start-image || "$MODE" == start-bundle ]] && launcher_may_reuse_running "$MODE" "$START_BUILT" "${AIDE_FORCE_IMAGE_ACTIVATION:-0}" && { launcher_running_ready "$DOCKER_BIN" || launcher_running_owned_instance "$DOCKER_BIN"; }; then
  MODE=start-image
fi

if [[ -f .aide-image && "${AIDE_INSTALLATION_KIND:-release}" == release ]]; then
  read -r BUNDLE_IMAGE BUNDLE_ID BUNDLE_PLATFORM BUNDLE_RELEASE_TAG < .aide-image
  if [[ "$MODE" == start ]] && launcher_should_build_source "${AIDE_BUILD_FROM_SOURCE:-auto}" "$PROJECT_DIR"; then
    export AIDE_IMAGE=aide:local
  else
    export AIDE_IMAGE="$BUNDLE_IMAGE" COMPOSE_FILE=compose.yaml
  fi
fi
if [[ "$MODE" == start-bundle ]]; then
  [[ -f .aide-image ]] || { echo "当前目录不是离线包：缺少 .aide-image。" >&2; exit 1; }
  ENGINE_PLATFORM="$("$DOCKER_BIN" info --format '{{.OSType}}/{{.Architecture}}' | sed 's|/aarch64$|/arm64|;s|/x86_64$|/amd64|')"
  if [[ "$ENGINE_PLATFORM" != "$BUNDLE_PLATFORM" ]]; then
    echo "镜像架构 $BUNDLE_PLATFORM 与 Docker 引擎 $ENGINE_PLATFORM 不匹配，请使用对应架构的包。" >&2
    exit 1
  fi
  CURRENT_ID="$("$DOCKER_BIN" image inspect "$BUNDLE_IMAGE" --format '{{.Id}}' 2>/dev/null || true)"
  if [[ "$CURRENT_ID" != "$BUNDLE_ID" ]]; then
    echo "== 校验并导入包内镜像 =="
    IMAGE_ARCHIVE="docker-images/aide-local.tar"
    [[ -f "$IMAGE_ARCHIVE" ]] || IMAGE_ARCHIVE="docker-images/aide-local.tar.gz"
    if [[ ! -f "$IMAGE_ARCHIVE" ]]; then
      IMAGE_ARCHIVE="$(find docker-images -maxdepth 1 -type f -name 'aide-v*-linux-*-image.tar.gz' -print -quit)"
    fi
    if [[ -n "${BUNDLE_RELEASE_TAG:-}" ]]; then
      RELEASE_IMAGE="docker-images/aide-${BUNDLE_RELEASE_TAG}-linux-${BUNDLE_PLATFORM#linux/}-image.tar.gz"
      [[ -f "$IMAGE_ARCHIVE" ]] || IMAGE_ARCHIVE="$RELEASE_IMAGE"
      IMAGE_URL="https://github.com/skyelan1999/aide/releases/download/${BUNDLE_RELEASE_TAG}/${RELEASE_IMAGE##*/}"
      SUMS_URL="https://github.com/skyelan1999/aide/releases/download/${BUNDLE_RELEASE_TAG}/SHA256SUMS"
    fi
    if [[ ! -f "$IMAGE_ARCHIVE" ]]; then
      [[ -n "${BUNDLE_RELEASE_TAG:-}" ]] || { echo "包内缺少镜像，且 .aide-image 没有 Release tag，无法自动下载。" >&2; exit 1; }
      command -v curl >/dev/null 2>&1 || { echo "缺少 curl，无法自动下载镜像。请安装 curl 后重试。" >&2; exit 1; }
      echo "包内没有镜像，正在从官方发行源下载 $BUNDLE_RELEASE_TAG"
    fi
    if [[ ! -f docker-images/SHA256SUMS && -n "${BUNDLE_RELEASE_TAG:-}" ]]; then
      command -v curl >/dev/null 2>&1 || { echo "缺少 curl，无法下载 SHA256SUMS。" >&2; exit 1; }
      for sums_source in "$SUMS_URL" "https://atomgit.com/skyelan/aide/releases/download/$BUNDLE_RELEASE_TAG/SHA256SUMS" "https://gitee.com/skyelan/aide/releases/download/$BUNDLE_RELEASE_TAG/SHA256SUMS"; do
        if curl -q --fail --location --proto '=https' --proto-redir '=https' --connect-timeout 8 --max-time 22 --max-filesize 1048576 --output docker-images/SHA256SUMS.partial "$sums_source" &&
          awk -v name="${RELEASE_IMAGE##*/}" '{file=$2; sub(/^\*/, "", file); if (file == name && length($1)==64 && $1 ~ /^[0-9a-f]+$/) ok=1} END{exit !ok}' docker-images/SHA256SUMS.partial; then
          break
        fi
        rm -f docker-images/SHA256SUMS.partial
      done
      [[ -s docker-images/SHA256SUMS.partial ]] || { echo "官方源均未提供有效的 SHA256SUMS。" >&2; exit 1; }
      mv docker-images/SHA256SUMS.partial docker-images/SHA256SUMS
    fi
    if [[ ! -f "$IMAGE_ARCHIVE" && -n "${BUNDLE_RELEASE_TAG:-}" ]]; then
      # GitHub/CDN connections can be closed mid-transfer. Keep the partial
      # file and resume it on the next attempt; only promote a complete file
      # after its digest matches the published checksum.
      ARCHIVE_NAME="$(basename "$IMAGE_ARCHIVE")"
      EXPECTED_HASH="$(awk -v name="$ARCHIVE_NAME" '{file=$2; sub(/^\*/, "", file); if (file == name) {print $1; exit}}' docker-images/SHA256SUMS 2>/dev/null || true)"
      [[ "$EXPECTED_HASH" =~ ^[[:xdigit:]]{64}$ ]] || { echo "SHA256SUMS 中没有 $ARCHIVE_NAME 的有效校验值。" >&2; exit 1; }
      downloaded=0
      for attempt in {1..8}; do
        case $((attempt % 3)) in
          1) image_source="$IMAGE_URL" ;;
          2) image_source="https://atomgit.com/skyelan/aide/releases/download/$BUNDLE_RELEASE_TAG/$ARCHIVE_NAME" ;;
          0) image_source="https://gitee.com/skyelan/aide/releases/download/$BUNDLE_RELEASE_TAG/$ARCHIVE_NAME" ;;
        esac
        if curl -q --fail --location --proto '=https' --proto-redir '=https' --connect-timeout 8 --speed-time 16 --speed-limit 1 --continue-at - --output "$IMAGE_ARCHIVE.partial" "$image_source"; then
          if command -v shasum >/dev/null 2>&1; then ACTUAL_HASH="$(shasum -a 256 "$IMAGE_ARCHIVE.partial" | awk '{print $1}')";
          elif command -v sha256sum >/dev/null 2>&1; then ACTUAL_HASH="$(sha256sum "$IMAGE_ARCHIVE.partial" | awk '{print $1}')";
          else echo "缺少 shasum/sha256sum，无法校验下载镜像。" >&2; exit 1; fi
          if [[ "$ACTUAL_HASH" == "$EXPECTED_HASH" ]]; then
            mv "$IMAGE_ARCHIVE.partial" "$IMAGE_ARCHIVE"
            downloaded=1
            break
          fi
          echo "下载内容校验未通过，重新下载（尝试 $attempt/8）…" >&2
          rm -f "$IMAGE_ARCHIVE.partial"
        else
          echo "镜像下载中断，正在从已下载位置续传（尝试 $attempt/8）…" >&2
        fi
      done
      if (( downloaded == 0 )); then
        echo "镜像下载未完成。请检查网络后重新运行 start.command；已下载部分会尝试续传。" >&2
        exit 1
      fi
    fi
    [[ -f "$IMAGE_ARCHIVE" ]] || { echo "缺少镜像归档：docker-images/aide-local.tar[.gz]。" >&2; exit 1; }
    ARCHIVE_NAME="$(basename "$IMAGE_ARCHIVE")"
    EXPECTED_HASH="$(awk -v name="$ARCHIVE_NAME" '{file=$2; sub(/^\*/, "", file); if (file == name) {print $1; exit}}' docker-images/SHA256SUMS 2>/dev/null || true)"
    [[ "$EXPECTED_HASH" =~ ^[[:xdigit:]]{64}$ ]] || { echo "SHA256SUMS 中没有 $ARCHIVE_NAME 的有效校验值。" >&2; exit 1; }
    if command -v shasum >/dev/null 2>&1; then ACTUAL_HASH="$(shasum -a 256 "$IMAGE_ARCHIVE" | awk '{print $1}')";
    elif command -v sha256sum >/dev/null 2>&1; then ACTUAL_HASH="$(sha256sum "$IMAGE_ARCHIVE" | awk '{print $1}')";
    else echo "缺少 shasum/sha256sum，无法校验下载镜像。" >&2; exit 1; fi
    [[ "$ACTUAL_HASH" == "$EXPECTED_HASH" ]] || { echo "Docker 镜像 SHA256 校验失败。" >&2; rm -f "$IMAGE_ARCHIVE"; exit 1; }
    LOAD_OUTPUT="$("$DOCKER_BIN" image load -i "$IMAGE_ARCHIVE" 2>&1)"
    printf '%s\n' "$LOAD_OUTPUT"
    BUNDLE_ID="$(resolve_imported_image "$BUNDLE_ID" "$BUNDLE_PLATFORM" "$LOAD_OUTPUT")"
  fi
  # Release launchers address images through stable A/B tags. Migrate old
  # bundles after loading the immutable release tag, without touching data.
  if [[ "$BUNDLE_IMAGE" != aide:slot-* ]]; then BUNDLE_IMAGE=aide:slot-a; fi
  SLOT_ID="$("$DOCKER_BIN" image inspect "$BUNDLE_IMAGE" --format '{{.Id}}' 2>/dev/null || true)"
  if [[ "$SLOT_ID" != "$BUNDLE_ID" ]]; then "$DOCKER_BIN" image tag "$BUNDLE_ID" "$BUNDLE_IMAGE"; fi
  printf '%s %s %s %s\n' "$BUNDLE_IMAGE" "$BUNDLE_ID" "$BUNDLE_PLATFORM" "${BUNDLE_RELEASE_TAG:-}" > .aide-image
  [[ "$("$DOCKER_BIN" image inspect "$BUNDLE_IMAGE" --format '{{.Id}}')" == "$BUNDLE_ID" ]] || { echo "镜像身份不匹配。" >&2; exit 1; }
  mkdir -p workspace context
  if [[ ! -e .env ]]; then cp .env.example .env; fi
  launcher_data_prepare "$DOCKER_BIN" "$BUNDLE_IMAGE"
  SAVED_PORT="$(cat .aide-data/storage/data/config/host-port 2>/dev/null | tr -d '\r\n' || true)"
  if [[ "$SAVED_PORT" =~ ^[0-9]{1,5}$ ]] && (( SAVED_PORT >= 1 && SAVED_PORT <= 65535 )); then
    AIDE_PORT="$SAVED_PORT"
    export AIDE_PORT
    if grep -q '^AIDE_PORT=' .env; then
      sed -i.bak "s/^AIDE_PORT=.*/AIDE_PORT=$AIDE_PORT/" .env && rm -f .env.bak
    else
      printf '\nAIDE_PORT=%s\n' "$AIDE_PORT" >> .env
    fi
  fi
  # A bundle is often started while the regular developer install is already
  # using 8097. Pick and persist the next free port instead of failing after
  # Docker has created its network and volumes.
  if [[ -z "${AIDE_PORT:-}" ]]; then
    CONFIGURED_PORT="$(awk -F= '$1 == "AIDE_PORT" { gsub(/[[:space:]]/, "", $2); print $2; exit }' .env)"
    CONFIGURED_PORT="${CONFIGURED_PORT:-8097}"
    port_is_listening() {
      if command -v lsof >/dev/null 2>&1; then
        lsof -nP -iTCP:"$1" -sTCP:LISTEN -t >/dev/null 2>&1
      elif command -v ss >/dev/null 2>&1; then
        [[ -n "$(ss -H -ltn "sport = :$1" 2>/dev/null)" ]]
      elif command -v nc >/dev/null 2>&1; then
        nc -z -w 1 127.0.0.1 "$1" >/dev/null 2>&1
      else
        return 1
      fi
    }
    # During an A/B restart this port belongs to the current aide container.
    # Reuse it; only avoid occupied ports when no bundle service is running.
    BUNDLE_RUNNING=0
    if [[ -f .aide-image ]] && "$DOCKER_BIN" compose ps --status running --services 2>/dev/null | grep -qx aide; then
      BUNDLE_RUNNING=1
    fi
    if (( BUNDLE_RUNNING == 0 )) && port_is_listening "$CONFIGURED_PORT"; then
      for candidate in $(seq "$((CONFIGURED_PORT + 1))" "$((CONFIGURED_PORT + 100))"); do
        if ! port_is_listening "$candidate"; then
          AIDE_PORT="$candidate"
          export AIDE_PORT
          if grep -q '^AIDE_PORT=' .env; then
            sed -i.bak "s/^AIDE_PORT=.*/AIDE_PORT=$AIDE_PORT/" .env && rm -f .env.bak
          else
            printf '\nAIDE_PORT=%s\n' "$AIDE_PORT" >> .env
          fi
          echo "端口 $CONFIGURED_PORT 已占用，离线包改用端口 $AIDE_PORT。"
          break
        fi
      done
      [[ -n "${AIDE_PORT:-}" ]] || { echo "端口 $CONFIGURED_PORT 至 $((CONFIGURED_PORT + 100)) 均被占用，请在 .env 中设置 AIDE_PORT。" >&2; exit 1; }
    fi
  fi
  export AIDE_IMAGE="$BUNDLE_IMAGE" COMPOSE_FILE=compose.yaml
  MODE=start-image
fi

case "$MODE" in
  start|start-image)
    rm -f .cache/aide-manual-stop
    # Per-install authentication for the macOS Safari relay. .env is parsed as
    # data by Compose and is never executed as shell code.
    if [[ ! -f .env ]]; then cp .env.example .env; fi
    BRIDGE_TOKEN="$(awk -F= '$1 == "AIDE_BROWSER_BRIDGE_TOKEN" { sub(/^[^=]*=/, ""); print; exit }' .env)"
    if [[ ${#BRIDGE_TOKEN} -lt 32 ]]; then
      BRIDGE_TOKEN="$(openssl rand -hex 32)"
      if grep -q '^AIDE_BROWSER_BRIDGE_TOKEN=' .env; then
        sed -i.bak "s/^AIDE_BROWSER_BRIDGE_TOKEN=.*/AIDE_BROWSER_BRIDGE_TOKEN=$BRIDGE_TOKEN/" .env && rm -f .env.bak
      else
        printf '\nAIDE_BROWSER_BRIDGE_TOKEN=%s\n' "$BRIDGE_TOKEN" >> .env
      fi
    fi
    export AIDE_BROWSER_BRIDGE_TOKEN="$BRIDGE_TOKEN"
    COMPUTER_BRIDGE_TOKEN="$(awk -F= '$1 == "AIDE_COMPUTER_BRIDGE_TOKEN" { sub(/^[^=]*=/, ""); print; exit }' .env)"
    if [[ ${#COMPUTER_BRIDGE_TOKEN} -lt 32 ]]; then
      COMPUTER_BRIDGE_TOKEN="$(openssl rand -hex 32)"
      if grep -q '^AIDE_COMPUTER_BRIDGE_TOKEN=' .env; then
        sed -i.bak "s/^AIDE_COMPUTER_BRIDGE_TOKEN=.*/AIDE_COMPUTER_BRIDGE_TOKEN=$COMPUTER_BRIDGE_TOKEN/" .env && rm -f .env.bak
      else
        printf '\nAIDE_COMPUTER_BRIDGE_TOKEN=%s\n' "$COMPUTER_BRIDGE_TOKEN" >> .env
      fi
    fi
    export AIDE_COMPUTER_BRIDGE_TOKEN="$COMPUTER_BRIDGE_TOKEN"
    if [[ "$(uname -s)" == Darwin ]]; then bash scripts/computer-bridge-control.sh stop || true; fi
    REUSE_RUNNING=0
    source scripts/prebuilt-image.sh
    if launcher_may_reuse_running "$MODE" "$START_BUILT" "${AIDE_FORCE_IMAGE_ACTIVATION:-0}" && launcher_running_ready "$DOCKER_BIN"; then
      echo "== Aide 已在运行且健康，重新打开现有工作台 =="
      REUSE_RUNNING=1
      IMG="$("$DOCKER_BIN" compose config --images aide)"
    else
      if launcher_may_reuse_running "$MODE" "$START_BUILT" "${AIDE_FORCE_IMAGE_ACTIVATION:-0}" && launcher_running_owned_instance "$DOCKER_BIN"; then
        echo "现有 Aide 实例正在初始化，将等待就绪后自动打开；保留其镜像、资源配置和数据。" >&2
        REUSE_RUNNING=1
      fi
      IMG="$("$DOCKER_BIN" compose config --images aide)"
      if [[ "$REUSE_RUNNING" != 1 ]]; then
      if ! launcher_local_runtime_ready "$DOCKER_BIN" "$IMG" "$AIDE_INSTALLATION_KIND"; then
        if [[ "$AIDE_INSTALLATION_KIND" == source ]]; then
          echo "当前源码安装缺少可用的已编译镜像；请先运行 build.command / build.sh。start 不会编译或替换成其他版本。" >&2
        else
          echo "缺少此 Release 的可用镜像；请恢复完整发行包及其校验过的镜像归档。" >&2
        fi
        exit 1
      fi
      export AIDE_IMAGE="$IMG"
      fi
    fi
    # Append after offline image selection, which resets COMPOSE_FILE.
    ensure_license_service
    if [[ -f scripts/license-component-control.sh ]]; then
      if LICENSE_OVERRIDE="$(bash scripts/license-component-control.sh prepare)"; then
        if [[ -n "$LICENSE_OVERRIDE" ]]; then launcher_append_compose_override "$DOCKER_BIN" "$LICENSE_OVERRIDE"; fi
      else
        echo "PP 授权组件连接目录不可用，请检查组件启动日志。" >&2
      fi
    fi
    if [[ "$REUSE_RUNNING" != 1 ]]; then
    launcher_data_prepare "$DOCKER_BIN" "$IMG"
    MOUNT_OVERRIDE="$(bash scripts/local-mounts-control.sh prepare "$IMG")"
    if [[ -n "$MOUNT_OVERRIDE" ]];then
      launcher_append_compose_override "$DOCKER_BIN" "$MOUNT_OVERRIDE"
    fi
    if [[ "$START_BUILT" == 1 ]] && ! launcher_stop_for_built_activation "$DOCKER_BIN"; then
      echo 'AIDE: 无法确认当前安装的旧实例已退出，新版未启动。请检查服务状态后重试。' >&2
      exit 1
    fi
    launcher_env_save
    rm -f .cache/aide-manual-stop
    if ! "$DOCKER_BIN" compose up -d --no-build --pull never; then
      if [[ -n "${AIDE_STARTUP_PREVIOUS_IMAGE_ID:-}" ]]; then
        echo "Release 启动命令失败，恢复原镜像。" >&2
        "$DOCKER_BIN" image tag "$AIDE_STARTUP_PREVIOUS_IMAGE_ID" "$IMG" && "$DOCKER_BIN" compose up -d --no-build --pull never || echo "自动恢复启动失败；旧镜像仍保留为 $AIDE_STARTUP_PREVIOUS_IMAGE_ID。" >&2
      fi
      exit 1
    fi
    fi
    if [[ "$REUSE_RUNNING" != 1 ]]; then
    bash scripts/local-mounts-control.sh start || echo "本地目录服务未启动，请检查 .aide-data/local-mounts/helper.log。"
    if command -v node >/dev/null 2>&1; then node scripts/codex-host-control.cjs start --root "$PROJECT_DIR" --image "$IMG" || echo "Codex host component unavailable; see launcher output."; else echo "Codex Bridge requires host Node.js 18+."; fi
    if [[ "$(uname -s)" == Darwin ]]; then
      echo "电脑控制由 Aide 桌面主程序提供；独立桥接已停用。"
    elif [[ "$(uname -s)" == Linux ]] && command -v node >/dev/null 2>&1; then
      bash scripts/computer-bridge-control.sh start || echo "电脑桥接未启动；Aide 其他功能仍可用。"
    fi
    if [[ "$(uname -s)" == Darwin ]] && command -v node >/dev/null 2>&1; then
      bash scripts/safari-bridge-control.sh start || echo "Safari 桥接未启动；Aide 其他功能仍可用。"
      bash scripts/headless-browser-control.sh start || echo "无头浏览器未启动；可先运行 bash scripts/headless-browser-control.sh install。"
    fi
    fi
    if ! launcher_wait_container_ready "$DOCKER_BIN"; then
      echo "AIDE 启动等待未完成，下面是容器日志；浏览器尚未打开。" >&2
      "$DOCKER_BIN" compose logs --tail=30 aide >&2
      if [[ -n "${AIDE_STARTUP_PREVIOUS_IMAGE_ID:-}" ]]; then
        echo "最新 Release 健康检查失败，恢复原镜像并重建服务。" >&2
        "$DOCKER_BIN" image tag "$AIDE_STARTUP_PREVIOUS_IMAGE_ID" "$IMG" && "$DOCKER_BIN" compose up -d --no-build --pull never || echo "自动恢复启动失败；旧镜像仍保留为 $AIDE_STARTUP_PREVIOUS_IMAGE_ID。" >&2
      fi
      exit 1
    fi
    # The controller writes into persistent storage. Start it only after
    # storage has been initialized and the service has passed its health check.
    if [[ "$(uname -s)" == Darwin || "$(uname -s)" == Linux ]]; then
      python3 scripts/memory-controller.py start --root "$PROJECT_DIR" --docker "$DOCKER_BIN" || echo '动态内存控制器未启动；容器保留启动时计算的 80% 内存上限，请查看 .aide-data/storage/data/host-components/memory-budget/controller.log。' >&2
    fi
    if [[ "${AIDE_FORCE_IMAGE_ACTIVATION:-0}" == 1 ]]; then
      ACTIVE_CONTAINER="$("$DOCKER_BIN" compose ps --status running --quiet aide)"
      ACTIVE_IMAGE_ID="$("$DOCKER_BIN" inspect --format '{{.Image}}' "$ACTIVE_CONTAINER")"
      [[ "$ACTIVE_IMAGE_ID" == "$BUNDLE_ID" ]] || { echo "A/B 激活镜像不匹配（expected $BUNDLE_ID, running $ACTIVE_IMAGE_ID）。" >&2; exit 1; }
    fi
    VOIP_HOST_MISSING="$(python3 -c 'import json,sys; d=json.load(sys.stdin); print(int(d.get("capabilities",{}).get("voipHostProtocol")==1 and not d.get("voipReady")))' <<< "$CONTAINER_HEALTH" 2>/dev/null || true)"
    if [[ "$REUSE_RUNNING" != 1 || "$VOIP_HOST_MISSING" == 1 ]]; then
      bash scripts/message-lan-control.sh start || echo "消息局域网桥未启动；聊天发现请检查 .aide-data/message-lan/bridge.log，工作台仍可使用。"
    fi
    if [[ -n "${AIDE_STARTUP_RELEASE_TAG:-}" ]]; then
      python3 scripts/latest-release-runtime.py commit --tag "$AIDE_STARTUP_RELEASE_TAG" --image-id "$AIDE_STARTUP_RELEASE_IMAGE_ID" --state .agent-state/startup/active-release.json --cache .cache/aide/releases || echo "Release 已通过容器健康检查，但版本标记写入失败；下次启动将重新核对。" >&2
    fi
    ADDRESS="$("$DOCKER_BIN" compose port aide 8080)" || {
      echo 'AIDE 容器健康，但无法查询宿主端口；浏览器尚未打开。请检查 Compose 端口与网络配置。' >&2
      exit 1
    }
    HOSTPORT=''
    while IFS= read -r binding; do
      if [[ ! "$binding" =~ ^([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+|\[[0-9A-Fa-f:.%]+\]):([0-9]{1,5})$ ]]; then
        echo 'AIDE 容器健康，但没有有效宿主端口；浏览器尚未打开。请检查 Compose ports 和 internal 网络配置。' >&2
        exit 1
      fi
      published_port=$((10#${BASH_REMATCH[2]}))
      if (( published_port < 1 || published_port > 65535 )) || [[ -n "$HOSTPORT" && "$HOSTPORT" != "$published_port" ]]; then
        echo 'AIDE 宿主端口无效或映射不一致；浏览器尚未打开。请检查 Compose ports 配置。' >&2
        exit 1
      fi
      HOSTPORT="$published_port"
    done <<< "$ADDRESS"
    CONTAINER_INSTANCE="$(printf '%s' "$CONTAINER_HEALTH" | sed -n 's/.*"instanceId"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
    HOST_CERT='.aide-data/storage/data/certs/cert.pem'
    if [[ -z "$CONTAINER_INSTANCE" || ! -r "$HOST_CERT" ]] || ! command -v curl >/dev/null 2>&1; then
      echo 'AIDE 无法核对宿主连接（缺少实例身份、本地证书或 curl）；浏览器尚未打开。容器和数据已保留。' >&2
      exit 1
    fi
    if ! launcher_wait_host_ready "$HOSTPORT" "$HOST_CERT" "$CONTAINER_INSTANCE"; then
      echo 'AIDE 容器健康，但宿主 HTTPS 连接、证书或实例核对未通过；浏览器尚未打开。请检查端口发布、防火墙和启动目录证书。容器和数据已保留。' >&2
      exit 1
    fi
    if [[ "$REUSE_RUNNING" != 1 ]]; then
    (nohup bash scripts/watch-port.sh >/dev/null 2>&1 </dev/null &)
    if [[ "$AIDE_INSTALLATION_KIND" == release && -f .aide-image && -x scripts/update-agent.sh ]]; then
      (nohup bash scripts/update-agent.sh >/dev/null 2>&1 </dev/null &)
    fi
    fi
    # #31 数据分层后令牌位于 /data/auth/access-token；兼容旧路径，读取失败不中断启动
    TOKEN="$("$DOCKER_BIN" compose exec -T aide sh -c 'cat /data/auth/access-token 2>/dev/null || cat /data/access-token 2>/dev/null' || true)"
    if [[ -n "$TOKEN" ]]; then LOGIN_URL="https://localhost:$HOSTPORT/#token=$TOKEN"; else LOGIN_URL="https://localhost:$HOSTPORT/"; fi
    echo "aide 已就绪：https://localhost:$HOSTPORT/ （自签证书，浏览器告警需由用户确认）"
    if [[ -z "$TOKEN" ]]; then echo "未自动读到令牌，已打开登录页；可运行：$DOCKER_BIN compose exec -T aide cat /data/auth/access-token"; fi
    if [[ "${AIDE_OPEN_BROWSER:-1}" == 0 ]]; then :;
    elif [[ "$(uname -s)" == Darwin ]]; then
      if [[ -f scripts/build-macos-desktop.py ]] && python3 scripts/build-macos-desktop.py --root "$PROJECT_DIR" --open-existing >/dev/null; then :;
      else open "$LOGIN_URL"; fi;
    elif command -v xdg-open >/dev/null; then xdg-open "$LOGIN_URL";
    else echo "在浏览器打开 $LOGIN_URL ；令牌位于容器 /data/auth/access-token，自签证书浏览器会告警，选择继续。"; fi
    ;;
  status) "$DOCKER_BIN" compose ps ;;
  logs) "$DOCKER_BIN" compose logs --tail=100 aide ;;
  export)
    mkdir -p docker-images
    ARCHIVE="$PROJECT_DIR/docker-images/aide-local.tar.gz"
    trap 'rm -f "$ARCHIVE.partial"' EXIT
    "$DOCKER_BIN" image save aide:local | gzip -1 > "$ARCHIVE.partial"
    mv "$ARCHIVE.partial" "$ARCHIVE"
    record_archive_sum "$ARCHIVE"
    echo "镜像已导出：$ARCHIVE"
    ;;
  export-bundle)
    # Package the already-built image. Never include .env, host files or data volumes.
    IMG="$("$DOCKER_BIN" compose config --images aide)"
    if [[ "$("$DOCKER_BIN" image inspect "$IMG" --format '{{index .Config.Labels "aide.srcsha"}}')" != "$(source_sha)" ]]; then
      echo "镜像与当前构建输入不一致，请先运行 build.command / build.sh 完成构建。" >&2
      exit 1
    fi
    IMAGE_ID="$("$DOCKER_BIN" image inspect "$IMG" --format '{{.Id}}')"
    PLATFORM="$("$DOCKER_BIN" image inspect "$IMG" --format '{{.Os}}/{{.Architecture}}')"
    SHORT_ID="${IMAGE_ID#sha256:}"
    SHORT_ID="${SHORT_ID:0:12}"
    BUNDLE_TAG="aide:offline-$SHORT_ID"
    VERSION="$(bash scripts/version.sh show | tr ' ' '-')"
    mkdir -p docker-images .agent-state
    ARCHIVE="$PROJECT_DIR/docker-images/aide-$VERSION-${PLATFORM//\//-}-$SHORT_ID-offline.tar.gz"
    STAGING="$(mktemp -d "$PROJECT_DIR/.agent-state/bundle.XXXXXX")"
    trap 'rm -rf "$STAGING"; rm -f "$ARCHIVE.partial"' EXIT
    BUNDLE="$STAGING/aide-offline"
    WINDOWS_LAUNCHER="$(bash scripts/windows-launcher-asset.sh "${PLATFORM#linux/}" "$IMG")"
    mkdir -p "$BUNDLE/scripts" "$BUNDLE/docker-images" "$BUNDLE/workspace" "$BUNDLE/context"
    cp "$WINDOWS_LAUNCHER" "$BUNDLE/aide-launcher.exe"
    cp scripts/codex-host-control.cjs scripts/windows-launcher-asset.sh scripts/windows-entrypoint.bat "$BUNDLE/scripts/"
    cp start.command start.sh desktop.sh start.bat "$BUNDLE/"
    cp scripts/launcher.py scripts/linux-desktop.py scripts/desktop-session.py scripts/build-macos-desktop.py "$BUNDLE/scripts/"
    cp scripts/aide.sh scripts/watch-port.sh scripts/update-agent.sh scripts/message-lan-control.sh "$BUNDLE/scripts/"
    python3 scripts/license_component.py stage "$BUNDLE/scripts/" "full-${PLATFORM#linux/}"
    cp scripts/launcher-data.sh scripts/launcher-data.py scripts/prebuilt-image.sh scripts/resource-guard.sh scripts/memory-controller.py "$BUNDLE/scripts/"
    cp scripts/safari-bridge-control.sh scripts/safari-bridge.js scripts/computer-bridge-control.sh scripts/computer-bridge.js scripts/computer-bridge-linux.js \
      scripts/build-native-computer-bridge.sh scripts/native-computer-bridge.swift scripts/headless-browser-control.sh scripts/headless-browser-bridge.js scripts/browser-url-policy.cjs "$BUNDLE/scripts/"
    mkdir -p "$BUNDLE/scripts/browser-runtime"
    cp scripts/browser-runtime/package.json scripts/browser-runtime/package-lock.json "$BUNDLE/scripts/browser-runtime/"
    cp docker/compose.offline.yaml "$BUNDLE/compose.yaml"
    cp docker/offline.env.example "$BUNDLE/.env.example"
    cp docker/OFFLINE.md "$BUNDLE/README.md"
    cp LICENSE "$BUNDLE/"
    python3 scripts/stage-third-party-licenses.py "$BUNDLE/licenses"
    printf '%s %s %s v%s\n' "$BUNDLE_TAG" "$IMAGE_ID" "$PLATFORM" "$VERSION" > "$BUNDLE/.aide-image"
    printf 'version=%s\nimage=%s\nplatform=%s\nsrcsha=%s\n' "$VERSION" "$IMAGE_ID" "$PLATFORM" \
      "$("$DOCKER_BIN" image inspect "$IMG" --format '{{index .Config.Labels "aide.srcsha"}}')" > "$BUNDLE/BUILD.txt"
    "$DOCKER_BIN" image tag "$IMAGE_ID" "$BUNDLE_TAG"
    BUNDLE_IMAGES=("$BUNDLE_TAG")
    if [[ "$("$DOCKER_BIN" image inspect aide:dependencies-v2 --format '{{index .Config.Labels "aide.local-base"}}' 2>/dev/null || true)" == v2 ]] && \
       [[ "$("$DOCKER_BIN" image inspect aide:dependencies-v2 --format '{{.Os}}/{{.Architecture}}')" == "$PLATFORM" ]]; then
      BUNDLE_IMAGES+=(aide:dependencies-v2)
      printf 'dependencyImage=%s\n' "$("$DOCKER_BIN" image inspect aide:dependencies-v2 --format '{{.Id}}')" >> "$BUNDLE/BUILD.txt"
    fi
    "$DOCKER_BIN" image save -o "$BUNDLE/docker-images/aide-local.tar" "${BUNDLE_IMAGES[@]}"
    (cd "$BUNDLE/docker-images" && shasum -a 256 aide-local.tar > SHA256SUMS)
    COPYFILE_DISABLE=1 tar -czf "$ARCHIVE.partial" -C "$STAGING" aide-offline
    mv "$ARCHIVE.partial" "$ARCHIVE"
    record_archive_sum "$ARCHIVE"
    record_prebuilt_image "$PLATFORM" "$IMAGE_ID" "$(source_sha)" "$ARCHIVE" "v$VERSION"
    echo "离线启动包已导出：$ARCHIVE"
    ;;
  load) "$DOCKER_BIN" image load -i "$PROJECT_DIR/docker-images/aide-local.tar.gz" ;;
  *) echo "用法：scripts/aide.sh {start|stop|build|clean|docker_clean|verify|release|start-image|start-bundle|clean-cache|status|logs|test|export|export-bundle|load|source-sha}" >&2; exit 1 ;;
esac
