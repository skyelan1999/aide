# python 基础镜像默认引用本地 tag，避免受限网络下按 digest 拉取 metadata 卡死。
# 本机 tag 镜像与下述 digest 内容一致（从既有构建产物提取，见 HANDOVER）。
# 发布构建可重新固定：--build-arg PYTHON_BASE=python:3.12-slim-bookworm@sha256:392307d22300de8b5986851a12d9176dfc0fc073e65bf6523ebd7dcbeb23564e
ARG PYTHON_BASE=python:3.12-slim-bookworm
# node/golang 同样用本地 tag，避免受限网络下按 digest 拉取 metadata 卡死（与 python 一致）
ARG NODE_BASE=node:24-bookworm-slim
ARG GO_BASE=golang:1.26-bookworm
ARG AIDE_RUNTIME_MODE=source
FROM ${NODE_BASE} AS node
FROM ${PYTHON_BASE} AS python
FROM ${GO_BASE} AS toolchain
COPY scripts/pip-install-retry.sh scripts/apt-install-retry.sh /usr/local/lib/aide/
ARG AIDE_CN_SOURCE_FALLBACK=1
ARG AIDE_APT_SOURCE=standard
COPY --from=python /usr/local /usr/local
RUN ldconfig
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
    && ln -s ../lib/node_modules/npm/bin/npx-cli.js /usr/local/bin/npx

# Source-development runtime: keep Python tooling aligned with the release
# runtime while retaining Go and Node for `go run` and plugin hosting.
FROM toolchain AS dev
COPY scripts/install-office-preview.sh /usr/local/lib/aide/install-office-preview.sh
RUN sh /usr/local/lib/aide/install-office-preview.sh
ARG PIP_INDEX_URL=https://pypi.org/simple/
ARG AIDE_PRIVATE_PIP=0
RUN --mount=type=secret,id=aide_pip_index \
    sh /usr/local/lib/aide/pip-install-retry.sh pip install --retries 5 --timeout 60 \
      python-docx==1.2.0 openpyxl==3.1.5 python-pptx==1.0.2 ezdxf==1.4.4 pypdf[crypto]==6.19.0 \
    && groupadd -g 1000 aide \
    && useradd -m -u 1000 -g aide aide \
    && mkdir -p /data /workspace /context /local /home/aide/.cache/go-build /home/aide/go \
    && chown -R aide:aide /data /workspace /context /local /home/aide
USER aide
WORKDIR /src

# Pinned standalone DWG conversion component, cached independently of app code.
FROM toolchain AS dwg-converter
USER root
ARG AIDE_CN_SOURCE_FALLBACK=1
ARG AIDE_APT_SOURCE=standard
ARG AIDE_GNU_SOURCE=
COPY docker/libredwg /dwg-build/docker/libredwg
COPY scripts/build-dwg-converter.sh scripts/test_libredwg_strings.py /dwg-build/scripts/
WORKDIR /dwg-build
RUN if ! command -v make >/dev/null 2>&1 || ! command -v xz >/dev/null 2>&1 || ! command -v pkg-config >/dev/null 2>&1; then sh /usr/local/lib/aide/apt-install-retry.sh make xz-utils pkg-config; fi
RUN --mount=type=cache,target=/root/.cache/aide/libredwg \
    sh scripts/build-dwg-converter.sh /opt/aide/dwg docker/libredwg/source.json \
    && cp docker/libredwg/source.json docker/libredwg/README.md scripts/build-dwg-converter.sh /opt/aide/dwg/

# Stable public host components: UI/application edits do not invalidate this stage.
FROM toolchain AS codex-host
WORKDIR /src
COPY scripts/build-codex-host.py ./scripts/build-codex-host.py
COPY docker/codex-host-source.json ./docker/codex-host-source.json
COPY docker/host-sources/ ./docker/host-sources/
RUN --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/root/.cache/aide/codex-host-sources \
    python3 scripts/build-codex-host.py --cache-dir /root/.cache/aide/codex-host-sources

FROM toolchain AS go-dependencies
WORKDIR /src
ENV GOPROXY=https://goproxy.cn,direct GOSUMDB=sum.golang.google.cn
COPY go.mod go.sum ./
COPY vendor ./vendor

