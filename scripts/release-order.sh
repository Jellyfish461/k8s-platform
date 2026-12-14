#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)

: "${RELEASE_VERSION:?RELEASE_VERSION is required}"
: "${ORDER_IMAGE_SHA:?ORDER_IMAGE_SHA is required (commit sha image tag)}"

helm_release=${HELM_RELEASE:-business}
helm_namespace=${HELM_NAMESPACE:-business}
helm_chart=${HELM_CHART:-$root/env/business}
helm_timeout=${HELM_TIMEOUT:-10m}
base_url=${PLATFORM_BASE_URL:-http://127.0.0.1:18080}

platform_token=${PLATFORM_TOKEN:-}
if [ -z "$platform_token" ]; then
  : "${PLATFORM_ADMIN_EMAIL:?PLATFORM_TOKEN or PLATFORM_ADMIN_EMAIL is required}"
  : "${PLATFORM_ADMIN_PASSWORD:?PLATFORM_TOKEN or PLATFORM_ADMIN_PASSWORD is required}"
  platform_token=$(curl -fsS -X POST -H 'Content-Type: application/json' \
    --data-binary "$(jq -cn --arg email "$PLATFORM_ADMIN_EMAIL" --arg password "$PLATFORM_ADMIN_PASSWORD" '{email:$email,password:$password}')" \
    "$base_url/api/v1/auth/login" | jq -r '.token')
  [ -n "$platform_token" ] && [ "$platform_token" != "null" ] || { echo "platform login failed" >&2; exit 1; }
fi

previous_tag=$(helm get values "$helm_release" -n "$helm_namespace" -o json 2>/dev/null | jq -r '.orderSystem.image.tag // ""')
previous_revision=$(helm history "$helm_release" -n "$helm_namespace" -o json 2>/dev/null | jq -r 'map(select(.status=="deployed")) | last | .revision // ""')

release_id=$(curl -fsS -X POST -H "Authorization: Bearer $platform_token" -H 'Content-Type: application/json' \
  --data-binary "$(jq -cn --arg version "$RELEASE_VERSION" --arg sha "$ORDER_IMAGE_SHA" --arg prev "$previous_tag" \
    '{kind:"order-system",version:$version,image_sha:$sha,previous_version:$prev,previous_image_sha:$prev}')" \
  "$base_url/api/v1/releases" | jq -r '.id')
[ -n "$release_id" ] && [ "$release_id" != "null" ] || { echo "release record creation failed" >&2; exit 1; }

finish_release() {
  status=$1
  detail=$2
  curl -fsS -X POST -H "Authorization: Bearer $platform_token" -H 'Content-Type: application/json' \
    --data-binary "$(jq -cn --arg status "$status" --arg detail "$detail" '{status:$status,detail:$detail}')" \
    "$base_url/api/v1/releases/$release_id/complete" >/dev/null
}

echo "releasing $helm_release version=$RELEASE_VERSION image=$ORDER_IMAGE_SHA"
set -- upgrade --install "$helm_release" "$helm_chart" \
  --namespace "$helm_namespace" --create-namespace \
  --set orderSystem.image.tag="$ORDER_IMAGE_SHA" \
  --set orderSystem.image.pullPolicy=IfNotPresent \
  --wait --timeout "$helm_timeout" --atomic
if [ -n "${HELM_VALUES_FILE:-}" ]; then
  set -- "$@" --values "$HELM_VALUES_FILE"
fi
if helm "$@"; then
  finish_release succeeded "helm release $helm_release converged"
  echo "release $release_id succeeded"
else
  finish_release rolled_back "helm upgrade failed; --atomic restored revision ${previous_revision:-unknown}"
  echo "release $release_id failed and helm restored revision ${previous_revision:-unknown}" >&2
  exit 1
fi
