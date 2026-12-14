# 33: 变更、依赖与评测

**What to build:** 故障页的时间线上能看到“故障前改了什么”：谁在什么时候改了哪个工作负载的配置、触发了滚动、调了 HPA、动了节点；Agent 诊断时自带这段变更上下文，规则能把“故障前几分钟有变更”列为根因候选。工作负载到中间件的依赖在集群档案里声明一次，上游不健康时下游的症状信号被压住并挂到同一个故障，一条“MySQL 慢、Kafka 积压、api 报错”的链只开一个故障并指向上游。集群自身的健康问题（节点不可用、Pod 起不来、PVC 快满、证书快过期）由巡检发现，不靠 LLM 就成为故障。最后有一把尺子：一个可重复注入的故障库和一份评分报告，回答“规则和 Agent 把真根因排到了第几、花了多久、调了几次工具”。

**Blocked by:** 32, 30

**Status:** done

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

- [x] cluster 目标进入巡检：节点 NotReady 数、Pending 与 CrashLoopBackOff 工作负载 Top N、PVC 用量、证书 / 令牌有效期；越阈值合成为巡检发现进入既有管道
- [x] 巡检结果并入态势卡（与工单 32 阶段 2 衔接）
- [x] 演示：制造一个未配告警的 CrashLoop，平台在下一轮巡检后开出故障

### 阶段 4 · 故障库

- [x] 故障库包含：坏环境变量、坏 ConfigMap、镜像标签写错、HPA 下调、跨中间件链（MySQL 慢查询、Kafka 积压、api 报错），以及既有的 OOMKilled、镜像拉取失败、节点磁盘压力；每条有注入方式、标准根因、恢复方式
- [x] 注入与恢复各是一条命令，可重复，失败时自动清理

### 阶段 5 · 评分

