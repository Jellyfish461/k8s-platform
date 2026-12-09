# 中间件命名空间

`middleware` 命名空间用自包含 Helm chart 安装四个被巡检对象：

| 组件 | 镜像 | NodePort | 存储 |
|---|---|---|---|
| MySQL 8 | `mysql:8.0` | `30306` -> `3306` | PVC 1 GiB |
| Redis 7 | `redis:7-alpine` | `30379` -> `6379` | 无状态 |
| Kafka KRaft | `apache/kafka:3.9.1` | `30092` -> `9094` | PVC 1 GiB |
| Nginx | `nginx:1.27-alpine` | `30080` -> `80` | 无状态，开启 `stub_status` |

## 安装

```sh
helm upgrade --install middleware env/middleware \
  --namespace middleware \
  -f env/middleware/values.yaml \
  -f env/middleware/values.local.yaml \
  --wait --timeout 15m
```

`values.local.yaml` 未跟踪，只保存真实 worker2 地址（Kafka 的 `advertised.listeners` 必须指向节点 IP）。

MySQL 默认调度到 `k8s-worker1`，Kafka 留在 `k8s-worker2`。worker2 只有 2 vCPU / 4 GiB，且承载
`monitoring` 栈；MySQL 8 初始化在该节点会触发内存压力，导致 kubelet 失联。MySQL 的 startupProbe
因此放宽到 120 × 10s，并直接用 `platform` 用户执行 `SELECT 1`，避免初始化未完成时被误判为可用。

## 凭据

Helm 首次安装时生成随机密码，写入 Secret `middleware-credentials`：

| 键 | 用途 |
|---|---|
| `mysql-root-password` | MySQL root |
| `mysql-password` | MySQL 用户 `platform` |
| `redis-password` | Redis `requirepass` |

Secret 是中间件凭据的唯一真源；README 与仓库只记录键名，不记录密码。`lookup` 会在 `helm upgrade` 时复用已有 Secret，避免密码轮换。

读取示例：

```sh
kubectl get secret -n middleware middleware-credentials \
  -o jsonpath='{.data.redis-password}' | base64 -d
```

## Kafka listener

- 集群内：`kafka.middleware.svc.cluster.local:9092`
- 集群外：`<worker2-ip>:30092`
- `advertised.listeners`：`INTERNAL://kafka.middleware.svc.cluster.local:9092,EXTERNAL://<worker2-ip>:30092`
- KRaft 单 broker，`KAFKA_CONTROLLER_QUORUM_VOTERS=1@127.0.0.1:9093`。

## 验收

在 `k8s-dev` 上执行下列命令，临时容器落在 `k8s-ops`：

```sh
REDIS_PW=$(kubectl get secret -n middleware middleware-credentials -o jsonpath='{.data.redis-password}' | base64 -d)
ssh k8s-ops "docker run --rm redis:7-alpine redis-cli -h <worker1-ip> -p 30379 -a '$REDIS_PW' ping"

MYSQL_PW=$(kubectl get secret -n middleware middleware-credentials -o jsonpath='{.data.mysql-password}' | base64 -d)
ssh k8s-ops "docker run --rm mysql:8.0 mysql -h <worker1-ip> -P 30306 -uplatform -p'$MYSQL_PW' -e 'select 1'"

ssh k8s-ops "curl -s http://<worker1-ip>:30080/nginx_status"
```

Kafka 用 `apache/kafka` 镜像内的脚本从 `k8s-ops`（临时容器）生产/消费；详见 ticket 05 的 Comments。
