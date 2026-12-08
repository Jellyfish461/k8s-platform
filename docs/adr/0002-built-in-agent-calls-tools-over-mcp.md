---
status: accepted
---

# 内置 Agent 通过 MCP 协议调用工具，而非进程内直调

平台的内置 Agent（LLM 循环 + 聊天 UI）作为 MCP Host/Client 运行在 `platform` 中，所有工具实现集中在 `mcp-server` 并作为 MCP Server 暴露，两者之间走 Streamable HTTP。我们没有让 Agent 直接调用 Go 工具注册表，尽管它们在同一个代码库。

## Why

- 工具以 MCP 的 JSON Schema 定义，直接就是 LLM 的 function schema，不需要二次定义。
- Agent 包只依赖 MCP Client 接口，与工具实现彻底解耦，可用假 Server 测试。
- 护栏、审批判定、审计记录只存在于 `mcp-server` 一处；内置 Agent 和任何外部 Agent 受到完全相同的约束。外部 Agent 接入是副产品而非目标。

## Consequences

- 每次工具调用多一跳 HTTP，相对 LLM 延迟可忽略。
- `mcp-server` 成为所有危险操作的唯一闸口，必须始终在线；执行器也放在这里。
