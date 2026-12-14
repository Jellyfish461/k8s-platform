# 34: 加厚检索——重排与研究子运行

**What to build:** 知识检索的前几条更准：候选结果经交叉编码器重排。一键诊断之前，平台先派一个只读的研究子运行，对着当前故障把知识库和故障史迭代地翻一遍，产出一份带引用的研究笔记，主运行带着它开工。有没有用不靠感觉：黄金集和工单 33 的评分报告给出前后对比。

**Blocked by:** 32, 33

**Status:** ready-for-agent

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- 纪律同工单 29：按阶段、单独提交、证据入评论、只认外部证据、过不去就停。
- 研究子运行住在 agent 服务里，不住在 mcp-server（ADR-0002、ADR-0005 不变）；它的所有工具调用仍经 MCP，同一会话令牌、同一护栏与审计。
- 子运行与主运行之间的信息经平台 PG 传递并持久化，不用临时文件；不在 agent 里重新开启任何文件工具。
- 每一步都要有对照数字；没有提升就不合并。

## 通过点

### 阶段 1 · 重排

- [x] 混合检索的候选经 bge-reranker-v2-m3 重排后取前若干；重排服务不可用时退回融合排序并给提示
- [x] 黄金集复测：recall@5 与首位命中高于工单 32 阶段 6 的数字，写进评论

### 阶段 2 · 研究子运行

- [x] 新增 `research` 模式的 Agent 运行：只给只读工具，输入为故障上下文，输出为带引用（条目 id、故障 id）的研究笔记；运行契约只写一份（沿用 OpenAPI 单一来源的做法）
- [x] platform 在一键诊断前编排研究子运行，笔记落 PG，注入主运行；笔记在故障页与会话里可见
- [x] 严格套件可编排：LLM 假服务对研究子运行与主运行分别按脚本应答；断言主运行收到的提示含笔记与引用
- [x] 研究子运行落一条 ADR；术语“研究运行”入 GLOSSARY

### 阶段 3 · 对照评测

- [ ] 用工单 33 的评分报告比较“带研究笔记”与“不带”的一键诊断：首位命中、耗时、token 成本
- [ ] 结论写进评论：默认开启、默认关闭或按故障类型开启

### 阶段 4 · 视情况（默认不做，须经用户在评论里明确开启）

- [ ] 语料超过约一千块且黄金集显示关键词一路拖后腿时，评估 pg_search（BM25，带中文分词）替换关键词一路
- [ ] 主 Agent 主动委派：仅在修订“LLM 只有 MCP 工具”不变量（允许一个自身无能力的委派工具，只许一层、只读、独立预算）并经用户确认后进行

## 测试标准

- 检索质量以黄金集数字为证据；诊断质量以评分报告为证据。
- 子运行的外部可观察面：运行事件、消息、诊断引用、故障页展示；不测内部函数。

## 待确认的默认决定

1. 重排候选数：前 30 重排取前 5。
2. 研究子运行的预算：独立计入每用户并发与工具调用上限，默认不超过主运行的一半。
3. 研究笔记的长度上限与截断规则在实现时定并写入评论。

## 范围外

- 通用多智能体编排框架。
- 自研 Agent 循环。

## Comments

