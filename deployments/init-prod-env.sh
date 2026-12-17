#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${1:-${SCRIPT_DIR}/.env.prod}"

if [[ -f "${ENV_FILE}" ]]; then
  echo "[!] ${ENV_FILE} already exists. Refusing to overwrite existing secrets."
  echo "    (Overwriting FLUXGATE_CHANNEL_AES_KEY_HEX would make existing encrypted DB keys unreadable!)"
  exit 1
fi

rand_hex() {
  openssl rand -hex "$1"
}

MYSQL_ROOT_PASSWORD="$(rand_hex 16)"
REDIS_PASSWORD="$(rand_hex 16)"
FLUXGATE_JWT_SECRET="$(rand_hex 32)"
FLUXGATE_CHANNEL_AES_KEY_HEX="$(rand_hex 32)"
FLUXGATE_ADMIN_PASSWORD="$(rand_hex 12)"

umask 077
cat > "${ENV_FILE}" <<EOF
# Auto-generated FluxGate production secrets ($(date -u +"%Y-%m-%dT%H:%M:%SZ"))
# DO NOT commit this file to Git. Back up FLUXGATE_CHANNEL_AES_KEY_HEX safely!

SITE_ADDRESS=:80
TZ=Asia/Shanghai

FLUXGATE_IMAGE=fluxgate-server:local
FLUXGATE_WEB_IMAGE=fluxgate-web:local
GOPROXY=https://proxy.golang.org,direct

MYSQL_DATABASE=fluxgate
MYSQL_ROOT_PASSWORD=${MYSQL_ROOT_PASSWORD}

REDIS_PASSWORD=${REDIS_PASSWORD}

FLUXGATE_KAFKA_BROKERS=kafka:9092
FLUXGATE_KAFKA_USAGE_TOPIC=fluxgate.usage.events
KAFKA_CLUSTER_ID=4L6g3nShT-eMCtK--X86sw
KAFKA_HEAP_OPTS=-Xms512m -Xmx1024m

FLUXGATE_JWT_SECRET=${FLUXGATE_JWT_SECRET}
FLUXGATE_CHANNEL_AES_KEY_HEX=${FLUXGATE_CHANNEL_AES_KEY_HEX}
FLUXGATE_ADMIN_USERNAME=admin
FLUXGATE_ADMIN_PASSWORD=${FLUXGATE_ADMIN_PASSWORD}

FLUXGATE_LOG_LEVEL=info
FLUXGATE_LOG_FORMAT=json
EOF

chmod 600 "${ENV_FILE}"

echo "[OK] Generated ${ENV_FILE} (chmod 600)"
echo "------------------------------------------------------------"
echo "Admin Username : admin"
echo "Admin Password : ${FLUXGATE_ADMIN_PASSWORD}"
echo "------------------------------------------------------------"
echo "Save the Admin Password & FLUXGATE_CHANNEL_AES_KEY_HEX in a password manager."
