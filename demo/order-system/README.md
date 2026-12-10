# Mini order system

这是一个只用于运维平台演示的迷你订单系统。`web-api` 接收创建订单请求并把 `OrderCreated`
事件写入 Kafka；`order-worker` 消费事件后幂等写入 MySQL；商品信息先查 Redis，未命中再读
MySQL 并回填 Redis。Nginx 只做 HTTP 反向代理，`load-gen` 按 QPS 持续产生流量。

```mermaid
flowchart LR
  lg[load-gen] --> nginx[Nginx] --> api[web-api]
  api --> Redis[(Redis)]
  api --> MySQL[(MySQL)]
  api --> Kafka[(Kafka)]
  Kafka --> worker[order-worker]
  worker --> MySQL
  api -.-> Prom[Prometheus]
  worker -.-> Prom
```

## Module layout

| 程序 | 入口 | 说明 |
|---|---|---|
| `order-init` | `cmd/init` | 幂等创建 `products` / `orders` 表、种子商品和 `order-created` topic |
| `order-web-api` | `cmd/web-api` | Gin REST API、Redis 商品缓存、Prometheus 指标 |
| `order-worker` | `cmd/order-worker` | Kafka consumer group、幂等订单写入、消费延迟指标 |
| `order-loadgen` | `cmd/loadgen` | 可配置 QPS 的 HTTP 流量生成器 |

接口：

```sh
POST /api/orders
{"customer_id":"customer-1","product_id":"sku-book","quantity":2}

# 返回 202，订单先处于 PENDING；worker 消费后可在 MySQL 看到 COMPLETED
{"id":"...","status":"PENDING"}

GET /api/orders/<id>
GET /healthz
GET /readyz
```

种子商品 ID 是 `sku-book`、`sku-pen` 和 `sku-cup`。

## Local checks

单元测试通过 fake Redis、fake MySQL、fake Kafka 驱动 `web-api` 和 `order-worker`，不需要真实
中间件或集群：

```sh
cd demo/order-system
gofmt -l cmd internal
go test ./...
go vet ./...
go build ./...
```

镜像构建使用模块目录作为 context：

```sh
docker build -f demo/order-system/Dockerfile -t ghcr.io/jellyfish461/k8s-platform-order-system:dev demo/order-system
```

## Configuration and credentials

| 变量 | 默认值 | 说明 |
|---|---|---|
| `ORDER_API_ADDR` | `:8080` | API 监听地址 |
| `ORDER_METRICS_ADDR` | `:9090` | Prometheus 指标地址 |
| `ORDER_MYSQL_ADDR` | `mysql.middleware.svc.cluster.local:3306` | MySQL Service |
| `ORDER_MYSQL_DATABASE` | `platform` | 中间件 chart 已为 `platform` 用户创建的数据库 |
| `ORDER_REDIS_ADDR` | `redis.middleware.svc.cluster.local:6379` | Redis Service |
| `ORDER_KAFKA_BROKER` | 无 | 必填；`kafka.middleware.svc.cluster.local:9092` |
| `ORDER_KAFKA_TOPIC` | `order-created` | Kafka topic |
| `ORDER_CACHE_TTL` | `5m` | 商品缓存 TTL |
| `LOADGEN_API_URL` | `http://order-nginx.business.svc.cluster.local/` | Nginx 入口 |
| `LOADGEN_QPS` | `5` | 流量生成 QPS |

`ORDER_MYSQL_PASSWORD` 和 `ORDER_REDIS_PASSWORD` 只由 Kubernetes 注入，来源分别是
`middleware-credentials` Secret 的 `mysql-password` 和 `redis-password` 键。仓库和命令输出不得
包含真实密码。

Helm chart 在 `env/business/`。镜像可用后重复部署：

```sh
helm upgrade --install business env/business -n business --wait --timeout 15m
```

## Metrics and alerts

| 指标 | 含义 |
|---|---|
| `order_api_cache_lookups_total` / `order_api_cache_hits_total` | 商品缓存查询和命中 |
| `order_api_request_duration_seconds` | API 请求延迟 |
| `order_worker_consumer_lag_seconds` | 消费到事件时的消息年龄 |
| `order_worker_consumer_lag_messages` | 最近一次拉取后的分区 lag |
| `order_db_errors_total` | web-api 和 order-worker 的 MySQL 错误 |

`PrometheusRule order-system` 包含消费延迟、缓存命中率和数据库错误率告警，并进入监控栈已有
Alertmanager webhook。

## Human cluster acceptance

以下步骤需要用户授权访问真实业务集群；本文档的作者未执行任何集群写入：

1. 构建并发布镜像，或在 `k8s-worker1` 本地导入 `:dev` 镜像；所有 Go 组件使用同一个多二进制镜像。
2. 从 `k8s-dev` 执行 `make env`（实际执行 `helm upgrade --install business env/business -n business --wait`）。
3. 验证 `kubectl get pods,job,svc,prometheusrule -n business -l app.kubernetes.io/part-of=k8s-platform` 中
   `order-web-api`、`order-worker`、`order-loadgen`、`order-nginx` Running，`order-system-init` Completed。
4. 从任一能访问业务集群的机器通过 NodePort `30081` 或 port-forward 创建订单；用返回 ID 查询接口。
5. 用临时 MySQL 客户端容器检查 `platform.orders`，只通过 Secret 引用注入密码，不要在终端历史打印密码。
6. 在 Prometheus 查询 QPS、P95 延迟、缓存命中率、消费延迟和 DB 错误率；在 Grafana 确认曲线。
7. 执行 `kubectl scale deployment/order-worker -n business --replicas=0`，等待 `OrderConsumerLagHigh`
   在 Alertmanager firing；确认平台 webhook 收到（ticket 10 已部署时查看故障列表），然后恢复 replicas。
8. 重复执行 `make env`，确认 Helm revision 增加、Secret 未被覆盖、Init Job 仍成功结束。

### Fault injection

- **消费延迟**：把 `order-worker` 缩到 0。`order_worker_consumer_lag_seconds` 或其 absent 分支触发告警。
- **缓存命中率下降**：滚动重启 Redis 会清空缓存；重启期间请求全部走 MySQL 并回填，命中率瞬时下降。
- **数据库错误**：把 MySQL Service 指向不可用端口只在授权演练环境执行；恢复 Service 后
  `order_db_errors_total` 停止增长。

不要对 `middleware` 命名空间或既有 VM 做其他变更。