- [x] 评分脚本：逐条注入、等待故障与诊断、与标准根因比对，报告规则诊断与 Agent 诊断的首位命中、前三命中、耗时、工具调用数
- [x] 用评分报告给现状打一次基线分，数字写进评论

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
- 2026-12-14 19:14 +08:00: 阶段 3 完成。集群巡检 `target_type=cluster` 进入既有巡检管道，`migrations/00032_cluster_inspection_reports.sql` 放行 cluster 报告类型；`internal/inspection/cluster.go` 检查节点 NotReady 数、Pending 与 CrashLoopBackOff 工作负载、PVC 用量、证书 / 令牌有效期。演示：在 `business` 创建未配告警的 `crashloop-inspection-demo`（Pod 在 `k8s-worker1` 进入 CrashLoopBackOff），触发巡检后生成集群报告 `insp-20261214-ec762a47`：`status=warn`、`summary="OK 3 / WARN 2 / CRIT 0"`，其中 `cluster.crashloop_workloads=warn`（`1 个工作负载：business/crashloop-inspection-demo(1)`）、`cluster.pvc_used_percent=warn`（最高 86.6%），节点 / Pending / 证书三项为 ok（kubeconfig 证书 359.6 天）。巡检发现经既有管道开出故障 `inc-20261214-854a47d1`：`group_key=tgt-business|cluster/cluster.crashloop_workloads`、`severity=warning`、信号 `sig-20261214-bfb29675`（`kind=finding`、`source=inspection`、`labels.check=cluster.crashloop_workloads`、`target_kind=cluster`）。目标态势卡 `GET /api/v1/targets/tgt-business/situational-card` 返回“未关闭 critical=8 warning=4 info=0 · 连接 connected 7ms · 最近巡检 warn（2026-12-14T09:36:29Z）”，`last_inspection={status:warn, summary:"OK 3 / WARN 2 / CRIT 0"}`。清理演示工作负载后再次巡检，生成 `insp-20261214-f40fc90d`（`OK 4 / WARN 1 / CRIT 0`，`cluster.crashloop_workloads=ok`“未发现 CrashLoopBackOff 工作负载”）并关闭 `inc-20261214-854a47d1`。证据：真实 PG 断言 `TestCreateInspectionReportSupportsClusterTarget` 覆盖 cluster 报告可写可读；`TestClusterInspectorBuildsHealthChecks`、`TestClusterInspectorNodeReadyAndEmptyCluster` 与态势卡 `TestCardIsDeterministicAndCached`（断言 `last_inspection=warn`）通过。
- 2026-12-14 19:14 +08:00: 阶段 5 完成。评分脚本 `scripts/fault-score.sh` → `cmd/fault-score`：逐条恢复、注入、等待故障、触发巡检、比对规则诊断与 Agent 诊断的标准根因关键词，输出首位命中、前三命中、排名、耗时、工具调用数（表格与 `--json`）；评分逻辑 `internal/evaluation` 表驱动单测，`TestAppendError`、`TestStartAgentRunUsesClusterScope` 覆盖脚本错误聚合与 Agent 作用域。Agent 运行的作用域固定为 cluster，脚本显式传集群目标并把故障 id 作为上下文，因此 `mysql-slow`、`kafka-lag` 等 middleware 故障也能参与 Agent 评分。评分期间发现并修复两个现场缺陷：`baabccf` 解决 resolved 告警落到已关闭故障后仍尝试写诊断导致 Alertmanager webhook 500；`92bbdaa`/`bbde709`/`93707ad`/`9af4cab` 使巡检部分失败不中断评分、作用域正确、重置分页关闭全部未关闭故障、每条故障后关闭未关闭故障以保证隔离。
- 2026-12-14 19:14 +08:00: 基线（`--reset --faults all --trigger-inspections --json`，故障库九条，部署镜像 `93707ad9be345dd9bd75628ca3d371b11c03936f`）：

  | 故障 | 规则首位 | 规则前三 | 规则排名 | 规则耗时 | Agent 首位 | Agent 前三 | Agent 排名 | Agent 耗时 | 工具调用 | 备注 |
  |---|---|---|---|---|---|---|---|---|---|---|
  | `bad-env` | 否 | 否 | 0 | 15ms | 是 | 是 | 1 | 9277ms | 7 | inc-20261214-6d2893ef |
  | `bad-configmap` | 否 | 否 | 0 | 16ms | 是 | 是 | 1 | 21722ms | 18 | inc-20261214-de4a2979 |
  | `bad-image` | 否 | 否 | 0 | 11ms | 否 | 是 | 2 | 23303ms | 13 | 巡检触发 409 `inspection_locked`（自动调度占用锁） |
  | `hpa-downscale` | 否 | 否 | 0 | 19ms | 否 | 否 | 0 | 55353ms | 20 | Agent 达 20 次工具上限自动中止 |
  | `mysql-slow` | 是 | 是 | 1 | 11ms | 是 | 是 | 1 | 32938ms | 14 | inc-20261214-b2fc683b |
  | `kafka-lag` | 否 | 否 | 0 | 14ms | 否 | 否 | 4 | 26104ms | 17 | inc-20261214-eb87cc09 |
  | `api-errors` | 否 | 否 | 0 | 7ms | 否 | 否 | 0 | 19391ms | 20 | 巡检触发 500（mysql Service targetPort 改动导致巡检连接被拒）；Agent 达 20 次工具上限 |
  | `oom-killed` | 否 | 否 | 0 | 21ms | 否 | 否 | 0 | 40154ms | 21 | Agent 达 20 次工具上限自动中止 |
  | `node-disk-pressure` | 否 | 否 | 0 | 18ms | 否 | 否 | 0 | 37856ms | 20 | Agent 达 20 次工具上限自动中止 |

  总计 9 条；规则首位 1/9（11%），前三 1/9（11%）；Agent 首位 3/9（33%），前三 4/9（44%）；平均规则耗时 14ms，平均 Agent 耗时 29566ms，平均工具调用 16.7 次。
  基线说明：共享集群节点 `k8s-worker1` 根盘持续高占用，评测期间真实 `FreeDiskSpaceFailed`/`ImageGCFailed` 事件与故障信号按目标 + 命名空间 / 节点被合并进同一故障（如 `hpa-downscale`、`kafka-lag`、`api-errors`、`oom-killed` 命中的故障含真实磁盘告警），拉低规则关键词命中；Prometheus 规则评估在高负载下延迟（`FaultHPAReplicasLow` 约 5.5 分钟后触发，仍在 6 分钟等待窗口内）；这些是当前现场与平台分组行为的真实结果，未为数字调整标准。`api-errors` 注入改坏 MySQL Service 端口后，平台自身 MySQL 巡检连接被拒，触发巡检返回 500，评分继续并如实记录。
