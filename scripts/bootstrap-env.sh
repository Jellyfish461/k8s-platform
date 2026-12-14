#!/usr/bin/env sh
set -eu

root_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
env_file="$root_dir/deploy/.env"
example_file="$root_dir/deploy/.env.example"

if [ -e "$env_file" ]; then
  echo "deploy/.env already exists; leaving it untouched"
  exit 0
fi

random_hex() {
  openssl rand -hex 24
}

pg_password=$(random_hex)
redis_password=$(random_hex)
jwt_secret=$(random_hex)
mcp_internal_token=$(random_hex)
mcp_session_secret=$(random_hex)
agent_internal_token=$(random_hex)
notification_token_secret=$(random_hex)

sed \
  -e "s|__PG_PASSWORD__|$pg_password|g" \
  -e "s|__REDIS_PASSWORD__|$redis_password|g" \
  -e "s|__JWT_SECRET__|$jwt_secret|g" \
  -e "s|__MCP_INTERNAL_TOKEN__|$mcp_internal_token|g" \
  -e "s|__MCP_SESSION_JWT_SECRET__|$mcp_session_secret|g" \
  -e "s|__AGENT_INTERNAL_TOKEN__|$agent_internal_token|g" \
  -e "s|__NOTIFICATION_TOKEN_SECRET__|$notification_token_secret|g" \
  -e "s|__DEEPSEEK_API_KEY__|replace-locally|g" \
  -e "s|__EMBEDDING_API_KEY__|replace-locally|g" \
  "$example_file" > "$env_file"

chmod 600 "$env_file"
echo "created deploy/.env with generated platform credentials"
echo "open the web entry and create the first administrator account"
echo "set DEEPSEEK_API_KEY and EMBEDDING_API_KEY locally before enabling Agent diagnosis"
echo "set PLATFORM_KUBECONFIG_PATH to the business kubeconfig before compose up"
