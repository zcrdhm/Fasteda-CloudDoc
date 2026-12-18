#!/usr/bin/env bash
# Print / export env vars that wire Fasteda Drive to a local Document Server.
# Usage: eval "$(./packaging/office/wire-env.sh)"
set -euo pipefail

PORT="${FASTEDA_OO_PORT:-8088}"
PROVIDER="${FASTEDA_OFFICE_PROVIDER:-onlyoffice}"
JWT="${FASTEDA_OFFICE_JWT_SECRET:-office-secret}"
PUBLIC="${FASTEDA_PUBLIC_URL:-http://127.0.0.1:18088}"
INTERNAL="${FASTEDA_INTERNAL_URL:-http://host.docker.internal:18088}"

cat <<EOF
export FASTEDA_OFFICE_PROVIDER=${PROVIDER}
export FASTEDA_OFFICE_DS_URL=http://127.0.0.1:${PORT}
export FASTEDA_OFFICE_JWT_SECRET=${JWT}
export FASTEDA_PUBLIC_URL=${PUBLIC}
export FASTEDA_INTERNAL_URL=${INTERNAL}
EOF
