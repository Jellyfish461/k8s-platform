# 33: 变更、依赖与评测

**What to build:** 故障页的时间线上能看到“故障前改了什么”：谁在什么时候改了哪个工作负载的配置、触发了滚动、调了 HPA、动了节点；Agent 诊断时自带这段变更上下文，规则能把“故障前几分钟有变更”列为根因候选。工作负载到中间件的依赖在集群档案里声明一次，上游不健康时下游的症状信号被压住并挂到同一个故障，一条“MySQL 慢、Kafka 积压、api 报错”的链只开一个故障并指向上游。集群自身的健康问题（节点不可用、Pod 起不来、PVC 快满、证书快过期）由巡检发现，不靠 LLM 就成为故障。最后有一把尺子：一个可重复注入的故障库和一份评分报告，回答“规则和 Agent 把真根因排到了第几、花了多久、调了几次工具”。

**Blocked by:** 32, 30

**Status:** ready-for-agent

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- 纪律同工单 29：按阶段、单独提交、证据入评论、只认外部证据、过不去就停。
- 变更事件不是信号：不进去重、抑制、成组，只作为故障上下文与时间线的一类条目；保留期与信号一致。
- 故障库注入优先走工单 30 的发布通道（变更类故障）；非变更类直接用清单。
- 评测对着运维栈跑，不进 CI；结果含分数不含内网地址。注入对业务集群的影响限于 `business` 与 `middleware` 命名空间。

## 通过点

### 阶段 1 · 变更事件流

- [x] 平台记录工作负载、配置、HPA、节点的变更事件（对象、类型、时间、变更概要、可得知的发起者），以及一组相关的 Normal 事件作为线索；只记摘要，不存全量对象
- [x] 变更事件出现在故障时间线（故障前一段时间窗口内）与一键诊断的上下文里；严格套件断言 LLM 假服务收到的提示含变更条目
- [x] 规则匹配支持“故障前 N 分钟内存在相关变更”条件；内置规则至少一条使用它
- [x] 新增只读工具按目标与时间窗列出变更；HTTP 接口可查询
- [x] 变更事件落一条 ADR；术语“变更事件”入 GLOSSARY

### 阶段 2 · 依赖声明

- [x] 集群档案可声明工作负载到中间件 / 工作负载的依赖；未声明时行为与现在一致
- [x] 上游中间件目标不健康时，下游工作负载的相关信号被抑制（沿用拓扑抑制机制，标明抑制原因）或挂到上游的活跃故障；真实 PG 上有断言
- [x] 依赖进入作用域上下文

### 阶段 3 · 集群健康巡检

- [ ] cluster 目标进入巡检：节点 NotReady 数、Pending 与 CrashLoopBackOff 工作负载 Top N、PVC 用量、证书 / 令牌有效期；越阈值合成为巡检发现进入既有管道
- [ ] 巡检结果并入态势卡（与工单 32 阶段 2 衔接）
- [ ] 演示：制造一个未配告警的 CrashLoop，平台在下一轮巡检后开出故障

### 阶段 4 · 故障库

- [x] 故障库包含：坏环境变量、坏 ConfigMap、镜像标签写错、HPA 下调、跨中间件链（MySQL 慢查询、Kafka 积压、api 报错），以及既有的 OOMKilled、镜像拉取失败、节点磁盘压力；每条有注入方式、标准根因、恢复方式
- [x] 注入与恢复各是一条命令，可重复，失败时自动清理

### 阶段 5 · 评分

- [ ] 评分脚本：逐条注入、等待故障与诊断、与标准根因比对，报告规则诊断与 Agent 诊断的首位命中、前三命中、耗时、工具调用数
- [ ] 用评分报告给现状打一次基线分，数字写进评论

## 测试标准

- 变更事件、依赖抑制、巡检发现的缝上测试照旧（HTTP、MCP、真实 PG）。
- 评测脚本是现场尺子，不是 CI 测试；它的报告是证据，评分逻辑本身有表驱动单测。
- 跨中间件链的“只开一个故障”以 HTTP 缝读回的故障与信号归属为准。

## 待确认的默认决定

1. 变更事件的保留期：与信号一致（30 天）。
2. 变更窗口默认值：故障前 60 分钟。
3. 依赖首版只做抑制与挂接，不改成组键公式。
4. 故障库注入不碰 `monitoring` 与 `kube-system`。

## 范围外

- GitOps 集成与漂移检测。
- 服务图谱可视化。
- 基于调用链的自动依赖发现。

## Comments

