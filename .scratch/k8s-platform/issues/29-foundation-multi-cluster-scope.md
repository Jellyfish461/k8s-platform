# 29: 地基——多集群正确性与会话作用域

**What to build:** 第二个集群接入后，信号、故障、工具调用、会话各归各的集群：两个集群里同名命名空间与工作负载的告警不再并成同一个故障；每条告警由服务端按入站路径认定所属集群；中间件凭据去所属集群读取。用户在某个集群的页面里打开聊天，Agent 就知道自己在这个集群里，读工具省略目标时自动落在作用域内；作用域不唯一时 Agent 给出候选而不是报错。顺手做掉不改架构的小事：聊天会话开启自动压缩，工具描述写清用法，Agent 能列出目标，PR 上也构建镜像。

**Blocked by:** None (can start immediately)

**Status:** done

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- **按阶段做，顺序即依赖**。每个阶段单独提交；阶段结束时 `make lint`、`make test`、`make build` 全绿。
- **认领与证据**：认领时在评论里追加 `claimed by <agent> at <time>`；每完成一个阶段，在评论里追加一行证据（阶段号、提交号、测试名、命令输出摘要或 CI 链接），再勾选对应通过点。
- **通过点只认外部证据**：缝上的测试、CI 输出、类型检查报错、实况命令输出。“读过代码觉得对”不算。
- **过不去就停**：某条通过点不成立、与 ADR 冲突，或需要连虚拟机时，停下写评论，不要自行降低标准。
- 第二集群只用开发机上的容器创建，不得改动任何既有 VM，不得改动 `warden-dev`。仓库公开，证据里不放内网地址与凭据。
- 不重开 ADR-0001–0006 的任何决定。

## 通过点

### 阶段 0 · 不改架构的小事

- [x] 聊天会话开启 pi 自动压缩；压缩触发与阈值在严格套件或运行时测试里有断言；记忆模型落一条 ADR（聊天模式靠压缩，诊断模式靠工具结果塑形，证据以审计操作为准）
- [x] 每个工具的描述写明用途、何时不用、参数示例；`tools/list` 给出的描述与工具目录的定义一致（契约测试）
- [x] 新增只读工具 `list_targets`：返回目标的 id、名称、类型、状态；Agent 上下文里的目标清单给 id，不再只给名称；经 MCP 缝有测试
- [x] CI 在 pull request 上构建全部镜像（不推送）；golangci-lint 版本固定；CI 输出里可见

### 阶段 1 · 多集群正确性

- [x] 成组键与信号指纹包含目标；真实 PG 上断言：两个 cluster 目标下同 namespace / workload / node 的告警不并入同一故障
- [x] kubeconfig 的上下文名成为 cluster 目标的属性（留空则用 kubeconfig 自身的 current-context）；代码与配置中不再有写死的上下文名与默认目标（全文检索为 0）
- [x] middleware 目标记录所属 cluster 目标；凭据按所属目标读取；跨集群读取有测试
- [x] `make fake-alert` 新增跨集群场景，外部结果可见
- [x] 事件监听、巡检、工具调用在两个目标下互不串（真实 PG 或严格套件）

### 阶段 2 · 告警按目标寻址

- [x] 每个 cluster 目标有独立的告警入站路径与凭据；服务端据路径认定目标，告警标签不再作为目标来源
- [x] 单集群部署的旧入站路径保留，行为不变（兼容有测试）
- [x] 目标管理页能看出某个目标的入站地址与凭据是否已配置（不显示凭据本身）

### 阶段 3 · 会话作用域

- [x] 会话带作用域（目标、可选命名空间、可选故障）；来源优先级：页面上下文、用户在会话中的明确指定、唯一候选
- [x] 会话令牌携带作用域声明；mcp-server 据此解析省略的 `target_id`；HTTP 缝与 MCP 缝各有断言
- [x] 作用域不唯一时工具返回候选列表，Agent 追问一次（严格套件：LLM 假服务收到的提示含候选）
- [x] 会话作用域落一条 ADR；术语“作用域”入 GLOSSARY

### 阶段 4 · 第二集群验收

- [x] 开发机上用容器创建一个单节点 K3s，作为第二个 cluster 目标接入运维栈（命名避开其他项目）；两个集群的告警、事件、巡检报告、操作、会话在界面上可区分
- [x] 在第二集群制造一次故障：故障、规则诊断、一键诊断、只读工具调用全程指向正确的集群（实况证据）
- [x] `docs/DESIGN.md` §1、§3、§5.1 与 `README.md` 中“只接一个集群”的表述更新

## 测试标准

