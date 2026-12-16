#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
chaos_dir="$root/env/business/chaos"
context=${KUBE_CONTEXT:-k8s-business}
action=${1:-list}
fault=${2:-}
target_port_annotation=fault-library/original-target-port
replicas_annotation=fault-library/original-replicas
broken_mysql_port=3307
order_api_forward_port=${ORDER_API_FORWARD_PORT:-18081}
prometheus_forward_port=${ORDER_PROM_FORWARD_PORT:-19091}
prometheus_service=${PROMETHEUS_SERVICE:-svc/kps-kube-prometheus-stack-prometheus}

k() {
  kubectl --context "$context" "$@"
}

wait_deployment() {
  namespace=$1
  name=$2
  timeout=${3:-120s}
  k -n "$namespace" rollout status "deployment/$name" --timeout="$timeout" >/dev/null
}

wait_deployment_scaled_down() {
  namespace=$1
  name=$2
  selector=$3
  timeout=${4:-180}
  index=0
  while [ "$index" -lt "$timeout" ]; do
    if ! deployment_json=$(k -n "$namespace" get deployment "$name" -o json 2>/dev/null); then
      echo "failed to read deployment $namespace/$name" >&2
      return 1
    fi
    replicas=$(printf '%s' "$deployment_json" | jq -r '.status.replicas // 0')
    if ! pods_json=$(k -n "$namespace" get pods -l "$selector" -o json 2>/dev/null); then
      echo "failed to list pods for $namespace/$name" >&2
      return 1
    fi
    pod_count=$(printf '%s' "$pods_json" | jq -r '.items | length')
    if [ "$replicas" = "0" ] && [ "$pod_count" = "0" ]; then
      return 0
    fi
    index=$((index + 1))
    sleep 1
  done
  echo "deployment $namespace/$name did not scale to zero" >&2
  return 1
}

middleware_secret() {
  encoded=$(k -n middleware get secret middleware-credentials -o jsonpath="{.data.$1}") || return 1
  [ -n "$encoded" ] || return 1
  printf '%s' "$encoded" | base64 -d
}

mysql_password() {
  middleware_secret mysql-password
}

mysql_root_password() {
  middleware_secret mysql-root-password
}

mysql_endpoint_port_matches() {
  expected_port=$1
  mode=$2
  k -n middleware get endpointslice -l kubernetes.io/service-name=mysql -o json 2>/dev/null |
    jq -e --arg expected "$expected_port" --arg mode "$mode" '
      [.items[]?.ports[]? | (.port | tostring)] as $ports |
      ($ports | length) > 0 and
      (if $mode == "present" then
        ($ports | unique) == [$expected]
      else
        ($ports | index($expected)) == null
      end)
    ' >/dev/null 2>&1
}

wait_mysql_endpoint_port_state() {
  expected_port=$1
  timeout=${2:-30}
  mode=${3:-present}
  index=0
  while [ "$index" -lt "$timeout" ]; do
    if mysql_endpoint_port_matches "$expected_port" "$mode"; then
      return 0
    fi
    index=$((index + 1))
    sleep 1
  done
  if [ "$mode" = "present" ]; then
    echo "mysql endpoint port did not become $expected_port" >&2
  else
    echo "mysql endpoint port is still $expected_port" >&2
  fi
  return 1
}

wait_mysql_endpoint_port() {
  wait_mysql_endpoint_port_state "$1" "${2:-30}" present
}

wait_mysql_endpoint_not_port() {
  wait_mysql_endpoint_port_state "$1" "${2:-30}" absent
}

drop_slow_tables() {
  if ! k -n middleware get pod mysql-0 >/dev/null 2>&1; then
    return 0
  fi
  password=$(mysql_password)
  {
    index=1
    while [ "$index" -le 12 ]; do
      printf 'DROP TABLE IF EXISTS fault_slow_%s;\n' "$index"
      index=$((index + 1))
    done
  } | k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$password" mysql -uplatform platform >/dev/null 2>&1 || true
  if root_password=$(mysql_root_password 2>/dev/null); then
    printf 'TRUNCATE TABLE performance_schema.events_statements_summary_by_digest;\n' |
      k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot >/dev/null 2>&1 || true
  fi
}