- 2026-12-14 10:33 +08:00: 由 2026-12 的多轮讨论与代码走查综合而成，所属规范 `spec-02-scope-closure-knowledge.md`；用户已确认拆分粒度、阻塞边与规范文件名。
- 2026-12-14 16:35 +08:00: claimed by codex at 2026-12-14 16:35 +08:00，按阶段实现工单 33。
- 2026-12-14 16:35 +08:00: 阶段 1 完成。`migrations/00031_change_events.sql` 新增 `change_events`（30 天清理、只存摘要）；`internal/kube/changes.go` 用 informer 监听 Deployment/StatefulSet/ConfigMap/HPA/Node，记录 `business`/`middleware` 的变更与 Normal 线索事件；`internal/store/changes*.go` 提供写入、按目标/类型/命名空间/工作负载/时间窗查询；`GetIncident` 加载故障前 60 分钟相关变更并合成 `change` 时间线条目。相关变更按 namespace+workload 精确匹配，节点故障只匹配本节点变更，无位置的 cluster 故障不挂载全量变更；真实 PG 断言覆盖同命名空间其他工作负载排除、节点过滤与 cluster 为空。
- 2026-12-14 16:35 +08:00: 规则新增 `change_within_minutes` 与 `change_kind`，只读 `change_events` 而不伪装成信号；内置规则 `recent-change-before-failure`（60 分钟，workload/config/hpa/node，confidence 0.55）。HTTP `GET /api/v1/changes` 与 MCP 只读工具 `list_changes` 均支持目标与时间窗；OpenAPI 已同步 61 个操作，并补充 `IncidentTimelineEntry.type=change` 与 `RootCauseEvidence.kind=change`。
- 2026-12-14 16:35 +08:00: 证据：`go test ./internal/rules ./internal/store ./internal/kube ./internal/api ./internal/mcp -count=1` 通过；`TestChangeEventsFilterAndIncidentWindow`、`TestListChanges`、`TestMCPListChanges` 覆盖真实 PG/HTTP/MCP；严格套件 `TestStrictPlatformMCPAgentSuite` 断言 LLM 假服务收到 `strict-change-image checkout-api v1 -> v2`，通过；`node scripts/openapi-generate.mjs --check` 通过（61 operations）。ADR-0010、GLOSSARY 与 DESIGN 模型表已更新。
- 2026-12-14 16:50 +08:00: 阶段 2 完成。集群档案新增 `dependency_edges`（`namespace`、`workload`、`upstream_kind=middleware|workload`、`upstream`、`upstream_namespace`、`reason`），首版只驱动抑制、不改成组键；服务端归一化并校验最多 50 条、字段 200 字、kind 白名单，workload 上游自动补同命名空间。目标页新增依赖声明文本域，格式 `business/checkout-api -> middleware:order-mysql | 原因`；Agent 作用域上下文输出 `依赖声明：...`。
- 2026-12-14 16:50 +08:00: 抑制服务读取声明：上游中间件目标状态为 `degraded/unreachable/down/critical/failing/error` 时抑制下游工作负载当前活跃信号；上游工作负载同集群存在 open/diagnosed 故障时同样抑制。抑制记录标记 `ExternalUpstream`，允许上游不在本故障信号集合内，并把原因写成“上游中间件/工作负载 … 抑制下游”。未声明依赖时行为与之前一致。
- 2026-12-14 16:50 +08:00: 证据：`TestApplySuppressesDownstreamWhenMiddlewareUnhealthy` 覆盖中间件上游抑制与原因，`TestDependencySuppressionPersistsOnPostgres` 在真实 PG 上断言抑制落库及 `ExternalUpstream`；`TestNormalizeAndValidateDependencyEdges` 覆盖依赖归一化/校验。严格套件 `TestStrictPlatformMCPAgentSuite` 的集群档案含 `business/checkout-api -> middleware:strict-dependency-edge-order-mysql`，断言 LLM 假服务收到 `strict-dependency-edge-order-mysql`，通过。
- 2026-12-14 17:05 +08:00: 阶段 4 完成。`env/business/chaos/` 增加 `fault-bad-env.yaml`、`fault-bad-configmap.yaml`、`fault-bad-image.yaml`、`fault-hpa.yaml`、`fault-oom.yaml`、`fault-node-disk-pressure-event.yaml`；`scripts/fault-library.sh` 提供 `list`、`catalog`、`inject <fault>`、`recover <fault>`、`status <fault>`。九条场景：`bad-env`、`bad-configmap`、`bad-image`、`hpa-downscale`、`mysql-slow`、`kafka-lag`、`api-errors`、`oom-killed`、`node-disk-pressure`，每条包含注入命令、标准根因与恢复命令；注入前先清理旧资源，失败时 `trap` 自动调用恢复。
- 2026-12-14 17:05 +08:00: 现场验证（`KUBE_CONTEXT=k8s-business`）：`bad-env`/`bad-configmap` 新 Pod 进入 `BackOff`；`bad-image` 进入 `ImagePullBackOff` 并产生 `ErrImagePull` 事件；`oom-killed` 容器 `lastState.terminated.reason=OOMKilled`、exit 137；`hpa-downscale` 从 2 副本缩到 1 并产生 `FaultHPAReplicasLow` 告警规则；`mysql-slow` 创建 12 张临时表执行 `SELECT SLEEP(1.2)` 后恢复清理；`kafka-lag` 将 `order-worker` 缩到 0 再恢复到 1；`api-errors` 把 `mysql` Service 的 `targetPort` 改为 3307 再恢复为 `mysql`；`node-disk-pressure` 写入 `NodeHasDiskPressure` Warning 事件后删除。全部注入/恢复命令可重复执行，验证后 `business`/`middleware` 无残留故障资源。
- 2026-12-14 17:05 +08:00: 安全说明：节点磁盘压力不向共享 VM 根盘写入大文件，只注入与真实 kubelet 相同结构的 `NodeHasDiskPressure` Warning 事件；故障库不触碰 `monitoring` 与 `kube-system`。现场验证时发现 `k8s-worker1` 既有 DiskPressure（根盘 83% 使用、大量历史 Evicted Pod），已清理 apt/日志缓存与失败/已完成 Pod 并重启 k3s-agent 恢复节点健康；随后 `mysql-0`、订单系统恢复 Running。
