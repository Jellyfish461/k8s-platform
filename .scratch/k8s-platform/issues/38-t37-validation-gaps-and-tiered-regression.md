# 38: 工单 37 验证缺口修复与低成本回归

**What to build:** 修复工单 37 最终验证暴露的阻塞项和审查发现：无命名空间故障详情页 400、聊天抽屉 404、MCP 列表裁剪/分页保真、`api-errors` 与 `pvc-nearly-full` 注入稳定性、CI release 与五镜像 SHA 一致性；同时把测试缝收回 HTTP API/MCP 外部协议面，并把真实 LLM 评分改为分层门禁，避免在迭代中反复消耗 token。

**Blocked by:** 无（本票承接工单 37 的验收缺口；工单 37 保持 `ready-for-human`，由用户最终验收）

**Status:** ready-for-human

所属规范：`spec-02-scope-closure-knowledge.md`；决策见 `docs/adr/0001-*`、`docs/adr/0004-*`、`docs/adr/0012-*`；背景见工单 37 的最终验证评论（2026-12-16 20:55）。

## 怎么做这张票

- 一轮一处，先补能失败的外部可观察测试，再改实现；不改写已有评分证据，不为了让评分通过放宽判定。
- 真实模型成本控制：默认用零 token 自动化测试和定向故障验证；全量 11×3 只在所有修改冻结后作为最终验收跑一次，不在中间轮次反复运行。
- 只有修改 prompt、工具描述或 skill 时才跑真实模型，且只跑受影响的那条故障 1 次；效果不涨就撤，撤了也记。
- 如果把最终验收标准降为“11×1 粗筛 + 失败项/四条难故障补到 3 次”，必须由用户明确确认；默认仍保留工单 37 的 11×3 门禁。
- 运维机写操作、业务集群重部署、故障注入和数据库清理须授权；不改工单 36；不伪造第二集群；工单 37 状态保持 `ready-for-human`，不代用户验收。
- 仓库公开，评论、日志和代码里不放内网地址、凭据或令牌。

## 通过点

### 阶段 0 · 红名单闭环（零 token）

- [x] 无命名空间故障详情：`web/src/features/incidents/IncidentDetailPage.tsx` 向日志/指标面板传入 `incident.namespace`；缺失时不发送 `/api/v1/incidents/<id>/logs`、`/metrics`，显示明确的不可用说明，不再进入 `error-state`
- [x] 后端保留缺 namespace 返回 `invalid_query` 的 API 契约，不为页面兼容而放宽参数校验
- [x] 冒烟断言无命名空间 PVC 与集群级 CrashLoop 详情页零 4xx、零 console error、零 `error-state`；第二集群/双集群断言继续如实记为环境阻塞，不伪造
- [x] 聊天抽屉只展示、选择 `mode=chat` 的会话，不再自动复用 diagnose 会话发送 `mode=chat`
- [x] `internal/api/agent.go` 的 `startAgentRun` 在更新会话作用域和创建运行前校验 conversation mode；不匹配返回明确的 409/400（如 `conversation_mode_mismatch`），不落成误导性的 404
- [x] HTTP API 与真实栈冒烟覆盖：diagnose 会话发 chat 返回明确错误且无副作用；新建 chat 会话和复用 chat 会话均返回 202，聊天抽屉能看到工具调用

### 阶段 1 · 工具返回保真（零 token）

- [x] `compactDiagnosisListResult` 使用 `name -> id -> title -> object` 回退，超限 `list_incidents` 的裁剪汇总保留故障 ID/标题，不再产生空的 `names`
- [x] `internal/kube/resources.go` 的列表查询按 Kubernetes `Continue` 分页取完，`Total` 返回真实总数，不静默截断第 200 条之后的资源
- [x] 通过 MCP 工具调用面补测试：超限故障列表摘要包含 ID/标题；fake cluster 中超过 200 个资源的 `k8s_list` 返回真实 `total` 和完整汇总
- [x] 明确 `get_knowledge_entry` 已由阶段 5/ADR-0012 的 `search_knowledge` 取代；确认 `search_knowledge` 每段结果带 `entry_id`，并在工单 37 说明阶段 3 该项的替代关系

### 阶段 2 · 故障注入稳定性（定向真实运行）

- [x] `api-errors`：没有现成 MySQL PROCESSLIST 会话时不再直接失败；改端口后驱动 order-system 请求并等待连接/错误产生，存在会话则终止，最后验证故障信号确实出现；失败路径自动恢复 MySQL Service 端口
- [x] `pvc-nearly-full`：先抓取失败现场（Pod 状态与事件、是否 OOMKilled、PVC 实际用量、Prometheus 指标、巡检触发时序），再修内存上限或注入/等待条件；不改评分脚本的判定逻辑
- [x] 仅对 `api-errors`、`pvc-nearly-full` 做定向 3 次运行；未连续通过前不跑 11×3
- [x] 故障库 shell 测试覆盖：无会话、会话延迟出现、终止会话失败、注入后确认信号、恢复路径

