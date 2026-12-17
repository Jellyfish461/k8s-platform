#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

KUBECTL_LOG="$tmp/kubectl.log"
KILL_LOG="$tmp/kill.log"
SLEEP_LOG="$tmp/sleep.log"
CURL_LOG="$tmp/curl.log"

cat > "$tmp/kubectl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "$KUBECTL_LOG"

case "$*" in
  *"port-forward svc/order-web-api"*)
    printf '%s' "$$" > "$SERVICE_STATE/order_api_forward_pid"
    exec /bin/sleep 300
    ;;
  *"port-forward svc/kps-kube-prometheus-stack-prometheus"*)
    printf '%s' "$$" > "$SERVICE_STATE/prometheus_forward_pid"
    exec /bin/sleep 300
    ;;
  *"get service mysql"*)
    if [ "$SCENARIO" = "no-service" ]; then
      case "$*" in
        *"--ignore-not-found"*) exit 0 ;;
        *) exit 1 ;;
      esac
    fi
    case "$*" in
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
    if [ -n "${ENDPOINTS_STUCK_PORT:-}" ]; then
      printf '{"items":[{"ports":[{"port":%s}]}]}\n' "$ENDPOINTS_STUCK_PORT"
    else
      count=0
      if [ -f "$SERVICE_STATE/endpoint_calls" ]; then
        count=$(cat "$SERVICE_STATE/endpoint_calls")
      fi
      count=$((count + 1))
      printf '%s' "$count" > "$SERVICE_STATE/endpoint_calls"
      ready_port=3306
      if [ -f "$SERVICE_STATE/current_port" ] && [ "$(cat "$SERVICE_STATE/current_port")" = "3307" ]; then
        ready_port=3307
      fi
      if [ "$count" -le "${ENDPOINTS_NOT_READY_CALLS:-0}" ]; then
        printf '%s\n' '{"items":[{"ports":[{"port":3306}]}]}'
      else
        printf '{"items":[{"ports":[{"port":%s}]}]}\n' "$ready_port"
      fi
    fi
    ;;
  *"get pods"*"order-web-api,order-worker"*)
    case "$SCENARIO" in
      pods-list-fail)
        exit 1
        ;;
      no-worker-pods)
        printf '%s\n' '{"items":[]}'
        ;;
      pods-without-ip)
        printf '%s\n' '{"items":[{"status":{}},{"status":{}}]}'
        ;;
      *)
        printf '%s\n' '{"items":[{"metadata":{"labels":{"app.kubernetes.io/name":"order-web-api"}},"status":{"podIP":"192.0.2.10"}},{"metadata":{"labels":{"app.kubernetes.io/name":"order-worker"}},"status":{"podIP":"192.0.2.1"}}]}'
        ;;
    esac
    ;;
  *"get pods"*"app.kubernetes.io/name=order-worker"*)
    if [ -f "$SERVICE_STATE/worker_scaled_zero" ]; then
      printf '%s\n' '{"items":[]}'
    else
      printf '%s\n' '{"items":[{"status":{"podIP":"192.0.2.1"}}]}'
    fi
    ;;
  *"get secret middleware-credentials"*"mysql-root-password"*)
    if [ "$SCENARIO" = "secret-fail" ]; then
      exit 1
    fi
    printf '%s' 'fixture-root' | base64
    ;;
  *"get secret middleware-credentials"*"mysql-password"*)
    printf '%s' 'fixture-user' | base64
    ;;
  *"exec -i mysql-0"*"information_schema.PROCESSLIST"*)
    if [ "$SCENARIO" = "processlist-fail" ]; then
      exit 1
    fi
    if [ "$SCENARIO" = "no-sessions" ] ||
      { [ "$SCENARIO" = "delayed-sessions" ] && [ ! -f "$SERVICE_STATE/sessions_ready" ]; }; then
      printf '103\t192.0.2.2:54321\n'
    elif [ "$SCENARIO" = "sessions-retry" ]; then
      if [ ! -f "$SERVICE_STATE/kill_calls" ] ||
        [ "$(cat "$SERVICE_STATE/kill_calls")" -lt 2 ]; then
        printf '101\t192.0.2.1:54321\n102\t192.0.2.10:54321\n103\t192.0.2.2:54321\n'
      else
        printf '103\t192.0.2.2:54321\n'
      fi
    elif [ "$SCENARIO" != "sessions-persist" ] && [ -f "$SERVICE_STATE/killed" ]; then
      printf '103\t192.0.2.2:54321\n'
    else
      printf '101\t192.0.2.1:54321\n102\t192.0.2.10:54321\n103\t192.0.2.2:54321\n'
    fi
    ;;
  *"exec -i mysql-0"*)
    if [ "$SCENARIO" = "kill-fail" ]; then
      exit 1
    fi
    cat >> "$KILL_LOG"
    printf '1' > "$SERVICE_STATE/killed"
    kill_calls=0
    if [ -f "$SERVICE_STATE/kill_calls" ]; then
      kill_calls=$(cat "$SERVICE_STATE/kill_calls")
    fi
    kill_calls=$((kill_calls + 1))
    printf '%s' "$kill_calls" > "$SERVICE_STATE/kill_calls"
    ;;
  *"get pods"*"app.kubernetes.io/name=fault-pvc-nearly-full"*)
    printf '%s\n' '{"items":[{"metadata":{"name":"fault-pvc-nearly-full-abc"}}]}'
    ;;
  *"exec deployment/fault-pvc-nearly-full"*)
    printf '240000000\n'
    ;;
  *"get deployment order-worker"*"-o json"*)
    if [ "$SCENARIO" = "deployment-missing" ]; then
      case "$*" in
        *"--ignore-not-found"*) exit 0 ;;
        *) exit 1 ;;
      esac
    fi
    if [ -f "$SERVICE_STATE/worker_replicas" ]; then
      replicas=$(cat "$SERVICE_STATE/worker_replicas")
    else
      replicas=${CURRENT_REPLICAS:-1}
    fi
    status_replicas=$replicas
    if [ -f "$SERVICE_STATE/worker_scaled_zero" ]; then
      status_replicas=0
    fi
    original_replicas=
    if [ -f "$SERVICE_STATE/worker_original_replicas" ]; then
      original_replicas=$(cat "$SERVICE_STATE/worker_original_replicas")
    elif [ -n "${ORIGINAL_REPLICAS:-}" ]; then
      original_replicas=$ORIGINAL_REPLICAS
    fi
    if [ -n "$original_replicas" ]; then
      printf '{"metadata":{"annotations":{"fault-library/original-replicas":"%s"}},"spec":{"replicas":%s},"status":{"replicas":%s}}\n' "$original_replicas" "$replicas" "$status_replicas"
    else
      printf '{"metadata":{"annotations":{}},"spec":{"replicas":%s},"status":{"replicas":%s}}\n' "$replicas" "$status_replicas"
    fi
    ;;
  *"scale deployment order-worker"*)
    if [ "$SCENARIO" = "scale-fail" ]; then
      exit 1
    fi
    for arg in "$@"; do
      case "$arg" in
        --replicas=0)
          printf '0' > "$SERVICE_STATE/worker_replicas"
          printf '1' > "$SERVICE_STATE/worker_scaled_zero"
          ;;
        --replicas=*)
          printf '%s' "${arg#--replicas=}" > "$SERVICE_STATE/worker_replicas"
          rm -f "$SERVICE_STATE/worker_scaled_zero"
          ;;
      esac
    done
    ;;
  *"rollout status deployment/order-worker"*)
    if [ "$SCENARIO" = "rollout-fail" ]; then
      exit 1
    fi
    ;;
  *"annotate deployment order-worker"*)
    for arg in "$@"; do
      case "$arg" in
        fault-library/original-replicas-)
          rm -f "$SERVICE_STATE/worker_original_replicas"
          ;;
        fault-library/original-replicas=*)
          printf '%s' "${arg#*=}" > "$SERVICE_STATE/worker_original_replicas"
          ;;
      esac
    done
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

