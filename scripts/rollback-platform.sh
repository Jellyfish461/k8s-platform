#!/usr/bin/env sh
set -eu

: "${OPS_HOST:?OPS_HOST is required}"
: "${OPS_DIR:?OPS_DIR is required}"
: "${IMAGE_TAG:?IMAGE_TAG is required (explicit rollback target)}"

current_env=$(ssh "$OPS_HOST" "cd '$OPS_DIR' && grep -E '^(PLATFORM_IMAGE|MCP_SERVER_IMAGE|AGENT_IMAGE|WEB_IMAGE)=' deploy/.env || true")

value_of() {
  printf '%s\n' "$current_env" | sed -n "s/^$1=//p" | head -n 1
}

image_repo() {
  printf '%s' "$1" | sed 's/:[^/:]*$//'
}

platform_image=${PLATFORM_IMAGE:-$(image_repo "$(value_of PLATFORM_IMAGE)"):$IMAGE_TAG}
mcp_image=${MCP_SERVER_IMAGE:-$(image_repo "$(value_of MCP_SERVER_IMAGE)"):$IMAGE_TAG}
agent_image=${AGENT_IMAGE:-$(image_repo "$(value_of AGENT_IMAGE)"):$IMAGE_TAG}
web_image=${WEB_IMAGE:-$(image_repo "$(value_of WEB_IMAGE)"):$IMAGE_TAG}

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
set_env PLATFORM_IMAGE '$platform_image'
set_env MCP_SERVER_IMAGE '$mcp_image'
set_env AGENT_IMAGE '$agent_image'
set_env WEB_IMAGE '$web_image'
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

ssh "$OPS_HOST" "cd '$OPS_DIR' && i=0; while [ \$i -lt 60 ]; do if curl -fsS http://127.0.0.1:8080/healthz >/dev/null 2>&1; then exit 0; fi; i=\$((i+1)); sleep 2; done; exit 1"
echo "rolled back to $IMAGE_TAG"
