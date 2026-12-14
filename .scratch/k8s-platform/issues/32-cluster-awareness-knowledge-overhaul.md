# 32: 集群认知与知识库整治

**What to build:** 用户在某个集群的页面里打开聊天，Agent 就知道这个集群是干什么的、谁负责、依赖哪些中间件、有哪些已知怪癖，以及它现在整体怎么样，这些不花一次工具调用。知识条目按集群归位：A 集群的经验不会被检索给 B 集群。知识检索先有一把尺子：一组“故障应命中哪条 SOP / 案例”的黄金集和 recall@k 基线，然后才改检索。工具结果不再把原始大块塞进上下文：列表给计数和最重要的几项，超限带截断提示；Agent 能列出资源、按名字查指标、看归并后的日志模式。知识库按块检索、按结构化键召回，返回片段并按需取全文。关闭故障时，案例由 LLM 写成结构化复盘草稿，人确认后发布；诊断是否被确认、引用是否有用都记录下来。

**Blocked by:** 29

**Status:** done

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- 纪律同工单 29：按阶段、单独提交、证据入评论、只认外部证据、过不去就停。
- **阶段 4（尺子）必须先于阶段 6（检索改动）**：先量现状，再改，再复测。
- 档案与态势卡是逐轮注入的上下文，不放进只在建会话时生成的系统提示。
- 不改 ADR-0005（运行时不换）；检索改造在 platform 侧，不在 agent 侧。

## 通过点

### 阶段 1 · 集群档案

- [x] cluster 目标带结构化档案：用途、环境、负责人 / 值班联系、关键业务、依赖的中间件、已知怪癖、维护计划；目标管理页可编辑，有校验
- [x] 进入该目标作用域的会话，逐轮上下文含档案；严格套件断言 LLM 假服务收到的提示含档案字段
- [x] 只读工具可按目标取档案；术语“集群档案”入 GLOSSARY

### 阶段 2 · 最小态势卡

- [x] 平台为每个 cluster 目标确定性计算一张态势卡（未关闭故障按级别计数、连通性与延迟、最近一次巡检状态），短时缓存，限行数
- [x] 态势卡随每轮注入当前作用域目标；全局页面每个目标一行
- [x] 态势卡内容只来自已落库事实，不含 LLM 生成；有接口可查（供界面复用）；术语“态势卡”入 GLOSSARY

### 阶段 3 · 知识与规则的集群范围

- [x] 知识条目与规则可标注集群范围（目标或环境标签）；未标注视为全局
- [x] 检索与规则求值按作用域过滤：A 集群范围的条目不会出现在 B 集群会话的检索结果里（HTTP 缝与 MCP 缝各有断言）

### 阶段 4 · 尺子先行

- [x] 知识库黄金集：不少于 30 条“故障描述 / 信号集到应命中条目”，覆盖四类中间件与通用 K8s 故障；以数据文件形式入库管理
- [x] 基线脚本输出 recall@k 与平均首位排名；现状基线数字写进评论；术语“黄金集”入 GLOSSARY

### 阶段 5 · 工具结果塑形

- [x] mcp-server 的只读工具结果经统一出口：列表类默认给计数与 Top N、字节上限、截断标记与收窄提示、显式要求才取全量；MCP 缝断言任一默认结果不超上限且截断时带标记
- [x] 新增 `list_resources`：按类型、命名空间、标签与状态筛选，返回紧凑行（名称、就绪、状态、重启、节点、年龄）
- [x] 故障页的指标模板成为只读工具；Agent 上下文带一份本环境可用指标的目录
- [x] 日志查询先做模式归并：返回 Top 模式加样例，可按模式展开

### 阶段 6 · 知识库模型与检索

- [x] 条目分块（SOP 按步骤标题、案例按复盘章节），块向量；嵌入失败可见（状态与原因在界面可查），不再静默；术语“知识分块”入 GLOSSARY
- [x] 结构化键：告警名、根因标签、中间件类型、集群范围；查询由故障信号集构造多路（告警名、错误信息关键串、类型、标签）
- [x] 三路召回（结构化精确、关键词、向量）融合；返回块级片段、高亮与父条目引用；新增按 id 取全文的只读工具
- [x] 黄金集复测：recall@5 高于基线，数字写进评论；检索行为经 MCP 缝有测试

### 阶段 7 · 案例结构化与反馈

