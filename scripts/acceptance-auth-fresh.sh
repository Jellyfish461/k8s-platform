#!/usr/bin/env sh
set -eu

base_url=${BASE_URL:-http://127.0.0.1:18080}
stamp=$(date +%s)
admin_email="smoke-admin-${stamp}@example.invalid"
viewer_email="smoke-viewer-${stamp}@example.invalid"
password=$(openssl rand -base64 24 | tr -d '=+/\n' | cut -c1-24)

python3 - "$base_url" "$admin_email" "$viewer_email" "$password" <<'PY'
import json
import sys
import urllib.error
import urllib.request

base, admin_email, viewer_email, password = sys.argv[1:]


def call(method, path, token=None, body=None, expected=200):
    data = None if body is None else json.dumps(body).encode()
    request = urllib.request.Request(base + path, data=data, method=method)
    request.add_header("Content-Type", "application/json")
    if token:
        request.add_header("Authorization", "Bearer " + token)
    try:
        with urllib.request.urlopen(request, timeout=10) as response:
            status = response.status
            payload = response.read()
    except urllib.error.HTTPError as error:
        status = error.code
        payload = error.read()
    if status != expected:
        raise SystemExit(f"{method} {path}: status={status} expected={expected} body={payload[:300]!r}")
    return json.loads(payload) if payload else None


bootstrap = call("GET", "/api/v1/auth/bootstrap")
assert bootstrap["initialized"] is False, bootstrap
assert bootstrap["registration_open"] is True, bootstrap

admin = call(
    "POST",
    "/api/v1/auth/register",
    body={"email": admin_email, "display_name": "Smoke Admin", "password": password},
    expected=201,
)
assert admin["user"]["role"] == "admin", admin
admin_token = admin["token"]

me = call("GET", "/api/v1/auth/me", token=admin_token)
assert me["email"] == admin_email and me["role"] == "admin", me

viewer = call(
    "POST",
    "/api/v1/auth/register",
    body={"email": viewer_email, "display_name": "Smoke Viewer", "password": password},
    expected=201,
)
assert viewer["user"]["role"] == "viewer", viewer
viewer_token = viewer["token"]
viewer_id = viewer["user"]["id"]

call("GET", "/api/v1/incidents?page=1&page_size=1", token=viewer_token)
call("GET", "/api/v1/users", token=viewer_token, expected=403)

users = call("GET", "/api/v1/users?page=1&page_size=20", token=admin_token)
assert users["total"] == 2, users

promoted = call(
    "PATCH",
    f"/api/v1/users/{viewer_id}/role",
    token=admin_token,
    body={"role": "approver"},
)
assert promoted["role"] == "approver", promoted

approver_login = call(
    "POST",
    "/api/v1/auth/login",
    body={"email": viewer_email, "password": password},
)
approver_token = approver_login["token"]
assert approver_login["user"]["role"] == "approver", approver_login
call("GET", "/api/v1/approvals", token=approver_token)

call(
    "PATCH",
    f"/api/v1/users/{viewer_id}/role",
    token=admin_token,
    body={"role": "viewer"},
)
call("GET", "/api/v1/approvals", token=viewer_token, expected=403)
call("GET", "/api/v1/approvals", token=approver_token, expected=403)

login = call(
    "POST",
    "/api/v1/auth/login",
    body={"email": admin_email, "password": password},
)
assert login["user"]["role"] == "admin", login

print("fresh auth acceptance: ok")
PY
