#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

: "${OPS_HOST:?OPS_HOST is required}"
: "${OPS_DIR:?OPS_DIR is required}"
: "${IMAGE_TAG:?IMAGE_TAG is required (commit sha)}"

current_env=$(ssh "$OPS_HOST" "cd '$OPS_DIR' && grep -E '^(PLATFORM_IMAGE|MCP_SERVER_IMAGE|AGENT_IMAGE|WEB_IMAGE|PLATFORM_VERSION|PLATFORM_COMMIT|MCP_VERSION|MCP_COMMIT|AGENT_VERSION|AGENT_COMMIT)=' deploy/.env || true")

value_of() {
  printf '%s\n' "$current_env" | sed -n "s/^$1=//p" | head -n 1
}

image_repo() {
  printf '%s' "$1" | sed 's/:[^/:]*$//'
}

previous_platform_image=$(value_of PLATFORM_IMAGE)
previous_mcp_image=$(value_of MCP_SERVER_IMAGE)
previous_agent_image=$(value_of AGENT_IMAGE)
previous_web_image=$(value_of WEB_IMAGE)

[ -n "$previous_platform_image" ] || { echo "PLATFORM_IMAGE is missing from $OPS_DIR/deploy/.env" >&2; exit 1; }
[ -n "$previous_mcp_image" ] || { echo "MCP_SERVER_IMAGE is missing from $OPS_DIR/deploy/.env" >&2; exit 1; }
[ -n "$previous_agent_image" ] || { echo "AGENT_IMAGE is missing from $OPS_DIR/deploy/.env" >&2; exit 1; }
[ -n "$previous_web_image" ] || { echo "WEB_IMAGE is missing from $OPS_DIR/deploy/.env" >&2; exit 1; }

new_platform_image=${PLATFORM_IMAGE:-$(image_repo "$previous_platform_image"):$IMAGE_TAG}
new_mcp_image=${MCP_SERVER_IMAGE:-$(image_repo "$previous_mcp_image"):$IMAGE_TAG}
new_agent_image=${AGENT_IMAGE:-$(image_repo "$previous_agent_image"):$IMAGE_TAG}
new_web_image=${WEB_IMAGE:-$(image_repo "$previous_web_image"):$IMAGE_TAG}

wait_health() {
  ssh "$OPS_HOST" "cd '$OPS_DIR' && i=0; while [ \$i -lt 60 ]; do if curl -fsS http://127.0.0.1:8080/healthz >/dev/null 2>&1; then exit 0; fi; i=\$((i+1)); sleep 2; done; exit 1"
}

remote_apply() {
  ssh "$OPS_HOST" sh -s <<EOF
set -eu
cd '$OPS_DIR'
cp deploy/.env deploy/.env.release-backup
set_env() {
  key=\$1
  value=\$2
  if grep -q "^\$key=" deploy/.env; then
    sed -i "s|^\$key=.*|\$key=\$value|" deploy/.env
  else
    printf '%s=%s\n' "\$key" "\$value" >> deploy/.env
  fi
}
set_env PLATFORM_IMAGE '$new_platform_image'
set_env MCP_SERVER_IMAGE '$new_mcp_image'
set_env AGENT_IMAGE '$new_agent_image'
set_env WEB_IMAGE '$new_web_image'
set_env PLATFORM_VERSION '$IMAGE_TAG'
set_env PLATFORM_COMMIT '$IMAGE_TAG'
set_env MCP_VERSION '$IMAGE_TAG'
set_env MCP_COMMIT '$IMAGE_TAG'
set_env AGENT_VERSION '$IMAGE_TAG'
set_env AGENT_COMMIT '$IMAGE_TAG'
if [ "${PULL_IMAGES:-1}" = "1" ]; then
  docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env pull
fi
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env up -d --remove-orphans
EOF
}

remote_rollback() {
  ssh "$OPS_HOST" sh -s <<EOF
set -eu
cd '$OPS_DIR'
set_env() {
  key=\$1
  value=\$2
  if grep -q "^\$key=" deploy/.env; then
    sed -i "s|^\$key=.*|\$key=\$value|" deploy/.env
  else
    printf '%s=%s\n' "\$key" "\$value" >> deploy/.env
  fi
}
set_env PLATFORM_IMAGE '$previous_platform_image'
set_env MCP_SERVER_IMAGE '$previous_mcp_image'
set_env AGENT_IMAGE '$previous_agent_image'
set_env WEB_IMAGE '$previous_web_image'
set_env PLATFORM_VERSION '${previous_platform_version:-$IMAGE_TAG}'
set_env PLATFORM_COMMIT '${previous_platform_commit:-$IMAGE_TAG}'
set_env MCP_VERSION '${previous_mcp_version:-$IMAGE_TAG}'
set_env MCP_COMMIT '${previous_mcp_commit:-$IMAGE_TAG}'
set_env AGENT_VERSION '${previous_agent_version:-$IMAGE_TAG}'
set_env AGENT_COMMIT '${previous_agent_commit:-$IMAGE_TAG}'
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env up -d --remove-orphans
EOF
}

previous_platform_version=$(value_of PLATFORM_VERSION)
previous_platform_commit=$(value_of PLATFORM_COMMIT)
previous_mcp_version=$(value_of MCP_VERSION)
previous_mcp_commit=$(value_of MCP_COMMIT)
previous_agent_version=$(value_of AGENT_VERSION)
previous_agent_commit=$(value_of AGENT_COMMIT)

echo "deploying $IMAGE_TAG to $OPS_HOST"
if ! remote_apply; then
  echo "deployment failed; restoring previous images" >&2
  remote_rollback || true
  echo "rolled back to $previous_platform_image" >&2
  exit 1
fi

if ! wait_health; then
  echo "health check failed; restoring previous images" >&2
  remote_rollback || true
  wait_health || true
  echo "rolled back to $previous_platform_image" >&2
  exit 1
fi

if [ "${SKIP_SMOKE:-0}" != "1" ]; then
  : "${SMOKE_EMAIL:?SMOKE_EMAIL is required unless SKIP_SMOKE=1}"
  : "${SMOKE_PASSWORD:?SMOKE_PASSWORD is required unless SKIP_SMOKE=1}"
  smoke_base_url=${SMOKE_BASE_URL:-http://$OPS_HOST:8080}
  if ! BASE_URL="$smoke_base_url" SMOKE_EMAIL="$SMOKE_EMAIL" SMOKE_PASSWORD="$SMOKE_PASSWORD" sh "$root/scripts/smoke-auth.sh"; then
    echo "smoke test failed; restoring previous images" >&2
    remote_rollback || true
    wait_health || true
    echo "rolled back to $previous_platform_image" >&2
    exit 1
  fi
fi

ssh "$OPS_HOST" "cd '$OPS_DIR' && rm -f deploy/.env.release-backup"
echo "deployed $IMAGE_TAG successfully"
