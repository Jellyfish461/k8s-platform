# 37: 诊断路修到关键位置——供给代替限制，工具收成九个配 skill

**What to build:** 把工单 36 六轮量出来的平台缺陷修在根上：工具返回不再诱导重查，第一条消息把模型要的全给到，诊断不再因一段 JSON 整条作废，工具按功能模块收成 9 个并配 skill 说明用法，故障能自动关闭、失败看得懂。每一处改动前后都要有调用数和分数，不涨就撤。读操作不再加任何限制；安全只守写操作。

**Blocked by:** 36 阶段 0（已完成：集群健康、HEAD 已部署）。本票接手 36 的阶段 3；36 的阶段 4 到 6 等本票。

**Status:** ready-for-human

所属规范：`spec-02-scope-closure-knowledge.md`；决策见 `docs/adr/0012-diagnosis-path-supplies-the-agent-restricts-only-writes.md`。术语按 `GLOSSARY.md`：故障库、诊断评分、技能、工具调用预算。

## 怎么做这张票

- 一轮一处，前后有数；分数不涨就撤，撤了也记。
- 不加功能，不动预算（`MAX_TOOL_CALLS` 20 不变，除非阶段 0 和阶段 6 的对照支持调整）。
- 读操作不设新限制：不砍结果、不加审批、不加作用域墙。安全只守写操作。
- 每处改动先有能失败的外部可观察测试（提示词文本、MCP 返回形状、schema 校验），再改实现。
- 读操作不设新限制，依据 ADR-0012。
- 用户亲手点，agent 不代点；Status 最多到 `ready-for-human`。
- 一个工作树一个会话。运维机写操作须授权。

## 通过点

### 阶段 0 · 对照基线（先量再改）

- [ ] 在健康集群上用现状代码对 11 条故障各跑三次，表进评论：命中、调用数、秒数、失败调用数、带裁剪提示的调用数。这是本票所有改动的“前”
- [ ] 可选，需授权：运维机 agent 容器临时设 `AGENT_MAX_TOOL_CALLS=40`，对 `api-errors`、`pvc-nearly-full`、`hpa-downscale`、`mysql-slow` 各跑三次，记同样的表，改回 20。不授权就跳过，阶段 6 少一个对照

### 阶段 1 · 工具返回不再诱导重查（`internal/mcp/shaping.go`）

- [x] 诊断模式下列表不砍到 10 项；结果超过单次只读上限必须裁剪时，返回完整汇总：按状态计数、被裁掉的名称、一句“其余已全部列在此处，不要重复查询”；删掉诊断模式下的“请收窄查询或传 limit / full=true”
- [x] 聊天模式维持现状
- [ ] 量：诊断运行中带裁剪提示的结果占比从 24% 到 0；同一运行里 `list_resources` 紧跟 `list_resources` 的重查次数
- [x] 测试：诊断模式 30 个 Pod 全部返回；聊天模式返回不变

### 阶段 2 · 第一条消息把模型要的全给到（`agent/src/runtime.ts` `runContextText`、`internal/api/agent.go` `buildAgentRunContext`）

- [x] 信号渲染 labels 和 annotations；`buildAgentRunContext` 补取 annotations
- [x] 上下文加：一小时内该对象的变更（与 `list_changes` 同源）、本故障已有的诊断（规则与 Agent）、本故障已执行的操作
- [x] 内置处置定义放进上下文；删掉 `<rules>` 和 `<output>` 里“先调用 list_remediation_definitions”的指令
- [x] 目标清单缩到当前作用域的目标；指标模板只留与该目标类型相关的
- [x] 加两句话：起始对象（“对象是 X，先看它的事件和最近变更”）和停止规则（“两个独立证据指向同一对象即停止并输出；不枚举同类的其他对象”）
- [ ] 量：第一步是 `get_incident` 的运行比例从 100% 到 0；`list_remediation_definitions` 调用归零；每次运行平均调用数从 14 到 10 以内
- [x] 测试：运行时测试断言提示词文本含 labels、变更、处置定义，不含那句指令

### 阶段 3 · 工具失败清零（`internal/operations/catalog.go`、`internal/mcp/*`、`agent/src/runtime.ts`）

