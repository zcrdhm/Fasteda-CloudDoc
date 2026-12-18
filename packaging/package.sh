#!/usr/bin/env bash
# Fasteda Drive 一键打包脚本：产出单文件自解压可执行程序 dist/fasteda-drive-linux-<arch>.run
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${FASTEDA_VERSION:-1.1.0}"
GOARCH="${TARGET_ARCH:-$(go env GOARCH 2>/dev/null || echo amd64)}"
BUNDLE_MODE="full"
SKIP_CLIENTS=0
OUT_PATH=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --lite) BUNDLE_MODE="lite"; SKIP_CLIENTS=1; shift ;;
    --no-clients) SKIP_CLIENTS=1; shift ;;
    --arch) GOARCH="${2:?缺少架构参数}"; shift 2 ;;
    --version) VERSION="${2:?缺少版本号参数}"; shift 2 ;;
    -o|--output) OUT_PATH="${2:?缺少输出路径}"; shift 2 ;;
    -h|--help)
      echo "用法: $0 [--lite] [--no-clients] [--arch amd64|arm64] [--version 1.1.0] [-o output.run]"
      exit 0
      ;;
    *) echo "未知参数: $1" >&2; exit 2 ;;
  esac
done

SUFFIX=""
[[ "$BUNDLE_MODE" == "lite" ]] && SUFFIX="-lite"
OUT_PATH="${OUT_PATH:-$ROOT/dist/fasteda-drive-linux-${GOARCH}${SUFFIX}.run}"

# 构建号：由源码内容 + 版本号 + 架构 + 模式决定（可复现：同样的源码得到同样的构建号）
BUILD_ID="$(
  {
    echo "$VERSION $GOARCH $BUNDLE_MODE"
    cd "$ROOT"
    find services/platform-core apps/web/src packaging/sfx-stub.sh \
      \( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' -o -path 'apps/web/src/*' -o -name 'sfx-stub.sh' \) -type f 2>/dev/null \
      | LC_ALL=C sort | xargs sha256sum
  } | sha256sum | awk '{print substr($1,1,16)}'
)"
export FASTEDA_BUILD_ID="$BUILD_ID"
VERSION_PKG="github.com/fasteda/drive/internal/version"
GO_LDFLAGS="-s -w -X ${VERSION_PKG}.Version=${VERSION} -X ${VERSION_PKG}.BuildID=${BUILD_ID}"

echo "==> [1/5] 构建前端界面 (build $BUILD_ID)"
"$ROOT/apps/web/build.sh"

if [[ "$BUNDLE_MODE" == "full" ]]; then
  echo "==> [2/5] 检查内置 Office 运行时"
  if [[ ! -f "$ROOT/apps/office-runtime/wasm/x2t/x2t.wasm" ]]; then
    "$ROOT/packaging/office/fetch-runtime.sh"
  else
    echo "    已存在 apps/office-runtime，跳过下载"
  fi
  # 完整包必须带上离线可编辑补丁，避免安装后只读/工具栏残缺
  chmod +x "$ROOT/packaging/office/patch-runtime.sh"
  "$ROOT/packaging/office/patch-runtime.sh" "$ROOT/apps/office-runtime"
else
  echo "==> [2/5] 轻量模式，跳过内置 Office 运行时"
fi

echo "==> [3/5] 编译静态服务端二进制 (linux/$GOARCH, CGO_ENABLED=0)"
mkdir -p "$ROOT/dist"
STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT
mkdir -p "$STAGE/bin" "$STAGE/web"

(
  cd "$ROOT/services/platform-core"
  GOOS=linux GOARCH="$GOARCH" CGO_ENABLED=0 \
    go build -buildvcs=false -trimpath -ldflags "$GO_LDFLAGS" \
    -o "$STAGE/bin/fasteda-drive" ./cmd/fasteda-drive
)
chmod +x "$STAGE/bin/fasteda-drive"
cp -a "$ROOT/apps/web/dist/." "$STAGE/web/"

if [[ "$BUNDLE_MODE" == "full" ]]; then
  echo "==> [4/5] 收集内置 Office 运行时与同步客户端"
  cp -a "$ROOT/apps/office-runtime" "$STAGE/office-runtime"
  if [[ "$SKIP_CLIENTS" -eq 0 ]]; then
    mkdir -p "$STAGE/clients"
    (
      cd "$ROOT/services/platform-core"
      GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o "$STAGE/clients/fasteda-tray-linux-amd64" ./cmd/fasteda-tray
      GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w" -o "$STAGE/clients/fasteda-tray-linux-arm64" ./cmd/fasteda-tray
      GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -buildvcs=false -trimpath -ldflags "-s -w -H=windowsgui" -o "$STAGE/clients/fasteda-tray-windows-amd64.exe" ./cmd/fasteda-tray
    )
  fi
else
  echo "==> [4/5] 轻量模式，跳过同步客户端"
fi

echo "$VERSION" > "$STAGE/VERSION"
# 构建指纹（用于升级时自动重解包、同版本秒启动）已在开头由源码计算
echo "$BUILD_ID" > "$STAGE/BUILD_ID"

echo "==> [5/5] 生成单文件自解压可执行程序: $OUT_PATH"
PAYLOAD_TGZ="$STAGE.tar.gz"
trap 'rm -rf "$STAGE" "$PAYLOAD_TGZ"' EXIT
(cd "$STAGE" && tar -cf - .) | gzip -1 > "$PAYLOAD_TGZ"

mkdir -p "$(dirname "$OUT_PATH")"
sed \
  -e "s|__FASTEDA_VERSION__|$VERSION|g" \
  -e "s|__FASTEDA_BUILD_ID__|$BUILD_ID|g" \
  -e "s|__FASTEDA_ARCH__|linux-$GOARCH|g" \
  -e "s|__FASTEDA_BUNDLE_MODE__|$BUNDLE_MODE|g" \
  "$ROOT/packaging/sfx-stub.sh" > "$OUT_PATH"
cat "$PAYLOAD_TGZ" >> "$OUT_PATH"
chmod +x "$OUT_PATH"

sha256sum "$OUT_PATH" > "${OUT_PATH}.sha256"
SIZE="$(du -h "$OUT_PATH" | awk '{print $1}')"

echo
echo "============================================================"
echo "  打包完成！"
echo "  输出文件: $OUT_PATH ($SIZE)"
echo "  校验文件: ${OUT_PATH}.sha256"
echo "  构建指纹: $BUILD_ID"
echo
echo "  用户直接运行: ./$(basename "$OUT_PATH")"
echo "  安装系统服务: sudo ./$(basename "$OUT_PATH") --install"
echo "============================================================"