### 阶段 3 · CI 与镜像一致性

- [x] 查清 CI run `49772780471` 中 `release` 任务 `actions/download-artifact` 失败原因并修复（若确认为瞬时故障则正常重跑并留证）；CI 整体全绿，不跳过 release
- [x] 获授权后把业务集群 `order-web-api`、`order-worker`、`order-loadgen` 更新到与运维栈相同的提交 SHA；核对 `platform`、`mcp-server`、`agent`、`web`、`order-system` 五个镜像与 `/healthz`
- [x] 记录部署授权、提交 SHA 和镜像核对结果；未获授权时明确记为未完成

### 阶段 4 · 测试缝与代码整洁

- [ ] 按 `docs/DESIGN.md` §15，把直接调用内部实现的测试迁到 HTTP API、MCP 或真实栈；只保留收敛、规则匹配、护栏谓词等允许的纯逻辑表驱动单测（未满足：`internal/inspection/scheduler_test.go` 与 `scheduler_real_test.go` 仍直接调用包内 `RunOnce` 并使用包内 fake，见最终评论）
- [x] 低风险合并 `agentIncidentChanges` / `incidentChangesForTool`、裁剪预算循环和故障库端口等待等重复逻辑，避免两处行为漂移
- [x] 全套 Go、Agent、Web、OpenAPI 一致性测试与故障库脚本测试通过

### 阶段 5 · 最终验收（费用门禁）

- [x] 所有修改冻结后先跑零 token 测试和红名单冒烟，确认没有平台层回归
- [x] 仅在用户确认后跑一次全量 11×3；记录首位命中、调用数、耗时、失败调用、裁剪、中止、契约失败，以及模型返回 usage 时的 token 用量
- [x] `pvc-nearly-full` 与 `api-errors` 连续通过且无未解释超时；按工单 37 的门禁判定是否过线，不能过线则如实记录
- [x] 评分完成后按需备份 `signals`、清理 active 残留并验证 `active_total=0`、无 fault 资源和异常 Pod
- [x] 更新工单 37 评论与证据，工单 37 保持 `ready-for-human`，等待用户亲手验收

## 过线标准

- 红名单两项真实缺陷（无命名空间详情页 400、聊天抽屉 404）通过 HTTP/冒烟验证；第二集群仍按环境阻塞单独记录，不伪造。
- MCP 测试证明超限列表不丢 ID/名称、`k8s_list` 不静默截断超过 200 条的资源。
- `api-errors`、`pvc-nearly-full` 定向 3 次连续通过；故障库测试覆盖新增分支。
- CI 整体全绿；获授权后五个业务镜像统一到同一提交 SHA，`/healthz` 一致。
- 新增测试符合 `docs/DESIGN.md` §15 的外部协议面要求。
- 真实 LLM 成本门禁得到执行：迭代阶段不跑全量 11×3，只在冻结后跑一次并记录结果；工单 37 最终结论由用户确认。

## 测试标准

- 默认零 token：HTTP API、MCP、真实栈/假 LLM、fake Kubernetes/Prometheus/Loki 和故障库 shell 测试。
- 真实 LLM 评分只作定向效果验证和最终证据，不作为每次改动的回归测试。
- 结果与轨迹脱敏：不含内网地址、凭据、令牌。

## 待确认的默认决定

1. 工单 37 的 11×3 最终门禁保留，但只在所有修改冻结后跑一次；若改为“11×1 + 失败项/难故障补 3 次”，需用户另行确认。
2. `get_knowledge_entry` 由 `search_knowledge` 取代，不恢复旧工具。
3. 第二集群与双集群冒烟不在本票范围，等用户决定。
4. 业务集群重部署和故障注入需单独授权。
5. 本票不改写工单 36，不把工单 37 标为 `done`。

## 范围外

- 新功能、前端重构、第二集群、评分脚本判定逻辑改动、写操作工具改动、用户亲手验收。

## Comments