# Cross-platform host helpers only depend on these packages, not the web UI or
# server. Keep their builds cached while those application sources change.
FROM go-dependencies AS host-helpers
COPY cmd/aide-message-lan ./cmd/aide-message-lan
COPY cmd/aide-message-relay ./cmd/aide-message-relay
COPY cmd/aide-local-mounts ./cmd/aide-local-mounts
COPY internal/messaging ./internal/messaging
COPY internal/hostbridge ./internal/hostbridge
COPY internal/localmounts ./internal/localmounts
COPY internal/voip ./internal/voip
COPY scripts/build-message-lan.sh ./scripts/build-message-lan.sh
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags "-s -w" -o /usr/local/bin/aide-message-relay ./cmd/aide-message-relay && \
    sh scripts/build-message-lan.sh /opt/aide-message-lan

# Build and validate application source. Release CI enables the full Go test suite.
FROM go-dependencies AS build
COPY cmd ./cmd
COPY internal ./internal
COPY LICENSE ./LICENSE
COPY legal/third_party ./legal/third_party
COPY native/windows-launcher/third_party ./native/windows-launcher/third_party
COPY scripts/stage-third-party-licenses.py ./scripts/stage-third-party-licenses.py
RUN python3 scripts/stage-third-party-licenses.py /opt/aide/licenses
COPY plugins/testdata ./plugins/testdata
COPY scripts/office ./scripts/office
COPY scripts/ci/public-plugins.lock.json scripts/ci/public_plugins.py scripts/ci/rc6_scope.py ./scripts/ci/
# The release-only Go handoff test invokes the real host-side Python runner.
# Check the staged module graph before the expensive native test/build steps.
RUN cd scripts/ci && python3 -B -c 'from public_plugins import plugin_evidence_env; assert callable(plugin_evidence_env)'
COPY scripts/benchmarks/luna-large-workload.cjs ./scripts/benchmarks/luna-large-workload.cjs
# Fail the build before shipping a page whose application script cannot parse.
RUN node --check internal/server/web/app.js \
    && node --check internal/server/web/message-center.js \
    && node --check internal/server/web/voip.js \
    && node --check internal/server/web/voip-pcm-worklet.js \
    && node --check internal/server/web/assistant-live.js \
    && node --check internal/server/web/settings-init.js \
    && node --check internal/server/web/i18n.js \
    && node --check internal/server/web/locales/en.js
ARG AIDE_RUN_TESTS=0
ARG PIP_INDEX_URL=https://pypi.org/simple/
ARG AIDE_PRIVATE_PIP=0
# Go tests exercise the same Office scripts that the runtime image ships. Give
# the build-stage test process the pinned Python modules too; these packages do
# not enter the final runtime stage from this build stage.
RUN --mount=type=secret,id=aide_pip_index \
    if [ "${AIDE_RUN_TESTS}" = "1" ]; then \
      mkdir -p /workspace && \
      sh /usr/local/lib/aide/pip-install-retry.sh pip install --retries 5 --timeout 60 \
        python-docx==1.2.0 openpyxl==3.1.5 python-pptx==1.0.2 ezdxf==1.4.4 pypdf[crypto]==6.19.0; \
    fi
RUN --mount=type=cache,target=/root/.cache/go-build \
    echo "[build] AIDE_RUN_TESTS=${AIDE_RUN_TESTS}" && \
    if [ "${AIDE_RUN_TESTS}" = "1" ]; then echo "[build] 发布门禁：跑全量 go test"; AIDE_OFFICE_SCRIPTS=/src/scripts/office go test -mod=vendor -count=1 -timeout=30m ./...; fi && \
    go vet -mod=vendor ./...

# Commit/version changes only invalidate the application binary and its checksum.
ARG AIDE_VERSION=dev
ARG AIDE_COMMIT=unknown
ARG AIDE_RUNTIME_MODE=source
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -mod=vendor -trimpath \
    -ldflags "-s -w -X 'aide/internal/server.buildVersion=${AIDE_VERSION}' -X 'aide/internal/server.buildCommit=${AIDE_COMMIT}' -X 'aide/internal/server.buildRuntimeMode=${AIDE_RUNTIME_MODE}'" \
    -o /usr/local/bin/aide ./cmd/aide

