#!/usr/bin/env bash
# 编译 zedge Go 后端到 bin/zws-server（Linux 薄封装；Windows 用 scripts/build.bat 或 README 命令）。
# 环境变量：VERSION（默认 git describe / dev）、GOOS / GOARCH（交叉编译目标，留空=当前平台）。
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
BIN_EXT=""
[ "${GOOS:-}" = "windows" ] && BIN_EXT=".exe"
mkdir -p bin

CGO_ENABLED=0 go build -tags plugaccess -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o "bin/zws-server$BIN_EXT" ./cmd/server
echo "[build] bin/zws-server$BIN_EXT ($VERSION)"
