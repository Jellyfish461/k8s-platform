#!/usr/bin/env sh
set -eu

scenario="${1:-single}"
webhook="${ALERT_WEBHOOK:-http://127.0.0.1:8080/api/v1/webhooks/alertmanager}"

now() {
  date -u '+%Y-%m-%dT%H:%M:%SZ'
}

payload() {
  alertname="$1"
  fingerprint="$2"
  severity="$3"
  namespace="$4"
  workload="$5"
  pod="$6"
  summary="$7"
  starts_at="${8:-$(now)}"

  cat <<EOF
{
  "version": "4",
  "status": "firing",
  "receiver": "platform",
  "groupKey": "{}:{alertname=\"${alertname}\"}",
  "alerts": [
    {
      "status": "firing",
      "labels": {
        "alertname": "${alertname}",
        "severity": "${severity}",
        "namespace": "${namespace}",
        "workload": "${workload}",
        "pod": "${pod}"
      },
      "annotations": {
        "summary": "${summary}",
        "description": "${summary}"
      },
      "startsAt": "${starts_at}",
      "endsAt": "0001-01-01T00:00:00Z",
      "fingerprint": "${fingerprint}"
    }
  ]
}
EOF
}

post() {
  url="$1"
  data="$2"
  token="${3:-}"
  if [ -n "$token" ]; then
    curl -fsS -X POST "$url" \
      -H 'Content-Type: application/json' \
      -H "Authorization: Bearer $token" \
      --data "$data"
  else
    curl -fsS -X POST "$url" \
      -H 'Content-Type: application/json' \
      --data "$data"
  fi
  printf '\n'
}

case "$scenario" in
  single)
    post "$webhook" "$(payload \
      "SampleAlert" "sample-fingerprint" "warning" \
      "business" "sample-workload" "sample-pod" \
      "Synthetic alert from make fake-alert")"
    ;;
  repeat)
    count="${REPEAT_COUNT:-3}"
    interval="${REPEAT_INTERVAL:-0.2}"
    starts_at="$(now)"
    index=1
    while [ "$index" -le "$count" ]; do
      post "$webhook" "$(payload \
        "KubePodCrashLooping" "fake-repeat-fingerprint" "warning" \
        "business" "checkout-api" "checkout-api-repeat" \
        "checkout-api is restarting repeatedly" "$starts_at")"
      index=$((index + 1))
      if [ "$index" -le "$count" ]; then
        sleep "$interval"
      fi
    done
    ;;
  related)
    starts_at="$(now)"
    post "$webhook" "$(payload \
      "KubePodCrashLooping" "fake-related-crashloop" "warning" \
      "business" "checkout-api" "checkout-api-related" \
      "checkout-api is restarting repeatedly" "$starts_at")"
    sleep "${RELATED_INTERVAL:-0.5}"
    post "$webhook" "$(payload \
      "KubePodNotReady" "fake-related-not-ready" "critical" \
      "business" "checkout-api" "checkout-api-related" \
      "checkout-api is not ready" "$starts_at")"
    ;;
  recurrence)
    starts_at="$(now)"
    post "$webhook" "$(payload \
      "KubePodCrashLooping" "fake-recurrence-fingerprint" "warning" \
      "business" "checkout-api" "checkout-api-recurrence" \
      "checkout-api is restarting repeatedly" "$starts_at")"
    wait_for="${RECURRENCE_WAIT:-11m}"
    printf 'waiting %s before sending the recurrence alert\n' "$wait_for"
    sleep "$wait_for"
    post "$webhook" "$(payload \
      "KubePodCrashLooping" "fake-recurrence-fingerprint" "critical" \
      "business" "checkout-api" "checkout-api-recurrence" \
      "checkout-api is restarting again" "$(now)")"
    ;;
  cross-cluster)
    base="${ALERT_BASE:-http://127.0.0.1:8080}"
    : "${ALERT_TARGET_A:?set ALERT_TARGET_A to the first cluster target id}"
    : "${ALERT_TARGET_B:?set ALERT_TARGET_B to the second cluster target id}"
    : "${ALERT_TOKEN_A:?set ALERT_TOKEN_A to the first target ingress token}"
    : "${ALERT_TOKEN_B:?set ALERT_TOKEN_B to the second target ingress token}"
    starts_at="$(now)"
    alert="$(payload \
      "CrossClusterSample" "fake-cross-cluster" "warning" \
      "business" "checkout-api" "checkout-api-shared" \
      "Same workload in two clusters" "$starts_at")"
    printf 'target A (%s):\n' "$ALERT_TARGET_A"
    post "$base/api/v1/webhooks/alertmanager/$ALERT_TARGET_A" "$alert" "$ALERT_TOKEN_A"
    printf 'target B (%s):\n' "$ALERT_TARGET_B"
    post "$base/api/v1/webhooks/alertmanager/$ALERT_TARGET_B" "$alert" "$ALERT_TOKEN_B"
    ;;
  help|-h|--help)
    printf '%s\n' \
      'usage: sh scripts/fake-alert.sh [single|repeat|related|recurrence|cross-cluster]' \
      '' \
      'environment:' \
      '  ALERT_WEBHOOK      webhook URL' \
      '  REPEAT_COUNT       repeat scenario alert count (default 3)' \
      '  REPEAT_INTERVAL    repeat scenario interval (default 0.2s)' \
      '  RELATED_INTERVAL   related scenario interval (default 0.5s)' \
      '  RECURRENCE_WAIT    recurrence scenario wait (default 11m)' \
      '  ALERT_BASE         base URL for cross-cluster (default http://127.0.0.1:8080)' \
      '  ALERT_TARGET_A/B   cluster target ids for cross-cluster' \
      '  ALERT_TOKEN_A/B    per-target ingress tokens for cross-cluster' \
      '' \
      'For a fast recurrence check, set PLATFORM_CONVERGENCE_SEAL_WINDOW=10s' \
      'in deploy/.env, restart platform, and use RECURRENCE_WAIT=12s.'
    ;;
  *)
    printf 'unknown scenario %s\n' "$scenario" >&2
    exit 2
    ;;
esac
