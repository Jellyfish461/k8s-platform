# 21: 中间件目标、直连采集器、secretRef 与目标页

**What to build:** 平台“看见”中间件的能力：目标（kind=middleware）注册表（类型、地址、端口、secretRef 指向 `middleware` 命名空间的 Secret 名与键）；连接时经 client-go 现取凭据并短暂缓存，绝不持久化；四个直连采集器——Redis（内存使用、maxmemory 策略、连接数、驱逐数）、Kafka（消费组延迟，经 sarama 读取 offset 与 lag）、MySQL（慢查询：performance_schema 摘要或慢日志表、连接数）、Nginx（stub_status 指标 + 经 client-go exec 在 Nginx Pod 内执行 `nginx -t`）；API `GET /targets/{id}/status`；`get_target_status` 工具；目标管理页支持列表、新增、编辑、测试连接，并展示最近一次状态。

**Blocked by:** 05, 12

**Status:** done

- [x] 目标管理页能新增四个中间件目标（只填地址与 secretRef），点“测试连接”成功；PG 与日志中无任何中间件密码（代码已实现；待业务集群恢复后现场验收）
- [x] `get_target_status` 对 Redis 返回内存/连接信息，对 Kafka 返回消费组延迟，对 MySQL 返回慢查询 Top N，对 Nginx 返回 stub_status 与 `nginx -t` 结果（代码已实现；待业务集群恢复后现场验收）
- [x] 把 Nginx 配置改坏后，`nginx -t` 结果为失败且信息可读（待业务集群恢复后现场验收）
- [x] secretRef 指向不存在的 Secret 时错误可读，不崩溃（已用接口缝测试覆盖）
- [x] 测试（MCP 缝，采集器用接口替身 + 一个 testcontainers Redis 真连）：四类状态、错误路径、凭据不落盘断言
- [x] 若 09b 已完成：目标管理页（表单、测试连接、状态）从 mock 切到真实数据；否则做最小页面
## Comments

- 2026-12-10 10:06 +08:00: 实现 middleware 目标凭据运行时读取与 30 秒缓存、Redis/Kafka/MySQL/Nginx 采集器、`nginx -t` client-go exec、目标状态 API、`get_target_status` MCP 工具和目标页真实数据。采集器四类状态、缺失 Secret、凭据脱敏、MCP 审计和 testcontainers Redis 真连测试通过；`make lint`、`make test`、`make build`（含五个镜像）通过。因 worker2 已恢复 clean install，四类真实目标、坏 Nginx 配置和浏览器现场验收等待基础环境恢复后执行。
- 2026-12-10 11:20 +08:00: 现场验收通过。Redis/Kafka/Nginx 测试连接 connected，MySQL 补 performance_schema 只读权限后 connected；status 分别返回 Redis 内存/连接、Kafka 消费组 lag、MySQL Top 5 statements 与 Nginx stub_status。坏配置验收中 `nginx -t` 返回 crit 且错误可读；平台/MCP 的业务 kubeconfig 只读挂载已修复。验收目标只保存地址与 secretRef。

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
