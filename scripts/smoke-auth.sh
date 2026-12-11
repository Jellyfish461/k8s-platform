#!/usr/bin/env sh
set -eu

base_url=${BASE_URL:-http://127.0.0.1:8080}
email=${SMOKE_EMAIL:-}
password=${SMOKE_PASSWORD:-}
register=${SMOKE_REGISTER:-false}
tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT

json_field() {
  python3 -c 'import json,sys; print(json.load(sys.stdin).get(sys.argv[1], ""))' "$1"
}

echo "healthz: $(curl -fsS "$base_url/healthz")"
curl -fsS "$base_url/api/v1/auth/bootstrap" > "$tmp_dir/bootstrap.json"
initialized=$(json_field initialized < "$tmp_dir/bootstrap.json")
registration_open=$(json_field registration_open < "$tmp_dir/bootstrap.json")
echo "bootstrap: initialized=$initialized registration_open=$registration_open"

if [ "$initialized" = "False" ]; then
  if [ "$register" != "true" ]; then
    echo "platform has no users; rerun with SMOKE_REGISTER=true and SMOKE_EMAIL/SMOKE_PASSWORD" >&2
    exit 1
  fi
  [ -n "$email" ] && [ -n "$password" ] || {
    echo "SMOKE_EMAIL and SMOKE_PASSWORD are required for first registration" >&2
    exit 1
  }
  printf '{"email":"%s","display_name":"Smoke Admin","password":"%s"}' "$email" "$password" \
    | curl -fsS -X POST -H 'Content-Type: application/json' --data-binary @- \
      "$base_url/api/v1/auth/register" > "$tmp_dir/session.json"
else
  [ -n "$email" ] && [ -n "$password" ] || {
    echo "SMOKE_EMAIL and SMOKE_PASSWORD are required to log in" >&2
    exit 1
  }
  printf '{"email":"%s","password":"%s"}' "$email" "$password" \
    | curl -fsS -X POST -H 'Content-Type: application/json' --data-binary @- \
      "$base_url/api/v1/auth/login" > "$tmp_dir/session.json"
fi

token=$(json_field token < "$tmp_dir/session.json")
[ -n "$token" ] || {
  echo "no token returned" >&2
  exit 1
}

curl -fsS -H "Authorization: Bearer $token" "$base_url/api/v1/auth/me" > "$tmp_dir/me.json"
role=$(json_field role < "$tmp_dir/me.json")
echo "me: role=$role"

if [ "$role" = "admin" ]; then
  curl -fsS -H "Authorization: Bearer $token" "$base_url/api/v1/users?page=1&page_size=20" > "$tmp_dir/users.json"
  total=$(json_field total < "$tmp_dir/users.json")
  echo "users: total=$total"
fi

echo "smoke auth: ok"
