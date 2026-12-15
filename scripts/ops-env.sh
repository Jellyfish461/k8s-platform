# shellcheck shell=sh

ops_host=${OPS_HOST:-k8s-ops}
ops_dir=${OPS_DIR:-/home/admin1/k8s-platform}

value_from_ops_env() {
  key=$1
  printf '%s\n' "$ops_env" | sed -n "s/^$key=//p" | head -n 1
}

if [ -z "${PLATFORM_ADMIN_EMAIL:-}" ] || [ -z "${PLATFORM_ADMIN_PASSWORD:-}" ] || [ -z "${PLATFORM_INTERNAL_TOKEN:-}${MCP_INTERNAL_TOKEN:-}" ]; then
  ops_env=$(ssh "$ops_host" "cd '$ops_dir' && grep -E '^(PLATFORM_ADMIN_EMAIL|PLATFORM_ADMIN_PASSWORD|MCP_INTERNAL_TOKEN)=' deploy/.env")
  if [ -z "${PLATFORM_ADMIN_EMAIL:-}" ]; then
    PLATFORM_ADMIN_EMAIL=$(value_from_ops_env PLATFORM_ADMIN_EMAIL)
  fi
  if [ -z "${PLATFORM_ADMIN_PASSWORD:-}" ]; then
    PLATFORM_ADMIN_PASSWORD=$(value_from_ops_env PLATFORM_ADMIN_PASSWORD)
  fi
  if [ -z "${PLATFORM_INTERNAL_TOKEN:-}" ]; then
    PLATFORM_INTERNAL_TOKEN=$(value_from_ops_env MCP_INTERNAL_TOKEN)
  fi
fi

if [ -z "${PLATFORM_BASE_URL:-}" ]; then
  ops_ip=$(ssh -G "$ops_host" | awk '$1 == "hostname" { print $2; exit }')
  PLATFORM_BASE_URL="http://$ops_ip:8080"
fi

: "${PLATFORM_ADMIN_EMAIL:?platform admin email is required}"
: "${PLATFORM_ADMIN_PASSWORD:?platform admin password is required}"
: "${PLATFORM_INTERNAL_TOKEN:?platform internal token is required}"

export PLATFORM_BASE_URL
export PLATFORM_ADMIN_EMAIL
export PLATFORM_ADMIN_PASSWORD
export PLATFORM_INTERNAL_TOKEN
export MCP_INTERNAL_TOKEN=${MCP_INTERNAL_TOKEN:-$PLATFORM_INTERNAL_TOKEN}
