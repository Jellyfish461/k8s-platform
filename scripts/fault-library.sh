#!/usr/bin/env sh
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
chaos_dir="$root/env/business/chaos"
context=${KUBE_CONTEXT:-k8s-business}
action=${1:-list}
fault=${2:-}

k() {
  kubectl --context "$context" "$@"
}

wait_deployment() {
  namespace=$1
  name=$2
  timeout=${3:-120s}
  k -n "$namespace" rollout status "deployment/$name" --timeout="$timeout" >/dev/null
}

mysql_password() {
  k -n middleware get secret middleware-credentials -o jsonpath='{.data.mysql-password}' | base64 -d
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
  if root_password=$(k -n middleware get secret middleware-credentials -o jsonpath='{.data.mysql-root-password}' | base64 -d 2>/dev/null); then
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
  if ! k -n business get deployment order-worker >/dev/null 2>&1; then
    return 0
  fi
  replicas=$(k -n business get deployment order-worker -o json 2>/dev/null | jq -r '.metadata.annotations["fault-library/original-replicas"] // empty' || true)
  if [ -z "$replicas" ]; then
    replicas=1
  fi
  k -n business scale deployment order-worker --replicas="$replicas" >/dev/null
  wait_deployment business order-worker 180s
  k -n business annotate deployment order-worker fault-library/original-replicas- >/dev/null 2>&1 || true
}

recover_api_errors() {
  if ! k -n middleware get service mysql >/dev/null 2>&1; then
    return 0
  fi
  current_port=$(k -n middleware get service mysql -o json 2>/dev/null | jq -r '.spec.ports[0].targetPort // empty' || true)
  target_port=$(k -n middleware get service mysql -o json 2>/dev/null | jq -r '.metadata.annotations["fault-library/original-target-port"] // empty' || true)
  port_annotation=$(k -n middleware get service mysql -o json 2>/dev/null | jq -r '.metadata.annotations["fault-library/original-target-port"] // empty' || true)
  if [ -z "$target_port" ]; then
    target_port=mysql
  fi
  if [ "$current_port" = "$target_port" ] && [ -z "$port_annotation" ]; then
    return 0
  fi
  k -n middleware patch service mysql --type=json \
    -p "[{\"op\":\"replace\",\"path\":\"/spec/ports/0/targetPort\",\"value\":\"$target_port\"}]" >/dev/null
  k -n middleware annotate service mysql fault-library/original-target-port- >/dev/null 2>&1 || true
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
  if ! k -n business get deployment order-worker >/dev/null 2>&1; then
    echo "order-worker deployment is not available" >&2
    return 1
  fi
  replicas=$(k -n business get deployment order-worker -o jsonpath='{.spec.replicas}')
  if [ "$replicas" -gt 0 ]; then
    k -n business annotate deployment order-worker "fault-library/original-replicas=$replicas" --overwrite >/dev/null
  fi
  k -n business scale deployment order-worker --replicas=0 >/dev/null
}

kill_order_worker_mysql_sessions() {
  worker_ips=$(k -n business get pods -l app.kubernetes.io/name=order-worker -o json |
    jq -r '.items[].status.podIP // empty' | tr '\n' ' ')
  if [ -z "${worker_ips% }" ]; then
    echo "order-worker pod IP is not available" >&2
    return 1
  fi
  root_password=$(k -n middleware get secret middleware-credentials -o jsonpath='{.data.mysql-root-password}' | base64 -d)
  kills=$(
    k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot -N -B \
      -e "SELECT ID, HOST FROM information_schema.PROCESSLIST WHERE USER='platform' AND DB='platform'" |
      awk -v ips="$worker_ips" 'BEGIN { count=split(ips, podIPs, " ") } { for (i=1; i<=count; i++) if (index($2, podIPs[i] ":") == 1) print "KILL " $1 ";" }'
  )
  if [ -n "$kills" ]; then
    printf '%s\n' "$kills" |
      k -n middleware exec -i mysql-0 -- env MYSQL_PWD="$root_password" mysql -uroot -N -B >/dev/null 2>&1 || true
  fi
}

inject_api_errors() {
  if ! k -n middleware get service mysql >/dev/null 2>&1; then
    echo "mysql service is not available" >&2
    return 1
  fi
  if ! k -n business get pods -l app.kubernetes.io/name=order-worker >/dev/null 2>&1; then
    echo "order-worker pods are not available" >&2
    return 1
  fi
  target_port=$(k -n middleware get service mysql -o jsonpath='{.spec.ports[0].targetPort}')
  k -n middleware annotate service mysql "fault-library/original-target-port=$target_port" --overwrite >/dev/null
  k -n middleware patch service mysql --type=json \
    -p '[{"op":"replace","path":"/spec/ports/0/targetPort","value":3307}]' >/dev/null
  sleep 2
  kill_order_worker_mysql_sessions
}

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

inject_pvc_nearly_full() {
  k apply -f "$chaos_dir/fault-pvc-nearly-full.yaml" >/dev/null
  wait_deployment business fault-pvc-nearly-full
  wait_pvc_filled
}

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
