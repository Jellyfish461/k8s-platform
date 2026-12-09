# 10: 告警 → 故障（直通）→ 页面 → MCP 只读工具与会话 token

**What to build:** 第一条纵向切片，打通“信号进、故障出、页面看、Agent 可读”：Alertmanager webhook 接收端（路径与 07 验证的一致）把每条告警持久化为信号（kind=alert，fingerprint、labels、severity、startsAt/endsAt），暂以一对一方式开一个故障；REST 提供故障分页列表（时间范围、状态、严重级别、namespace 过滤）与详情（含信号）；故障列表与详情页（信号表、时间线）用真实数据渲染；`mcp-server` 以 MCP Streamable HTTP 暴露 `list_incidents` 与 `get_incident`；**鉴权**：platform 的内部调用用内部 token，Agent 的调用用 **会话 token**（platform 签发的短期 JWT：conversation_id / user_id / mode），mcp-server 校验并把每次工具调用记为操作（只读：executing → succeeded / failed）并写发起者；提供签发会话 token 的内部接口（15 使用）；`make fake-alert` 向本地发送 Alertmanager 格式 payload。

**Blocked by:** 07, 09

**Status:** done

- [x] `make fake-alert` 后 PG 中出现信号与对应故障；`GET /incidents` 与 `GET /incidents/{id}` 返回它们；页面列表/详情正确显示
- [x] 在 `k8s-ops` 部署后，06 的真实 CrashLoop 告警经 Alertmanager 进入并出现在页面
- [x] MCP 端点可用 MCP inspector / curl 完成 `initialize` 与 `tools/list`，含 `list_incidents`、`get_incident`；无 token 或错 token 被拒
- [x] 每次工具调用产生一条操作记录，含工具名、参数、发起者（来自会话 token 的 `agent:<conversation_id>` 或内部调用的 `system`）、状态与结果摘要
- [x] 会话 token 签发接口仅内部 token 可调；过期/篡改的会话 token 被 mcp-server 拒绝
- [x] 测试（API 缝 + MCP 缝）：webhook → 信号 → 故障 → 列表/详情；`list_incidents` 返回同一故障；鉴权拒绝路径
- [x] 若 09b 已完成：把故障列表 / 详情页从 mock 切到真实数据（关闭对应接口的 mock 开关），交互与 09b 一致；若未完成：按本 ticket 原样做最小页面

## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claimed by codex-root at 2026-12-09 15:05 +08:00
- 2026-12-09 15:45 +08:00: 本地纵切完成。新增 `00003_incidents_signals.sql`；`POST /api/v1/webhooks/alertmanager` 按 Alertmanager v4 解析 alerts，每条 firing 告警写一条 signal 并开一个 incident；`GET /incidents` 支持分页、时间范围、状态、严重级别、namespace 等筛选与 counts，`GET /incidents/{id}` 返回信号、时间线与操作。MCP server 在 `POST /mcp` 提供 Streamable HTTP，支持 `initialize`、`tools/list`、`tools/call`、`ping`，工具为 `list_incidents` / `get_incident`；内部 token 记为 `system`，会话 token 记为 `agent:<conversation_id>`，每次调用写 operations（executing → succeeded / failed）。`POST /api/v1/internal/session-tokens` 仅接受 `MCP_INTERNAL_TOKEN`，会话 JWT 默认 30 分钟，过期/篡改/异签名均被 401 拒绝。platform 独占 goose 迁移，mcp-server 使用 `OpenWithoutMigrations`。前端默认把 login/getCurrentUser/logout/listIncidents/getIncident 切到真实后端，其他 mock 接口可解析真实 JWT；登录页可在真实后端与 Mock 演示间切换。已验证：本地 `make fake-alert` 后 PG signal/incident 各 1，列表/详情与筛选正常；curl MCP initialize/tools list/tools call 正常，operations 发起者分别为 system 与 agent:conv-e2e2；`go test ./...`、`go vet ./...`、web `tsc`/vitest/build、OpenAPI `--check` 均通过。镜像已本地构建并加载到 k8s-ops，platform 与 mcp-server 已按新代码运行且 healthy；真实 CrashLoop 已创建，Prometheus 规则 `KubePodCrashLooping`（for 15m）处于 pending，待 firing 后补最后一条验收。
- 2026-12-09 15:58 +08:00: 真实链路验收。`KubePodCrashLooping` 于 07:53:56Z firing，k8s-ops PG 生成故障 `inc-20261209-2f1fc90b`（business / warning / 1 signal）；在运维机调用 `GET /api/v1/incidents?namespace=business&q=crash` 返回该故障，详情含 1 条信号（pod `crashloop-demo-7dc4bb775c-j5n27`）与 1 条时间线。MCP 在运维机内部网络经 `docker compose exec platform wget` 完成 `initialize` 与 `tools/list`，含两个只读工具；8081 保持仅 compose 内网可达。部署时因改动尚未推送 GHCR，使用本地构建的 `k8s-platform/platform:ticket10` 与 `k8s-platform/mcp-server:ticket10` 通过 `docker load` 加载到 k8s-ops；后续 CI 发布镜像后仍需以正式 sha 执行一次 `make deploy`。验收后已删除 `crashloop-demo` 故障源。源码改动尚未提交（按本次会话约束）。
