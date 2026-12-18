#!/usr/bin/env bash
set -euo pipefail
PREFIX="${FASTEDA_PREFIX:-/opt/fasteda-drive}"
systemctl disable --now fasteda-drive.service 2>/dev/null || true
rm -f /etc/systemd/system/fasteda-drive.service
systemctl daemon-reload
rm -rf "$PREFIX"
echo "Removed service and $PREFIX (data/config under /var/lib and /etc kept)."
