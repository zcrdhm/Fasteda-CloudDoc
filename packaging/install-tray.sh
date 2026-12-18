#!/usr/bin/env bash
# Installs the Fasteda Drive sync client for the current user (Linux).
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN_SRC="${ROOT_DIR}/bin/fasteda-tray"
BIN_DST="${HOME}/.local/bin/fasteda-tray"
APP_DIR="${HOME}/.local/share/applications"

if [[ ! -x "${BIN_SRC}" ]]; then
  echo "[fasteda-tray] building binary..."
  (cd "${ROOT_DIR}/services/platform-core" && CGO_ENABLED=0 go build -buildvcs=false -o "${BIN_SRC}" ./cmd/fasteda-tray)
fi

mkdir -p "$(dirname "${BIN_DST}")" "${APP_DIR}"
# replace atomically so a running instance isn't broken mid-copy
install -m 0755 "${BIN_SRC}" "${BIN_DST}.new" && mv -f "${BIN_DST}.new" "${BIN_DST}"

cat > "${APP_DIR}/fasteda-tray.desktop" <<DESK
[Desktop Entry]
Type=Application
Name=Fasteda Drive 同步盘
Comment=Fasteda Drive 企业私有云盘双向同步客户端
Exec=${BIN_DST}
Icon=fasteda-drive
Terminal=false
Categories=Network;Utility;
DESK

# remove the legacy autostart entry, then let the binary register the current one
rm -f "${HOME}/.config/autostart/fasteda-tray.desktop"
"${BIN_DST}" install-autostart
"${BIN_DST}" install-desktop || true

echo "[fasteda-tray] installed to ${BIN_DST}"
if ! command -v secret-tool >/dev/null 2>&1; then
  echo "[fasteda-tray] 提示: 未找到 secret-tool(libsecret-tools)，登录凭据将保存在 0600 配置文件而非系统钥匙串。"
fi
echo "[fasteda-tray] GNOME 桌面需要启用 AppIndicator 扩展才能显示托盘图标（否则仍可使用 http://127.0.0.1:18099 控制面板）。"
echo "Run '${BIN_DST}' or open http://127.0.0.1:18099 after starting."
