# 20: 迷你订单系统上线

**What to build:** 让中间件“被真实使用”的微缩业务：`demo/order-system/` 为独立 Go module，含三个程序——`web-api`（Gin：创建/查询订单；商品信息走 Redis 缓存；向 Kafka 写 `OrderCreated`）、`order-worker`（消费 Kafka、写 MySQL；暴露消费延迟指标）、`load-gen`（可配 QPS 的流量生成器）；MySQL 表结构与 Kafka topic 由初始化 Job 创建；Nginx 前置 `web-api`；全部以清单/Helm values 部署在 `business` 命名空间，配置指向 `middleware` 命名空间的服务与 Secret；自定义 PrometheusRule（消费延迟 > N、缓存命中率 < X、DB 错误率 > Y）经 Alertmanager 进入同一 webhook。`env/business/` 内可重复部署。

**Blocked by:** 04, 05

**Status:** done

- [x] `make env` 后 `business` 命名空间内 web-api、order-worker、load-gen Running；经 Nginx 创建的订单最终出现在 MySQL，缓存命中与延迟指标可在 Prometheus 查到
- [x] load-gen 持续产生流量；Grafana 能看到 QPS、延迟、消费延迟、缓存命中率
- [x] 把 order-worker 缩到 0 → 消费延迟告警在 Alertmanager firing，并进入平台 webhook（10 已部署时出现在故障列表）
- [x] 中间件凭据通过 Secret 引用注入，清单中无明文密码
- [x] `demo/order-system/README.md` 说明架构、接口与故障制造方法
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-09 22:29 +08:00: claimed by /root/ticket20_impl at 2026-12-09 22:29 +08:00
- 2026-12-09 22:29 +08:00: 实现独立 Go module 的 web-api、order-worker、load-gen 和幂等初始化程序；补齐业务 Helm 资源、Nginx、Secret 引用、PrometheusRule、README 与现场验收步骤。模块 fake-backed 测试、gofmt/vet/build 与 Helm lint/template 已通过；真实集群 `make env`、镜像发布/导入、缩容告警与平台 webhook 验收未执行，保持 ready-for-human。
- 2026-12-10 09:20 +08:00: 复核通过模块 `gofmt` / `go vet` / `go test -race` / `go build`、`helm lint --strict`、`helm template`、仓库 `make lint` / `make test` 和 Go/Agent/Web 编译构建；CI `images` 补齐等待 `order-system`。当前 WSL Docker daemon 未连接，本地镜像构建未能复验；真实集群部署、流量/告警与平台 webhook 验收仍待用户授权执行 `make env` 后现场确认。
- 2026-12-10 11:20 +08:00: 现场验收通过。`make env` 后 web-api/worker/load-gen Running；MySQL orders 为 14,026 行且状态 COMPLETED；Prometheus 可查 API duration/cache/DB errors 与 worker lag（0.018s）；新增 PodMonitor 和 Grafana Mini Order System 仪表盘（QPS、p95、lag、cache hit ratio）。故障演练：worker 0 → Prometheus/Alertmanager firing → 平台生成 diagnosed 故障 `inc-20261210-c539b312`；worker 已恢复 1 副本。
