# 05: 中间件命名空间（Nginx / MySQL / Redis / Kafka）

**What to build:** 业务集群里四个被巡检、被诊断的中间件：用 Helm 在 `middleware` 命名空间安装 MySQL 8（StatefulSet + PVC）、Redis 7、Kafka（KRaft 单 broker）、Nginx（开启 stub_status）；凭据由 Helm 随机生成并存入 Secret（这是中间件凭据的唯一真源）；MySQL 30306、Redis 30379、Kafka 30092、Nginx 30080 以 NodePort 暴露给运维机；**Kafka 配置外部 listener 的 `advertised.listeners` 指向节点 IP**，否则集群外无法生产/消费。Secret 名称与键名写入 `env/middleware/README.md`（21 的 secretRef 依赖它）。

**Blocked by:** 02, 03

**Status:** ready-for-agent

- [ ] 四个中间件在 `middleware` 命名空间 Running，各自有 PVC（MySQL、Kafka）或无状态（Redis、Nginx）
- [ ] Secret 名称/键名清单在 `env/middleware/README.md`；平台侧任何地方不存这些密码
- [ ] 从 `k8s-ops` 用临时容器验证：`redis-cli -h <worker-ip> -p 30379 -a <pw> ping` → PONG；`mysql -h <worker-ip> -P 30306 -e 'select 1'`；Kafka console producer 发一条、console consumer 收到；`curl http://<worker-ip>:30080/nginx_status` 返回 stub_status
- [ ] Kafka 同时有集群内 listener（供业务应用）与集群外 listener（供运维机），`advertised.listeners` 正确
- [ ] 资源 requests/limits 已设置，values 在 `env/middleware/`，可重复 `helm upgrade`