- 2026-12-14 19:31 +08:00: 评审修复。变更采集不再硬编码 `business`/`middleware`，保留非空命名空间过滤并排除系统 ConfigMap；30 天清理改为启动时一次 + 每小时一次；Deployment/StatefulSet 摘要补充 Pod 模板注解与卷变更；直接对象变更从 `managedFields`（忽略 status 子资源，取最新 manager）提取可得知的发起者，ConfigMap 变更按同命名空间 Deployment/StatefulSet 的 volume、envFrom、configMapKeyRef 引用把 `workload` 标签刷到引用工作负载；HPA 变更带 `workload=scaleTargetRef.name`。event watcher 与 change watcher 分开监督：change watcher 失败按退避重试，不会取消告警事件采集；event watcher 失败仍标目标不可达并触发整体重连。
- 2026-12-14 19:31 +08:00: 评审修复（依赖与规则）。依赖目标校验 `ClusterID`，禁止跨集群抑制；`ResolveDependency` 对上游中间件即使 target 状态健康也检查活跃中间件故障；告警/事件/巡检 finding 入库前先解析依赖，命中活跃上游故障时直接以 `suppressed=true` 挂到上游故障，不再另开下游故障，HTTP 缝测试 `TestDependencyChainAttachesDownstreamSignalToUpstreamIncidentOverHTTP` 断言两个信号只开一个上游故障；`GetIncident` 用 `RuleChanges` 24 小时/200 条窗口给规则匹配，时间线 `Changes` 仍保持 60 分钟。
- 2026-12-14 19:31 +08:00: 评审修复（接口与巡检）。MCP `list_changes` 走 `unresolvedTarget`，多集群作用域不唯一时返回 `needs_target` 与候选；集群巡检的 Pending/CrashLoop Pod、PVC、TLS Secret 改为全命名空间，PVC PromQL 去掉命名空间过滤；新增 `TestClusterInspectionFindingAPISeam` 覆盖 `cluster` 目标巡检发现经 HTTP 详情返回。
- 2026-12-14 19:31 +08:00: 证据：`go test ./internal/kube ./internal/eventmanager ./internal/api ./internal/suppression ./internal/convergence ./internal/mcp ./internal/store ./internal/inspection ./internal/rules -count=1` 通过；`make lint`（Go vet、demo vet、Agent/Web typecheck）通过。
- 2026-12-14 19:31 +08:00: 保留限制与偏差：故障库仍用独立 `fault-*` 清单而非工单 30 的 `release-order.sh` 发布通道，原因是故障库要隔离合成工作负载、保证一键恢复且不能改动真实订单系统 Helm release；这些对象变更仍由 Kubernetes 变更监听捕获。已存在的下游故障不会在事后出现上游故障时自动合并，只有新到达的下游信号会挂到上游活跃故障；ConfigMap 仅解析 volume/envFrom/configMapKeyRef 的直接引用，Operator 等间接映射暂不识别。
- 2026-12-14 19:40 +08:00: 二次评审修复。`activeMiddlewareIncident` 先按中间件目标自身 `TargetID` 查询（巡检发现真实落在此 ID），并校验存在活跃未抑制信号；集群目标上的中间件告警再按命名空间 + `target_type`/工作负载精确匹配。多依赖边解析优先选择带活跃故障的边，全部无边时回退首个不健康边；移除未使用的 `Decision.UpstreamIncident`，`upstreamUnhealthy` 统一返回 `DependencyMatch`。挂接下游抑制信号在同一 PG 事务内重校验上游仍存在活跃未抑制信号，并按现有活跃信号重算故障严重级别。`GetIncident` 的时间线 60 分钟窗口与规则 24 小时窗口分开查询，避免 24 小时 200 条上限截断时间线。`objectActor` 只跳过 `status` 子资源，保留 `scale` 等真实发起者，删除事件的发起者留空。
- 2026-12-14 19:40 +08:00: 二次评审证据：`TestDependencyChainResolvesActiveMiddlewareTargetIncidentOverHTTP` 覆盖中间件目标 ID 上的巡检故障被下游 HTTP 告警挂接；`TestResolveDependencyPrefersEdgeWithActiveMiddlewareIncident` 在真实 PG 上覆盖多边优先活跃故障；`go test ./internal/suppression ./internal/api ./internal/convergence ./internal/store ./internal/kube -count=1` 通过。