catalog() {
  cat <<'EOF'
bad-env	工作负载环境变量配置错误导致容器启动失败	sh scripts/fault-library.sh inject bad-env	sh scripts/fault-library.sh recover bad-env
bad-configmap	ConfigMap 内容错误导致容器启动失败	sh scripts/fault-library.sh inject bad-configmap	sh scripts/fault-library.sh recover bad-configmap
bad-image	镜像标签不存在导致 ImagePullBackOff	sh scripts/fault-library.sh inject bad-image	sh scripts/fault-library.sh recover bad-image
hpa-downscale	HPA 上限被下调导致副本不足	sh scripts/fault-library.sh inject hpa-downscale	sh scripts/fault-library.sh recover hpa-downscale
mysql-slow	MySQL 慢查询拖慢数据库	sh scripts/fault-library.sh inject mysql-slow	sh scripts/fault-library.sh recover mysql-slow
kafka-lag	消费者暂停导致 Kafka 消费积压	sh scripts/fault-library.sh inject kafka-lag	sh scripts/fault-library.sh recover kafka-lag
api-errors	MySQL Service 指向错误端口导致 API 数据库报错	sh scripts/fault-library.sh inject api-errors	sh scripts/fault-library.sh recover api-errors
oom-killed	容器内存超限被 OOMKilled	sh scripts/fault-library.sh inject oom-killed	sh scripts/fault-library.sh recover oom-killed
node-disk-pressure	节点磁盘压力触发驱逐风险	sh scripts/fault-library.sh inject node-disk-pressure	sh scripts/fault-library.sh recover node-disk-pressure
pvc-nearly-full	PVC 用量接近容量上限	sh scripts/fault-library.sh inject pvc-nearly-full	sh scripts/fault-library.sh recover pvc-nearly-full
crashloop-no-alert	未配置告警的 CrashLoop 只能靠巡检发现	sh scripts/fault-library.sh inject crashloop-no-alert	sh scripts/fault-library.sh recover crashloop-no-alert
EOF
}

list_faults() {
  printf '%-20s %-42s %s\n' "FAULT" "STANDARD ROOT CAUSE" "INJECT"
  catalog | while IFS='	' read -r id cause inject _; do
    printf '%-20s %-42s %s\n' "$id" "$cause" "$inject"
  done
}

recover_bad_env() {
  k -n business delete deployment fault-bad-env --ignore-not-found >/dev/null 2>&1 || true
}

recover_bad_configmap() {
  k -n business delete deployment fault-bad-configmap --ignore-not-found >/dev/null 2>&1 || true
  k -n business delete configmap fault-bad-config --ignore-not-found >/dev/null 2>&1 || true
}

recover_bad_image() {
  k -n business delete deployment fault-bad-image --ignore-not-found >/dev/null 2>&1 || true
}

recover_hpa() {
  k -n business delete deployment fault-hpa --ignore-not-found >/dev/null 2>&1 || true
  k -n business delete hpa fault-hpa --ignore-not-found >/dev/null 2>&1 || true
  k -n business delete prometheusrule fault-hpa --ignore-not-found >/dev/null 2>&1 || true
}

recover_mysql_slow() {
  drop_slow_tables
}

recover_kafka_lag() {
  if ! deployment_json=$(k -n business get deployment order-worker -o json --ignore-not-found 2>/dev/null); then
    echo "failed to read order-worker deployment" >&2
    return 1
  fi
  if [ -z "$deployment_json" ]; then
    return 0
  fi
  replicas=$(printf '%s' "$deployment_json" | jq -r --arg key "$replicas_annotation" '.metadata.annotations[$key] // empty')
  if [ -z "$replicas" ]; then
    return 0
  fi
  case "$replicas" in
    *[!0-9]*) echo "invalid original-replicas annotation: $replicas" >&2; return 1 ;;
  esac
  k -n business scale deployment order-worker --replicas="$replicas" >/dev/null
  wait_deployment business order-worker 180s
  k -n business annotate deployment order-worker "$replicas_annotation-" >/dev/null 2>&1 || true
}

