#!/usr/bin/env bash
# Atomic remote rollout script for FluxGate on GCE VM.
# Executed by GitHub Actions over SSH (or manually on the VM).
#
# Required env vars:
#   SERVER_IMAGE   - e.g. ghcr.io/<owner>/fluxgate-server:sha-xxxxxxx
#   WEB_IMAGE      - e.g. ghcr.io/<owner>/fluxgate-web:sha-xxxxxxx
# Optional env vars:
#   DEPLOY_DIR     - default: /opt/fluxgate
#   TARGET_SHA     - git commit SHA to sync compose/Caddyfile from origin
#   GHCR_USERNAME  - GitHub username/actor for GHCR login & private repo fetch
#   GHCR_TOKEN     - ephemeral GITHUB_TOKEN for GHCR pull & private repo fetch

set -euo pipefail

DEPLOY_DIR="${DEPLOY_DIR:-/opt/fluxgate}"
ENV_FILE="${DEPLOY_DIR}/deployments/.env.prod"
COMPOSE_FILE="${DEPLOY_DIR}/deployments/docker-compose.prod.yml"
LOCK_FILE="/tmp/fluxgate-deploy.lock"

: "${SERVER_IMAGE:?SERVER_IMAGE is required}"
: "${WEB_IMAGE:?WEB_IMAGE is required}"

if [[ ! -d "${DEPLOY_DIR}/.git" ]]; then
  echo "[ERROR] ${DEPLOY_DIR} is not a git repository" >&2
  exit 1
fi
if [[ ! -f "${ENV_FILE}" ]]; then
  echo "[ERROR] Missing ${ENV_FILE}. Run deployments/init-prod-env.sh first." >&2
  exit 1
fi

# Prevent overlapping deployments
exec 9>"${LOCK_FILE}"
if ! flock -n 9; then
  echo "[ERROR] Another FluxGate deployment is currently in progress." >&2
  exit 1
fi

ASKPASS_SCRIPT=""
LOGGED_IN_GHCR=0

cleanup() {
  if [[ -n "${ASKPASS_SCRIPT}" && -f "${ASKPASS_SCRIPT}" ]]; then
    rm -f "${ASKPASS_SCRIPT}"
  fi
  if [[ "${LOGGED_IN_GHCR}" -eq 1 ]]; then
    docker logout ghcr.io >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

cd "${DEPLOY_DIR}"

# 1) Sync compose, Caddyfile, and migrations without touching gitignored .env.prod
if [[ -n "${TARGET_SHA:-}" ]]; then
  echo "==> [1/6] Syncing repository metadata to ${TARGET_SHA}"
  if [[ -n "${GHCR_TOKEN:-}" ]]; then
    ASKPASS_SCRIPT="$(mktemp /tmp/fluxgate-askpass.XXXXXX)"
    chmod 700 "${ASKPASS_SCRIPT}"
    cat > "${ASKPASS_SCRIPT}" <<'EOF'
#!/usr/bin/env bash
case "$1" in
  *Username*) printf '%s\n' "x-access-token" ;;
  *Password*) printf '%s\n' "${GHCR_TOKEN}" ;;
esac
EOF
    GIT_TERMINAL_PROMPT=0 GIT_ASKPASS="${ASKPASS_SCRIPT}" git fetch origin "${TARGET_SHA}" </dev/null \
      || GIT_TERMINAL_PROMPT=0 GIT_ASKPASS="${ASKPASS_SCRIPT}" git fetch origin master </dev/null
  else
    GIT_TERMINAL_PROMPT=0 git fetch origin "${TARGET_SHA}" </dev/null \
      || GIT_TERMINAL_PROMPT=0 git fetch origin master </dev/null
  fi
  git checkout -f -B master "${TARGET_SHA}" </dev/null
fi

# 2) Authenticate to GHCR with ephemeral token if provided
if [[ -n "${GHCR_TOKEN:-}" ]]; then
  echo "==> [2/6] Logging into ghcr.io"
  printf '%s' "${GHCR_TOKEN}" | docker login ghcr.io -u "${GHCR_USERNAME:-x-access-token}" --password-stdin >/dev/null
  LOGGED_IN_GHCR=1
else
  echo "==> [2/6] Skipping ghcr.io login (no GHCR_TOKEN supplied)"
fi

get_env_val() {
  local key="$1"
  grep -E "^${key}=" "${ENV_FILE}" | tail -n 1 | cut -d= -f2- || true
}

set_env_val() {
  local key="$1"
  local val="$2"
  local tmp
  tmp="$(mktemp "${ENV_FILE}.tmp.XXXXXX")"
  chmod 600 "${tmp}"
  if grep -qE "^${key}=" "${ENV_FILE}"; then
    awk -v k="${key}" -v v="${val}" '
      BEGIN { replaced = 0 }
      $0 ~ ("^" k "=") && !replaced { print k "=" v; replaced = 1; next }
      { print }
    ' "${ENV_FILE}" > "${tmp}"
  else
    cat "${ENV_FILE}" > "${tmp}"
    printf '\n%s=%s\n' "${key}" "${val}" >> "${tmp}"
  fi
  mv "${tmp}" "${ENV_FILE}"
  chmod 600 "${ENV_FILE}"
}

