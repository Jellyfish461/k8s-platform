#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

for binary in helm kubeconform promtool python3; do
  command -v "$binary" >/dev/null 2>&1 || {
    echo "$binary is required to validate env/" >&2
    exit 1
  }
done

image_tag=${VALIDATE_IMAGE_TAG:-validation}

for chart in business middleware; do
  helm lint "$root/env/$chart" \
    --set "orderSystem.image.tag=$image_tag" \
    --set "orderSystem.middleware.renderCredentialSecret=false"
  helm template "$chart" "$root/env/$chart" \
    --namespace "$chart" \
    --set "orderSystem.image.tag=$image_tag" \
    --set "orderSystem.middleware.renderCredentialSecret=false" \
    > "$tmp/$chart.yaml"
done

kubeconform -strict -ignore-missing-schemas -summary "$tmp/business.yaml" "$tmp/middleware.yaml"

python3 "$root/scripts/extract-rule-groups.py" "$tmp/business.yaml" "$tmp/rules"
for rule_file in "$tmp"/rules/*.yaml; do
  promtool check rules "$rule_file"
done

echo "env validation: ok"
