#!/usr/bin/env bash
# Start Collabora Online (CODE) as a companion Document Server.
set -euo pipefail

NAME="${FASTEDA_COOL_NAME:-fasteda-collabora}"
PORT="${FASTEDA_COOL_PORT:-9980}"
IMAGE="${FASTEDA_COOL_IMAGE:-docker.m.daocloud.io/collabora/code:latest}"
DOMAIN="${FASTEDA_COOL_DOMAIN:-.*}"
DRIVE_PUBLIC="${FASTEDA_PUBLIC_URL:-http://127.0.0.1:18088}"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker/podman not found." >&2
  exit 1
fi

if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$NAME"; then
  echo "Container $NAME exists — restarting…"
  docker start "$NAME" >/dev/null
else
  echo "Pulling/starting Collabora CODE on :$PORT …"
  docker pull "$IMAGE" || true
  docker run -d --name "$NAME" \
    -p "${PORT}:9980" \
    -e "domain=${DOMAIN}" \
    -e "extra_params=--o:ssl.enable=false --o:ssl.termination=true" \
    --restart unless-stopped \
    --cap-add MKNOD \
    "$IMAGE"
fi

echo "Waiting for Collabora…"
for i in $(seq 1 60); do
  if curl -fsS "http://127.0.0.1:${PORT}/hosting/discovery" >/dev/null 2>&1; then
    echo "Collabora ready: http://127.0.0.1:${PORT}"
    echo "  export FASTEDA_OFFICE_PROVIDER=collabora"
    echo "  export FASTEDA_OFFICE_DS_URL=http://127.0.0.1:${PORT}"
    echo "  export FASTEDA_PUBLIC_URL=${DRIVE_PUBLIC}"
    exit 0
  fi
  sleep 3
done
echo "Timed out. Check: docker logs $NAME" >&2
exit 1