cat > "$tmp/curl" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >> "$CURL_LOG"

case "$*" in
  *"/api/orders"*)
    count=0
    if [ -f "$SERVICE_STATE/order_requests" ]; then
      count=$(cat "$SERVICE_STATE/order_requests")
    fi
    count=$((count + 1))
    printf '%s' "$count" > "$SERVICE_STATE/order_requests"
    if [ "$SCENARIO" = "delayed-sessions" ] && [ "$count" -ge 1 ]; then
      printf '1' > "$SERVICE_STATE/sessions_ready"
    fi
    exit 0
    ;;
  *"/api/v1/query"*)
    calls=0
    if [ -f "$SERVICE_STATE/prometheus_calls" ]; then
      calls=$(cat "$SERVICE_STATE/prometheus_calls")
    fi
    calls=$((calls + 1))
    printf '%s' "$calls" > "$SERVICE_STATE/prometheus_calls"
    case "$SCENARIO" in
      signal-fail)
        printf '%s\n' '{"status":"success","data":{"result":[]}}'
        ;;
      pvc-metric-fail)
        printf '%s\n' '{"status":"success","data":{"result":[]}}'
        ;;
      signal-delayed)
        if [ "$calls" -lt 2 ]; then
          printf '%s\n' '{"status":"success","data":{"result":[]}}'
        else
          printf '%s\n' '{"status":"success","data":{"result":[{"metric":{"alertname":"OrderDatabaseErrorRateHigh","alertstate":"firing"},"value":[0,"1"]}]}}'
        fi
        ;;
      signal-wrong-value)
        printf '%s\n' '{"status":"success","data":{"result":[{"metric":{"alertname":"OrderDatabaseErrorRateHigh","alertstate":"firing"},"value":[0,"0"]}]}}'
        ;;
      *)
        printf '%s\n' '{"status":"success","data":{"result":[{"metric":{"alertname":"OrderDatabaseErrorRateHigh","alertstate":"firing"},"value":[0,"1"]}]}}'
        ;;
    esac
    exit 0
    ;;