- [x] 关闭故障时可选由 LLM 生成结构化复盘草稿（症状、根因、证据、有效处置、预防），附结构化键；人确认后发布
- [x] 关闭故障时可标记“诊断是否确认”；规则引用与 Agent 实际检索引用如实记录，关闭时可标“有用 / 没用”
- [x] 已关闭故障本身进入可检索语料（信号、诊断、处置、结果），案例是其精修版

## 测试标准

- 检索改动以黄金集脚本的前后对比为证据，不以“看起来更准”为证据。
- 上下文注入的断言只看 LLM 假服务收到的提示，不看内部函数。
- 塑形的断言看 MCP 返回的字节量与标记，不看实现。

## 待确认的默认决定

1. 集群范围的粒度：目标标签（环境加集群名），不做按用户的可见性。
2. 黄金集规模与形式：30–50 条，仓库内数据文件，脚本可重复运行。
3. 塑形的默认上限：单个只读结果默认不超过约 4k token 等价的字节数；具体数值在实现时按主要工具的典型结果定并写入评论。
4. LLM 生成复盘草稿：关闭时可选，默认生成草稿不自动发布；LLM 不可用时退回现有模板拼接。
5. 日志模式归并的首版实现（Loki 自带模式能力或平台内简单归并）在实现时按环境可用性决定并记录。

## 范围外

- 重排与研究子运行（工单 34）。
- BM25 引擎更换（工单 34 视语料规模）。
- 中文分词器引入。

## Comments

