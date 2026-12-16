# 五个演示剧本

这些剧本对应 `docs/DESIGN.md` 的里程碑。公共前置状态：

1. 运维栈六个 compose 服务全部 healthy，登录 admin/approver/viewer 三个角色可用；纯新部署先注册首位管理员，再在设置页创建审批者账号。
2. `kubectl --context k8s-business get nodes` 三个节点 Ready。
3. Prometheus、Loki、Alertmanager、Kafka、MySQL、Redis、Nginx 和迷你订单系统可访问。
4. 平台数据库已完成迁移，`make seed-rules` 已执行。
5. 不在终端展开 Secret 或 `.env`；所有集群写入通过平台审批或明确授权的演示变更窗口。

总览动图：![五个演示总览](img/demo-overview.gif)。

阶段 0 部署基线（2026-12-16）：运维栈四个服务统一部署提交 `26eb879`，`/healthz`、页面 `.build-chip` 与本文记录一致。

以下 2026-12-15 的 live acceptance 保留当时部署的工具名与契约，用来说明历史验收；当前工具面见 `docs/DESIGN.md` 6.1。

## Demo 1 — 信号 → 故障 → Agent

**前置**：业务 `business/podinfo` Running；Alertmanager webhook 指向 platform；`make dev` 或运维栈可用。

1. 在浏览器登录 approver，进入故障页，确认初始没有目标故障。
2. 在 WSL 执行 `make fake-alert SCENARIO=single`，向平台发送一条 CrashLoop 告警。
3. 等待列表刷新，打开新故障，确认信号带有 fingerprint、首末时间、严重级别和规则诊断。
4. 在故障页点「问 Agent」，发送“现在这个故障说明了什么？”。
5. 聊天侧栏应显示只读工具卡片 `get_incident` / `k8s_list` / `promql_query`，Agent 中文答案引用信号证据。
6. 验收：故障为 `open` 或 `diagnosed`，至少有一条 `source=rules` 诊断和一条 `source=agent` 诊断；每个工具调用在操作历史中有审计。

2026-12-15 live acceptance：在运维机部署提交 `b83e1fe`。创建隔离演示负载 `chaos-demo/crashloop-isolated` 并投递 CrashLoop 告警，生成状态为 `diagnosed` 的故障 `inc-20261215-0b488a42`，规则诊断 `diag-20261215-0099b949` 保留；聊天运行 `run-20261215-e59b8190` 通过 SSE 调用 `get_incident`、`describe_resource`、`query_logs`、`query_metrics`，中文回答结合 `sleep 5; exit 1`、事件与指标指出根因。随后在故障页侧栏追加提问“现在有什么故障？”，运行 `run-20261215-1767b96a` 实际调用只读工具 `list_incidents`（操作 `op-20261215-1ef32a75`），中文列出当前尚未关闭的 `diagnosed` 故障与活跃信号。

![聊天只读工具卡片](img/demo-20261215-chat-tools.jpg)
![聊天中文回答](img/demo-20261215-chat-answer.jpg)
![追加提问触发的 list_incidents 工具卡片](img/demo-20261215-chat-list-incidents.jpg)

## Demo 2 — 一键诊断与可观测查询

**前置**：Demo 1 的故障仍在排障窗口内；Prometheus 与 Loki 数据可查。

1. 打开目标故障，点「一键诊断」。
2. 观察 SSE 文本流和工具卡片：`k8s_get` → `logql_query` → `get_incident` 依次 `running` → `succeeded`。
3. Agent 完成后，故障页新增 Agent 诊断。核对根因候选、置信度、证据引用、排查步骤和处置建议。
4. 在日志和指标面板调整时间窗，确认图表与 Agent 结论指向同一时间范围。
5. 验收：Agent 诊断不会覆盖规则诊断；平台生成的诊断步骤中每个 `tool_call_id` 都能对应 MCP 操作审计。

2026-12-15 live acceptance：对故障 `inc-20261215-0b488a42` 执行页面“一键诊断”，运行 `run-20261215-32ab56de` 实时流式调用 `get_incident`、`list_resources`、`describe_resource`、`get_resource`、`query_logs`、`list_changes`、`get_target_profile`，完成后写回 Agent 诊断 `diag-20261215-769d6ef9`；规则诊断 `diag-20261215-0099b949` 保留。`steps_taken` 中的 `op-20261215-488b47fe`、`op-20261215-c4fccd03` 均与当前故障的 MCP 操作审计一一对应。SSE 工具卡片展示全部 7 个只读调用；`steps_taken` 按现有契约仅收录与当前故障关联且能对应 MCP 操作审计的调用，其余只读调用仍保留在工具卡片和操作历史中。

