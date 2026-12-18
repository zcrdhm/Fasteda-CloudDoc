#!/usr/bin/env bash
# 获取「内置 Office 运行时」（OnlyOffice web-apps + sdkjs + x2t WebAssembly），放到 apps/office-runtime。
# 只在开发/打包机上执行一次；运行时不需要联网，也不需要 Docker / Document Server。
#
#   FASTEDA_OFFICE_RUNTIME_PKG   npm 包（默认 onlyoffice-web-local@1.0.2）
#   NPM_REGISTRY                 默认 https://registry.npmmirror.com（国内），可改为 https://registry.npmjs.org
#
# 许可：运行时内核为 OnlyOffice（AGPL-3.0）；见 apps/office-runtime/LICENSE。
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
DEST="$ROOT/apps/office-runtime"
PKG="${FASTEDA_OFFICE_RUNTIME_PKG:-onlyoffice-web-local@1.0.2}"
REG="${NPM_REGISTRY:-https://registry.npmmirror.com}"

if [[ -f "$DEST/wasm/x2t/x2t.wasm" && "${1:-}" != "--force" ]]; then
  echo "office-runtime 已就绪：$DEST（--force 可重新获取）"
  exit 0
fi
command -v npm >/dev/null || { echo "需要 npm 来下载运行时包（仅打包机需要）" >&2; exit 1; }

TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
echo "==> 下载 $PKG（约 95MB）…"
( cd "$TMP" && npm pack "$PKG" --registry "$REG" --silent >/dev/null )
tar -xzf "$TMP"/*.tgz -C "$TMP"
SRC="$TMP/package/dist"
for d in web-apps sdkjs wasm fonts; do
  [[ -d "$SRC/$d" ]] || { echo "包结构不符合预期：缺少 dist/$d" >&2; exit 1; }
done
rm -rf "$DEST"; mkdir -p "$DEST"
for d in web-apps sdkjs wasm fonts img; do [[ -d "$SRC/$d" ]] && cp -a "$SRC/$d" "$DEST/"; done
cp "$TMP/package/LICENSE" "$DEST/LICENSE"
echo "$PKG" > "$DEST/VERSION"
# 离线 WASM 可编辑补丁（许可证注入 / rights 回落 / _offline_ 标记）
chmod +x "$ROOT/packaging/office/patch-runtime.sh"
"$ROOT/packaging/office/patch-runtime.sh" "$DEST"
echo "==> 完成：$DEST（$(du -sh "$DEST" | cut -f1)）"