recover_api_errors() {
  if ! service_json=$(k -n middleware get service mysql -o json --ignore-not-found 2>/dev/null); then
    echo "failed to read mysql service" >&2
    return 1
  fi
  if [ -z "$service_json" ]; then
    return 0
  fi
  current_port=$(printf '%s' "$service_json" | jq -r '.spec.ports[0].targetPort // empty')
  port_annotation=$(printf '%s' "$service_json" | jq -r --arg key "$target_port_annotation" '.metadata.annotations[$key] // empty')
  target_port=${port_annotation:-mysql}
  case "$target_port" in
    *[!A-Za-z0-9-]*) echo "invalid original-target-port annotation: $target_port" >&2; return 1 ;;
  esac
  if [ "$current_port" = "$target_port" ] && [ -z "$port_annotation" ]; then
    return 0
  fi
  if [ "$current_port" != "$target_port" ]; then
    k -n middleware patch service mysql --type=json \
      -p "[{\"op\":\"replace\",\"path\":\"/spec/ports/0/targetPort\",\"value\":\"$target_port\"}]" >/dev/null
  fi
  if [ -n "$port_annotation" ] || [ "$current_port" = "$broken_mysql_port" ]; then
    wait_mysql_endpoint_not_port "$broken_mysql_port" 30
  fi
  if [ -n "$port_annotation" ]; then
    k -n middleware annotate service mysql "$target_port_annotation-" >/dev/null
  fi
}

recover_oom_killed() {
  k -n business delete deployment fault-oom --ignore-not-found >/dev/null 2>&1 || true
}

recover_node_disk_pressure() {
  k -n business delete event fault-node-disk-pressure-k8s-worker2 --ignore-not-found >/dev/null 2>&1 || true
}

recover_pvc_nearly_full() {
  k -n business delete deployment fault-pvc-nearly-full --ignore-not-found --wait=true >/dev/null 2>&1 || true
  k -n business delete pvc fault-pvc-nearly-full --ignore-not-found --wait=true >/dev/null 2>&1 || true
  k -n business delete podmonitor fault-pvc-nearly-full --ignore-not-found --wait=true >/dev/null 2>&1 || true
}

recover_crashloop_no_alert() {
  k -n business delete deployment fault-crashloop-no-alert --ignore-not-found --wait=true >/dev/null 2>&1 || true
}

inject_bad_env() {
  k apply -f "$chaos_dir/fault-bad-env.yaml" >/dev/null
  wait_deployment business fault-bad-env
  k -n business set env deployment/fault-bad-env FAULT_ENV=broken >/dev/null
}

inject_bad_configmap() {
  k apply -f "$chaos_dir/fault-bad-configmap.yaml" >/dev/null
  wait_deployment business fault-bad-configmap
  k -n business patch configmap fault-bad-config --type merge -p '{"data":{"mode":"broken"}}' >/dev/null
  k -n business rollout restart deployment/fault-bad-configmap >/dev/null
}

inject_bad_image() {
  k apply -f "$chaos_dir/fault-bad-image.yaml" >/dev/null
}

inject_hpa_downscale() {
  k apply -f "$chaos_dir/fault-hpa.yaml" >/dev/null
  wait_deployment business fault-hpa
  k -n business patch hpa fault-hpa --type merge -p '{"spec":{"minReplicas":1,"maxReplicas":1}}' >/dev/null
}

