#!/usr/bin/env bash
# Start OnlyOffice Document Server via Docker/Podman (optional path).
# Prefer native packages? use: packaging/office/install-onlyoffice-native.sh
# Fasteda Drive itself stays non-container (systemd binary) either way.
set -euo pipefail

NAME="${FASTEDA_OO_NAME:-fasteda-onlyoffice}"
PORT="${FASTEDA_OO_PORT:-8088}"
JWT_SECRET="${FASTEDA_OFFICE_JWT_SECRET:-office-secret}"
# Default to DaoCloud mirror (docker.io often times out in CN).
IMAGE="${FASTEDA_OO_IMAGE:-docker.m.daocloud.io/onlyoffice/documentserver:latest}"
DRIVE_PUBLIC="${FASTEDA_PUBLIC_URL:-http://127.0.0.1:18088}"
DRIVE_INTERNAL="${FASTEDA_INTERNAL_URL:-http://host.docker.internal:18088}"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker/podman not found. Install Docker or deploy OnlyOffice via vendor packages, then set FASTEDA_OFFICE_DS_URL." >&2
  exit 1
fi

if docker ps -a --format '{{.Names}}' 2>/dev/null | grep -qx "$NAME"; then
  echo "Container $NAME exists — restarting…"
  docker start "$NAME" >/dev/null
else
  echo "Pulling/starting OnlyOffice Document Server on :$PORT from $IMAGE …"
  docker pull "$IMAGE" || true
  docker run -d --name "$NAME" \
    -p "${PORT}:80" \
    -e JWT_ENABLED=true \
    -e JWT_SECRET="$JWT_SECRET" \
    -e JWT_HEADER=Authorization \
    --restart unless-stopped \
    --add-host=host.docker.internal:host-gateway \
    "$IMAGE"
fi

echo
echo "Waiting for Document Server health…"
for i in $(seq 1 90); do
  if curl -fsS "http://127.0.0.1:${PORT}/healthcheck" >/dev/null 2>&1; then
    echo "OnlyOffice is ready: http://127.0.0.1:${PORT}"
    echo
    echo "Export these when starting Fasteda Drive:"
    echo "  export FASTEDA_OFFICE_PROVIDER=onlyoffice"
    echo "  export FASTEDA_OFFICE_DS_URL=http://127.0.0.1:${PORT}"
    echo "  export FASTEDA_OFFICE_JWT_SECRET=${JWT_SECRET}"
    echo "  export FASTEDA_PUBLIC_URL=${DRIVE_PUBLIC}"
    echo "  export FASTEDA_INTERNAL_URL=${DRIVE_INTERNAL}"
    exit 0
  fi
  sleep 3
done
echo "Timed out waiting for healthcheck. Check: docker logs $NAME" >&2
exit 1