# Explicit Windows build/release target. It never runs during ordinary start or
# enters the slim application image. Go, Python and the pinned C++ toolchain stay
# inside the user's dedicated build environment.
FROM toolchain AS native-launcher-build
WORKDIR /src
COPY . .
ARG AIDE_LAUNCHER_ARCH=amd64
RUN --mount=type=cache,target=/toolchain \
    --mount=type=cache,target=/root/.cache/go-build \
    python3 scripts/build-windows-launcher.py --in-container --arch "${AIDE_LAUNCHER_ARCH}" --output /out/aide-launcher.exe

# The Windows bootstrap only copies this executable out of the image. Keep the
# 600+ MB compiler/source layer in BuildKit's cache instead of exporting it to
# the Docker engine with every local build.
FROM scratch AS native-launcher
COPY --from=native-launcher-build /out/aide-launcher.exe /out/aide-launcher.exe

# ── runtime stage：运行时镜像 ──────────────────────────────────────────────────
# 层缓存优化（#46）：把「稳定层」（系统用户 + pip 依赖）放在 COPY 业务二进制【之前】，
# 把随每次代码/前端改动而变的 COPY 二进制放到最后。这样改 Go/前端只失效最末 COPY 层，
# pip 层稳定 CACHED、不重复联网下载；运行期镜像自包含、绝不联网 pip。
FROM ${PYTHON_BASE} AS runtime-base
ARG TARGETOS
ARG TARGETARCH
COPY scripts/pip-install-retry.sh scripts/apt-install-retry.sh /usr/local/lib/aide/
ARG AIDE_CN_SOURCE_FALLBACK=1
ARG AIDE_APT_SOURCE=standard
# A fresh root is essential: deleting SDK files from toolchain retains its layers.
RUN sh /usr/local/lib/aide/apt-install-retry.sh \
      ca-certificates curl git openssh-client xauth procps bzip2 \
      xvfb x11vnc openbox novnc websockify \
      libstdc++6 libgcc-s1 libgomp1 \
    && rm -rf /var/lib/apt/lists/*
COPY --from=node /usr/local/bin/node /usr/local/bin/node
ENV AIDE_RUNTIME_PROFILE=slim
LABEL aide.runtime-profile="slim"

# 1) 系统用户与目录（root 执行，早于 USER aide）——稳定层
RUN groupadd -g 1000 aide && useradd -m -u 1000 -g aide aide \
    && mkdir -p /data /workspace /context /local /home/aide/.cache \
    && chown -R aide:aide /data /workspace /context /local /home/aide

# 2) Office 文档解析依赖（开源免费）——稳定层，pin 版本可复现
#    PIP_INDEX_URL 仅限无凭据镜像；私有源通过 BuildKit secret aide_pip_index。
#    pip 下载缓存经 cache mount 跨构建复用。
#    离线/air-gap 首次构建：先在联网机跑 scripts/prebuild-wheels.sh 预下载到 docker/wheels/，
#    再 --build-arg PIP_OFFLINE=1 用 --no-index --find-links=/wheels 纯本地安装。
ARG PIP_INDEX_URL=https://pypi.org/simple/
ARG AIDE_PRIVATE_PIP=0
ARG PIP_OFFLINE=0
COPY docker/wheels /wheels
RUN --mount=type=cache,target=/root/.cache/pip --mount=type=secret,id=aide_pip_index \
    echo "[runtime] PIP_OFFLINE=${PIP_OFFLINE}" && \
    if [ "${PIP_OFFLINE}" = "1" ]; then \
      echo "[runtime] 离线模式：从 /wheels 安装（--no-index）"; \
      test -f /wheels/.aide-wheelhouse-target || { echo "离线 wheelhouse 缺少目标平台标记，请重新运行 scripts/prebuild-wheels.sh" >&2; exit 1; }; \
      grep -qx "platform=${TARGETOS}/${TARGETARCH}" /wheels/.aide-wheelhouse-target || { echo "wheelhouse 平台与构建目标 ${TARGETOS}/${TARGETARCH} 不匹配" >&2; exit 1; }; \
      grep -qx 'python=3.12' /wheels/.aide-wheelhouse-target || { echo "wheelhouse Python 版本与运行时不匹配" >&2; exit 1; }; \
      pip install --no-index --find-links=/wheels \
        python-docx==1.2.0 openpyxl==3.1.5 python-pptx==1.0.2 ezdxf==1.4.4 pypdf[crypto]==6.19.0; \
    else \
      echo "[runtime] 在线模式：安装 Python 依赖"; \
      sh /usr/local/lib/aide/pip-install-retry.sh pip install --retries 5 --timeout 60 \
        python-docx==1.2.0 openpyxl==3.1.5 python-pptx==1.0.2 ezdxf==1.4.4 pypdf[crypto]==6.19.0; \
    fi

# 2.5) 本地离线 TTS：sherpa-onnx 预编译 CPU 二进制（#44，Apache-2.0，无 cgo）——稳定层
#    单个 shared-cpu 包已含 bin/sherpa-onnx-offline-tts + lib/libonnxruntime.so 等运行库（自包含）。
#    模型仍外置 /data/tts（不进镜像控体积）。在线构建从 GitHub release 下载；
#    离线/air-gap 构建先在联网机把 shared-cpu tar.bz2 放进 docker/sherpa/，再 --build-arg SHERPA_OFFLINE=1
#    （与 docker/wheels 同一套离线约定）。体积增量约 +30MB 压缩（解压后 ~70MB）。
ARG SHERPA_VERSION=1.13.8
ARG SHERPA_OFFLINE=0
COPY docker/sherpa /sherpa-pkg
COPY scripts/verify-sherpa-archive.py /usr/local/lib/aide/verify-sherpa-archive.py
RUN set -ux; \
    arch="$(uname -m)"; \
    if [ "$arch" = "aarch64" ]; then sarch="aarch64"; spackage="shared-cpu"; else sarch="x64"; spackage="shared"; fi; \
    cd /tmp; \
    sherpa_ok=0; \
    if [ "${SHERPA_OFFLINE}" = "1" ]; then \
      echo "[runtime] sherpa 离线模式：使用 docker/sherpa 本地包"; \
      if [ -f "/sherpa-pkg/sherpa-onnx-v${SHERPA_VERSION}-linux-${sarch}-${spackage}.tar.bz2" ]; then \
        cp "/sherpa-pkg/sherpa-onnx-v${SHERPA_VERSION}-linux-${sarch}-${spackage}.tar.bz2" ./pkg.tar.bz2 && sherpa_ok=1; \
      else echo "[runtime] WARN: docker/sherpa/ 中未找到离线包，跳过 sherpa"; fi; \
    else \
      echo "[runtime] sherpa 在线模式：下载 v${SHERPA_VERSION} (${sarch})"; \
      if curl -fSL --retry 5 --retry-all-errors --retry-delay 2 \
        --connect-timeout 10 --speed-limit 10240 --speed-time 60 \
        -o pkg.tar.bz2 \
        "https://github.com/k2-fsa/sherpa-onnx/releases/download/v${SHERPA_VERSION}/sherpa-onnx-v${SHERPA_VERSION}-linux-${sarch}-${spackage}.tar.bz2"; then \
        sherpa_ok=1; \
      else echo "[runtime] WARN: sherpa 下载失败（网络不可达），跳过离线TTS，应用仍正常运行"; fi; \
    fi; \
    if [ "$sherpa_ok" = "1" ]; then \
      python3 /usr/local/lib/aide/verify-sherpa-archive.py pkg.tar.bz2 "sherpa-onnx-v${SHERPA_VERSION}-linux-${sarch}-${spackage}.tar.bz2" /sherpa-pkg/archive-digests.json || exit 1; \
      apt-get update -qq 2>/dev/null && apt-get install -y -qq bzip2 >/dev/null 2>&1 || true; \
      mkdir -p /sherpa-x; \
      if tar xjf pkg.tar.bz2 -C /sherpa-x 2>/dev/null; then \
        sherpa_dir="$(find /sherpa-x -maxdepth 1 -type d -name 'sherpa-onnx-*' 2>/dev/null | head -1)"; \
        if [ -n "$sherpa_dir" ] && [ -f "$sherpa_dir/bin/sherpa-onnx-offline-tts" ]; then \
          cp "$sherpa_dir/bin/sherpa-onnx-offline-tts" /usr/local/bin/sherpa-onnx-offline-tts; \
          cp -a "$sherpa_dir/lib/." /usr/local/lib/ 2>/dev/null || true; \
          ldconfig 2>/dev/null || true; \
          chmod +x /usr/local/bin/sherpa-onnx-offline-tts; \
          echo "[runtime] sherpa 安装成功"; \
        else echo "[runtime] WARN: sherpa 包内容异常，跳过"; fi; \
      else echo "[runtime] WARN: sherpa 解压失败，跳过"; fi; \
      rm -rf /sherpa-x /tmp/pkg.tar.bz2; \
    fi; \
    rm -rf /var/lib/apt/lists/*

# Install system dependencies before any application-generated assets.
# Open CJK glyph outlines for local CAD SVG rendering; license: Debian package copyright.
RUN sh /usr/local/lib/aide/apt-install-retry.sh fonts-wqy-zenhei=0.9.45-8 poppler-utils=22.12.0-2+deb12u3 \
    && mkdir -p /opt/aide/licenses/platform \
    && cp /usr/share/doc/fonts-wqy-zenhei/copyright /opt/aide/licenses/platform/wqy-zenhei-copyright \
    && cp /usr/share/doc/poppler-utils/copyright /opt/aide/licenses/platform/poppler-copyright \
    && chmod a+r /opt/aide/licenses/platform/*copyright \
    && rm -rf /var/lib/apt/lists/*
COPY scripts/install-office-preview.sh /usr/local/lib/aide/install-office-preview.sh
RUN sh /usr/local/lib/aide/install-office-preview.sh

# Open stroke-font source is hash-pinned; local original fonts stay in /data.
COPY docker/cad-fonts /opt/aide/cad-fonts
USER aide
RUN python3 -c 'import pathlib,json,hashlib; r=pathlib.Path("/opt/aide/cad-fonts"); m=json.loads((r/"source.json").read_text()); assert all(hashlib.sha256((r/n).read_bytes()).hexdigest()==v["sha256"] for n,v in m["files"].items())'
USER root

COPY --from=dwg-converter /opt/aide/dwg /opt/aide/dwg
COPY --from=build /opt/aide/licenses /opt/aide/licenses
COPY --from=node /usr/local/LICENSE /opt/aide/licenses/platform/node-LICENSE
COPY --from=toolchain /usr/local/go/LICENSE /opt/aide/licenses/platform/go-LICENSE
COPY --from=host-helpers /usr/local/bin/aide-message-relay /usr/local/bin/aide-message-relay
COPY --from=host-helpers /opt/aide-message-lan /opt/aide/message-lan
COPY --from=codex-host /opt/aide-host-components /opt/aide/host-components
COPY scripts/office /opt/aide/office-scripts
# Host checkouts may have private modes (for example after iCloud download).
RUN chmod -R a+rX /opt/aide/dwg /opt/aide/licenses /opt/aide/office-scripts

COPY --from=build /usr/local/bin/aide /usr/local/bin/aide
# Root-managed build identity; runtime upgrades may accept it only after readiness.
RUN sha256sum /usr/local/bin/aide > /usr/local/bin/aide.sha256 && chmod 0444 /usr/local/bin/aide.sha256

# 4) 元数据：源码哈希 label 供 aide.sh start 快捷路径比对；版本/环境/用户/健康检查
#    AIDE_SRC_SHA 由 aide.sh start 计算 cmd+internal+go.mod/go.sum/vendor 哈希后注入。
ARG AIDE_SRC_SHA=unknown
LABEL aide.srcsha="${AIDE_SRC_SHA}"
ENV AIDE_ADDR=0.0.0.0:8080 AIDE_WORKSPACE=/workspace AIDE_CONTEXT=/context AIDE_DATA=/data
USER aide
WORKDIR /workspace
EXPOSE 8080
HEALTHCHECK --interval=15s --timeout=3s --start-period=5s --retries=3 CMD curl -fsSk https://127.0.0.1:8080/healthz || exit 1
ENTRYPOINT ["/usr/local/bin/aide"]

FROM runtime-base AS runtime-release-image

# Source installations support Go debugging; distribution stays SDK-free.
FROM runtime-base AS runtime-source
COPY --from=toolchain /usr/local/go /usr/local/go
ENV AIDE_RUNTIME_PROFILE=source
LABEL aide.runtime-profile="source"

FROM runtime-${AIDE_RUNTIME_MODE} AS runtime
