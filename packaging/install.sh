#!/usr/bin/env bash
# Fasteda Drive one-click installer (non-container, systemd)
set -euo pipefail

PROFILE="${1:-all-in-one}"
PREFIX="${FASTEDA_PREFIX:-/opt/fasteda-drive}"
DATA="${FASTEDA_DATA:-/var/lib/fasteda-drive}"
ETC="${FASTEDA_ETC:-/etc/fasteda-drive}"
LOG="${FASTEDA_LOG:-/var/log/fasteda-drive}"
LISTEN="${FASTEDA_LISTEN:-127.0.0.1:8080}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

echo "==> Fasteda Drive installer (profile=$PROFILE)"
echo "    prefix=$PREFIX data=$DATA"

if [[ "$(id -u)" -ne 0 ]]; then
  echo "Please run as root (sudo)" >&2
  exit 1
fi

mkdir -p "$PREFIX/bin" "$DATA/blobs" "$DATA/web" "$ETC" "$LOG"

BIN_SRC=""
if [[ -x "$ROOT/dist/fasteda-drive" ]]; then
  BIN_SRC="$ROOT/dist/fasteda-drive"
elif [[ -x "$ROOT/services/platform-core/dist/fasteda-drive" ]]; then
  BIN_SRC="$ROOT/services/platform-core/dist/fasteda-drive"
elif [[ -x "$ROOT/services/platform-core/bin/fasteda-drive" ]]; then
  BIN_SRC="$ROOT/services/platform-core/bin/fasteda-drive"
else
  echo "Binary not found. Run: make build" >&2
  exit 1
fi
install -m 0755 "$BIN_SRC" "$PREFIX/bin/fasteda-drive"

if [[ -d "$ROOT/apps/web/dist" ]]; then
  cp -a "$ROOT/apps/web/dist/." "$DATA/web/"
fi

# 内置 Office 编辑器（浏览器内运行，无需 Document Server / Docker）
if [[ -f "$ROOT/apps/office-runtime/wasm/x2t/x2t.wasm" ]]; then
  echo "==> 安装内置 Office 运行时到 $DATA/office-runtime"
  rm -rf "$DATA/office-runtime"
  cp -a "$ROOT/apps/office-runtime" "$DATA/office-runtime"
else
  echo "!! 未找到 apps/office-runtime：Word/PPT 在线编辑不可用。请先在项目根目录执行 make office-runtime" >&2
fi

rand_hex() {
  openssl rand -hex "$1" 2>/dev/null || head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'
}

if [[ ! -f "$ETC/env" ]]; then
  SECRET=$(rand_hex 24)
  OFFICE_SECRET=$(rand_hex 24)
  ADMIN_PASS=$(rand_hex 12)
  umask 077
  cat > "$ETC/env" <<EOF
FASTEDA_LISTEN=$LISTEN
FASTEDA_PUBLIC_URL=http://127.0.0.1:8080
FASTEDA_DATA_DIR=$DATA
FASTEDA_DATABASE_URL=sqlite://$DATA/fasteda.db
FASTEDA_JWT_SECRET=$SECRET
FASTEDA_ADMIN_EMAIL=admin@fasteda.local
FASTEDA_ADMIN_PASSWORD=$ADMIN_PASS
FASTEDA_OFFICE_PROVIDER=builtin
FASTEDA_OFFICE_JWT_SECRET=$OFFICE_SECRET
FASTEDA_MOCK_DIRECTORY=false
FASTEDA_ALLOW_REGISTER=false
# 管理员可在此目录范围内添加存储位置（NAS/NFS/SMB 挂载点等），多个用逗号分隔；留空则仅允许 <数据目录>/storages
FASTEDA_STORAGE_ROOTS=
EOF
  chmod 600 "$ETC/env"
  echo "Generated initial credentials in $ETC/env (mode 600)."
fi

cat > /etc/systemd/system/fasteda-drive.service <<EOF
[Unit]
Description=Fasteda Drive
After=network.target

[Service]
Type=simple
EnvironmentFile=$ETC/env
WorkingDirectory=$DATA
ExecStart=$PREFIX/bin/fasteda-drive serve
Restart=on-failure
RestartSec=3
LimitNOFILE=65535
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ProtectKernelTunables=true
ProtectControlGroups=true
ReadWritePaths=$DATA $LOG

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now fasteda-drive.service
sleep 1
set -a
# shellcheck disable=SC1090
source "$ETC/env"
set +a
"$PREFIX/bin/fasteda-drive" doctor || true
systemctl --no-pager -l status fasteda-drive.service | head -20 || true

echo
echo "Install complete."
echo "  UI:     http://127.0.0.1:8080/ (front with TLS reverse proxy for external access)"
echo "  Env:    $ETC/env (mode 600)"
echo "  Doctor: set -a; source $ETC/env; set +a; $PREFIX/bin/fasteda-drive doctor"
