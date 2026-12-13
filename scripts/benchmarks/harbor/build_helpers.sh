#!/usr/bin/env bash
# Produce only trial-side executables. This does not start AIDE or Harbor.
set -euo pipefail
cd "$(dirname "$0")/../../.."
pkg=scripts/benchmarks/harbor/filebridge
for arch in arm64 amd64; do
    args=(build -mod=vendor -trimpath -ldflags="-s -w" -o "$pkg/linux-$arch" "./$pkg")
    if command -v go >/dev/null; then
        GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go "${args[@]}"
    else
        docker run --rm --network=none --pull=never \
            -v "$PWD/go.mod:/workspace/go.mod:ro" -v "$PWD/go.sum:/workspace/go.sum:ro" \
            -v "$PWD/vendor:/workspace/vendor:ro" -v "$PWD/$pkg:/workspace/$pkg" \
            -w /workspace -e GOARCH="$arch" -e GOOS=linux -e CGO_ENABLED=0 \
            golang:1.26 go "${args[@]}"
    fi
done
