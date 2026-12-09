# 15: agent 服务骨架——pi SDK 嵌入、内部 run API、SSE 代理、MCP 注册

**What to build:** 内置 Agent 的运行时（ADR-0005）：`agent/` 服务用 pi SDK `createAgentSession`（`SessionManager.inMemory()`、**内置工具全部关闭**、`cwd` 为空工作区），通过 `createMcpExtension()` + `pi.registerMcpServer("platform", { url, headers: Bearer 会话 token, exposure: "direct" })` 连到 `mcp-server`；对 platform 提供内部 API：`POST /runs`（mode、会话 id、上下文、会话 token、prompt）、`GET /runs/{id}/events`（SSE）、`POST /runs/{id}/abort`；把 pi 事件（文本增量、工具调用开始/结束含名称/参数/状态/结果摘要、`agent_settled`）映射为 SSE；按会话保活 pi 会话（空闲 30 分钟）；platform 侧建会话 / 消息 / Agent 运行的表，聊天侧栏接到 platform 的 SSE 代理，消息与工具卡片实时渲染并持久化。本 ticket 先用开发用 LLM 配置（任意可用 provider）跑通，提示模板与循环边界在 16。实现时核对 pi SDK 的具体 API（registerMcpServer 的 headers 注入方式、in-memory 重建、Node 版本），核对结果写回 `docs/DESIGN.md` §6。

**Blocked by:** 10

**Status:** ready-for-agent

- [ ] `agent` 服务在 `make dev` 与 `make deploy` 两种形态下运行；`/healthz` 可用
- [ ] 在聊天侧栏发送一条消息后，LLM 的回复以流式出现；LLM 调用 `list_incidents` 时侧栏出现工具卡片（名称、参数、状态、结果摘要），卡片状态随执行结果变化
- [ ] mcp-server 收到的调用带会话 token，操作记录中的发起者为 `agent:<conversation_id>`；agent 服务的配置里没有长期内部 token
- [ ] pi 会话中不存在读写文件 / bash 等内置工具（通过一次让 LLM 尝试读文件并被拒绝的交互或日志证明）
- [ ] 刷新页面后对话与工具卡片从 PG 恢复；会话空闲超时后再发消息仍能继续（由 platform 的记录重建）
- [ ] `POST /runs/{id}/abort` 停止运行且事件流以“已中止”结束
- [ ] 测试（API 缝，LLM 用脚本化的 OpenAI 兼容假服务）：一轮文本回复、一轮工具调用、中止
- [ ] 若 09b 已完成：复用其聊天组件（消息流、工具卡片），把事件源从 mock 事件流换成 platform 的真实 SSE，不改组件；否则按本 ticket 原样实现
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
