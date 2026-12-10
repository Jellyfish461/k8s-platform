# 22: 巡检调度、巡检报告、巡检发现 → 信号 → 演示 #3

**What to build:** 常态化巡检：巡检定义（四类检查项：Redis 内存与连接、Kafka 消费延迟、MySQL 慢查询、Nginx 配置校验，各带阈值与排期）；进程内 cron 调度器 + Redis leader 锁（多副本安全）；按排期对每个中间件目标运行采集器，结果写巡检报告（每目标每检查项：ok / warn / crit、详情）；巡检报告页（列表 + 详情，可按目标与时间筛选）；越阈值（warn / crit）的检查项合成为巡检发现（信号，kind=finding，source=inspection）注入收敛管道，与告警一样成组为故障；`list_inspection_reports` 工具。**演示 #3**：把 order-worker 缩到 0 → 消费延迟增长 → 巡检发现 → 故障（带规则诊断，22 内补一条消费延迟规则或复用 13 的规则机制）→ 巡检报告页可见 crit。

**Blocked by:** 11, 21

**Status:** done

- [x] 四类巡检按排期自动执行，报告持久化；巡检报告页可查每次结果
- [x] 演示 #3 跑通：worker 缩到 0 后下一次巡检产生 finding 信号，成组为故障，故障详情显示来源为巡检发现
- [x] 两个 platform 副本时同一排期只执行一次（Redis 锁生效，用测试或双实例演示）
- [x] 阈值与排期可配置；报告保留 90 天的清理任务存在
- [x] `list_inspection_reports` 工具可用，鉴权与操作记录同 10
- [x] 测试（API 缝 + MCP 缝）：调度触发、阈值判定、finding 入管道
- [x] 若 09b 已完成：巡检报告页从 mock 切到真实数据；否则做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claim: /root/ticket22_impl claimed ticket 22 at 2026-12-10T00:00:00Z
- 2026-12-10 11:35 +08:00 /root/ticket22_impl: implemented inspection schema, Redis-locked scheduler, four collector check adapters, threshold configuration/retention, convergence finding ingestion, platform APIs, MCP tool, scheduler/API/MCP seam tests, and switched inspection operations to real-data defaults. Live middleware/demo acceptance remains for human validation.
- 2026-12-10 22:20 +08:00: Deployed commit `ac705ab` after CI run `48468298285` passed. Migration `00013` fixed production report-count columns. Live scheduler produced 4 reports and 5 checks for Redis/Kafka/MySQL/Nginx; API list/detail returned persisted results. Fault drill scaled `order-worker` to zero until Kafka lag exceeded the threshold, generated inspection finding `sig-20261210-280e7500`, and attached source=`inspection` findings to incident `inc-20261210-429485ca`; the worker was restored to Running and all business nodes stayed Ready.