![故障详情与规则/Agent 诊断](img/demo-20261215-incident.jpg)
![Agent 诊断详情](img/demo-20261215-agent-diagnosis.jpg)

## Demo 3 — 巡检发现进入故障

**前置**：ticket 21 的四类中间件目标已创建且 Secret 引用正确；巡检调度启用。

1. 打开巡检列表，手动触发或等待下一次 Redis / Kafka 巡检。
2. 打开报告，确认 Redis 内存和连接数、Kafka 消费延迟和未同步副本分区、MySQL 慢查询与连接数、Nginx 配置校验共 7 类检查项。
3. 若状态为 `ok`，在授权变更窗口内把 Redis 内存或 Kafka lag 调到 warn 阈值以上，等待下一次巡检。
4. 巡检变 `warn` / `crit` 后，回到故障页确认已合成 Finding 并进入收敛管线。
5. 验收：Finding 信号可追溯到报告与检查项；Kafka lag / Redis 内存 / MySQL 慢查询 / Nginx 配置规则命中并给出根因候选。

## Demo 4 — 可控自治与审批

**前置**：Demo 2 的 Agent 诊断中有 `restart_workload` 或 `rollback_workload` 写入建议；admin 与 approver 使用不同账号。

1. 在故障页的 Agent 诊断处置建议点「发起处置」，确认工具、参数、关联故障和原诊断 ID。
2. 返回聊天侧栏，确认工具卡片是 `waiting_approval`，并显示操作编号。
3. 用 approver 打开审批队列，确认发起者不是当前审批者；先测试 viewer 无审批入口。
4. 先拒绝一次同类操作，验证理由必填；再批准目标操作。
5. 批准后 3 秒内刷新聊天卡片与故障时间线，状态应从 `waiting_approval` 变为 `executing` / `succeeded`。
6. 用 `business` 里的目标负载验证恢复正常；不要对 `kube-system` 或 `monitoring` 发起操作。
7. 验收：受保护命名空间在 MCP 侧被硬拒绝；拒绝理由、审批者、执行结果和时间线都有审计。

### 白名单附加场景

1. admin 在设置页保持总开关关闭，先执行一次匹配白名单的操作，应仍进入审批。
2. 创建 `restart_workload` + `namespace=business;workload=podinfo` 的启用条目并保存开关。
3. 在 chat 模式调用匹配参数，应直接返回成功且操作历史 `auto=true`。
4. 只改 workload 为不匹配值，应仍进入审批。
5. 演示结束建议关闭总开关，保留默认 human-in-the-loop。

2026-12-11 live acceptance：审批操作 `op-20261211-7a5b6e39` 成功且 `auto=false`；白名单操作 `op-20261211-a58f8a27` 成功且 `auto=true`；未命中操作 `op-20261211-f5539a68` 保持审批并已拒绝。

## Demo 5 — 知识沉淀与复用

**前置**：Demo 4 相关故障已关闭或可安全关闭；embedding 环境已配置。

1. 关闭 Demo 4 的故障，点「沉淀为案例」，检查草稿自动带信号、诊断、处置和原故障关联。
2. 在知识库编辑案例标题、正文、标签和中间件类型，发布。
3. 新建或确认 CrashLoop SOP，正文包含“先看退出码与最近变更”等步骤，并发布。
4. 搜索中文关键词（例如“退出码”“消费延迟”），确认全文命中；若语义服务可用，再搜索近义描述，确认混合检索结果。
5. 制造同类故障后点「一键诊断」，确认 prompt 上下文包含 `kb_refs` 对应 SOP 正文，Agent 回答引用 SOP 或案例。
6. 验收：关闭故障生成的案例是 draft 且关联原故障；MCP `search_knowledge` 审计为只读成功；embedding 不可用时保存成功并显示仅全文检索提示。

2026-12-11 live acceptance：案例草稿 `kb-20261211-16d639d7` 关联 `inc-20261210-3f65456a`；MCP 审计 `op-20261211-b085a88d` 为只读 `succeeded`；中文 SOP 创建、搜索和更新通过。

## 录制约定

- 每个演示单独录屏，开头展示前置健康检查，结尾停在验收结果页。
- 动图统一放在 `docs/img/`，当前总览为 `demo-overview.gif`。
- 提交前删除临时日志、kubeconfig 路径、数据库输出、密码、token 和内网地址。
