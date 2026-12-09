# 10: 告警 → 故障（直通）→ 页面 → MCP 只读工具与会话 token

**What to build:** 第一条纵向切片，打通“信号进、故障出、页面看、Agent 可读”：Alertmanager webhook 接收端（路径与 07 验证的一致）把每条告警持久化为信号（kind=alert，fingerprint、labels、severity、startsAt/endsAt），暂以一对一方式开一个故障；REST 提供故障分页列表（时间范围、状态、严重级别、namespace 过滤）与详情（含信号）；故障列表与详情页（信号表、时间线）用真实数据渲染；`mcp-server` 以 MCP Streamable HTTP 暴露 `list_incidents` 与 `get_incident`；**鉴权**：platform 的内部调用用内部 token，Agent 的调用用 **会话 token**（platform 签发的短期 JWT：conversation_id / user_id / mode），mcp-server 校验并把每次工具调用记为操作（只读：executing → succeeded / failed）并写发起者；提供签发会话 token 的内部接口（15 使用）；`make fake-alert` 向本地发送 Alertmanager 格式 payload。

**Blocked by:** 07, 09

**Status:** ready-for-agent

- [ ] `make fake-alert` 后 PG 中出现信号与对应故障；`GET /incidents` 与 `GET /incidents/{id}` 返回它们；页面列表/详情正确显示
- [ ] 在 `k8s-ops` 部署后，06 的真实 CrashLoop 告警经 Alertmanager 进入并出现在页面
- [ ] MCP 端点可用 MCP inspector / curl 完成 `initialize` 与 `tools/list`，含 `list_incidents`、`get_incident`；无 token 或错 token 被拒
- [ ] 每次工具调用产生一条操作记录，含工具名、参数、发起者（来自会话 token 的 `agent:<conversation_id>` 或内部调用的 `system`）、状态与结果摘要
- [ ] 会话 token 签发接口仅内部 token 可调；过期/篡改的会话 token 被 mcp-server 拒绝
- [ ] 测试（API 缝 + MCP 缝）：webhook → 信号 → 故障 → 列表/详情；`list_incidents` 返回同一故障；鉴权拒绝路径
- [ ] 若 09b 已完成：把故障列表 / 详情页从 mock 切到真实数据（关闭对应接口的 mock 开关），交互与 09b 一致；若未完成：按本 ticket 原样做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
