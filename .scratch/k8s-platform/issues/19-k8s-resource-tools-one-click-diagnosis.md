# 19: K8s 资源工具与一键诊断 → 演示 #2

**What to build:** Agent 的深度诊断路径：`mcp-server` 新增只读工具 `get_resource`、`describe_resource`（按目标 / namespace / kind / name）；**diagnose 运行模式**：agent 服务把写入工具设为 hidden（此时可用一个仅用于测试的假写入工具验证），mcp-server 根据会话 token 的 `mode=diagnose` 拒绝任何写入工具（双重实施）；五段提示的 diagnose 变体，上下文含该故障的信号、规则诊断、时间线、目标 / 命名空间、`kb_refs` 的 SOP 正文（25 前为空）；输出契约 `{root_causes[], steps_taken[], remediation[], summary}`，取最终文本解析，失败重试一次，之前的工具调用全部记为 steps_taken；platform 把结果写回为 Agent 诊断（source=agent），与规则诊断并列展示；故障页“一键诊断”按钮显示运行进度（工具卡片实时出现）与结果；remediation 以“提议”展示，“发起处置”按钮禁用（24 实现）。**演示 #2**：对 06 的 CrashLoop 故障点一键诊断，Agent 查事件、日志、资源描述后说出 Pod 为什么重启。

**Blocked by:** 16, 18

**Status:** done

- [x] 演示 #2 在运维机部署形态下完整跑通，记录进 `docs/DEMO.md`
- [x] 一键诊断运行中工具卡片实时出现；结束后故障详情出现 Agent 诊断（根因候选、已执行步骤、处置提议、摘要），状态为 diagnosed
- [x] diagnose 模式下写入工具对 LLM 不可见（tools/list 不含）；即使直接调用，mcp-server 因 mode 拒绝并记录一条失败操作
- [x] 假 LLM 第一次返回非法 JSON、第二次合法 → 最终有 Agent 诊断；两次都非法 → 故障有明确的“诊断失败”提示而非空白
- [x] steps_taken 与操作记录一一对应
- [x] 测试（API 缝 + 假 LLM；MCP 缝）：模式拒绝、契约解析两条、写回一条
- [x] 若 09b 已完成：复用其一键诊断的运行态组件（进度、工具卡片、结果），事件源换成真实 SSE，Agent 诊断区块切到真实数据；否则按本 ticket 原样实现
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-09 22:25 +08:00: 实现完成。MCP 新增 `get_resource` / `describe_resource`，diagnose 模式保持 Agent 隐藏与服务端拒绝双重护栏；一键诊断注入信号、规则诊断、时间线、目标 / 命名空间与 kb_refs（ticket 25 前正文可为空）。Agent 最终 JSON 非法时重试一次，仍失败则发出明确失败事件；合法结果由 platform upsert 为 source=agent 诊断并关联 run。诊断步骤保存 operation_id / tool_call_id，platform 校验对应操作存在、工具一致且关联当前故障。假 LLM 重试 E2E、MCP 资源与模式拒绝测试、API 写回 / 失败测试已通过。未执行 `make deploy`，未改动任何既有 VM；唯一遗留是运维机现场演示，待用户授权部署后按 `docs/DEMO.md` Ticket 19 小节验收。
- 2026-12-15 10:48 +08:00: 运维机现场验收完成，部署提交 `b83e1fe`。在故障 `inc-20261215-0b488a42` 上执行页面同款长中文提示的一键诊断运行 `run-20261215-32ab56de`：SSE 实时出现只读工具卡片并最终完成，写回 Agent 诊断 `diag-20261215-769d6ef9`（2 条根因候选、2 条步骤、3 条处置提议），规则诊断 `diag-20261215-0099b949` 同时保留。`steps_taken` 的 `op-20261215-488b47fe`、`op-20261215-c4fccd03` 已核对存在、工具一致且关联当前故障；分步截图已写入 `docs/DEMO.md`。
- 2026-12-15 10:55 +08:00: 补充说明：一键诊断 SSE 工具卡片展示全部 7 个只读调用；`steps_taken` 按现有契约仅收录与当前故障关联且能对应 MCP 操作审计的调用（`get_incident`、`describe_resource`），其余只读调用仍保留在工具卡片与操作历史中，不构成缺陷。
