# 20: 迷你订单系统上线

**What to build:** 让中间件“被真实使用”的微缩业务：`demo/order-system/` 为独立 Go module，含三个程序——`web-api`（Gin：创建/查询订单；商品信息走 Redis 缓存；向 Kafka 写 `OrderCreated`）、`order-worker`（消费 Kafka、写 MySQL；暴露消费延迟指标）、`load-gen`（可配 QPS 的流量生成器）；MySQL 表结构与 Kafka topic 由初始化 Job 创建；Nginx 前置 `web-api`；全部以清单/Helm values 部署在 `business` 命名空间，配置指向 `middleware` 命名空间的服务与 Secret；自定义 PrometheusRule（消费延迟 > N、缓存命中率 < X、DB 错误率 > Y）经 Alertmanager 进入同一 webhook。`env/business/` 内可重复部署。

**Blocked by:** 04, 05

**Status:** ready-for-agent

- [ ] `make env` 后 `business` 命名空间内 web-api、order-worker、load-gen Running；经 Nginx 创建的订单最终出现在 MySQL，缓存命中与延迟指标可在 Prometheus 查到
- [ ] load-gen 持续产生流量；Grafana 能看到 QPS、延迟、消费延迟、缓存命中率
- [ ] 把 order-worker 缩到 0 → 消费延迟告警在 Alertmanager firing，并进入平台 webhook（10 已部署时出现在故障列表）
- [ ] 中间件凭据通过 Secret 引用注入，清单中无明文密码
- [ ] `demo/order-system/README.md` 说明架构、接口与故障制造方法
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
