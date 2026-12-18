#!/usr/bin/env bash
# Install ONLYOFFICE Document Server as native systemd services (no Docker).
# Fasteda Drive only needs FASTEDA_OFFICE_DS_URL pointing at the DS HTTP port.
set -euo pipefail

JWT_SECRET="${FASTEDA_OFFICE_JWT_SECRET:-office-secret}"
DS_PORT="${FASTEDA_OO_PORT:-80}"
DRIVE_PUBLIC="${FASTEDA_PUBLIC_URL:-http://127.0.0.1:18088}"
DRIVE_INTERNAL="${FASTEDA_INTERNAL_URL:-http://127.0.0.1:18088}"

need_root() {
  if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
    echo "请用 root 运行：sudo $0" >&2
    exit 1
  fi
}

detect() {
  if [[ -f /etc/os-release ]]; then
    # shellcheck disable=SC1091
    . /etc/os-release
    echo "${ID:-unknown}"
  else
    echo unknown
  fi
}

install_rpm() {
  echo "==> RPM 系：安装 onlyoffice-documentserver（原生包）"
  if ! rpm -q onlyoffice-repo >/dev/null 2>&1; then
    yum install -y https://download.onlyoffice.com/repo/centos/main/noarch/onlyoffice-repo.noarch.rpm
  fi
  # RHEL8/衍生版：避免与 AppStream 的 Xvfb 冲突
  if [[ -f /etc/yum.repos.d/onlyoffice.repo ]] && ! grep -q 'excludepkgs=xorg-x11-server-Xvfb' /etc/yum.repos.d/onlyoffice.repo; then
    echo 'excludepkgs=xorg-x11-server-Xvfb,xorg-x11-server-common' >> /etc/yum.repos.d/onlyoffice.repo
  fi
  yum install -y onlyoffice-documentserver
  systemctl enable --now nginx || service nginx start || true
  echo
  echo "首次配置请交互执行（会初始化 PostgreSQL / RabbitMQ 等）："
  echo "  bash documentserver-configure"
  echo "JWT 建议与 Drive 一致：${JWT_SECRET}"
}

install_deb() {
  echo "==> DEB 系：安装 onlyoffice-documentserver（原生包）"
  apt-get update -y
  apt-get install -y gnupg ca-certificates curl
  mkdir -p /usr/share/keyrings
  curl -fsSL https://download.onlyoffice.com/GPG-KEY-ONLYOFFICE | gpg --dearmor -o /usr/share/keyrings/onlyoffice.gpg
  echo "deb [signed-by=/usr/share/keyrings/onlyoffice.gpg] https://download.onlyoffice.com/repo/debian squeeze main" \
    > /etc/apt/sources.list.d/onlyoffice.list
  apt-get update -y
  # 非交互 JWT（部分版本支持 debconf）
  echo "onlyoffice-documentserver onlyoffice-documentserver/ds-port string ${DS_PORT}" | debconf-set-selections || true
  echo "onlyoffice-documentserver onlyoffice-documentserver/jwt-enabled boolean true" | debconf-set-selections || true
  echo "onlyoffice-documentserver onlyoffice-documentserver/jwt-secret string ${JWT_SECRET}" | debconf-set-selections || true
  DEBIAN_FRONTEND=noninteractive apt-get install -y onlyoffice-documentserver
  systemctl enable --now nginx || true
}

wire_hint() {
  local url="http://127.0.0.1:${DS_PORT}"
  # 原生包默认常走 80；若改过端口请自行覆盖
  cat <<EOF

安装完成后，启动 Fasteda Drive 时导出：
  export FASTEDA_OFFICE_PROVIDER=onlyoffice
  export FASTEDA_OFFICE_DS_URL=${url}
  export FASTEDA_OFFICE_JWT_SECRET=${JWT_SECRET}
  export FASTEDA_PUBLIC_URL=${DRIVE_PUBLIC}
  export FASTEDA_INTERNAL_URL=${DRIVE_INTERNAL}

健康检查：
  curl -fsS \${FASTEDA_OFFICE_DS_URL}/healthcheck

说明：
  - Drive 本体始终是二进制 + systemd，不容器化。
  - Document Server 可用原生 RPM/DEB；容器只是可选部署方式。
  - 未装 DS 时，xlsx 仍可用内置表格编辑器；docx/pptx 需 DS 或下载。
EOF
}

main() {
  need_root
  local id
  id="$(detect)"
  case "$id" in
    rhel|centos|rocky|almalinux|ol|anolis|openEuler|euler)
      install_rpm
      ;;
    ubuntu|debian|linuxmint)
      install_deb
      ;;
    *)
      echo "未识别发行版（${id}）。请按官方文档安装原生包：" >&2
      echo "  https://helpcenter.onlyoffice.com/docs/installation/docs-community-install-centos.aspx" >&2
      echo "  https://helpcenter.onlyoffice.com/docs/installation/docs-community-install-ubuntu.aspx" >&2
      exit 1
      ;;
  esac
  wire_hint
}

main "$@"
