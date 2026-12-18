#!/usr/bin/env bash
# Fasteda Drive 自解压一键运行程序（由 packaging/package.sh 生成）
set -euo pipefail

FASTEDA_VERSION="__FASTEDA_VERSION__"
FASTEDA_BUILD_ID="__FASTEDA_BUILD_ID__"
FASTEDA_ARCH="__FASTEDA_ARCH__"
FASTEDA_BUNDLE_MODE="__FASTEDA_BUNDLE_MODE__"

SELF="$(readlink -f "$0" 2>/dev/null || { d="$(cd "$(dirname "$0")" && pwd)"; echo "$d/$(basename "$0")"; })"

usage() {
  cat <<EOF
Fasteda Drive $FASTEDA_VERSION ($FASTEDA_ARCH, $FASTEDA_BUNDLE_MODE) 一键运行包

用法:
  $(basename "$0") [选项]

直接运行（零配置，开箱即用）:
  ./$(basename "$0")                     前台启动（默认监听 0.0.0.0:8080）
  ./$(basename "$0") --daemon            后台守护运行
  ./$(basename "$0") --port 9000         指定端口启动
  ./$(basename "$0") --stop              停止后台运行的实例
  ./$(basename "$0") --status            查看运行状态

系统服务安装（需 root / sudo）:
  sudo ./$(basename "$0") --install      安装并启动 systemd 服务

常用选项:
  --port <端口>              监听端口（默认 8080，等同 --listen 0.0.0.0:<端口>）
  --listen <地址:端口>       监听地址（默认 0.0.0.0:8080）
  --url <URL>                对外访问地址（如 http://192.168.1.10:8080）
  --data <目录>              数据目录（默认 ./fasteda-drive-data）
  --admin-email <邮箱>       初始管理员邮箱（默认 admin@fasteda.local）
  --admin-password <密码>    预设初始管理员密码（不填则在首次打开网页时引导设置）
  -d, --daemon               后台运行（日志写入 <数据目录>/fasteda.log）
  --stop                     停止后台服务
  --status                   查看后台服务状态
  --doctor                   运行健康自检
  --install                  安装为 systemd 系统服务（/opt/fasteda-drive）
  --extract-only <目录>      仅解压程序文件到指定目录，不启动
  --version                  显示版本与构建信息
  -h, --help                 显示此帮助
EOF
}

rand_hex() {
  local n="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "$n"
  else
    head -c "$n" /dev/urandom | od -An -tx1 | tr -d ' \n'
  fi
}

detect_lan_ip() {
  local ip=""
  if command -v hostname >/dev/null 2>&1; then
    ip="$(hostname -I 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i !~ /^127\./ && $i !~ /:/) {print $i; exit}}')"
  fi
  if [[ -z "$ip" ]] && command -v ip >/dev/null 2>&1; then
    ip="$(ip route get 1.1.1.1 2>/dev/null | awk '/src/ {for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}')"
  fi
  echo "$ip"
}

extract_payload() {
  local dest="$1"
  mkdir -p "$dest"
  local line
  line="$(awk '/^__FASTEDA_PAYLOAD_BELOW__$/ {print NR + 1; exit 0; }' "$SELF")"
  if [[ -z "$line" ]]; then
    echo "错误：安装包损坏（未找到内嵌载荷标记）" >&2
    exit 1
  fi
  tail -n +"$line" "$SELF" | tar -xz -C "$dest"
}