esac
exit 0
EOF

chmod +x "$tmp/curl"

reset_case() {
  cleanup_test_forwards
  rm -rf "$tmp/state"
  mkdir -p "$tmp/state"
  : > "$KUBECTL_LOG"
  : > "$KILL_LOG"
  : > "$SLEEP_LOG"
  : > "$CURL_LOG"
  export SCENARIO=ok
  unset ORIGINAL_REPLICAS CURRENT_REPLICAS ENDPOINTS_NOT_READY_CALLS ENDPOINTS_STUCK_PORT
}

run_fault() {
  PATH="$tmp:$PATH" \
    KUBECTL_LOG="$KUBECTL_LOG" \
    KILL_LOG="$KILL_LOG" \
    SLEEP_LOG="$SLEEP_LOG" \
    CURL_LOG="$CURL_LOG" \
    SERVICE_STATE="$tmp/state" \
    sh "$root/scripts/fault-library.sh" "$@"
}

cleanup_test_forwards() {
  for file in order_api_forward_pid prometheus_forward_pid; do
    if [ -f "$tmp/state/$file" ]; then
      pid=$(cat "$tmp/state/$file")
      kill "$pid" 2>/dev/null || true
    fi
  done
}

assert_forward_cleanup() {
  message=$1
  index=0
  while [ "$index" -lt 50 ]; do
    if [ -f "$tmp/state/order_api_forward_pid" ] && [ -f "$tmp/state/prometheus_forward_pid" ]; then
      break
    fi
    sleep 0.05
    index=$((index + 1))
  done
  for file in order_api_forward_pid prometheus_forward_pid; do
    [ -f "$tmp/state/$file" ] || fail "$message ($file was never started)"
    pid=$(cat "$tmp/state/$file")
    if kill -0 "$pid" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      fail "$message ($file is still running)"
    fi
  done
}

assert_single_forward_cleanup() {
  file=$1
  message=$2
  index=0
  while [ "$index" -lt 50 ]; do
    if [ -f "$tmp/state/$file" ]; then
      break
    fi
    sleep 0.05
    index=$((index + 1))
  done
  [ -f "$tmp/state/$file" ] || fail "$message ($file was never started)"
  pid=$(cat "$tmp/state/$file")
  if kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
    fail "$message ($file is still running)"
  fi
}