- 2026-12-14 10:33 +08:00: 由 2026-12 的多轮讨论与代码走查综合而成，所属规范 `spec-02-scope-closure-knowledge.md`；用户已确认拆分粒度、阻塞边与规范文件名。
- 2026-12-14 15:10 +08:00: 阶段 1 已由 `fbdad07` 落地：`migrations/00027_cluster_profiles.sql`、`targets.profile`、目标 API、Agent 逐轮上下文与 `get_target_profile`；严格套件断言 LLM 假服务收到档案字段。阶段 2 由 `6c7221f` 落地：确定性态势卡、15s 缓存、`GET /api/v1/situational-cards` 与目标级接口、Agent 注入和严格套件断言。阶段 3 由 `ba21664`/`5dcfe88` 落地：`migrations/00028_knowledge_rule_scope.sql`、`ScopeRef`、知识/规则过滤与规则求值作用域；`TestKnowledgeSearchEnforcesClusterScopeOverHTTP`、`TestMCPSearchKnowledgeDefaultsToSessionScope` 覆盖两条缝。
- 2026-12-14 15:10 +08:00: 阶段 4 由 `9575540` 落地：`internal/knowledge/testdata/golden/knowledge_golden_set.json` 含 35 个 case、33 条语料，覆盖 Redis/Kafka/MySQL/Nginx 与通用 K8s；`scripts/knowledge-golden.sh` 可重复运行。改动前基线为 `misses=35 recall@1=0.000 recall@3=0.000 recall@5=0.000 mrr=0.000 mean_first_rank=34.00`。
- 2026-12-14 15:10 +08:00: 阶段 5 由 `3aa3c25` 落地：只读结果统一经 `internal/mcp/shaping.go`，默认每类列表 10 项、单结果 12 KiB 上限并带 `truncated/truncated_items/hint`，`full=true` 绕过；`list_resources`、`list_metric_templates`、Agent 指标目录与 `query_logs` 模式归并均已接入。测试：`TestShapeReadResultCapsListsAndBytes`、`TestMCPListResourcesFiltersStatusAndTruncates`、`TestAggregateLogPatternsGroupsDynamicValues`。
- 2026-12-14 15:10 +08:00: 阶段 6 由 `81d1fc1` 落地：`migrations/00029_knowledge_chunks.sql` 增加 `knowledge_chunks`、`alert_names`、`root_cause_tags`；SOP/案例按 Markdown 二级标题分块，块级嵌入状态与失败原因回写条目并可在知识页查看。检索由故障信号构造告警名、错误关键串、类型与标签，三路召回经 RRF 融合，返回 `chunk_id/heading/snippet/highlights/match_channels` 与父条目；新增 `get_knowledge_entry` 只读全文工具。评审修复后的黄金集复测（连续运行 3 次结果一致）：`cases=35 corpus=33 misses=0 recall@1=0.686 recall@3=0.971 recall@5=0.971 mrr=0.824 mean_first_rank=1.49`；recall@5 高于 0.000 基线。MCP 缝：`TestMCPSearchKnowledgeReturnsChunkAndFullText`。
- 2026-12-14 15:10 +08:00: 阶段 7 由 `81d1fc1` 落地：`migrations/00030_incident_feedback.sql` 记录诊断确认与知识引用反馈；`incident_knowledge_refs` 记录规则引用与 Agent 检索引用，关闭时可按条目标记有用/没用。关闭故障可选生成结构化案例草稿；评审修复后草稿由 agent 服务的 LLM 运行生成（遵守 ADR-0005），platform 校验症状/根因/证据/有效处置/预防五章节，不可用或失败回退模板；已关闭故障自动进入 `kb-corpus-<incident>` 可检索语料。测试：`TestCreateCaseDraftFallsBackAndKeepsStructuredKeys`、`TestIncidentCloseRecordsFeedbackAndIndexesCorpus`、`TestResolvedAlertIncidentClosesAutomatically`、`TestMCPSearchKnowledgeRecordsIncidentReferences`。
- 2026-12-14 15:10 +08:00: 验证：`go test ./... -count=1`、`make lint`、`sh scripts/knowledge-golden.sh`、`go test ./internal/e2e -run TestStrictPlatformMCPAgentSuite`、`node scripts/openapi-generate.mjs --check`、Web `pnpm typecheck/test/build`（16 项测试）与 Agent `pnpm typecheck/build` 均通过。
- 2026-12-14 15:00 +08:00: claimed by codex at 2026-12-14 15:00 +08:00，处理阶段完成后的代码评审发现；范围只含工单 32，不改 ADR-0001–0006。
- 2026-12-14 16:00 +08:00: 评审修复完成。1）案例草稿的 LLM 调用移入 agent 服务 `POST /case-drafts`，platform 通过 `agentclient.Draft` 调用并保留模板回退，删除 `internal/knowledge/draft.go` 与 `CASE_DRAFT_*` 注入，恢复 ADR-0005 的“平台 Go 不直连 LLM”。2）`get_knowledge_entry` 校验 published 与集群作用域，跨集群与草稿返回“不存在”（`TestMCPGetKnowledgeEntryEnforcesScopeAndPublished`）。3）告警名与根因标签改为精确匹配 `lower(btrim(item)) = lower(btrim(term))`，错误关键串仍走关键词通道（`TestKnowledgeStructuredKeysMatchExactly`）。4）规则诊断的 `kb_refs` 在同一事务写入 `incident_knowledge_refs(source='rule')`。5）关闭语料改用 `Service.Create/Update` 的 Markdown 分块与异步嵌入，新增 `IndexClosedIncident`/`IndexMissingClosedIncidentCorpora`，自动关闭后由收敛循环重试缺失语料，幂等且分块（`TestIndexClosedIncidentCorpusIsIdempotentAndChunked`）。6）案例草稿写入告警名/根因标签/中间件类型，并校验五个二级标题。7）反馈改为 `(entry_id, source)` 粒度，`knowledge_useful` OpenAPI 契约改为数组，Web 按来源分别标记。8）降级文案改为“语义检索暂不可用，已降级为结构化与全文召回”。9）检索排序的并列项改用标题/分块序号做确定性 tie-break，黄金集指标不再随随机 UUID 抖动。
- 2026-12-14 16:05 +08:00: CI 供应链修复与外部证据：`deploy/Dockerfile.platform`、`deploy/Dockerfile.mcp-server`、`demo/order-system/Dockerfile` 升级到 `golang:1.27-alpine` / `alpine:3.23` 并执行 `apk upgrade`；Go 模块升级 `pgx v5.9.0`、`klauspost/compress v1.20.2`、`x/crypto v0.60.0`、`x/net v0.64.0`、`x/text v0.44.0`，go 指令升至 1.26.0；CI 两个 Go job 使用 `1.26.x`。本地构建 3 个镜像后用 Trivy（`--severity HIGH,CRITICAL --ignore-unfixed`）复扫：`order-system`、`platform`、`mcp-server` 均为 0 条 HIGH/CRITICAL。
- 2026-12-14 16:05 +08:00: 最终验证：`go test ./... -count=1`、`make lint`、`sh scripts/knowledge-golden.sh`（3 次一致）、`go test ./internal/e2e -run TestStrictPlatformMCPAgentSuite`、`node scripts/openapi-generate.mjs --check`（60 operations）、Agent `pnpm test:contracts/test:runtime/build`、Web `pnpm test`（16 项）与 `pnpm build` 全部通过。
