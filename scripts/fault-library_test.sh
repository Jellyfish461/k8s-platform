#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

KUBECTL_LOG="$tmp/kubectl.log"
KILL_LOG="$tmp/kill.log"
SLEEP_LOG="$tmp/sleep.log"

cat > "$tmp/kubectl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "$KUBECTL_LOG"

case "$*" in
  *"get service mysql"*)
    if [ "$SCENARIO" = "no-service" ]; then
      exit 1
    fi
    case "$*" in
      *"jsonpath="*)
        if [ -f "$SERVICE_STATE/current_port" ]; then
          cat "$SERVICE_STATE/current_port"
        else
          printf '%s\n' mysql
        fi
        ;;
      *"-o json"*)
        if [ "$SCENARIO" = "service-read-fail" ]; then
          exit 1
        fi
        if [ -f "$SERVICE_STATE/current_port" ]; then
          current_port=$(cat "$SERVICE_STATE/current_port")
        else
          current_port=mysql
        fi
        if [ -f "$SERVICE_STATE/original_port" ]; then
          original_port=$(cat "$SERVICE_STATE/original_port")
          jq -n --arg current "$current_port" --arg original "$original_port" \
            '{spec:{ports:[{targetPort:$current}]},metadata:{annotations:{"fault-library/original-target-port":$original}}}'
        else
          jq -n --arg current "$current_port" \
            '{spec:{ports:[{targetPort:$current}]},metadata:{annotations:{}}}'
        fi
        ;;
    esac
    ;;
  *"annotate service mysql"*)
    for arg in "$@"; do
      case "$arg" in
        fault-library/original-target-port-)
          rm -f "$SERVICE_STATE/original_port"
          ;;
        fault-library/original-target-port=*)
          printf '%s' "${arg#*=}" > "$SERVICE_STATE/original_port"
          ;;
      esac
    done
    ;;
  *"patch service mysql"*)
    if [ "$SCENARIO" = "patch-fail" ]; then
      exit 1
    fi
    patch_json=
    previous=
    for arg in "$@"; do
      if [ "$previous" = "-p" ]; then
        patch_json=$arg
      fi
      previous=$arg
    done
    if [ -n "$patch_json" ]; then
      printf '%s' "$patch_json" | jq -r '.[0].value' > "$SERVICE_STATE/current_port" || exit 1
    fi
    ;;
  *"get endpointslice"*)
    if [ "${ENDPOINTS_NEVER_READY:-0}" = "1" ]; then
      printf '%s\n' '{"items":[{"ports":[{"port":3306}]}]}'
    else
      count=0
      if [ -f "$SERVICE_STATE/endpoint_calls" ]; then
        count=$(cat "$SERVICE_STATE/endpoint_calls")
      fi
      count=$((count + 1))
      printf '%s' "$count" > "$SERVICE_STATE/endpoint_calls"
      if [ "$count" -le "${ENDPOINTS_NOT_READY_CALLS:-0}" ]; then
        printf '%s\n' '{"items":[{"ports":[{"port":3306}]}]}'
      else
        printf '%s\n' '{"items":[{"ports":[{"port":3307}]}]}'
      fi
    fi
    ;;
  *"get pods"*"app.kubernetes.io/name=order-worker"*)
    case "$SCENARIO" in
      pods-list-fail)
        exit 1
        ;;
      no-worker-pods)
        case "$*" in
          *"-o json"*) printf '%s\n' '{"items":[]}' ;;
        esac
        ;;
      pods-without-ip)
        printf '%s\n' '{"items":[{"status":{}}]}'
        ;;
      *)
        case "$*" in
          *"-o json"*) printf '%s\n' '{"items":[{"status":{"podIP":"10.0.0.1"}}]}' ;;
        esac
        ;;
    esac
    ;;
  *"get secret middleware-credentials"*"mysql-root-password"*)
    if [ "$SCENARIO" = "secret-fail" ]; then
      exit 1
    fi
    printf 'cm9vdHBhc3M='
    ;;
  *"get secret middleware-credentials"*"mysql-password"*)
    printf 'cGFzc3dvcmQ='
    ;;
  *"exec -i mysql-0"*"information_schema.PROCESSLIST"*)
    if [ "$SCENARIO" = "processlist-fail" ]; then
      exit 1
    fi
    printf '101\t10.0.0.1:54321\n102\t10.0.0.2:54321\n'
    ;;
  *"exec -i mysql-0"*)
    if [ "$SCENARIO" = "kill-fail" ]; then
      exit 1
    fi
    cat >> "$KILL_LOG"
    ;;
  *"get deployment order-worker"*"-o json"*)
    if [ "$SCENARIO" = "deployment-missing" ]; then
      exit 1
    fi
    if [ -n "${ORIGINAL_REPLICAS:-}" ]; then
      printf '{"metadata":{"annotations":{"fault-library/original-replicas":"%s"}},"spec":{"replicas":0}}\n' "$ORIGINAL_REPLICAS"
    else
      printf '%s\n' '{"metadata":{"annotations":{}},"spec":{"replicas":0}}'
    fi
    ;;
  *"get deployment order-worker"*)
    if [ "$SCENARIO" = "deployment-missing" ]; then
      exit 1
    fi
    ;;
  *"scale deployment order-worker"*)
    if [ "$SCENARIO" = "scale-fail" ]; then
      exit 1
    fi
    ;;
  *"rollout status deployment/order-worker"*)
    if [ "$SCENARIO" = "rollout-fail" ]; then
      exit 1
    fi
    ;;
  *"annotate deployment order-worker"*)
    ;;
