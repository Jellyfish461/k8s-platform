# 16: 聊天可用——提示模板、循环边界、持久化与恢复 → 演示 #1

**What to build:** 让聊天成为可日常使用的“智能”入口：五段系统提示模板的 chat 变体（角色、平台规则、上下文：目标清单 / 命名空间清单 / 当前页面上下文如故障 ID、工具由 MCP 提供、无输出契约），由 agent 服务从 platform 传入的上下文拼出；循环边界在 agent 服务实施——统计工具执行事件，≥ 20 次或超时 3 分钟则 `abort()` 并给出可读提示；并发由 platform 控制（每用户 1、全局 4，超出排队或拒绝）；LLM 供应商正式配置为 DeepSeek（pi 自定义 OpenAI 兼容 provider，key 走环境变量）；在故障页打开侧栏时自动附带该故障。**演示 #1**：制造 06 的 CrashLoop → 告警进入 → 故障带规则诊断 → 在侧栏问“现在有什么故障” → Agent 调 `list_incidents`、`get_incident` → 用中文回答故障、信号与诊断。

**Blocked by:** 15, 13

**Status:** done

- [x] 演示 #1 在 `k8s-ops` 部署形态下完整跑通，录屏或分步截图存入 `docs/DEMO.md`
- [x] 系统提示包含五段；在故障页打开时上下文含该故障 ID，Agent 的回答引用了该故障
- [x] 用假 LLM 制造 21 次工具调用 → 第 20 次后被中止并有提示；制造 3 分钟以上 → 超时中止
- [x] 同一用户并发第二轮被排队/拒绝；全局第 5 个运行被排队/拒绝
- [x] 会话空闲超过 30 分钟后继续对话，Agent 仍记得上文（由 platform 记录重建）
- [x] 测试（API 缝 + 假 LLM）：边界两条、并发两条、上下文注入一条
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-09 21:21 +08:00: 实现完成。平台在每次 run 前组装目标清单、近期命名空间、页面上下文与关联故障摘要；agent 用 role/rules/context/tools/output 五段模板拼装 chat/diagnose 提示。循环边界保持 20 次工具或 3 分钟超时，并输出可读中止原因；并发由 PG 每用户唯一活跃索引与全局 4 活跃数拒绝。DeepSeek 通过 OpenAI-compatible provider 注册，key 仅经环境变量注入。新增 fake OpenAI-compatible LLM + fake MCP 真实 Pi-session 测试：20 个工具触发第 20 次上限、短超时触发中止、五段 prompt 注入故障 ID、显式 idle eviction 后重建；API seam 测试覆盖同用户并发、全局第 5 个、上下文注入。真实 DeepSeek E2E 的完整对话、中止、重启重建，以及故障页 `get_incident` 上下文回答均通过。
- 2026-12-09 21:21 +08:00: 保留 ready-for-human 的唯一原因是 `make deploy` 会更新既有 `k8s-ops` 运维机，当前 AGENTS 硬约束“不改动任何既有 VM”禁止未经用户明确授权的部署；`docs/DEMO.md` 演示 #1 步骤已存在，待授权部署后现场验收。本次另修复 latest golangci-lint 暴露的 14 个默认 lint 问题。
- 2026-12-15 10:48 +08:00: 运维机现场验收完成，部署提交 `b83e1fe`。在隔离 CrashLoop 故障 `inc-20261215-0b488a42` 上执行聊天运行 `run-20261215-e59b8190`，SSE 真实出现 `get_incident` / `describe_resource` / `query_logs` / `query_metrics` 工具调用并返回中文根因与证据，分步截图已写入 `docs/DEMO.md`。现场发现长中文提示在会话标题按字节截断时会切开 UTF-8 字符并导致 PostgreSQL 拒绝创建会话，已改为按 rune 截断并补回归测试（提交 `4c08088`）；同时修复阻塞镜像发布的 staticcheck 问题（提交 `b83e1fe`）。
- 2026-12-15 10:55 +08:00: 按演示 #1 脚本在故障页侧栏追加提问“现在有什么故障？”，运行 `run-20261215-1767b96a` 实际调用只读工具 `list_incidents`（操作 `op-20261215-1ef32a75`），中文返回当前尚未关闭的 `diagnosed` 故障与活跃信号；补充截图已写入 `docs/DEMO.md`。