inject_mysql_slow() {
  if ! k -n middleware get pod mysql-0 >/dev/null 2>&1; then
    echo "mysql-0 is not available" >&2
    return 1
  fi
  password=$(mysql_password)
  {
    index=1
    while [ "$index" -le 12 ]; do
      printf 'DROP TABLE IF EXISTS fault_slow_%s;\n' "$index"
      printf 'CREATE TABLE fault_slow_%s (id int);\n' "$index"
      printf 'INSERT INTO fault_slow_%s VALUES (1);\n' "$index"
      printf 'SELECT SLEEP(1.2) FROM fault_slow_%s;\n' "$index"
      index=$((index + 1))
    done
  } | k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$password" mysql -uplatform platform >/dev/null
}

inject_kafka_lag() {
  if ! deployment_json=$(k -n business get deployment order-worker -o json --ignore-not-found 2>/dev/null); then
    echo "failed to read order-worker deployment" >&2
    return 1
  fi
  if [ -z "$deployment_json" ]; then
    echo "order-worker deployment is not available" >&2
    return 1
  fi
  replicas=$(printf '%s' "$deployment_json" | jq -r '.spec.replicas // empty')
  case "$replicas" in
    ''|*[!0-9]*) echo "invalid order-worker replicas: $replicas" >&2; return 1 ;;
  esac
  if [ "$replicas" -gt 0 ]; then
    k -n business annotate deployment order-worker "$replicas_annotation=$replicas" --overwrite >/dev/null
  fi
  k -n business scale deployment order-worker --replicas=0 >/dev/null
  wait_deployment_scaled_down business order-worker 'app.kubernetes.io/name=order-worker' 180
}

order_system_pod_ips() {
  if ! pods_json=$(k -n business get pods -l 'app.kubernetes.io/name in (order-web-api,order-worker)' -o json); then
    return 1
  fi
  printf '%s' "$pods_json" | jq -r '[.items[].status.podIP // empty] | map(select(. != "")) | join(" ")'
}

kill_order_system_mysql_sessions() {
  order_ips=$1
  root_password=$2
  if [ -z "$order_ips" ]; then
    echo "order system pod IP is not available" >&2
    return 1
  fi
  index=0
  while [ "$index" -lt 5 ]; do
    if ! processlist=$(
      k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot -N -B \
        -e "SELECT ID, HOST FROM information_schema.PROCESSLIST WHERE USER='platform' AND DB='platform'"
    ); then
      echo "failed to read MySQL processlist" >&2
      return 1
    fi
    kill_statements=$(
      printf '%s\n' "$processlist" |
        awk -v ips="$order_ips" 'BEGIN { count=split(ips, podIPs, " ") } { for (i=1; i<=count; i++) if (index($2, podIPs[i] ":") == 1) print "KILL " $1 ";" }'
    )
    if [ -z "$kill_statements" ]; then
      if [ "$index" -lt 4 ]; then
        drive_order_api_request
        index=$((index + 1))
        sleep 1
        continue
      fi
      return 0
    fi
    if ! printf '%s\n' "$kill_statements" |
      k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot -N -B >/dev/null; then
      echo "failed to kill order-system MySQL sessions" >&2
      return 1
    fi
    verify=0
    while [ "$verify" -lt 5 ]; do
      sleep 1
      if ! processlist=$(
        k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot -N -B \
          -e "SELECT ID, HOST FROM information_schema.PROCESSLIST WHERE USER='platform' AND DB='platform'"
      ); then
        echo "failed to read MySQL processlist" >&2
        return 1
      fi
      kill_statements=$(
        printf '%s\n' "$processlist" |
          awk -v ips="$order_ips" 'BEGIN { count=split(ips, podIPs, " ") } { for (i=1; i<=count; i++) if (index($2, podIPs[i] ":") == 1) print "KILL " $1 ";" }'
      )
      if [ -z "$kill_statements" ]; then
        return 0
      fi
      verify=$((verify + 1))
    done
    echo "order-system MySQL sessions persisted after kill" >&2
    return 1
  done
  return 0
}

