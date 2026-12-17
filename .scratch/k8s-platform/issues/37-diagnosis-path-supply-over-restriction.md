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
- 2026-12-16 20:55 +08:00: 最终验证完成一轮，状态保持 `ready-for-human`，不标 `done`。
  - 认证冒烟通过：`/healthz` 返回 commit/version `519bd1689f31b125f4c7ed055a1caa4225837cbc`；bootstrap 为 `initialized=True`、`registration_open=False`；管理员登录成功，`/auth/me` 返回 `role=admin`，用户列表 `total=3`；输出 `smoke auth: ok`。
  - 最终 11×3 评分（`.scratch/runtime/t37-final-all.json`）：11 条故障 33 次尝试，29 次完成、0 次中止、0 次 `diagnosis_contract_invalid`；Agent 首位命中 9/11（三连全中口径，已完成单次运行 29/29），平均调用数 8.82（评分口径；29 次已完成运行合计 291 次模型计数调用，均值 10.03），平均诊断耗时 13.8s；`get_incident` 作为第一步 0 次（首步为 `k8s_get` 24 次、`middleware_status` 5 次）；工具完成 324 次、失败 4 次（1.23%）、带裁剪提示 0 次，`Operation aborted` 0 次。逐工具完成/失败：`k8s_get` 85/0、`k8s_list` 81/1、`promql_query` 55/0、`logql_query` 35/0、`submit_diagnosis` 32/3、`search_knowledge` 18/0、`middleware_status` 10/0、`get_incident` 8/0。
  - 逐故障调用数/首位命中（3 次）：`bad-env` 6/7/5（3/3）、`bad-configmap` 13/9/8（3/3）、`bad-image` 13/14/7（3/3）、`hpa-downscale` 9/10/13（3/3）、`mysql-slow` 11/9/9（3/3）、`kafka-lag` 10/19/13（3/3）、`api-errors` 20/14/-（已完成 2 次均首位，第 3 次注入失败）、`oom-killed` 8/9/9（3/3）、`node-disk-pressure` 9/11/10（3/3）、`pvc-nearly-full` 0/0/0（3 次各等待 6 分钟超时未生成故障）、`crashloop-no-alert` 4/7/5（3/3）。
  - 单项重跑：`hpa-downscale` 3/3 完成、0 中止，调用 10/14/12，2/3 首位、3/3 前三，均值 12；`pvc-nearly-full` 第 1 次仍等待 6 分钟超时，第 2、3 次完成且首位命中、各 9 次调用，仍按环境阻塞记为未完成。
  - CI：GitHub Actions run `49772780471` 中 env/order-system/go/agent/web 测试任务与 5 个镜像任务均成功；整体结论为 `failure`，`release` 任务在 `actions/download-artifact` 重试 5 次后失败，未绕过 CI。
  - 部署核对：运维机 `platform`、`mcp-server`、`agent`、`web` 四个镜像均为 `519bd1689f31b125f4c7ed055a1caa4225837cbc`，`/healthz` 一致；业务集群 `order-web-api`、`order-worker`、`order-loadgen` 仍使用 `ghcr.io/jellyfish461/k8s-platform-order-system:dev`，未满足“五镜像统一 SHA”核对，未擅自重部署。
  - 红名单冒烟（`.scratch/runtime/t37-e2e-smoke.log`）：6 项中仅 positioned workload alert detail 通过，1 过 5 败。仅有一个真实集群导致“双集群”与“第二集群”两项失败；聊天抽屉 `POST /api/v1/runs` 返回 404（UI 在已存在的 diagnose 会话上以 `mode=chat` 复用了会话；同一路由新建会话/聊天会话直接验证为 202）；无命名空间 PVC 与集群级 CrashLoop 详情页分别触发 `/logs`、`/metrics` 400 并显示 `error-state`。冒烟未全绿，红名单未勾选。
  - 清理前先备份 `signals`：`/home/admin1/backups/signals-20261216T124948Z.dump`，SHA-256 `d36cd0a2b039147735c89d6628fe303febb4f89b86548d0943538099d276cc30`（pg_dump custom 格式，1,163,931 字节）。关闭 2 条未关闭故障后执行清理：按更新的 resolved 关联 5 条、按已关闭故障关联 275 条，`active_total` 280→0，`open_incidents` 0；`active_with_newer_resolved` 0。临时冒烟执行器已删除。
  - 清理后健康检查：`k8s-master`/`k8s-worker1`/`k8s-worker2` 均 Ready；无 `fault-*` 资源、无异常运行 Pod、无未绑定 PVC、无空 Endpoints（排除 kubernetes）、无运行中的 agent run；5 个目标（business 与 4 个 middleware）均为 `connected`；运维机 4 个平台容器及 PG/Redis 均 healthy。
  - 仍未满足/未完成：`pvc-nearly-full` 未闭环；`api-errors` 第 3 次注入失败且有一次 20 调用，难故障 ≤14 的对照不能完整判定；红名单冒烟未全绿；五镜像未统一 SHA；CI 整体未绿；工单中的阶段 0 基线表、逐 skill 对照、20/40 最终并排对照、用户亲手验收等仍未完成或未勾选。不将这些项标为完成；本轮不改工单 36，也不代用户验收。
