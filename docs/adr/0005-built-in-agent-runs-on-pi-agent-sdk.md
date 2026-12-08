---
status: accepted
---

# 内置 Agent 以 pi agent（SDK 嵌入）作为运行时，而非自研 LLM 循环

平台的内置 Agent 不自己实现 LLM 循环、流式、重试、供应商抽象或 MCP 客户端，而是以 `@earendil-works/pi-coding-agent` 的 SDK 在一个独立的 Node 服务（`agent`）中嵌入 pi agent：platform 通过内部 HTTP + SSE 驱动它，pi 通过 MCP Streamable HTTP 调用 `mcp-server` 的工具。

## Why

- LLM 循环、压缩、重试、供应商适配、MCP 客户端、工具管线是难做且无差异化的部分；pi 已经做好了，并且是团队日常使用的 agent。
- 平台的价值在工具、收敛、规则引擎、知识库和审批 / 护栏，不在另一个 Agent 框架。platform 的 Go 代码里因此**没有任何 LLM 代码**。
- pi 的 MCP 工具暴露控制（`hidden` 等）与工具注解（`readOnlyHint` / `destructiveHint`）让我们能在 Host 侧和 Server 侧双重实施模式工具策略。

## Consequences

- 部署单元从两个变三个（`platform`、`mcp-server`、`agent`），运维机上多一个 Node 容器。
- pi 内置工具（读写文件、bash）在 agent 服务中**全部关闭**，LLM 只有 `mcp__platform__*` 工具。
- 会话持久化归 platform（PG），pi 会话用 in-memory SessionManager 按会话保活；循环边界（20 次工具调用 / 3 分钟）与一键诊断的 JSON 契约在 agent 服务实施，因为 pi 没有原生轮数上限。
- mcp-server 的调用方token 是 platform 为每个会话签发的短期 JWT（conversation_id / user_id / mode），agent 服务不持有长期内部凭据；发起者身份与模式策略由 token 决定并在 mcp-server 校验。
- 耦合 pi SDK 的 API 面：锁定版本，升级作为独立 ticket。