esac
exit 0
EOF

cat > "$tmp/sleep" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "$SLEEP_LOG"
exit 0
EOF

chmod +x "$tmp/kubectl" "$tmp/sleep"

reset_case() {
  rm -rf "$tmp/state"
  mkdir -p "$tmp/state"
  : > "$KUBECTL_LOG"
  : > "$KILL_LOG"
  : > "$SLEEP_LOG"
  export SCENARIO=ok
  unset ORIGINAL_REPLICAS ENDPOINTS_NOT_READY_CALLS ENDPOINTS_NEVER_READY
}

run_fault() {
  PATH="$tmp:$PATH" \
    KUBECTL_LOG="$KUBECTL_LOG" \
    KILL_LOG="$KILL_LOG" \
    SLEEP_LOG="$SLEEP_LOG" \
    SERVICE_STATE="$tmp/state" \
    sh "$root/scripts/fault-library.sh" "$@"
}

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

assert_contains() {
  grep -Fq -- "$2" "$1" || fail "$3 (missing: $2)"
}

assert_not_contains() {
  if grep -Fq -- "$2" "$1"; then
    fail "$3 (unexpected: $2)"
  fi
}

test_kafka_recovery_waits_for_rollout() {
  reset_case
  export ORIGINAL_REPLICAS=2
  run_fault recover kafka-lag >/dev/null
  assert_contains "$KUBECTL_LOG" 'scale deployment order-worker --replicas=2' 'kafka recovery restores original replicas'
  assert_contains "$KUBECTL_LOG" 'rollout status deployment/order-worker --timeout=180s' 'kafka recovery waits for rollout'
  assert_contains "$KUBECTL_LOG" 'annotate deployment order-worker fault-library/original-replicas-' 'kafka recovery clears annotation'
  scale_line=$(grep -Fn 'scale deployment order-worker' "$KUBECTL_LOG" | head -n 1 | cut -d: -f1)
  rollout_line=$(grep -Fn 'rollout status deployment/order-worker' "$KUBECTL_LOG" | head -n 1 | cut -d: -f1)
  [ "$scale_line" -lt "$rollout_line" ] || fail 'kafka recovery must scale before waiting for rollout'

  reset_case
  run_fault recover kafka-lag >/dev/null
  assert_contains "$KUBECTL_LOG" 'scale deployment order-worker --replicas=1' 'kafka recovery defaults to one replica'

  reset_case
  export SCENARIO=deployment-missing
  run_fault recover kafka-lag >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'scale deployment order-worker' 'kafka recovery skips an absent deployment'

  reset_case
  export SCENARIO=rollout-fail
  if run_fault recover kafka-lag >/dev/null 2>&1; then
    fail 'kafka recovery must fail when rollout does not converge'
  fi
}