service_port() {
  if [ -f "$tmp/state/current_port" ]; then
    cat "$tmp/state/current_port"
  else
    printf '%s' mysql
  fi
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

line_number() {
  awk -v pattern="$1" 'index($0, pattern) { print NR; exit }' "$2"
}

line_count() {
  awk -v pattern="$1" 'index($0, pattern) { count++ } END { print count + 0 }' "$2"
}

assert_service_restored() {
  message=$1
  [ "$(service_port)" = "mysql" ] || fail "$message (service stayed on $(service_port))"
  [ ! -f "$tmp/state/original_port" ] || fail "$message (annotation remained)"
}

expect_inject_api_errors_failure() {
  scenario=$1
  message=$2
  reset_case
  export SCENARIO="$scenario"
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail "$message"
  fi
}

test_kafka_recovery_waits_for_rollout() {
  reset_case
  export ORIGINAL_REPLICAS=2
  run_fault recover kafka-lag >/dev/null
  assert_contains "$KUBECTL_LOG" 'scale deployment order-worker --replicas=2' 'kafka recovery restores original replicas'
  assert_contains "$KUBECTL_LOG" 'rollout status deployment/order-worker --timeout=180s' 'kafka recovery waits for rollout'
  assert_contains "$KUBECTL_LOG" 'annotate deployment order-worker fault-library/original-replicas-' 'kafka recovery clears annotation'
  scale_line=$(line_number 'scale deployment order-worker' "$KUBECTL_LOG")
  rollout_line=$(line_number 'rollout status deployment/order-worker' "$KUBECTL_LOG")
  [ "$scale_line" -lt "$rollout_line" ] || fail 'kafka recovery must scale before waiting for rollout'

  reset_case
  run_fault recover kafka-lag >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'scale deployment order-worker' 'kafka recovery is a no-op without an annotation'
  assert_not_contains "$KUBECTL_LOG" 'rollout status deployment/order-worker' 'kafka recovery skips rollout wait without an annotation'

  reset_case
  export SCENARIO=deployment-missing
  run_fault recover kafka-lag >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'scale deployment order-worker' 'kafka recovery skips an absent deployment'

  reset_case
  export SCENARIO=rollout-fail
  export ORIGINAL_REPLICAS=2
  if run_fault recover kafka-lag >/dev/null 2>&1; then
    fail 'kafka recovery must fail when rollout does not converge'
  fi
}

test_kafka_injection() {
  reset_case
  export CURRENT_REPLICAS=2
  run_fault inject kafka-lag >/dev/null
  assert_contains "$KUBECTL_LOG" 'annotate deployment order-worker fault-library/original-replicas=2 --overwrite' 'kafka injection records original replicas'
  assert_contains "$KUBECTL_LOG" 'scale deployment order-worker --replicas=0' 'kafka injection pauses the worker'
  annotate_line=$(line_number 'annotate deployment order-worker fault-library/original-replicas=2 --overwrite' "$KUBECTL_LOG")
  scale_line=$(line_number 'scale deployment order-worker --replicas=0' "$KUBECTL_LOG")
  [ "$annotate_line" -lt "$scale_line" ] || fail 'kafka injection must record replicas before scaling down'
  pods_line=$(line_number 'get pods -l app.kubernetes.io/name=order-worker -o json' "$KUBECTL_LOG")
  [ "$scale_line" -lt "$pods_line" ] || fail 'kafka injection must wait for worker pods to terminate'
  [ "$(cat "$tmp/state/worker_replicas")" = "0" ] || fail 'kafka injection must scale the worker to zero'
  [ "$(cat "$tmp/state/worker_original_replicas")" = "2" ] || fail 'kafka injection must preserve the original replica count'

  run_fault recover kafka-lag >/dev/null
  [ "$(cat "$tmp/state/worker_replicas")" = "2" ] || fail 'kafka recovery must restore the original two replicas'
  [ ! -f "$tmp/state/worker_original_replicas" ] || fail 'kafka recovery must clear the replica annotation'

  reset_case
  export SCENARIO=deployment-missing
  if run_fault inject kafka-lag >/dev/null 2>&1; then
    fail 'kafka injection must fail when the deployment is absent'
  fi

  reset_case
  export SCENARIO=scale-fail
  if run_fault inject kafka-lag >/dev/null 2>&1; then
    fail 'kafka injection must surface a scale failure'
  fi
}

test_api_errors_injection() {
  reset_case
  export ENDPOINTS_NOT_READY_CALLS=2
  run_fault inject api-errors >/dev/null
  assert_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors patches the MySQL Service'
  assert_contains "$KUBECTL_LOG" '"value":3307' 'api-errors points targetPort at 3307'
  endpoint_calls=$(line_count 'get endpointslice' "$KUBECTL_LOG")
  [ "$endpoint_calls" -eq 3 ] || fail "api-errors must poll endpoint propagation (got $endpoint_calls calls)"
  assert_contains "$KILL_LOG" 'KILL 101;' 'api-errors kills order-worker sessions'
  assert_contains "$KILL_LOG" 'KILL 102;' 'api-errors kills order-web-api sessions'
  assert_not_contains "$KILL_LOG" 'KILL 103;' 'api-errors leaves unrelated MySQL sessions alone'
  kill_count=$(awk 'END { print NR + 0 }' "$KILL_LOG")
  [ "$kill_count" -eq 2 ] || fail "api-errors must kill exactly the order-system sessions (got $kill_count)"
  assert_not_contains "$KUBECTL_LOG" 'rollout' 'api-errors must not restart any workload'
  assert_not_contains "$KUBECTL_LOG" 'scale deployment' 'api-errors must not scale any workload'
  assert_not_contains "$SLEEP_LOG" '2' 'api-errors must wait for endpoints instead of a fixed sleep'
  bare_service_reads=$(awk 'index($0, "get service mysql") && !index($0, "-o json") { count++ } END { print count + 0 }' "$KUBECTL_LOG")
  [ "$bare_service_reads" -eq 0 ] || fail 'api-errors must not issue redundant Service existence probes'
  endpoint_line=$(awk 'index($0, "get endpointslice") { line=NR } END { print line }' "$KUBECTL_LOG")
  kill_line=$(awk 'index($0, "mysql -uroot -N -B") && !index($0, "PROCESSLIST") { print NR; exit }' "$KUBECTL_LOG")
  [ "$endpoint_line" -lt "$kill_line" ] || fail 'api-errors must wait for endpoint propagation before killing sessions'
  processlist_calls=$(line_count 'information_schema.PROCESSLIST' "$KUBECTL_LOG")
  [ "$processlist_calls" -eq 2 ] || fail "api-errors must verify no sessions remain (got $processlist_calls processlist reads)"
  [ "$(service_port)" = "3307" ] || fail 'api-errors must leave the Service on 3307'
  [ "$(cat "$tmp/state/original_port")" = "mysql" ] || fail 'api-errors must record the original targetPort'
  assert_contains "$KUBECTL_LOG" 'port-forward svc/order-web-api' 'api-errors must drive requests through the order API'
  assert_contains "$KUBECTL_LOG" 'port-forward svc/kps-kube-prometheus-stack-prometheus' 'api-errors must query Prometheus'
  assert_contains "$CURL_LOG" '/api/orders' 'api-errors must drive order-system requests'
  assert_contains "$CURL_LOG" '/api/v1/query' 'api-errors must confirm the Prometheus alert signal'
  assert_forward_cleanup 'api-errors must stop its port-forwards'
}

test_api_errors_empty_and_delayed_sessions() {
  reset_case
  export SCENARIO=no-sessions
  run_fault inject api-errors >/dev/null
  [ "$(service_port)" = "3307" ] || fail 'api-errors must keep the broken port without existing sessions'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not kill unrelated sessions when none match'
  assert_contains "$CURL_LOG" '/api/orders' 'api-errors must drive requests when no sessions exist'
  assert_contains "$CURL_LOG" '/api/v1/query' 'api-errors must confirm the signal without existing sessions'
  assert_forward_cleanup 'api-errors must stop port-forwards without existing sessions'

  reset_case
  export SCENARIO=delayed-sessions
  run_fault inject api-errors >/dev/null
  assert_contains "$KILL_LOG" 'KILL 101;' 'api-errors must kill sessions that appear after requests'
  assert_contains "$KILL_LOG" 'KILL 102;' 'api-errors must kill delayed order-web-api sessions'
  assert_not_contains "$KILL_LOG" 'KILL 103;' 'api-errors must leave unrelated delayed sessions alone'
  assert_contains "$CURL_LOG" '/api/orders' 'api-errors must drive requests while waiting for sessions'
  assert_forward_cleanup 'api-errors must stop port-forwards after delayed sessions'
}

test_api_errors_session_kill_retries() {
  reset_case
  export SCENARIO=sessions-retry
  run_fault inject api-errors >/dev/null
  retries=$(line_count 'KILL 101;' "$KILL_LOG")
  [ "$retries" -eq 2 ] || fail "api-errors must retry KILL when sessions reappear (got $retries)"
  assert_not_contains "$KILL_LOG" 'KILL 103;' 'api-errors must keep ignoring unrelated sessions while retrying'
  [ "$(service_port)" = "3307" ] || fail 'api-errors must keep the broken port after retrying KILL'
  assert_forward_cleanup 'api-errors must stop port-forwards after retrying KILL'
}

test_api_errors_waits_for_signal() {
  reset_case
  export SCENARIO=signal-delayed
  run_fault inject api-errors >/dev/null
  prometheus_calls=$(cat "$tmp/state/prometheus_calls")
  [ "$prometheus_calls" -ge 2 ] || fail "api-errors must wait for the fault signal (got $prometheus_calls queries)"
  [ "$(service_port)" = "3307" ] || fail 'api-errors must keep the broken port after confirming the signal'
  assert_forward_cleanup 'api-errors must stop port-forwards after confirming the signal'
}

test_pvc_nearly_full_injection() {
  grep -q 'path: /metrics.txt' env/business/chaos/fault-pvc-nearly-full.yaml ||
    fail 'pvc-nearly-full metrics endpoint must use a text content type'
  reset_case
  run_fault inject pvc-nearly-full >/dev/null
  assert_contains "$KUBECTL_LOG" 'apply -f ' 'pvc-nearly-full must apply its manifest'
  assert_contains "$KUBECTL_LOG" 'fault-pvc-nearly-full.yaml' 'pvc-nearly-full must use the chaos manifest'
  assert_contains "$KUBECTL_LOG" 'rollout status deployment/fault-pvc-nearly-full' 'pvc-nearly-full must wait for the writer'
  assert_contains "$KUBECTL_LOG" 'exec deployment/fault-pvc-nearly-full' 'pvc-nearly-full must verify the file fill'
  assert_contains "$KUBECTL_LOG" 'port-forward svc/kps-kube-prometheus-stack-prometheus' 'pvc-nearly-full must confirm its exported volume metric'
  assert_contains "$CURL_LOG" 'fault-pvc-nearly-full' 'pvc-nearly-full must query the exported volume metric'
  assert_single_forward_cleanup prometheus_forward_pid 'pvc-nearly-full must stop its Prometheus port-forward'

  run_fault recover pvc-nearly-full >/dev/null
  assert_contains "$KUBECTL_LOG" 'delete deployment fault-pvc-nearly-full' 'pvc-nearly-full recovery must delete the writer'
  assert_contains "$KUBECTL_LOG" 'delete pvc fault-pvc-nearly-full' 'pvc-nearly-full recovery must delete the PVC'
  assert_contains "$KUBECTL_LOG" 'delete podmonitor fault-pvc-nearly-full' 'pvc-nearly-full recovery must delete the PodMonitor'

  reset_case
  export SCENARIO=pvc-metric-fail
  if run_fault inject pvc-nearly-full >/dev/null 2>&1; then
    fail 'pvc-nearly-full must fail when Prometheus does not scrape the exported metric'
  fi
  assert_contains "$KUBECTL_LOG" 'delete deployment fault-pvc-nearly-full' 'pvc-nearly-full failure must clean up the writer'
  assert_contains "$KUBECTL_LOG" 'delete podmonitor fault-pvc-nearly-full' 'pvc-nearly-full failure must clean up the PodMonitor'
  assert_single_forward_cleanup prometheus_forward_pid 'pvc-nearly-full failure must stop its Prometheus port-forward'
}

test_api_errors_recovery() {
  reset_case
  printf '3307' > "$tmp/state/current_port"
  printf 'mysql' > "$tmp/state/original_port"
  run_fault recover api-errors >/dev/null
  assert_service_restored 'api-errors recovery restores targetPort'
  json_reads=$(line_count 'get service mysql -o json' "$KUBECTL_LOG")
  [ "$json_reads" -eq 1 ] || fail "api-errors recovery must read the Service once (got $json_reads)"
  endpoint_calls=$(line_count 'get endpointslice' "$KUBECTL_LOG")
  [ "$endpoint_calls" -eq 1 ] || fail "api-errors recovery must wait for endpoint propagation (got $endpoint_calls calls)"
  bare_service_reads=$(awk 'index($0, "get service mysql") && !index($0, "-o json") { count++ } END { print count + 0 }' "$KUBECTL_LOG")
  [ "$bare_service_reads" -eq 0 ] || fail 'api-errors recovery must not issue redundant Service existence probes'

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
  endpoint_calls=$(line_count 'get endpointslice' "$KUBECTL_LOG")
  [ "$endpoint_calls" -eq 1 ] || fail "api-errors recovery must confirm endpoint propagation (got $endpoint_calls calls)"

  reset_case
  printf 'mysql' > "$tmp/state/current_port"
  printf 'mysql' > "$tmp/state/original_port"
  export ENDPOINTS_STUCK_PORT=3307
  if run_fault recover api-errors >/dev/null 2>&1; then
    fail 'api-errors recovery must fail when the old endpoint port persists'
  fi
  [ -f "$tmp/state/original_port" ] || fail 'api-errors recovery must keep the annotation on propagation failure'

  reset_case
  export SCENARIO=no-service
  run_fault recover api-errors >/dev/null
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors recovery tolerates a missing Service'

  reset_case
  export SCENARIO=service-read-fail
  if run_fault recover api-errors >/dev/null 2>&1; then
    fail 'api-errors recovery must surface a Service read failure'
  fi
}

test_api_errors_failure_paths() {
  expect_inject_api_errors_failure no-worker-pods 'api-errors must fail when no order-system pods exist'
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch without order-system pods'

  expect_inject_api_errors_failure pods-without-ip 'api-errors must fail when order-system pods have no IP'
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch without an order-system pod IP'

  expect_inject_api_errors_failure pods-list-fail 'api-errors must surface a pod list failure'
  assert_not_contains "$KUBECTL_LOG" 'patch service mysql' 'api-errors must not patch after a pod list failure'

  expect_inject_api_errors_failure service-read-fail 'api-errors must surface a Service read failure'
  expect_inject_api_errors_failure no-service 'api-errors must fail when the MySQL Service is absent'

  expect_inject_api_errors_failure patch-fail 'api-errors must surface a Service patch failure'
  assert_service_restored 'trap must clear state after a Service patch failure'

  expect_inject_api_errors_failure secret-fail 'api-errors must surface a root secret read failure'
  assert_service_restored 'trap must restore state after a secret read failure'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not kill sessions when the secret read fails'

  expect_inject_api_errors_failure processlist-fail 'api-errors must surface a processlist failure'
  assert_service_restored 'trap must restore state after a processlist failure'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not run KILL when the processlist fails'

  expect_inject_api_errors_failure kill-fail 'api-errors must surface a KILL failure'
  assert_service_restored 'trap must restore state after a KILL failure'

  expect_inject_api_errors_failure sessions-persist 'api-errors must fail when sessions persist after KILL'
  assert_service_restored 'trap must restore state when sessions persist'

  expect_inject_api_errors_failure signal-fail 'api-errors must fail when the fault signal never appears'
  assert_service_restored 'trap must restore state when the fault signal never appears'
  assert_forward_cleanup 'api-errors must stop port-forwards when signal confirmation fails'

  expect_inject_api_errors_failure signal-wrong-value 'api-errors must fail when the Prometheus alert is not firing'
  assert_service_restored 'trap must restore state when the Prometheus alert is not firing'
  assert_forward_cleanup 'api-errors must stop port-forwards when the alert value is wrong'

  reset_case
  export ENDPOINTS_STUCK_PORT=3306
  if run_fault inject api-errors >/dev/null 2>&1; then
    fail 'api-errors must fail when the endpoint port never propagates'
  fi
  assert_service_restored 'trap must restore state when endpoints stall'
  assert_not_contains "$KILL_LOG" 'KILL ' 'api-errors must not kill sessions before endpoints propagate'
}

test_kafka_recovery_waits_for_rollout
test_kafka_injection
test_api_errors_injection
test_api_errors_empty_and_delayed_sessions
test_api_errors_session_kill_retries
test_api_errors_waits_for_signal
test_pvc_nearly_full_injection
test_api_errors_recovery
test_api_errors_failure_paths

echo "fault-library tests passed"