- 2026-12-16 21:15 +08:00: claimed by codex at 2026-12-16 21:15 +08:00.
- 2026-12-16 22:10 +08:00: 阶段 0–2、阶段 4 的代码与零 token 验证完成；阶段 2 的真实定向运行、阶段 3 的 CI 复跑与重部署、阶段 5 的最终验收均未执行，仍等待授权。
  - 阶段 0：无命名空间详情页禁用日志/指标查询并显示不可用说明，后端仍以 `400 invalid_query` 拒绝缺 namespace；聊天抽屉只列出和复用 `mode=chat` 会话；复用会话模式不匹配时在更新作用域、创建运行前返回 `409 conversation_mode_mismatch`，HTTP 测试验证无会话/消息/运行副作用。真实栈 E2E 断言已补，待授权运行。
  - 阶段 1：MCP 超限故障摘要按 `name -> id -> title -> object` 保留 ID/标题；`k8s_list` 按 `Continue` 取完 200 条之后的分页；`search_knowledge` 测试确认返回 `entry_id` 且显示文本带条目 ID 前缀。`get_knowledge_entry` 不恢复，已在工单 37 记录 ADR-0012 的替代关系。
  - 阶段 2：`api-errors` 改为驱动订单请求、容忍无会话与延迟会话、终止匹配会话并等待 `OrderDatabaseErrorRateHigh`；每次等待批量驱动 5 个请求，避免 5 分钟窗口内的速率阈值迟迟不满足；失败路径由 trap 恢复 MySQL Service 端口。`pvc-nearly-full` 由故障自有导出器和 PodMonitor 暴露 256Mi 容量与 235Mi 用量的指标，注入等待 Prometheus 指标达到 90%，恢复同时删除 PodMonitor；README 已同步。
  - 历史只读故障现场证据（非本轮新注入）：local-path 报告的是节点根文件系统而不是单 PVC 用量；`k8s-worker2` 上故障 PVC 与 monitoring PVC 均约 20.95 GB 容量、约 72% 用量，写入 235 MiB 几乎不改变比例；历史故障运行无重启、无 `OOMKilled`，内存低于 128Mi 上限。旧的 256Mi PVC/235Mi 写入无法把巡检最高项稳定推过 90%，因此改用按 PVC 声明容量导出的故障指标。`api-errors` 原失败为 `no order-system MySQL sessions found to kill`；本轮未做真实注入。
  - 阶段 3：CI run `49772780471` 的测试与 5 个镜像任务均绿，仅 `release` 的 `actions/download-artifact` 反复重试临时 Buildx `.dockerbuild` 产物后失败；工作流已改为只下载 `*-${{ github.sha }}` 产物，尚未触发新 CI 验证。业务集群三个 `order-system` 工作负载仍为 `:dev`，未授权重部署。
  - 阶段 4：新增 `internal/incidentcontext/changes.go` 合并 HTTP/MCP 故障变更查询；合并诊断裁剪预算和 MySQL 端口等待；`shaping_test.go`、`agent_supply_test.go`、事件行与分页测试改由 MCP/HTTP 外部协议面驱动。评审修正了 chaos README 漂移与批量请求计数器覆盖外层循环变量的问题。
  - 零 token 验证：`make test` 通过（Go 全套、故障库 shell 测试、order-system、Agent typecheck/contracts/runtime、Web 12 个文件 29 个测试）；`node scripts/openapi-generate.mjs --check` 通过（61 个操作）；`make lint`、`make validate-env`、`git diff --check` 通过。环境校验 22 个资源中 20 valid、0 invalid、2 skipped，promtool 检查 3 条规则。未运行真实 LLM。
  - 仍需授权/执行：红名单真实栈冒烟；`api-errors`、`pvc-nearly-full` 定向各 3 次真实运行；新 CI 运行；`order-web-api`/`order-worker`/`order-loadgen` 到统一 SHA 的重部署与五镜像 `/healthz` 核对；冻结后一次全量 11×3、评分后清理与工单 37 最终证据更新。工单 37 保持 `ready-for-human`，工单 36 未改。