cleanup_order_api_port_forwards() {
  if [ -n "${order_api_forward_pid:-}" ]; then
    kill "$order_api_forward_pid" 2>/dev/null || true
    wait "$order_api_forward_pid" 2>/dev/null || true
    order_api_forward_pid=
  fi
  if [ -n "${prometheus_forward_pid:-}" ]; then
    kill "$prometheus_forward_pid" 2>/dev/null || true
    wait "$prometheus_forward_pid" 2>/dev/null || true
    prometheus_forward_pid=
  fi
}

start_order_api_port_forward() {
  kubectl --context "$context" -n business port-forward svc/order-web-api "${order_api_forward_port}:80" >/dev/null 2>&1 &
  order_api_forward_pid=$!
}

start_prometheus_port_forward() {
  kubectl --context "$context" -n monitoring port-forward "$prometheus_service" "${prometheus_forward_port}:9090" >/dev/null 2>&1 &
  prometheus_forward_pid=$!
}

drive_order_api_request() {
  curl -sS --max-time 5 -o /dev/null -X POST \
    -H 'Content-Type: application/json' \
    --data '{"customer_id":"fault-api-errors","product_id":"sku-book","quantity":1}' \
    "http://127.0.0.1:${order_api_forward_port}/api/orders" >/dev/null 2>&1 || true
}

drive_order_api_requests() {
  request_index=0
  while [ "$request_index" -lt 5 ]; do
    drive_order_api_request
    request_index=$((request_index + 1))
  done
}

wait_order_db_error_signal() {
  index=0
  while [ "$index" -lt 60 ]; do
    drive_order_api_requests
    if response=$(curl -fsS --max-time 5 --get \
      --data-urlencode 'query=ALERTS{alertname="OrderDatabaseErrorRateHigh",alertstate="firing"}' \
      "http://127.0.0.1:${prometheus_forward_port}/api/v1/query" 2>/dev/null) &&
      printf '%s' "$response" |
        jq -e '.status == "success" and (.data.result | length > 0) and ([.data.result[].value[1]] | any(. == "1"))' >/dev/null 2>&1; then
      return 0
    fi
    index=$((index + 1))
    sleep 5
  done
  echo "OrderDatabaseErrorRateHigh did not fire after api-errors injection" >&2
  return 1
}

inject_api_errors() (
  order_api_forward_pid=
  prometheus_forward_pid=
  trap cleanup_order_api_port_forwards EXIT INT TERM
  if ! order_ips=$(order_system_pod_ips); then
    echo "failed to list order system pods" >&2
    return 1
  fi
  if [ -z "$order_ips" ]; then
    echo "order system pods are not available" >&2
    return 1
  fi
  if ! service_json=$(k -n middleware get service mysql -o json --ignore-not-found 2>/dev/null); then
    echo "mysql service is not available" >&2
    return 1
  fi
  if [ -z "$service_json" ]; then
    echo "mysql service is not available" >&2
    return 1
  fi
  original_port=$(printf '%s' "$service_json" |
    jq -r --arg key "$target_port_annotation" '.metadata.annotations[$key] // .spec.ports[0].targetPort // empty')
  case "$original_port" in
    ''|*[!A-Za-z0-9-]*) echo "invalid mysql targetPort: $original_port" >&2; return 1 ;;
  esac
  k -n middleware annotate service mysql "$target_port_annotation=$original_port" --overwrite >/dev/null
  k -n middleware patch service mysql --type=json \
    -p "[{\"op\":\"replace\",\"path\":\"/spec/ports/0/targetPort\",\"value\":$broken_mysql_port}]" >/dev/null
  wait_mysql_endpoint_port "$broken_mysql_port" 30
  if ! root_password=$(mysql_root_password); then
    echo "failed to read MySQL root password" >&2
    return 1
  fi
  start_order_api_port_forward
  start_prometheus_port_forward
  kill_order_system_mysql_sessions "$order_ips" "$root_password"
  wait_order_db_error_signal
)