- 缝不新增：platform HTTP API（含 SSE）与 MCP 工具调用；严格套件仍是三件真实加外部替身。
- 跨集群隔离必须在真实 PG 上以两个 cluster 目标断言，不用单目标替身推断。
- 实况证据可以含目标名称与故障 id，不含内网地址与凭据。

## 待确认的默认决定

1. kubeconfig 上下文留空的语义：使用该 kubeconfig 的 current-context。
2. 告警标签里的 `target_id` / `cluster_id`：不再采信；入站路径是唯一来源。
3. 第二集群的形态：开发机容器里的单节点 K3s，不新增 VM。
4. 压缩阈值：沿用 pi 默认，不另行调参，除非运行时测试证明需要。

## 范围外

- 集群档案与态势卡（工单 32）。
- 多集群的权限隔离（哪些用户能看哪些集群）。
- 集群间关联故障。

## Comments

- 2026-12-14 10:33 +08:00: 由 2026-12 的多轮讨论与代码走查综合而成，所属规范 `spec-02-scope-closure-knowledge.md`；用户已确认拆分粒度、阻塞边与规范文件名。
- 2026-12-14: claimed by Codex at 2026-12-14 (Asia/Shanghai).
- 2026-12-14 12:15 +08:00 · 阶段 0 证据 · 提交 `2b7c73a`：`pnpm test:contracts` 通过；契约测试 `TestCatalogListedReadToolsAreDispatchable`、`TestMCPResourceToolsListAndCallAudit` 断言工具描述与目录一致；`agent/test/contracts.test.ts` 断言 pi 自动压缩阈值取自 `DEFAULT_COMPACTION_SETTINGS` / `shouldCompact`；ADR-0007 记录记忆模型；`.github/workflows/ci.yml` 在 PR 构建五个镜像且固定 golangci-lint `v2.1.6`。
- 2026-12-14 12:16 +08:00 · 阶段 1 证据 · 提交 `2b7c73a`：真实 PG 多集群用例 `TestMultiClusterSignalsAndIngressStaySeparate`、`TestMultiClusterEventWatchersStaySeparate`、`TestMultiClusterInspectionAndToolCallsStaySeparate` 通过；`TestSecretCredentialProviderReadsFromOwningCluster` 验证凭据按所属目标读取；`make fake-alert` 已加入跨集群场景；全仓检索 `BusinessContext` / `tgt-business` 无写死上下文与默认目标。
- 2026-12-14 12:17 +08:00 · 阶段 2 证据 · 提交 `2b7c73a`：`TestAlertIngressUsesPathTargetAndIgnoresLabels` 断言服务端按入站路径认定目标且忽略标签；`TestLegacyAlertIngressRequiresTargetWhenAmbiguous` 覆盖单集群旧路径兼容；目标页展示入站地址与凭据配置状态，不返回凭据值。
- 2026-12-14 12:18 +08:00 · 阶段 3 证据 · 提交 `2b7c73a`、`857e7e0`：`TestConversationScopeFollowsNewIncidentTarget`、`TestMCPResourceToolUsesSessionScopeWhenTargetOmitted`、`TestMCPResourceToolReturnsCandidatesWhenScopeIsAmbiguous`、`TestMCPListToolsApplySessionScope`、`TestMCPTargetReadToolsReturnCandidatesWhenScopeIsAmbiguous`、`TestStrictPlatformMCPAgentSuite` 通过；会话令牌携带作用域，省略 `target_id` 时落到会话作用域，歧义时返回候选；ADR-0008 与 GLOSSARY「作用域」已落。
- 2026-12-14 12:19 +08:00 · 阶段 4 证据 · 提交 `2b7c73a`、`857e7e0`：容器 `k8s-platform-k3s-2` 单节点 K3s 接入为 `tgt-20261214-e307d80b`（`second`），主目标 `tgt-business`（`business`）。告警按路径分别生成 `inc-20261214-3fad8b7b` / `inc-20261214-c549ec7d`，查询目标名分别为 `business` / `second`；巡检报告 `insp-20261214-eacae22a` 与 `insp-20261214-87e8c6c9` 各归属本集群 middleware 目标；第二集群操作 `op-20261214-b6b0a8ad` 为 `target_name=second`、`pending_approval`；一键诊断 `run-20261214-39853ef4`（会话 `conv-20261214-1c2d74cf`）完成并写回；MCP 作用域验证 `list_incidents` / `get_events` 返回项全部属于 `tgt-20261214-e307d80b`，`get_target_status` 返回 `second` / `connected`，无作用域时返回 `needs_target` 与两个候选。`make lint`、`make test`、`make build` 全绿，构建五个镜像；DESIGN §1/§3/§5.1 与 README 已更新。
