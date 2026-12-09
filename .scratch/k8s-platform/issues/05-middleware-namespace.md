# 05: 中间件命名空间（Nginx / MySQL / Redis / Kafka）

**What to build:** 业务集群里四个被巡检、被诊断的中间件：用 Helm 在 `middleware` 命名空间安装 MySQL 8（StatefulSet + PVC）、Redis 7、Kafka（KRaft 单 broker）、Nginx（开启 stub_status）；凭据由 Helm 随机生成并存入 Secret（这是中间件凭据的唯一真源）；MySQL 30306、Redis 30379、Kafka 30092、Nginx 30080 以 NodePort 暴露给运维机；**Kafka 配置外部 listener 的 `advertised.listeners` 指向节点 IP**，否则集群外无法生产/消费。Secret 名称与键名写入 `env/middleware/README.md`（21 的 secretRef 依赖它）。

**Blocked by:** 02, 03

**Status:** done

- [x] 四个中间件在 `middleware` 命名空间 Running，各自有 PVC（MySQL、Kafka）或无状态（Redis、Nginx）
- [x] Secret 名称/键名清单在 `env/middleware/README.md`；平台侧任何地方不存这些密码
- [x] 从 `k8s-ops` 用临时容器验证：`redis-cli -h <worker-ip> -p 30379 -a <pw> ping` → PONG；`mysql -h <worker-ip> -P 30306 -e 'select 1'`；Kafka console producer 发一条、console consumer 收到；`curl http://<worker-ip>:30080/nginx_status` 返回 stub_status
- [x] Kafka 同时有集群内 listener（供业务应用）与集群外 listener（供运维机），`advertised.listeners` 正确
- [x] 资源 requests/limits 已设置，values 在 `env/middleware/`，可重复 `helm upgrade`

## Comments

- claimed by codex-root at 2026-12-09 11:40 +08:00
- 2026-12-09 12:10 +08:00: 完成。`middleware` 四个 Pod 均 Running，MySQL/Kafka PVC 均 Bound，Secret `middleware-credentials` 的三个键与 README 一致。从 `k8s-ops` 临时容器验收：Redis PING→PONG、MySQL `select 1`→1、Nginx stub_status 返回连接统计、Kafka console producer/consumer 经集群外 listener 收发成功；`advertised.listeners` 同时包含 INTERNAL 服务名与 EXTERNAL 节点地址。连续 `helm upgrade` 至 revision 3，Secret 哈希未变化（lookup 复用旧密码）。MySQL 因 worker2（2 vCPU/4 GiB，且承载监控栈）内存压力迁至 worker1；startupProbe 放宽到 120×10s 并改为 `platform` 用户真实凭据探针，values 与模板均已版本化。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
