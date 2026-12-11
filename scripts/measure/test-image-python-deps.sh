#!/usr/bin/env bash
# 给本地 Go 测试镜像补装测试所需的 Python 依赖：
# - scripts/office/*.py: python-docx / openpyxl / lxml / python-pptx
# - relay 代理脚本: cryptography、pypdf
# 用法：bash scripts/measure/test-image-python-deps.sh [镜像名]
# 默认镜像 aide-test:go-node；脚本会就地 commit 回同名镜像。
set -euo pipefail

IMAGE="${1:-aide-test:go-node}"
NAME="aide-test-pydeps-$$"

cleanup() { docker rm -f "$NAME" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker run --name "$NAME" "$IMAGE" bash -c '
  set -e
  apt-get update
  apt-get install -y --no-install-recommends python3-pip
  pip3 install --break-system-packages --no-cache-dir \
    python-docx==1.2.0 openpyxl==3.1.5 python-pptx==1.0.2 pypdf==6.19.0 cryptography lxml
  rm -rf /var/lib/apt/lists/*
  python3 -c "import docx, openpyxl, lxml, pptx, cryptography; print(\"test python deps ok\")"
'

docker commit "$NAME" "$IMAGE" >/dev/null
echo "已更新镜像 $IMAGE"
