#!/usr/bin/env bash
# 前端构建：把 src/index.html + src/styles.css + src/app.js 组装为单文件 dist/index.html，
# 写入构建号，并在有 node 时检查 app.js 语法。构建号可由 FASTEDA_BUILD_ID 传入（package.sh 会传）。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$ROOT/../.." && pwd)"
BUILD_ID="${FASTEDA_BUILD_ID:-dev}"
mkdir -p "$ROOT/dist"
cd "$REPO/services/platform-core"
GOPROXY="${GOPROXY:-off}" \
  go run -buildvcs=false ./cmd/webbuild -src "$ROOT/src" -out "$ROOT/dist" -build "$BUILD_ID"
