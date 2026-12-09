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
  curl -fsS -X POST "$webhook" \
    -H 'Content-Type: application/json' \
    --data "$1"
  printf '\n'
}

case "$scenario" in
  single)
    post "$(payload \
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
      post "$(payload \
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
    post "$(payload \
      "KubePodCrashLooping" "fake-related-crashloop" "warning" \
      "business" "checkout-api" "checkout-api-related" \
      "checkout-api is restarting repeatedly" "$starts_at")"
    sleep "${RELATED_INTERVAL:-0.5}"
    post "$(payload \
      "KubePodNotReady" "fake-related-not-ready" "critical" \
      "business" "checkout-api" "checkout-api-related" \
      "checkout-api is not ready" "$starts_at")"
    ;;
  recurrence)
    starts_at="$(now)"
    post "$(payload \
      "KubePodCrashLooping" "fake-recurrence-fingerprint" "warning" \
      "business" "checkout-api" "checkout-api-recurrence" \
      "checkout-api is restarting repeatedly" "$starts_at")"
    wait_for="${RECURRENCE_WAIT:-11m}"
    printf 'waiting %s before sending the recurrence alert\n' "$wait_for"
    sleep "$wait_for"
    post "$(payload \
      "KubePodCrashLooping" "fake-recurrence-fingerprint" "critical" \
      "business" "checkout-api" "checkout-api-recurrence" \
      "checkout-api is restarting again" "$(now)")"
    ;;
  help|-h|--help)
    printf '%s\n' \
      'usage: sh scripts/fake-alert.sh [single|repeat|related|recurrence]' \
      '' \
      'environment:' \
      '  ALERT_WEBHOOK      webhook URL' \
      '  REPEAT_COUNT       repeat scenario alert count (default 3)' \
      '  REPEAT_INTERVAL    repeat scenario interval (default 0.2s)' \
      '  RELATED_INTERVAL   related scenario interval (default 0.5s)' \
      '  RECURRENCE_WAIT    recurrence scenario wait (default 11m)' \
      '' \
      'For a fast recurrence check, set PLATFORM_CONVERGENCE_SEAL_WINDOW=10s' \
      'in deploy/.env, restart platform, and use RECURRENCE_WAIT=12s.'
    ;;
  *)
    printf 'unknown scenario %s\n' "$scenario" >&2
    exit 2
    ;;
esac