- 2026-12-17 13:05 +08:00: 工单 38 执行完成，状态改为 `ready-for-human`；工单 37 保持 `ready-for-human`，本轮不代用户验收。
  - 阶段 0：真实栈冒烟中聊天抽屉、positioned workload、无命名空间 PVC 与集群级 CrashLoop 详情页通过；diagnose 会话发 chat 返回 `409 conversation_mode_mismatch` 且无副作用，新建/复用 chat 会话返回 202 并展示工具调用；无命名空间详情页零 4xx、零 `error-state`。`.scratch/runtime/t38-e2e-smoke.log` 为 4 通过、2 失败，2 项失败均仅为环境只有 1 个真实集群（双集群页与第二集群故障断言），如实保留为环境阻塞。
  - 阶段 1：MCP 超限故障摘要保留 ID/标题；`k8s_list` 按 Kubernetes `Continue` 分页取全并返回真实 `total`；`search_knowledge` 返回 `entry_id` 且显示带条目 ID；ADR-0012 的替代关系已记录，`get_knowledge_entry` 不恢复。
  - 阶段 2：`api-errors` 定向 3 次 3/3 完成、0 中止，Top-3 3/3、Top-1 2/3，调用 20/17/16（均值 18），证据 `.scratch/runtime/t38-api-errors-3x.json`；`pvc-nearly-full` 3/3 完成、0 中止，Top-1 3/3，调用 13/6/9，证据 `.scratch/runtime/t38-pvc-nearly-full-3x.json`。修复了 `pvc` 故障导出器响应缺少 `Content-Type` 导致 Prometheus 抓取失败的问题。
  - 阶段 3：CI run `49772780471` 的 `release` 失败已定位为 `actions/download-artifact` 重试临时 Buildx `.dockerbuild` 产物；工作流限定只下载 `*-${{ github.sha }}` 产物后，后续 run `49969387742`、`49971812230` 全绿（含 release），此前 `49824186883`、`49834632515` 也全绿。经用户授权，运维栈与业务 Helm release 11 统一到 `fda83a9882c1f6e9035ea06cbb89ed7350c048f5`：`platform`、`mcp-server`、`agent`、`web` 与 `order-web-api`、`order-worker`、`order-loadgen` 五个 SHA 一致，`/healthz` 返回 `fda83a9`，认证冒烟通过；`f1caa0e` 仅测试改动，未重部署。
  - 阶段 4：低风险合并与全套零 token 测试已完成；但外部测试缝仍未完全达标：`internal/inspection/scheduler_test.go` 与 `scheduler_real_test.go` 仍直接调用包内 `RunOnce` 并使用包内 fake，不符合 `docs/DESIGN.md` §15，因此该复选框改回未勾选。审查保留项（最终冻结后未再改动）：聊天抽屉只取默认 30 条会话，较早的 `mode=chat` 会话可能不可见；`pvc-nearly-full` 使用故障自有导出器合成近满指标，未改变真实 local-path 约 20 GiB 磁盘用量；`kill_order_system_mysql_sessions` 第五次轮询边界存在终止后未再核对的窗口。
  - 阶段 5：冻结后零 token 门禁通过：`make test`、`make lint`、`node scripts/openapi-generate.mjs --check`（61 个操作）、`make validate-env`（20 valid、0 invalid、2 skipped、3 条规则）、`git diff --check`；红名单冒烟见阶段 0。按确认只跑一次全量 11×3，证据 `.scratch/runtime/t38-final-all.json`、`.scratch/runtime/t38-final-all.log`、`.scratch/runtime/t38-final-stats.tsv`：33/33 完成，0 失败，0 中止，0 `diagnosis_contract_invalid`；Agent Top-1 7/11（门禁要求 ≥8/11，不通过），Top-3 9/11，单次口径 29/33；平均调用 10.73（≤12），平均 Agent 耗时 13.13s；首步 `get_incident` 0 次（`k8s_get` 28、`middleware_status` 5）；`tool.finished` 396 次，失败 7 次（1.77%，≤2%），裁剪 0，`Operation aborted` 0；失败为 3 次 `k8s_list` 非法 namespace 参数与 4 次 `submit_diagnosis` 参数/schema 错误。逐故障平均调用：bad-env 8.33、bad-configmap 11.67、bad-image 10.00、hpa-downscale 10.67、mysql-slow 11.00、kafka-lag 13.33、api-errors 15.00、oom-killed 10.00、node-disk-pressure 11.67、pvc-nearly-full 11.33、crashloop-no-alert 5.00；`api-errors` 超过难故障 ≤14 门禁。最终判定：未通过工单 37 的 11×3 门禁（Top-1 7/11、`api-errors` 平均 15.00），未放宽门禁。运行载荷无 token `usage` 字段，未估算 token。
  - 清理与健康：先备份 `signals` 到 `/home/admin1/backups/signals-20261217T050310Z.dump`（SHA-256 `920a8b814d663fe8b239d289d5b18aaee2d2f02b430c3fac98d774d45074b6a6`），关闭 1 条巡检产生的未关闭故障并清理 2 条 active 信号；复查 `active_total=0`、`open_incidents=0`、`running_runs=0`、`active_with_newer_resolved=0`，5 个目标 `connected`，3 个节点 Ready，无 `fault-*` 资源、无异常 Pod、无临时 port-forward；运维机磁盘约 91% 使用（1.8 GiB 可用）。运行证据均留在忽略的 `.scratch/runtime/t38-*`，未入库；工单 36 未改。