inject_oom_killed() {
  k apply -f "$chaos_dir/fault-oom.yaml" >/dev/null
}

inject_node_disk_pressure() {
  k -n business delete event fault-node-disk-pressure-k8s-worker2 --ignore-not-found >/dev/null 2>&1 || true
  k apply -f "$chaos_dir/fault-node-disk-pressure-event.yaml" >/dev/null
}

wait_pvc_filled() {
  index=0
  while [ "$index" -lt 120 ]; do
    size=$(k -n business exec deployment/fault-pvc-nearly-full -- sh -c 'wc -c < /data/fill 2>/dev/null || echo 0' 2>/dev/null | tr -d '[:space:]' || true)
    if [ "${size:-0}" -ge 220000000 ]; then
      return 0
    fi
    index=$((index + 1))
    sleep 2
  done
  echo "PVC data fill did not reach 220 MB" >&2
  return 1
}

wait_pvc_prometheus_metric() {
  pod_name=$1
  index=0
  while [ "$index" -lt 30 ]; do
    if response=$(curl -fsS --max-time 5 --get \
      --data-urlencode "query=max(kubelet_volume_stats_used_bytes{namespace=\"business\",persistentvolumeclaim=\"fault-pvc-nearly-full\",source=\"fault-library\",fault_instance=\"$pod_name\"} / kubelet_volume_stats_capacity_bytes{namespace=\"business\",persistentvolumeclaim=\"fault-pvc-nearly-full\",source=\"fault-library\",fault_instance=\"$pod_name\"} * 100) >= 90" \
      "http://127.0.0.1:${prometheus_forward_port}/api/v1/query" 2>/dev/null) &&
      printf '%s' "$response" |
        jq -e '.status == "success" and (.data.result | length > 0)' >/dev/null 2>&1; then
      return 0
    fi
    index=$((index + 1))
    sleep 5
  done
  echo "fault PVC usage metric did not reach 90% in Prometheus" >&2
  return 1
}

inject_pvc_nearly_full() (
  prometheus_forward_pid=
  trap cleanup_order_api_port_forwards EXIT INT TERM
  k apply -f "$chaos_dir/fault-pvc-nearly-full.yaml" >/dev/null
  wait_deployment business fault-pvc-nearly-full
  wait_pvc_filled
  if ! pod_name=$(k -n business get pods -l app.kubernetes.io/name=fault-pvc-nearly-full -o json |
    jq -r '.items[0].metadata.name // empty'); then
    echo "failed to read fault-pvc-nearly-full pod" >&2
    return 1
  fi
  if [ -z "$pod_name" ]; then
    echo "fault-pvc-nearly-full pod is not available" >&2
    return 1
  fi
  start_prometheus_port_forward
  wait_pvc_prometheus_metric "$pod_name"
)

wait_crashloop_backoff() {
  index=0
  while [ "$index" -lt 120 ]; do
    state=$(k -n business get pods -l app.kubernetes.io/name=fault-crashloop-no-alert -o json 2>/dev/null |
      jq -r '.items[0].status.containerStatuses[0] | [(.restartCount // 0), (.state.waiting.reason // ""), (.state.terminated.exitCode // "")] | @tsv' 2>/dev/null || true)
    restarts=$(printf '%s\n' "$state" | cut -f1)
    reason=$(printf '%s\n' "$state" | cut -f2)
    exit_code=$(printf '%s\n' "$state" | cut -f3)
    if [ "$reason" = "CrashLoopBackOff" ] || { [ "$restarts" -ge 1 ] && [ -n "$exit_code" ] && [ "$exit_code" -ne 0 ]; }; then
      return 0
    fi
    index=$((index + 1))
    sleep 2
  done
  echo "fault-crashloop-no-alert did not enter CrashLoopBackOff" >&2
  return 1
}

inject_crashloop_no_alert() {
  k apply -f "$chaos_dir/fault-crashloop-no-alert.yaml" >/dev/null
  wait_crashloop_backoff
}