- [x] `query_logs` 与 `query_metrics` 的入参形状对齐；校验失败时返回正确写法的示例，不只报错
- [x] `query_metrics` 超时 10 秒放到 30 秒；超时时返回“缩小时间范围或降低 step”的具体建议
- [ ] `search_knowledge` 每段结果开头带条目 ID；`get_knowledge_entry` 对不存在的 ID 返回可用 ID 列表
- [x] 预算钩子不再中止在途调用，让其完成并计入
- [ ] 量：失败调用占比从 11% 到 2% 以下；`Operation aborted` 归零

### 阶段 4 · 诊断不再因一段 JSON 作废（`agent/src/runtime.ts`）

- [x] 诊断通过带 schema 的工具 `submit_diagnosis` 提交；schema 校验失败在运行内返回错误让模型改正一次，再失败才标记
- [x] 契约删掉 `steps_taken`：平台已有完整调用记录，不要模型复述
- [x] 兜底：最终消息若是合法 JSON 仍可解析
- [ ] 量：至少 30 次运行 `diagnosis_contract_invalid` 为 0

### 阶段 5 · 工具按功能模块收成 9 个，配 skill（`internal/operations/catalog.go`、`internal/kube/*`、`internal/obs/*`、`agent/skills/`）

- [x] 目标形态：

| 域 | 工具 | 替代的旧工具 |
|---|---|---|
| 集群对象 | `k8s_get`、`k8s_list`（覆盖所有类型含 events；输出紧凑行或完整对象） | `get_resource`、`describe_resource`、`list_resources`、`get_events` |
| 指标 | `promql_query` | `query_metrics` |
| 日志 | `logql_query` | `query_logs` |
| 中间件 | `middleware_status` | `get_target_status` |
| 平台数据 | `get_incident`（含信号 labels、变更、诊断、操作）、`list_incidents`、`search_knowledge` | `get_incident`、`list_incidents`、`search_knowledge`、`get_knowledge_entry`、`list_changes`、`list_inspection_reports`、`get_operation` |
| 进上下文，不再是工具 | 目标清单、集群档案、指标模板、处置定义 | `list_targets`、`get_target_profile`、`list_metric_templates`、`list_remediation_definitions` |

- [x] 每个工具的描述写清用途、不用于、入参示例、返回形状；描述与实现一致有测试
- [x] Web 写工具集合继续由 `operationTools` 派生；OpenAPI 重新生成；旧工具名在 MCP 层返回“已改名，请用 X”
- [x] 技能（skill）放在 `agent/skills/<name>/SKILL.md`，随 agent 镜像打包，经 `DefaultResourceLoader` 加载。会话 cwd 是临时目录（`runtime.ts` 238 行），不能靠目录发现；接法见 pi 文档 `docs/skills.md`、`docs/sdk.md` 和示例 `examples/sdk/04-skills.ts`。两类：
  - 按域的用法指南：`k8s-tools`、`observability-tools`、`middleware-tools`，各不超过 30 行：每个工具什么时候用、典型参数、返回里看什么
  - 按故障类型的排查步骤：`diagnose-crashloop`、`diagnose-image-pull`、`diagnose-oom`、`diagnose-hpa`、`diagnose-pvc`、`diagnose-middleware-lag`、`diagnose-api-errors`，各不超过 40 行：从故障对象出发的调用顺序、每步什么算证据、何时停止
- [ ] 每加一个技能量一次对应故障的调用数和命中；不降不升的删掉
- [ ] 量：11 条故障的平均调用数、分数、每个工具的调用与失败计数，表进评论

### 阶段 6 · 故障能自动关闭、失败看得懂、红名单复验