- 2026-12-14 10:33 +08:00: 由 2026-12 的多轮讨论与代码走查综合而成，所属规范 `spec-02-scope-closure-knowledge.md`；用户已确认拆分粒度、阻塞边与规范文件名。
- 2026-12-14 19:46 +08:00: claimed by codex at 2026-12-14 19:46 +08:00，按阶段实现工单 34。
- 2026-12-14 20:34 +08:00: 阶段 1 完成。混合检索结构化/全文/向量融合后取前 30 个候选，经 `bge-reranker-v2-m3` 交叉编码器稳定降序重排；`Page=1` 与分页参数保持兼容，深分页不重复截断候选。重排服务超时、非 2xx、结果数量/index/分数非法时回退融合排序，warning 为“重排服务暂不可用，已降级为融合排序”，并与语义检索降级提示用 `；` 合并；单次重排 15 秒超时。`OpenAIReranker` 的请求/响应契约与降级边界由 `rerank_test.go`、`embeddings_test.go` 覆盖。
- 2026-12-14 20:34 +08:00: 黄金集复测（真实 `BAAI/bge-reranker-v2-m3` 权重、本地临时 CPU 推理服务；评测后临时模型与虚拟环境已删除，不入库不改部署）：`cases=35 corpus=33 misses=0 recall@1=1.000 recall@3=1.000 recall@5=1.000 mrr=1.000 mean_first_rank=1.00`。基线（工单 32 阶段 6）：`recall@1=0.686 recall@3=0.971 recall@5=0.971 mrr=0.824 mean_first_rank=1.49`。recall@5 与首位命中均提升。`go test ./internal/knowledge -count=1` 通过。
- 2026-12-14 20:55 +08:00: 阶段 2 完成。`migrations/00033_research_runs.sql` 为 `agent_runs` 增加 `queued` 状态、`research` 模式、`parent_run_id` / `research_run_id` 与按用户的根运行 / 研究运行唯一并发约束，并新增 `incident_research_notes`；研究子运行由 platform 在一键诊断时创建，主运行先处于 `queued`，待研究结束后再启动。`internal/api/research.go` 负责编排、输出校验、笔记落 PG、追加会话消息、注入主运行上下文，并把研究引用的知识条目合并进 Agent 诊断 `kb_refs` 与故障知识引用。研究失败、超时、中止、非法输出、无有效引用或写库失败时，主运行不带笔记继续；中止 `queued` 主运行会级联中止研究子运行。全局并发在创建和 `StartAgentRun` 两处原子校验，避免研究切换主诊断时超过 4 条 running。
- 2026-12-14 20:55 +08:00: 默认决定落地并记录：研究子运行默认工具调用上限为主运行一半（10）、超时为主运行一半（90s），可由 `AGENT_RESEARCH_MAX_TOOL_CALLS` / `AGENT_RESEARCH_TIMEOUT` 覆盖；研究笔记写入前确定性截断为 summary ≤ 1200、claim ≤ 400、evidence ≤ 800 字符，最多保留 8 条 finding，每组引用去重并按原始顺序保留最多 6 个已存在的知识条目 / 故障 ID；缺少 claim/evidence 或无任何有效引用的 finding 丢弃，全部无效时研究判失败并降级主诊断。`research` 模式在 agent 服务隐藏写入工具，MCP 按会话令牌 `mode=research` 隐藏写工具并以 `mode_rejected` 审计拒绝写入。
- 2026-12-14 20:55 +08:00: 证据：`go test ./internal/store ./internal/api ./internal/mcp ./internal/auth ./internal/agentclient -count=1`、`node scripts/openapi-generate.mjs --check`、`cd agent && pnpm typecheck && pnpm test:contracts && pnpm test:runtime`、`cd web && pnpm typecheck`、`make lint`、`make test`、`go test ./internal/e2e -run '^TestStrictPlatformMCPAgentSuite$' -count=1` 全部通过。严格套件中的假 LLM 分别应答研究子运行与主诊断：研究运行只调用 `search_knowledge` 且无写工具，研究笔记落库并出现在故障页与会话历史，主诊断系统提示包含笔记摘要、finding 与知识条目 / 故障引用，Agent 诊断合并研究知识引用；MCP `tools/list` 不暴露研究写工具且直接写入调用落 `failed` 审计。新增平台单测覆盖截断与无效引用丢弃、研究笔记注入和引用合并、queued 主运行中止级联、研究失败后主诊断继续。ADR-0011、GLOSSARY“研究运行”、DESIGN 运行模式与编排说明已同步。