test_api_errors_injection() {
  reset_case
  export ENDPOINTS_NOT_READY_CALLS=2
  run_fault inject api-errors >/dev/null
  assert_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors patches the MySQL Service'
  assert_contains "$KUBECTL_LOG" '"value":3307' 'api-errors points targetPort at 3307'
  endpoint_calls=$(grep -Fc 'get endpointslice' "$KUBECTL_LOG")
  [ "$endpoint_calls" -eq 3 ] || fail "api-errors must poll endpoint propagation (got $endpoint_calls calls)"
  assert_contains "$KILL_LOG" 'KILL 101;' 'api-errors kills sessions from the worker pod IP'
  assert_not_contains "$KILL_LOG" 'KILL 102;' 'api-errors leaves unrelated MySQL sessions alone'
  assert_not_contains "$KUBECTL_LOG" 'rollout' 'api-errors must not restart any workload'
  assert_not_contains "$KUBECTL_LOG" 'scale deployment' 'api-errors must not scale any workload'
  assert_not_contains "$SLEEP_LOG" '2' 'api-errors must wait for endpoints instead of a fixed sleep'
  endpoint_line=$(grep -Fn 'get endpointslice' "$KUBECTL_LOG" | tail -n 1 | cut -d: -f1)
  kill_line=$(grep -Fn 'mysql -uroot -N -B' "$KUBECTL_LOG" | grep -v 'PROCESSLIST' | head -n 1 | cut -d: -f1)
  [ "$endpoint_line" -lt "$kill_line" ] || fail 'api-errors must wait for endpoint propagation before killing sessions'
  [ "$(cat "$tmp/state/current_port")" = "3307" ] || fail 'api-errors must leave the Service on 3307'
  [ "$(cat "$tmp/state/original_port")" = "mysql" ] || fail 'api-errors must record the original targetPort'
}

test_api_errors_recovery() {
  reset_case
  printf '3307' > "$tmp/state/current_port"
  printf 'mysql' > "$tmp/state/original_port"
  run_fault recover api-errors >/dev/null
  [ "$(cat "$tmp/state/current_port")" = "mysql" ] || fail 'api-errors recovery restores targetPort'
  [ ! -f "$tmp/state/original_port" ] || fail 'api-errors recovery removes the annotation'
  json_reads=$(grep -Fc 'get service mysql -o json' "$KUBECTL_LOG")
  [ "$json_reads" -eq 1 ] || fail "api-errors recovery must read the Service once (got $json_reads)"

  : > "$KUBECTL_LOG"
  run_fault recover api-errors >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors recovery is idempotent'

  reset_case
  printf 'mysql' > "$tmp/state/current_port"
  printf 'mysql' > "$tmp/state/original_port"
  run_fault recover api-errors >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors recovery skips an unchanged Service'
  assert_contains "$KUBECTL_LOG" 'annotate service mysql fault-library/original-target-port-' 'api-errors recovery still clears the annotation'
  [ ! -f "$tmp/state/original_port" ] || fail 'api-errors recovery clears a stale annotation'

  reset_case
  export SCENARIO=no-service
  run_fault recover api-errors >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors recovery tolerates a missing Service'
}

test_api_errors_failure_paths() {
  reset_case
  export SCENARIO=no-worker-pods
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must fail when no worker pods exist'
  fi
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch without worker pods'

  reset_case
  export SCENARIO=pods-without-ip
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must fail when worker pods have no IP'
  fi
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch without a worker pod IP'

  reset_case
  export SCENARIO=pods-list-fail
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must surface a pod list failure'
  fi
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch after a pod list failure'

  reset_case
  export SCENARIO=processlist-fail
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must surface a processlist failure'
  fi
  [ "$(cat "$tmp/state/current_port")" = "mysql" ] || fail 'trap must restore targetPort after a processlist failure'
  [ ! -f "$tmp/state/original_port" ] || fail 'trap must clear the annotation after a processlist failure'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not run KILL when the processlist fails'

  reset_case
  export SCENARIO=kill-fail
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must surface a KILL failure'
  fi
  [ "$(cat "$tmp/state/current_port")" = "mysql" ] || fail 'trap must restore targetPort after a KILL failure'
  [ ! -f "$tmp/state/original_port" ] || fail 'trap must clear the annotation after a KILL failure'

  reset_case
  export ENDPOINTS_NEVER_READY=1
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must fail when the endpoint port never propagates'
  fi
  [ "$(cat "$tmp/state/current_port")" = "mysql" ] || fail 'trap must restore targetPort when endpoints stall'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not kill sessions before endpoints propagate'
}

test_kafka_recovery_waits_for_rollout
test_api_errors_injection
test_api_errors_recovery
test_api_errors_failure_paths

echo "fault-library tests passed"
