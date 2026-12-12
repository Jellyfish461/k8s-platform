#!/usr/bin/env sh
set -eu

# Black-box acceptance for a clean deployment: brand-new volumes, the real
# web image, and every request going through the Nginx entrypoint.

platform_image=${FRESH_PLATFORM_IMAGE:-k8s-platform/platform:local}
web_image=${FRESH_WEB_IMAGE:-k8s-platform/web:local}
web_port=${FRESH_WEB_PORT:-18099}
project="k8s-platform-fresh-$$"
tmp_dir=$(mktemp -d)

cleanup() {
  docker compose --project-name "$project" -f "$tmp_dir/compose.yml" --env-file "$tmp_dir/.env" \
    down --volumes --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

pg_password=$(openssl rand -hex 16 2>/dev/null || head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
redis_password=$(openssl rand -hex 16 2>/dev/null || head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
jwt_secret=$(openssl rand -hex 32 2>/dev/null || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')
internal_token=$(openssl rand -hex 16 2>/dev/null || head -c 16 /dev/urandom | od -An -tx1 | tr -d ' \n')
admin_password=$(openssl rand -base64 24 2>/dev/null | tr -d '=+/\n' | cut -c1-24)
viewer_password=$(openssl rand -base64 24 2>/dev/null | tr -d '=+/\n' | cut -c1-24)

cat >"$tmp_dir/.env" <<EOF
PLATFORM_IMAGE=$platform_image
WEB_IMAGE=$web_image
WEB_PORT=$web_port
PG_PASSWORD=$pg_password
REDIS_PASSWORD=$redis_password
JWT_SECRET=$jwt_secret
INTERNAL_TOKEN=$internal_token
EOF

cat >"$tmp_dir/compose.yml" <<'EOF'
services:
  postgres:
    image: pgvector/pgvector:pg16
    environment:
      POSTGRES_USER: platform
      POSTGRES_PASSWORD: ${PG_PASSWORD}
      POSTGRES_DB: platform
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U platform -d platform"]
      interval: 3s
      timeout: 3s
      retries: 30

  redis:
    image: redis:7-alpine
    command: ["redis-server", "--appendonly", "no", "--requirepass", "${REDIS_PASSWORD}"]
    environment:
      REDIS_PASSWORD: ${REDIS_PASSWORD}
    healthcheck:
      test: ["CMD-SHELL", "redis-cli -a \"$$REDIS_PASSWORD\" ping | grep -q PONG"]
      interval: 3s
      timeout: 3s
      retries: 30

  platform:
    image: ${PLATFORM_IMAGE}
    environment:
      PLATFORM_HTTP_ADDR: ":8080"
      PLATFORM_DATABASE_URL: "postgres://platform:${PG_PASSWORD}@postgres:5432/platform?sslmode=disable"
      PLATFORM_REDIS_URL: "redis://:${REDIS_PASSWORD}@redis:6379/0"
      PLATFORM_JWT_SECRET: ${JWT_SECRET}
      PLATFORM_ALLOW_REGISTRATION: "true"
      PLATFORM_REGISTRATION_DEFAULT_ROLE: viewer
      PLATFORM_ADMIN_EMAIL: ""
      PLATFORM_ADMIN_PASSWORD: ""
      PLATFORM_AGENT_URL: "http://agent:8090"
      PLATFORM_MCP_URL: "http://mcp-server:8081"
      MCP_INTERNAL_TOKEN: ${INTERNAL_TOKEN}
      MCP_SESSION_JWT_SECRET: ${INTERNAL_TOKEN}
      AGENT_INTERNAL_TOKEN: ${INTERNAL_TOKEN}
    depends_on:
      postgres:
        condition: service_healthy
      redis:
        condition: service_healthy
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1:8080/healthz >/dev/null"]
      interval: 3s
      timeout: 3s
      retries: 40

  web:
    image: ${WEB_IMAGE}
    ports:
      - "${WEB_PORT}:80"
    depends_on:
      platform:
        condition: service_healthy
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://127.0.0.1/ >/dev/null"]
      interval: 3s
      timeout: 3s
      retries: 40
EOF

if ! docker compose --project-name "$project" -f "$tmp_dir/compose.yml" --env-file "$tmp_dir/.env" \
  up -d --wait; then
  docker compose --project-name "$project" -f "$tmp_dir/compose.yml" --env-file "$tmp_dir/.env" \
    logs --tail=40 platform >&2 || true
  exit 1
fi

BASE_URL="http://127.0.0.1:$web_port" python3 - "$web_port" "$admin_password" "$viewer_password" <<'PY'
import json
import sys
import urllib.error
import urllib.request

base = "http://127.0.0.1:" + sys.argv[1]
admin_password = sys.argv[2]
viewer_password = sys.argv[3]


def raw(path, token=None):
    request = urllib.request.Request(base + path)
    if token:
        request.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            return response.status, response.read()
    except urllib.error.HTTPError as error:
        return error.code, error.read()


def call(method, path, token=None, body=None, expected=200):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(base + path, data=data, method=method)
    request.add_header("Content-Type", "application/json")
    if token:
        request.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            status, payload = response.status, response.read()
    except urllib.error.HTTPError as error:
        status, payload = error.code, error.read()
    if status != expected:
        raise SystemExit(f"{method} {path}: status={status} expected={expected} body={payload[:200]!r}")
    return json.loads(payload) if payload else None


for path in ("/", "/guide", "/login"):
    status, body = raw(path)
    assert status == 200, (path, status)
    assert b'<div id="root">' in body, path
    assert b"KubeSignal" in body, path

bootstrap = call("GET", "/api/v1/auth/bootstrap")
assert bootstrap["initialized"] is False, bootstrap
assert bootstrap["registration_open"] is True, bootstrap

admin = call(
    "POST",
    "/api/v1/auth/register",
    body={"email": "fresh-admin@example.invalid", "display_name": "Fresh Admin", "password": admin_password},
    expected=201,
)
assert admin["user"]["role"] == "admin", admin
admin_token = admin["token"]

viewer = call(
    "POST",
    "/api/v1/auth/register",
    body={"email": "fresh-viewer@example.invalid", "display_name": "Fresh Viewer", "password": viewer_password},
    expected=201,
)
assert viewer["user"]["role"] == "viewer", viewer

call("GET", "/api/v1/users", expected=401)
call("GET", "/api/v1/users", token=viewer["token"], expected=403)
users = call("GET", "/api/v1/users", token=admin_token)
assert users["total"] == 2, users

call("POST", "/api/v1/auth/login", body={"email": "fresh-admin@example.invalid", "password": "wrong"}, expected=401)
session = call(
    "POST",
    "/api/v1/auth/login",
    body={"email": "fresh-admin@example.invalid", "password": admin_password},
)
me = call("GET", "/api/v1/auth/me", token=session["token"])
assert me["role"] == "admin", me

for _ in range(5):
    call(
        "POST",
        "/api/v1/auth/login",
        body={"email": "fresh-admin@example.invalid", "password": "definitely-wrong"},
        expected=401,
    )
call(
    "POST",
    "/api/v1/auth/login",
    body={"email": "fresh-admin@example.invalid", "password": admin_password},
    expected=429,
)

print("fresh web deployment acceptance: ok")
PY

echo "checking the shipped bundle for demo artefacts"
if docker compose --project-name "$project" -f "$tmp_dir/compose.yml" --env-file "$tmp_dir/.env" \
  exec -T web sh -c '
    test -e /usr/share/nginx/html/mockServiceWorker.js ||
      grep -R -E "mockRunContexts|streamMockRun|setupWorker|demoIncidents|演示账号|演示数据|PLATFORM_ADMIN_PASSWORD|管理员密码" \
        /usr/share/nginx/html
  ' >/dev/null 2>&1; then
  echo "production bundle still contains mock code or demo data" >&2
  exit 1
fi

echo "web bundle hygiene: ok"