inject_fault() {
  case "$1" in
    bad-env) inject_bad_env ;;
    bad-configmap) inject_bad_configmap ;;
    bad-image) inject_bad_image ;;
    hpa-downscale) inject_hpa_downscale ;;
    mysql-slow) inject_mysql_slow ;;
    kafka-lag) inject_kafka_lag ;;
    api-errors) inject_api_errors ;;
    oom-killed) inject_oom_killed ;;
    node-disk-pressure) inject_node_disk_pressure ;;
    pvc-nearly-full) inject_pvc_nearly_full ;;
    crashloop-no-alert) inject_crashloop_no_alert ;;
    *) echo "unknown fault: $1" >&2; return 2 ;;
  esac
}

recover_fault() {
  case "$1" in
    bad-env) recover_bad_env ;;
    bad-configmap) recover_bad_configmap ;;
    bad-image) recover_bad_image ;;
    hpa-downscale) recover_hpa ;;
    mysql-slow) recover_mysql_slow ;;
    kafka-lag) recover_kafka_lag ;;
    api-errors) recover_api_errors ;;
    oom-killed) recover_oom_killed ;;
    node-disk-pressure) recover_node_disk_pressure ;;
    pvc-nearly-full) recover_pvc_nearly_full ;;
    crashloop-no-alert) recover_crashloop_no_alert ;;
    *) echo "unknown fault: $1" >&2; return 2 ;;
  esac
}

status_fault() {
  case "$1" in
    bad-env) k -n business get deployment fault-bad-env -o wide ;;
    bad-configmap) k -n business get deployment fault-bad-configmap configmap/fault-bad-config -o wide ;;
    bad-image) k -n business get deployment fault-bad-image -o wide ;;
    hpa-downscale) k -n business get deployment fault-hpa hpa/fault-hpa -o wide ;;
    mysql-slow) k -n middleware exec mysql-0 -- env MYSQL_PWD="$(mysql_password)" mysql -uplatform platform -e 'SHOW TABLES LIKE "fault_slow_%";' ;;
    kafka-lag) k -n business get deployment order-worker -o wide ;;
    api-errors) k -n middleware get service mysql -o wide ;;
    oom-killed) k -n business get deployment fault-oom -o wide ;;
    node-disk-pressure) k -n business get event fault-node-disk-pressure-k8s-worker2 -o wide ;;
    pvc-nearly-full) k -n business get deployment fault-pvc-nearly-full persistentvolumeclaim/fault-pvc-nearly-full -o wide ;;
    crashloop-no-alert) k -n business get deployment fault-crashloop-no-alert -o wide ;;
    *) echo "unknown fault: $1" >&2; return 2 ;;
  esac
}

injected=1
on_exit() {
  if [ "$injected" -eq 0 ]; then
    echo "injection failed; cleaning up $fault" >&2
    recover_fault "$fault" >/dev/null 2>&1 || true
  fi
}

case "$action" in
  list|help|-h|--help)
    list_faults
    ;;
  catalog)
    catalog
    ;;
  inject)
    [ -n "$fault" ] || { echo "usage: sh scripts/fault-library.sh inject <fault>" >&2; exit 2; }
    recover_fault "$fault" >/dev/null 2>&1 || true
    injected=0
    trap on_exit EXIT INT TERM
    inject_fault "$fault"
    injected=1
    echo "injected $fault"
    ;;
  recover)
    [ -n "$fault" ] || { echo "usage: sh scripts/fault-library.sh recover <fault>" >&2; exit 2; }
    recover_fault "$fault"
    echo "recovered $fault"
    ;;
  status)
    [ -n "$fault" ] || { echo "usage: sh scripts/fault-library.sh status <fault>" >&2; exit 2; }
    status_fault "$fault"
    ;;
  *)
    echo "usage: sh scripts/fault-library.sh [list|catalog|inject|recover|status] [fault]" >&2
    exit 2
    ;;
esac
