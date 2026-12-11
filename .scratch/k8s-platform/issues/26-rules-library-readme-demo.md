# 26: 规则库扩充、README、演示脚本与收尾

**What to build:** 让项目可被评估、可被接手：规则库扩到 10+ 条（含中间件类：Kafka 消费延迟、MySQL 慢查询、Redis 内存逼近、Nginx 配置错误），抑制规则补齐常见拓扑；巡检项增加（如 MySQL 连接数、Kafka under-replicated）；README 用 Mermaid 画架构图与拓扑图（与 `docs/DESIGN.md` 同源），含快速开始与五个演示的一览；`docs/DEMO.md` 整理五个演示的完整脚本与前置状态、录制 GIF；收尾：MCP 按客户端限流、错误处理与加载态一致性、`docs/DESIGN.md` 与实现的对账更新、GLOSSARY 补齐实现中出现的新术语。

**Blocked by:** 24, 25

**Status:** ready-for-agent

- [ ] 规则 ≥ 10 条、抑制规则 ≥ 2 条，各有表驱动测试；巡检项 ≥ 6
- [ ] README 的 Mermaid 图在 GitHub 渲染正确；快速开始从零到 `make dev` 可用
- [ ] `docs/DEMO.md` 的五个演示都能按脚本复现，GIF 存于 `docs/img/`
- [ ] MCP 限流按客户端生效（超限返回结构化错误）
- [ ] `docs/DESIGN.md`、`GLOSSARY.md` 与最终实现一致；无未记录的 ADR 级决策
- [ ] 全部 tickets 关闭，CI 绿，运维机部署为最新版本
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-11 10:25 +08:00: claimed by /root at 2026-12-11 10:25 +08:00