- 2026-12-16 22:10 +08:00: 补充阶段 3 知识检索替代关系：`get_knowledge_entry` 已按 ADR-0012 由 `search_knowledge` 取代，不恢复旧工具；`search_knowledge` 的每段结果返回 `entry_id`，显示文本带 `[<entry_id>]` 前缀，已由 MCP 调用面测试确认。工单 37 状态保持 `ready-for-human`，最终结论仍由用户亲手验收。
- 2026-12-17 13:05 +08:00: 工单 38 回归后的最终验证完成；状态保持 `ready-for-human`，不标 `done`，等待用户亲手验收。
  - 最终 11×3 在冻结后只运行一次（证据 `.scratch/runtime/t38-final-all.json`、`.scratch/runtime/t38-final-all.log`、`.scratch/runtime/t38-final-stats.tsv`）：33 次尝试 33 次完成、0 失败、0 中止、0 `diagnosis_contract_invalid`；Agent Top-1 7/11（门禁 ≥8/11，不通过）、Top-3 9/11、单次口径 29/33；平均调用 10.73（门禁 ≤12），平均 Agent 耗时 13.13s；首步 `get_incident` 0 次（`k8s_get` 28、`middleware_status` 5）；`tool.finished` 396 次，失败 7 次（1.77%，门禁 ≤2%），裁剪 0，`Operation aborted` 0；失败为 3 次 `k8s_list` 非法 namespace 参数和 4 次 `submit_diagnosis` 参数/schema 错误。运行载荷无 token `usage` 字段，未估算 token。
  - 逐故障 Agent Top-1（3 次全中口径）与平均调用数：`api-errors` 2/3、15.00；`bad-configmap` 3/3、11.67；`bad-env` 2/3、8.33；`bad-image` 3/3、10.00；`crashloop-no-alert` 3/3、5.00；`hpa-downscale` 2/3、10.67；`kafka-lag` 3/3、13.33；`mysql-slow` 3/3、11.00；`node-disk-pressure` 3/3、11.67；`oom-killed` 3/3、10.00；`pvc-nearly-full` 2/3、11.33。逐工具调用/失败：`k8s_list` 107/3、`k8s_get` 106/0、`promql_query` 57/0、`submit_diagnosis` 37/4、`logql_query` 37/0、`search_knowledge` 29/0、`get_incident` 9/0、`middleware_status` 8/0、`list_incidents` 1/0。`api-errors` 平均 15.00，超过难故障 ≤14 门禁。
  - 定向 3×：`api-errors` 3/3 完成、0 中止，Top-3 3/3、Top-1 2/3，调用 20/17/16（均值 18）；`pvc-nearly-full` 3/3 完成、0 中止，Top-1 3/3，调用 13/6/9；`pvc` 抓取失败根因是故障导出器响应缺少 `Content-Type`，已改为提供 `/metrics.txt`。
  - 红名单冒烟（`.scratch/runtime/t38-e2e-smoke.log`）：4 项通过、2 项失败，2 项失败均仅因环境只有 1 个真实集群（双集群页与第二集群故障断言）；聊天抽屉复用 diagnose 会话发 chat 返回 `409 conversation_mode_mismatch` 且无副作用，新建/复用 chat 会话返回 202 并展示工具调用；无命名空间 PVC 与集群级 CrashLoop 详情页零 4xx、零 `error-state`。
  - CI 与部署：CI run `49772780471` 的 `release` 失败已通过限定下载 commit 标签 artifact 修复，后续 `49969387742`、`49971812230` 全绿（含 release），此前 `49824186883`、`49834632515` 也全绿；经用户授权，运维栈与业务 Helm release 11 统一到 `fda83a9882c1f6e9035ea06cbb89ed7350c048f5`，`platform`、`mcp-server`、`agent`、`web` 与 `order-web-api`、`order-worker`、`order-loadgen` 五镜像一致，`/healthz` 返回 `fda83a9`，`order-web-api` `/healthz` 返回 `{"status":"ok"}`；`f1caa0e` 仅测试改动，未重部署。
  - 最终判定：本轮未通过工单 37 的 11×3 门禁（Agent Top-1 7/11 < 8/11；`api-errors` 平均调用 15.00 > 14）；没有放宽门禁或改写评分证据。审查保留项：`internal/inspection/scheduler_test.go` 与 `scheduler_real_test.go` 仍直接调用包内 `RunOnce` 并使用包内 fake，违反 `docs/DESIGN.md` §15，因此工单 38 阶段 4 复选框保持未勾选；聊天抽屉只取默认 30 条会话；`pvc-nearly-full` 使用故障自有导出器合成近满指标而非真实 local-path 用量；`kill_order_system_mysql_sessions` 第五次轮询边界存在终止后未再核对的窗口。这些均未在最终冻结后继续修改。
  - 清理与健康：先备份 `signals` 到 `/home/admin1/backups/signals-20261217T050310Z.dump`（SHA-256 `920a8b814d663fe8b239d289d5b18aaee2d2f02b430c3fac98d774d45074b6a6`），关闭 1 条巡检产生的未关闭故障并清理 2 条 active 信号；复查 `active_total=0`、`open_incidents=0`、`running_runs=0`、`active_with_newer_resolved=0`，5 个目标 `connected`，3 个节点 Ready，无 `fault-*` 资源、无异常 Pod、无临时 port-forward；运维机磁盘约 91% 使用（1.8 GiB 可用）。工单 36 未修改。