ensure_runtime() {
  local data_dir="$1"
  local rt_dir="$data_dir/.runtime"
  local cur_id=""
  [[ -f "$rt_dir/BUILD_ID" ]] && cur_id="$(cat "$rt_dir/BUILD_ID" 2>/dev/null || true)"

  if [[ "$cur_id" == "$FASTEDA_BUILD_ID" && -x "$rt_dir/bin/fasteda-drive" ]]; then
    return 0
  fi

  echo "==> 首次运行或版本升级，正在解压 Fasteda Drive 运行时到 $rt_dir ..."
  local tmp_dir="$data_dir/.runtime.tmp.$$"
  rm -rf "$tmp_dir"
  extract_payload "$tmp_dir"
  chmod +x "$tmp_dir/bin/fasteda-drive"
  rm -rf "$rt_dir"
  mv "$tmp_dir" "$rt_dir"

  # 同步静态资源到数据目录（不触碰数据库、blobs、fasteda.env）
  mkdir -p "$data_dir/web"
  rm -rf "$data_dir/web"/*
  cp -a "$rt_dir/web/." "$data_dir/web/"

  if [[ -d "$rt_dir/office-runtime" ]]; then
    rm -rf "$data_dir/office-runtime"
    cp -a "$rt_dir/office-runtime" "$data_dir/office-runtime"
  fi
  if [[ -d "$rt_dir/clients" ]]; then
    mkdir -p "$data_dir/clients"
    cp -a "$rt_dir/clients/." "$data_dir/clients/"
  fi
  echo "==> 解压完成。"
}

MODE="run"
DATA_DIR=""
PORT=""
LISTEN=""
PUBLIC_URL=""
ADMIN_EMAIL=""
ADMIN_PASSWORD=""
EXTRACT_DIR=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help) usage; exit 0 ;;
    --version) echo "Fasteda Drive $FASTEDA_VERSION ($FASTEDA_ARCH, $FASTEDA_BUNDLE_MODE, build $FASTEDA_BUILD_ID)"; exit 0 ;;
    -d|--daemon) MODE="daemon"; shift ;;
    --stop) MODE="stop"; shift ;;
    --status) MODE="status"; shift ;;
    --doctor) MODE="doctor"; shift ;;
    --install) MODE="install"; shift ;;
    --extract-only) MODE="extract"; EXTRACT_DIR="${2:?缺少目录参数}"; shift 2 ;;
    --data) DATA_DIR="${2:?缺少目录参数}"; shift 2 ;;
    --port) PORT="${2:?缺少端口参数}"; shift 2 ;;
    --listen) LISTEN="${2:?缺少监听地址参数}"; shift 2 ;;
    --url) PUBLIC_URL="${2:?缺少 URL 参数}"; shift 2 ;;
    --admin-email) ADMIN_EMAIL="${2:?缺少邮箱参数}"; shift 2 ;;
    --admin-password) ADMIN_PASSWORD="${2:?缺少密码参数}"; shift 2 ;;
    *) echo "未知选项: $1（使用 --help 查看帮助）" >&2; exit 2 ;;
  esac
done

if [[ "$MODE" == "extract" ]]; then
  echo "==> 正在解压到 $EXTRACT_DIR ..."
  extract_payload "$EXTRACT_DIR"
  echo "==> 完成：$EXTRACT_DIR"
  exit 0
fi

# 系统服务安装模式
if [[ "$MODE" == "install" ]]; then
  if [[ "$(id -u)" -ne 0 ]]; then
    echo "错误：--install 需要 root 权限，请使用 sudo 运行。" >&2
    exit 1
  fi
  PREFIX="${FASTEDA_PREFIX:-/opt/fasteda-drive}"
  DATA="${DATA_DIR:-${FASTEDA_DATA:-/var/lib/fasteda-drive}}"
  ETC="${FASTEDA_ETC:-/etc/fasteda-drive}"
  LOG="${FASTEDA_LOG:-/var/log/fasteda-drive}"
  SVC_LISTEN="${LISTEN:-${PORT:+0.0.0.0:$PORT}}"
  SVC_LISTEN="${SVC_LISTEN:-${FASTEDA_LISTEN:-0.0.0.0:8080}}"
  SVC_PORT="${SVC_LISTEN##*:}"
  SVC_URL="${PUBLIC_URL:-${FASTEDA_PUBLIC_URL:-http://127.0.0.1:$SVC_PORT}}"

  echo "==> 安装 Fasteda Drive $FASTEDA_VERSION 到 $PREFIX (数据目录 $DATA)"
  mkdir -p "$PREFIX/bin" "$DATA/blobs" "$DATA/web" "$ETC" "$LOG"

  TMP_EX="$(mktemp -d)"
  trap 'rm -rf "$TMP_EX"' EXIT
  extract_payload "$TMP_EX"

  install -m 0755 "$TMP_EX/bin/fasteda-drive" "$PREFIX/bin/fasteda-drive"
  rm -rf "$DATA/web"/*
  cp -a "$TMP_EX/web/." "$DATA/web/"
  if [[ -d "$TMP_EX/office-runtime" ]]; then
    echo "==> 安装内置 Office 运行时到 $DATA/office-runtime"
    rm -rf "$DATA/office-runtime"
    cp -a "$TMP_EX/office-runtime" "$DATA/office-runtime"
  fi
  if [[ -d "$TMP_EX/clients" ]]; then
    mkdir -p "$DATA/clients"
    cp -a "$TMP_EX/clients/." "$DATA/clients/"
  fi

  if [[ ! -f "$ETC/env" ]]; then
    SECRET="$(rand_hex 24)"
    OFFICE_SECRET="$(rand_hex 24)"
    umask 077
    cat > "$ETC/env" <<EOF
FASTEDA_LISTEN=$SVC_LISTEN
FASTEDA_PUBLIC_URL=$SVC_URL
FASTEDA_DATA_DIR=$DATA
FASTEDA_DATABASE_URL=sqlite://$DATA/fasteda.db
FASTEDA_JWT_SECRET=$SECRET
FASTEDA_ADMIN_EMAIL=${ADMIN_EMAIL:-admin@fasteda.local}
FASTEDA_ADMIN_PASSWORD=${ADMIN_PASSWORD:-}
FASTEDA_OFFICE_PROVIDER=builtin
FASTEDA_OFFICE_JWT_SECRET=$OFFICE_SECRET
FASTEDA_MOCK_DIRECTORY=false
FASTEDA_ALLOW_REGISTER=false
FASTEDA_STORAGE_ROOTS=
EOF
    chmod 600 "$ETC/env"
    echo "==> 已生成初始配置：$ETC/env (mode 600)"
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
  systemctl --no-pager -l status fasteda-drive.service | head -15 || true

  LAN_IP="$(detect_lan_ip)"
  echo
  echo "============================================================"
  echo "  Fasteda Drive 安装完成并已启动"
  echo "  本机访问: http://127.0.0.1:$SVC_PORT"
  [[ -n "$LAN_IP" ]] && echo "  局域网访问: http://$LAN_IP:$SVC_PORT"
  echo "  配置文件: $ETC/env"
  if [[ -z "${ADMIN_PASSWORD:-}" && ! -f "$DATA/fasteda.db" ]]; then
    echo "  初始设置: 请在浏览器打开上述地址，完成管理员账号和密码初始化"
  elif [[ -n "${ADMIN_PASSWORD:-}" ]]; then
    echo "  管理员邮箱: ${ADMIN_EMAIL:-admin@fasteda.local}（已通过参数预设密码）"
  fi
  echo "============================================================"
  exit 0
fi

# 便携模式（默认 ./fasteda-drive-data）
if [[ -z "$DATA_DIR" ]]; then
  DATA_DIR="$(pwd)/fasteda-drive-data"
fi
mkdir -p "$DATA_DIR"
DATA_DIR="$(cd "$DATA_DIR" && pwd)"
PID_FILE="$DATA_DIR/fasteda.pid"
LOG_FILE="$DATA_DIR/fasteda.log"
ENV_FILE="$DATA_DIR/fasteda.env"

if [[ "$MODE" == "stop" ]]; then
  if [[ -f "$PID_FILE" ]]; then
    PID="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$PID" ]] && kill -0 "$PID" 2>/dev/null; then
      kill "$PID"
      for _ in $(seq 1 20); do
        kill -0 "$PID" 2>/dev/null || break
        sleep 0.2
      done
      rm -f "$PID_FILE"
      echo "已停止 Fasteda Drive (PID $PID)。"
      exit 0
    fi
    rm -f "$PID_FILE"
  fi
  echo "未发现运行中的 Fasteda Drive 实例（$DATA_DIR）。"
  exit 0
fi

if [[ "$MODE" == "status" ]]; then
  if [[ -f "$PID_FILE" ]]; then
    PID="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$PID" ]] && kill -0 "$PID" 2>/dev/null; then
      echo "Fasteda Drive 正在运行 (PID $PID, 数据目录 $DATA_DIR)"
      exit 0
    fi
  fi
  echo "Fasteda Drive 未运行（数据目录 $DATA_DIR）。"
  exit 1
fi

ensure_runtime "$DATA_DIR"
BIN="$DATA_DIR/.runtime/bin/fasteda-drive"

# 首次运行自动生成持久化配置（JWT 密钥与默认参数）
if [[ ! -f "$ENV_FILE" ]]; then
  INIT_LISTEN="${LISTEN:-0.0.0.0:${PORT:-8080}}"
  INIT_PORT="${INIT_LISTEN##*:}"
  INIT_URL="${PUBLIC_URL:-http://127.0.0.1:$INIT_PORT}"
  SECRET="$(rand_hex 24)"
  OFFICE_SECRET="$(rand_hex 24)"
  OFFICE_PROV="builtin"
  [[ ! -d "$DATA_DIR/office-runtime" ]] && OFFICE_PROV="onlyoffice"
  umask 077
  cat > "$ENV_FILE" <<EOF
FASTEDA_LISTEN=$INIT_LISTEN
FASTEDA_PUBLIC_URL=$INIT_URL
FASTEDA_DATA_DIR=$DATA_DIR
FASTEDA_DATABASE_URL=sqlite://$DATA_DIR/fasteda.db
FASTEDA_JWT_SECRET=$SECRET
FASTEDA_ADMIN_EMAIL=${ADMIN_EMAIL:-admin@fasteda.local}
FASTEDA_OFFICE_PROVIDER=$OFFICE_PROV
FASTEDA_OFFICE_JWT_SECRET=$OFFICE_SECRET
FASTEDA_MOCK_DIRECTORY=false
FASTEDA_ALLOW_REGISTER=false
FASTEDA_STORAGE_ROOTS=
EOF
  chmod 600 "$ENV_FILE"
fi

set -a
# shellcheck disable=SC1090
source "$ENV_FILE"
set +a

# 命令行参数优先覆盖
[[ -n "$PORT" ]] && export FASTEDA_LISTEN="0.0.0.0:$PORT"
[[ -n "$LISTEN" ]] && export FASTEDA_LISTEN="$LISTEN"
EFF_PORT="${FASTEDA_LISTEN##*:}"
if [[ -n "$PUBLIC_URL" ]]; then
  export FASTEDA_PUBLIC_URL="$PUBLIC_URL"
elif [[ -n "$PORT" || -n "$LISTEN" ]]; then
  export FASTEDA_PUBLIC_URL="http://127.0.0.1:$EFF_PORT"
fi
export FASTEDA_DATA_DIR="$DATA_DIR"
export FASTEDA_DATABASE_URL="sqlite://$DATA_DIR/fasteda.db"
[[ -n "$ADMIN_EMAIL" ]] && export FASTEDA_ADMIN_EMAIL="$ADMIN_EMAIL"
[[ -n "$ADMIN_PASSWORD" ]] && export FASTEDA_ADMIN_PASSWORD="$ADMIN_PASSWORD"

if [[ "$MODE" == "doctor" ]]; then
  exec "$BIN" doctor
fi

FRESH_DB=0
[[ ! -f "$DATA_DIR/fasteda.db" ]] && FRESH_DB=1
LAN_IP="$(detect_lan_ip)"

print_banner() {
  echo "============================================================"
  echo "  Fasteda Drive $FASTEDA_VERSION 已启动"
  echo "  本机访问:   http://127.0.0.1:$EFF_PORT"
  [[ -n "$LAN_IP" ]] && echo "  局域网访问: http://$LAN_IP:$EFF_PORT"
  echo "  数据目录:   $DATA_DIR"
  echo "  配置文件:   $ENV_FILE"
  if [[ "$FRESH_DB" -eq 1 && -z "${FASTEDA_ADMIN_PASSWORD:-}" ]]; then
    echo "  初始设置:   首次运行，请在浏览器打开上述地址设置管理员账号和密码"
  elif [[ "$FRESH_DB" -eq 1 && -n "${FASTEDA_ADMIN_PASSWORD:-}" ]]; then
    echo "  管理员账号: ${FASTEDA_ADMIN_EMAIL:-admin@fasteda.local}（已使用预设密码初始化）"
  fi
  echo "============================================================"
}

if [[ "$MODE" == "daemon" ]]; then
  if [[ -f "$PID_FILE" ]]; then
    OLD_PID="$(cat "$PID_FILE" 2>/dev/null || true)"
    if [[ -n "$OLD_PID" ]] && kill -0 "$OLD_PID" 2>/dev/null; then
      echo "Fasteda Drive 已在运行 (PID $OLD_PID)。如需重启请先运行 --stop。"
      exit 0
    fi
  fi
  nohup "$BIN" serve >> "$LOG_FILE" 2>&1 < /dev/null &
  NEW_PID=$!
  echo "$NEW_PID" > "$PID_FILE"
  OK=0
  for _ in $(seq 1 40); do
    if ! kill -0 "$NEW_PID" 2>/dev/null; then
      echo "错误：服务启动失败，最近日志如下：" >&2
      tail -n 30 "$LOG_FILE" >&2 || true
      rm -f "$PID_FILE"
      exit 1
    fi
    if curl -fsS "http://127.0.0.1:$EFF_PORT/healthz" >/dev/null 2>&1; then
      OK=1
      break
    fi
    sleep 0.25
  done
  print_banner
  echo "  后台 PID:   $NEW_PID"
  echo "  日志文件:   $LOG_FILE"
  echo "  停止服务:   $0 --data \"$DATA_DIR\" --stop"
  [[ "$OK" -eq 0 ]] && echo "  提示：服务仍在初始化中，可查看日志 $LOG_FILE"
  exit 0
fi

print_banner
exec "$BIN" serve

exit 0
__FASTEDA_PAYLOAD_BELOW__
