#!/usr/bin/env sh
set -eu

root_dir=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root_dir"

test_db="k8s_platform_auth_$(date +%s)"
binary="/tmp/k8s-platform-auth-acceptance"
log_file="/tmp/k8s-platform-auth-acceptance.log"
platform_pid=""

cleanup() {
  if [ -n "$platform_pid" ]; then
    kill "$platform_pid" 2>/dev/null || true
    wait "$platform_pid" 2>/dev/null || true
  fi
  docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env \
    exec -T postgres psql -U "$PLATFORM_PG_USER" -d postgres \
    -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '$test_db'" >/dev/null 2>&1 || true
  docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env \
    exec -T postgres psql -U "$PLATFORM_PG_USER" -d postgres \
    -c "DROP DATABASE IF EXISTS $test_db" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

set -a
. ./deploy/.env
set +a

docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env \
  exec -T postgres psql -U "$PLATFORM_PG_USER" -d postgres -c "CREATE DATABASE $test_db" >/dev/null

go build -trimpath -o "$binary" ./cmd/platform

PLATFORM_DATABASE_URL="postgres://${PLATFORM_PG_USER}:${PLATFORM_PG_PASSWORD}@127.0.0.1:15432/${test_db}?sslmode=disable" \
PLATFORM_HTTP_ADDR=":18080" \
PLATFORM_ADMIN_EMAIL="" \
PLATFORM_ADMIN_PASSWORD="" \
PLATFORM_ALLOW_REGISTRATION="true" \
PLATFORM_REGISTRATION_DEFAULT_ROLE="viewer" \
PLATFORM_BOOTSTRAP_CLUSTER_ID="tgt-business" \
PLATFORM_BOOTSTRAP_CLUSTER_NAME="business" \
PLATFORM_BOOTSTRAP_CLUSTER_KUBECONFIG="${HOME}/.kube/config" \
PLATFORM_AGENT_URL="http://127.0.0.1:8090" \
PLATFORM_MCP_URL="http://127.0.0.1:8081" \
PLATFORM_PROMETHEUS_URL="" \
PLATFORM_LOKI_URL="" \
"$binary" >"$log_file" 2>&1 &
platform_pid=$!

ready=false
for _ in $(seq 1 60); do
  if curl -fsS http://127.0.0.1:18080/healthz >/dev/null 2>&1; then
    ready=true
    break
  fi
  sleep 1
done
if [ "$ready" != "true" ]; then
  echo "platform did not become healthy" >&2
  tail -40 "$log_file" >&2
  exit 1
fi

BASE_URL="http://127.0.0.1:18080" sh scripts/acceptance-auth-fresh.sh