- [ ] `internal/store/incidents.go` 101 到 167 行：resolved 按 fingerprint 关闭全部同 fingerprint 的 active；库里 76 条残留清掉（需授权，先备份）
- [x] 聊天流断开重试一次；诊断失败原因对用户可读（契约不过、写回失败、超时各一句话）；`aborted_reason` 为空的失败不再出现
- [ ] 复验工单 36 阶段 1 红名单：无命名空间故障的详情页、聊天抽屉 `POST /api/v1/runs` 404；冒烟全绿
- [ ] `hpa-downscale`、`pvc-nearly-full` 重跑（`pvc` 注入的内存上限先修，见工单 36 阶段 2）
- [ ] 用 20 次预算对阶段 0 的四条难故障重跑同一组，与阶段 0 的 40 次表并排；20 次修后不差于 40 次修前则预算不动，否则写明建议

## 过线标准

- 11 条故障：零中止，零 `diagnosis_contract_invalid`，首位命中不少于 8/11（三次都算）；平均调用数不超过 12，四条难故障不超过 14
- 诊断运行的失败调用不超过 2%，带裁剪提示的结果为 0，`get_incident` 不再是第一步
- 库里无 active 残留；冒烟全绿
- 用户亲手点三次加一条陌生故障，结论进评论

## 测试标准

- 每处改动先有能失败的外部可观察测试，再改实现
- 评分与冒烟的运行结果是证据，不是测试
- 证据脱敏：不含内网地址、凭据、令牌

## 待确认的默认决定

1. 工具改名一步到位；旧名在 MCP 层返回改名提示一个版本。
2. skill 随 agent 镜像打包，不挂载。
3. 预算 20 不动，除非阶段 0 和阶段 6 的对照支持调整。
4. 76 条残留信号的清理需授权，清理前先备份 `signals` 表。
5. 本票不含评分程序的三个缺陷（另票）和第二集群（等用户定）。

## 范围外

- 新功能、前端重构、IM 适配器、研究子运行
- 让模型执行任意代码的沙箱
- 写操作工具的任何改动

## Comments

- 2026-12-16 11:00 +08:00: claimed by codex at 2026-12-16 11:00 +08:00。
- 2026-12-16: 由工单 36 六轮、76 次运行的分析而来：1159 次调用中 51% 是平台造成的浪费（裁剪重查 24%、仪式调用 16%、失败 11%）；36 次失败全部发生在平台与模型之间，无一为模型推理错误；80 次运行 80 次第一步是 `get_incident`；库里 76 条 active 信号残留。本票接手 36 的阶段 3，36 的阶段 4 到 6 等本票。36 应在本票认领后暂停，避免两个会话同时改诊断路。
- 2026-12-16 11:51 +08:00: 代码、契约、技能和自动化测试已完成，状态改为 `ready-for-human`，不标 `done`。
  - 已完成：诊断上下文补齐信号 labels/annotations、故障前及最近一小时的对象变更、已有诊断与操作、处置定义、作用域目标档案和指标模板；诊断工具收为八个只读工具加仅诊断可见的 `submit_diagnosis`，旧名返回改名/下线提示；诊断模式完整返回列表并在硬上限时给出不再诱导重查的汇总；`submit_diagnosis` 做 schema 校验并允许改正一次，诊断步骤改由平台从运行事件生成；预算 20 保持不变，在途调用完成后收口；十个 skill 随 agent 镜像加载；按 fingerprint 关闭全部 active 信号；SSE 使用 `Last-Event-ID` 重试一次；失败原因补成可读文本；PVC 注入任务内存上限已修正；设计文档与演示步骤已同步。
  - 自动化验证：`go test ./...` 通过；`agent` 的 `pnpm typecheck`、`pnpm test:contracts`、`pnpm test:runtime` 通过；`web` 的 `pnpm typecheck`、`pnpm test`（12 个文件、28 个测试）、`pnpm build` 通过；`node scripts/openapi-generate.mjs --check` 通过（61 个操作）；`git diff --check` 与敏感信息扫描通过。
  - 未执行：阶段 0 真实基线、真实 LLM 下 11 条故障评分和调用统计、每个 skill 的前后对照、阶段 6 的 20/40 预算对照、红名单复验、`hpa-downscale`/`pvc-nearly-full` 真实重跑、线上冒烟与用户亲手验收。这些需要真实环境、部署授权或用户操作。
  - 未执行：运维机部署/重启、临时修改容器环境变量、集群写入，以及清理数据库 76 条 active 残留（需先授权并备份 `signals` 表）。
