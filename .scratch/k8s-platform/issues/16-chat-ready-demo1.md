# 16: 聊天可用——提示模板、循环边界、持久化与恢复 → 演示 #1

**What to build:** 让聊天成为可日常使用的“智能”入口：五段系统提示模板的 chat 变体（角色、平台规则、上下文：目标清单 / 命名空间清单 / 当前页面上下文如故障 ID、工具由 MCP 提供、无输出契约），由 agent 服务从 platform 传入的上下文拼出；循环边界在 agent 服务实施——统计工具执行事件，≥ 20 次或超时 3 分钟则 `abort()` 并给出可读提示；并发由 platform 控制（每用户 1、全局 4，超出排队或拒绝）；LLM 供应商正式配置为 DeepSeek（pi 自定义 OpenAI 兼容 provider，key 走环境变量）；在故障页打开侧栏时自动附带该故障。**演示 #1**：制造 06 的 CrashLoop → 告警进入 → 故障带规则诊断 → 在侧栏问“现在有什么故障” → Agent 调 `list_incidents`、`get_incident` → 用中文回答故障、信号与诊断。

**Blocked by:** 15, 13

**Status:** ready-for-agent

- [ ] 演示 #1 在 `k8s-ops` 部署形态下完整跑通，录屏或分步截图存入 `docs/DEMO.md`
- [ ] 系统提示包含五段；在故障页打开时上下文含该故障 ID，Agent 的回答引用了该故障
- [ ] 用假 LLM 制造 21 次工具调用 → 第 20 次后被中止并有提示；制造 3 分钟以上 → 超时中止
- [ ] 同一用户并发第二轮被排队/拒绝；全局第 5 个运行被排队/拒绝
- [ ] 会话空闲超过 30 分钟后继续对话，Agent 仍记得上文（由 platform 记录重建）
- [ ] 测试（API 缝 + 假 LLM）：边界两条、并发两条、上下文注入一条
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