PREV_SERVER_IMAGE="$(get_env_val FLUXGATE_IMAGE)"
PREV_WEB_IMAGE="$(get_env_val FLUXGATE_WEB_IMAGE)"
SITE_ADDR="$(get_env_val SITE_ADDRESS)"

echo "==> [3/6] Pulling new images"
echo "    Server : ${SERVER_IMAGE} (prev: ${PREV_SERVER_IMAGE:-none})"
echo "    Web    : ${WEB_IMAGE} (prev: ${PREV_WEB_IMAGE:-none})"

set_env_val "FLUXGATE_IMAGE" "${SERVER_IMAGE}"
set_env_val "FLUXGATE_WEB_IMAGE" "${WEB_IMAGE}"

if ! docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" pull fluxgate web </dev/null; then
  echo "[ERROR] Image pull failed; restoring previous .env.prod image tags." >&2
  [[ -n "${PREV_SERVER_IMAGE}" ]] && set_env_val "FLUXGATE_IMAGE" "${PREV_SERVER_IMAGE}"
  [[ -n "${PREV_WEB_IMAGE}" ]] && set_env_val "FLUXGATE_WEB_IMAGE" "${PREV_WEB_IMAGE}"
  exit 1
fi

echo "==> [4/6] Rolling out fluxgate & web containers (DB/Redis/Kafka untouched)"
docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" up -d --no-build --no-deps fluxgate web </dev/null
# Single-file bind mounts retain the old inode across git checkout; recreate caddy when Caddyfile diverges.
HOST_CADDY_SUM="$(sha256sum "${DEPLOY_DIR}/deployments/Caddyfile" | awk '{print $1}')"
CONT_CADDY_SUM="$(docker exec fluxgate-caddy sha256sum /etc/caddy/Caddyfile 2>/dev/null | awk '{print $1}' || true)"
if [[ "${HOST_CADDY_SUM}" != "${CONT_CADDY_SUM}" ]]; then
  echo "    Caddyfile changed on host; recreating fluxgate-caddy to refresh bind-mount inode"
  docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" up -d --no-build --no-deps --force-recreate caddy </dev/null
else
  docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" up -d --no-build --no-deps caddy </dev/null
  docker exec fluxgate-caddy caddy reload --config /etc/caddy/Caddyfile >/dev/null 2>&1 || true
fi

check_health() {
  docker exec fluxgate-server wget -qO- http://127.0.0.1:8080/healthz 2>/dev/null | grep -q '"status":"ok"' || return 1
  docker exec fluxgate-server wget -qO- http://127.0.0.1:8080/readyz  2>/dev/null | grep -q '"status":"ready"' || return 1
  docker exec fluxgate-web node -e "fetch('http://127.0.0.1:3000/login').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))" >/dev/null 2>&1 || return 1
  if [[ "${SITE_ADDR:-:80}" == ":80" ]]; then
    curl -fsS http://127.0.0.1/healthz 2>/dev/null | grep -q '"status":"ok"' || return 1
    curl -fsS -o /dev/null http://127.0.0.1/login 2>/dev/null || return 1
  fi
  return 0
}

echo "==> [5/6] Waiting for post-deploy health checks (timeout 60s)"
HEALTHY=0
for i in $(seq 1 30); do
  if check_health; then
    HEALTHY=1
    echo "    [OK] All health checks passed on attempt ${i}"
    break
  fi
  sleep 2
done

if [[ "${HEALTHY}" -ne 1 ]]; then
  echo "[ERROR] Health checks failed after rollout!" >&2
  echo "--- fluxgate-server logs ---" >&2
  docker logs --tail 60 fluxgate-server >&2 || true
  echo "--- fluxgate-web logs ---" >&2
  docker logs --tail 40 fluxgate-web >&2 || true

  if [[ -n "${PREV_SERVER_IMAGE}" && -n "${PREV_WEB_IMAGE}" ]]; then
    echo "==> Rolling back to previous images: ${PREV_SERVER_IMAGE} & ${PREV_WEB_IMAGE}" >&2
    set_env_val "FLUXGATE_IMAGE" "${PREV_SERVER_IMAGE}"
    set_env_val "FLUXGATE_WEB_IMAGE" "${PREV_WEB_IMAGE}"
    docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" up -d --no-build --no-deps fluxgate web </dev/null || true
  fi
  exit 1
fi

echo "==> [6/6] Pruning stale images (>72h) & printing status"
docker image prune -f --filter "until=72h" >/dev/null 2>&1 || true
docker compose --env-file "${ENV_FILE}" -f "${COMPOSE_FILE}" ps
echo "[DONE] FluxGate rollout succeeded (${SERVER_IMAGE})"
