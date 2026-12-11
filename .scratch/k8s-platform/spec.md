# Spec — 云原生运维智能诊断与自治平台（MVP）

Status: ready-for-agent

本 spec 是 2026-12 设计访谈的综合，不复述已在别处记录的内容：拓扑与环境见 `docs/DESIGN.md` §3、§12，架构与领域模型见 §4–§6，决策理由见 `docs/adr/0001–0005`，术语见 `GLOSSARY.md`。tickets 在 `.scratch/k8s-platform/issues/`。

## Problem Statement

运维工程师面对一个跑着 Nginx / MySQL / Redis / Kafka 和业务应用的 Kubernetes 集群时：告警散落在 Alertmanager，事件要翻 `kubectl`，日志和指标在另外两个系统里；一条告警从出现到定位根因要在四五个界面之间来回切换，排障链路长且依赖个人经验；日常的中间件巡检（内存、连接、消费延迟、慢查询、配置合法性）没有常态化手段，出了事才发现；处置变更没有统一的发起、审批、执行和留痕路径，LLM 类工具更不敢直接碰集群；排障经验停留在个人脑子里，没有沉淀和复用。

## Solution

一个独立于业务集群部署的运维平台：
- **统一接入信号**：Alertmanager 告警、K8s Warning 事件、平台自身的巡检发现都成为信号，经收敛（去重、抑制、成组）变成故障；指标和日志不落盘，按需实时查 Prometheus / Loki。
- **诊断有两层**：规则引擎在故障产生时立即给出可解释的规则诊断；内置 Agent（pi agent 运行时）通过聊天或“一键诊断”用只读工具做深度诊断，写回 Agent 诊断。
- **工具只有一个面**：所有能力以 MCP 工具暴露，Agent 通过 MCP 调用；写入工具一律经护栏和人工审批，由平台执行器执行，全程留痕。
- **巡检常态化**：四类中间件巡检定时执行、出报告，越阈值的发现自动成为信号。
- **知识可沉淀**：SOP 和案例作为知识条目被检索、被规则引用、被诊断使用；关闭的故障一键沉淀为案例。
- 演示环境是一个真实的微缩业务环境：三节点 K3s 跑监控栈、四个中间件和一个用到它们的迷你订单系统，平台跑在独立的运维机上。

## User Stories

1. 作为运维工程师，我想在一个页面看到当前所有未关闭的故障及其严重级别，以便决定先处理哪个。
2. 作为运维工程师，我想按时间范围、状态、严重级别、namespace、workload、node、目标、信号类型、来源和根因标签筛选故障，以便从任意维度切分问题。
3. 作为运维工程师，我想打开一个故障就看到它聚合的全部信号（告警、事件、巡检发现）及各自的重复次数和首末时间，以便不用再翻 Alertmanager 和 kubectl。
4. 作为运维工程师，我想重复的告警在故障里只出现一次并显示次数，以便噪声不淹没真正的信息。
5. 作为运维工程师，我想节点故障时该节点上 Pod 的下游告警被标记为受抑制，以便我先看根因而不是症状。
6. 作为运维工程师，我想相关的信号在时间窗口内被归到同一个故障，以便一个故障对应一次排障。
7. 作为运维工程师，我想故障内所有告警恢复后故障自动关闭，以便列表不被已恢复的问题堆满。
8. 作为运维工程师，我想手动关闭一个故障并填写结论，以便在告警未自动恢复时也能结束排障。
9. 作为运维工程师，我想同一类问题在故障关闭后再次出现时开一个新的故障并链接到旧的，以便区分“复发”和“未恢复”。
10. 作为运维工程师，我想每个故障一创建就有规则诊断（根因候选、置信度、排查步骤、处置建议），以便不依赖 LLM 也有起点。
11. 作为运维工程师，我想规则诊断零命中时也有“原因未知 + 通用排查步骤”，以便故障页永远不空白。
12. 作为运维工程师，我想在故障页点“一键诊断”，看 Agent 用只读工具（指标、日志、事件、资源描述）逐步排查并给出结构化的 Agent 诊断，以便比我手动翻系统更快得到根因。
13. 作为运维工程师，我想看到一键诊断过程中 Agent 调了哪些工具、带了什么参数、拿到什么摘要，以便信任并复核它的结论。
14. 作为运维工程师，我想一键诊断产出的处置建议只是提议，由我决定是否发起，以便 LLM 不能直接变更集群。
15. 作为运维工程师，我想在任意页面叫出聊天侧栏向 Agent 提问（“Redis 现在什么状态”“解释一下这个故障”），以便不用切换工具。
16. 作为运维工程师，我想在故障页打开聊天时 Agent 自动知道我在看哪个故障，以便不用重复描述上下文。
17. 作为运维工程师，我想 Agent 在聊天中调用写入工具时告诉我它发起了什么、给了我操作编号，并说明正在等待审批，以便我知道下一步该找谁。
18. 作为运维工程师，我想 Agent 的回答和工具调用在刷新页面后仍然可见，以便回溯一次排障。
19. 作为运维工程师，我想 Agent 每轮的工具调用次数和时长有上限，以便一次失控的对话不会烧光预算。
20. 作为运维工程师，我想从故障页按时间窗直接看相关 Pod 的日志和关键指标，以便不用手写 LogQL / PromQL。
21. 作为运维工程师，我想在目标管理页看到业务集群和每个中间件实例的连接状态，以便知道平台“看得见”什么。
22. 作为运维工程师，我想新增一个中间件目标时只填地址和 Secret 引用，不把密码交给平台，以便凭据只有一个真源。
23. 作为运维工程师，我想定时巡检 Redis 内存与连接、Kafka 消费延迟、MySQL 慢查询、Nginx 配置合法性，并查看每次的巡检报告，以便问题在告警之前被发现。
24. 作为运维工程师，我想巡检发现越阈值时自动成为一个信号并归入故障，以便巡检和告警走同一条排障路径。
25. 作为运维工程师，我想从 Agent 诊断或聊天中发起一个处置（重启、扩缩容、删 Pod、回滚、进容器执行），得到一个待审批的操作编号。
26. 作为审批者，我想在审批队列看到每个待审批操作的工具、参数、目标、发起者（用户或哪个会话的 Agent）、上下文（关联故障），以便判断风险。
27. 作为审批者，我想批准或拒绝并填写理由，以便执行或拒绝都有据可查。
28. 作为审批者，我想自己发起的操作不能自己审批，以便审批不是走过场。
29. 作为审批者，我想批准后平台执行器执行、结果回写到操作、故障时间线和聊天卡片同时更新，以便所有人看到同一事实。
30. 作为运维工程师，我想受保护命名空间（kube-system、monitoring）的任何写入被平台硬拒绝且审批无法绕过，以便平台和监控栈不会被 Agent 或人误伤。
31. 作为运维工程师，我想一键诊断模式下写入工具根本不可用（Agent 侧隐藏、服务端拒绝），以便诊断运行不可能产生变更。
32. 作为管理员，我想打开“低风险白名单自动执行”开关并维护白名单，以便对零风险操作省去审批；默认关闭。
33. 作为管理员，我想自动执行的操作仍记录为操作并标记 auto，以便审计完整。
34. 作为运维工程师，我想在知识库页面浏览、搜索、新建和编辑 SOP 与案例，以便经验有归宿。
35. 作为运维工程师，我想关闭故障时一键把它沉淀为案例草稿（预填信号、诊断、处置），以便沉淀不费事。
36. 作为运维工程师，我想规则引用的 SOP 正文出现在一键诊断的上下文里，以便 Agent 按团队的 SOP 排查。
37. 作为运维工程师，我想 Agent 能按需检索知识库并引用条目，以便回答有依据。
38. 作为管理员，我想用 JWT 登录并给用户分配 admin / approver / viewer 角色，以便权限最小化。
39. 作为只读用户，我想能看故障、诊断、报告和知识库但不能发起操作，以便安全地了解现状。
40. 作为外部集成方，我想通过 MCP 协议以同样的工具和同样的护栏使用平台能力，以便把平台接入我自己的 Agent（副产品，不是目标）。
41. 作为平台自身，我想 Alertmanager 的 webhook、K8s 事件、巡检发现三种来源的信号走同一条收敛管道，以便一套逻辑覆盖被动和主动两条路径。
42. 作为平台自身，我想 Redis 里只有可重建的收敛窗口状态，以便 Redis 丢失不影响任何持久事实。
43. 作为平台自身，我想每次工具调用（含只读）都记录发起者、参数、结果，以便任何变更都能追溯到人或会话。
44. 作为平台自身，我想信号保留 30 天、巡检报告保留 90 天并自动清理，以便 PG 不会无限增长。
45. 作为开发者，我想 `make dev` 一条命令起全栈并连真实集群，`make fake-alert` 不依赖集群就能调收敛逻辑，以便日常开发不被环境拖慢。
46. 作为开发者，我想 CI 在每个 PR 跑 lint、测试、前端构建、agent 类型检查并校验 OpenAPI 生成的类型未漂移，以便契约不会被悄悄破坏。
47. 作为开发者，我想护栏、模式策略、审批判定、收敛决策、规则匹配都有从外部缝（HTTP API / MCP）驱动的测试，以便安全边界被回归覆盖。
48. 作为面试官 / 读者，我想 README 的架构图和 `docs/DEMO.md` 的五个演示脚本能让我 10 分钟内理解平台做了什么，以便这个项目可被评估。

## Implementation Decisions

**形态与边界**
- 按生产形态设计，单集群、单租户、三角色（admin / approver / viewer）实现；多集群在目标模型层支持但只接一个；不做多租户、HA、SSO。
- 所有写入操作默认审批，白名单自动执行默认关闭（ADR-0001）。
- 四个部署单元：`platform`（Go，API + 收敛 + 规则 + 巡检调度 + 会话持久化）、`mcp-server`（Go，工具 + 护栏 + 审批判定 + 执行器）、`agent`（TypeScript，pi SDK）、`web`（React SPA）；一个 Go module、一个 TS 包、一个 Web 包（ADR-0002、ADR-0005）。
- 管理面独立于业务集群，以 kubeconfig 访问集群；护栏在代码中实施而非 RBAC（ADR-0003、ADR-0004）。
- 平台不存储指标与日志：按需查 Prometheus / Loki；只持久化信号、故障、诊断、操作、审批、巡检、知识、规则、会话。

**信号与收敛**
- 信号三种来源：告警（Alertmanager webhook 推送）、事件（client-go informer，仅 Warning，按 reason + involvedObject 去重并同步 count）、巡检发现（巡检越阈值时合成）。
- 收敛三步：去重（fingerprint，Redis TTL 窗口默认 5 分钟）、抑制（YAML 拓扑抑制规则，Node NotReady 压该节点 Pod 告警，信号保留并标 suppressed）、成组（group_key 由 namespace / workload / node 共享决定，窗口 3 分钟；故障空闲 10 分钟封口）。
- 严重级别派生 = 故障内信号最高级。封口后同组新信号开新故障并链接旧故障。
- 生命周期 open → diagnosed → closed；自动关闭条件：全部告警 resolved 且 10 分钟无新信号；支持手动关闭。

**诊断**
- 规则引擎：YAML 规则存 PG（migration seed），match 支持 alertname 集合 / label 条件 / event reason / 目标类型 + 检查项，all / any 组合；输出 cause、confidence、steps、remediation、kb_refs；故障创建和每条新信号到达时求值；多命中按 confidence 排序；零命中产出兜底诊断。
- Agent 诊断：pi agent 运行时（`createAgentSession`，in-memory 会话，内置工具全部关闭）；`diagnose` 模式只给只读工具；五段 prompt（角色 / 平台规则 / 上下文 / 工具由 MCP 提供 / 输出契约）；输出契约 `{root_causes[], steps_taken[], remediation[], summary}`，解析失败重试一次；写回为 source=agent 的诊断；处置仅为提议。
- `chat` 模式：全部工具，带页面上下文；写入照常进审批。

**MCP 与工具**
- 官方 Go MCP SDK，Streamable HTTP；工具注解 readOnlyHint / destructiveHint；写入工具全部 high_risk。
- 会话 token：platform 为每个会话签发短期 JWT（conversation_id / user_id / mode），agent 服务以 Bearer 注册 MCP server，mcp-server 校验并据此记录发起者 `agent:<conversation_id>`、执行模式策略；platform 自身的内部调用用单独的内部 token。
- 工具策略双重实施：diagnose 模式下 agent 服务把写入工具设为 hidden，mcp-server 根据 token mode 拒绝写入。
- 巡检调度：进程内 cron + Redis leader 锁；检查项注册在代码，排期与阈值在配置。

**操作、审批与护栏**
- Operation 状态机：只读 executing → succeeded / failed；高危 pending_approval → approved / rejected → executing → succeeded / failed；写入工具调用立即返回 `{operation_id, status}`。
- 审批者 ≠ 发起者由后端强制；批准后 platform 调 mcp-server 内部接口执行；执行前二次护栏校验；状态变化通过 PG 通知推送到聊天卡片与故障时间线。
- 受保护命名空间 `kube-system`、`monitoring` 硬编码，不可配置；白名单自动执行开关为管理员设置，默认关。

**知识库**
- 知识条目 SOP / 案例；案例由关闭的故障一键生成草稿并关联；混合检索（PG 全文 + pgvector 1024，SiliconFlow bge-m3 embedding，OpenAI 兼容，备用 Ollama）；`search_knowledge` 工具按需检索；规则 kb_refs 在一键诊断 prompt 中附正文。

**数据与存储**
- PG 持久化一切事实（含会话 / 消息 / Agent 运行事件），pgvector；Redis 只放收敛窗口、leader 锁、限流。
- 保留：信号 30 天、巡检报告 90 天，平台内定时清理。
- 中间件凭据只在业务集群 Secret，目标记 secretRef，连接时现取；平台凭据全在运维机 `.env`。

**契约与前端**
- OpenAPI 3 是前后端唯一契约；TS 类型生成并在 CI 校验漂移；前端 React 18 + Vite + TS + Ant Design 5 + TanStack Query，聊天用 Ant Design X；6 页 + 全局聊天侧栏（新增“使用指南”页）。
- **网页先行**：OpenAPI 一次性覆盖全部资源与 SSE 事件 schema（ticket 09）；前端对着 OpenAPI 生成的 mock（Prism / MSW，每接口 mock / 真实开关）先做到完整（ticket 09b），后端 tickets 完成时把对应页面从 mock 切到真实；聊天 / 一键诊断的运行态以 pi 的真实事件为准，组件在 09b 做好、15 / 19 只换事件源。网页线 01 → 08 → 09 → 09b 不依赖任何 VM。
- 查询对象是故障（主）与操作；信号只通过故障取。

**环境**
- 迷你订单系统（web-api / order-worker / load-gen）部署在 business ns，用到全部四个中间件，自定义 PrometheusRule；podinfo + chaos 清单作为前期占位故障源。
- 四个 NodePort 暴露监控栈与中间件；Kafka 配 advertised.listeners。

## Testing Decisions

- **好的测试只断言外部可观察行为**：通过 platform HTTP API（含 SSE）和 MCP 工具调用驱动，不断言内部函数、不依赖表结构细节（除非测迁移本身）。
- **两个缝**：(1) platform HTTP API——登录 / 角色、故障查询与生命周期、聊天流、一键诊断写回、审批流、巡检报告、知识检索；Agent 行为测试时 pi 指向一个脚本化的 OpenAI 兼容假服务（固定回复、按序的工具调用、非法 JSON 一次后合法）以验证循环边界、JSON 契约、持久化与恢复；(2) MCP 工具调用——每个工具的成功 / 失败路径、护栏每条规则、mode 拒绝、high_risk 判定、initiator 记录。
- **集成测试**用 testcontainers 起 PG / Redis，client-go fake clientset 替代集群，Prometheus / Loki / 中间件用接口替身（真实连通性由环境 tickets 的验收脚本覆盖）。
- **纯逻辑表驱动单测**：收敛决策（去重 / 成组 / 封口 / 严重级别）、规则匹配、护栏谓词、Operation 状态机迁移。
- **无先例可循**（greenfield）；首个建立测试基建的 ticket 应给出可复用的 harness（API 测试服务器、MCP 测试客户端、假 LLM）。
- 每个 ticket 的验收标准本身即端到端检查；演示 #1–#5 是最终的回归脚本。

## Out of Scope

- 多租户、HA、SSO / LDAP、审计合规导出。
- 多集群 UI（模型支持，只接一个）。
- 指标 / 日志的本地存储与长期保留；替代 Grafana 的 dashboard。
- 无人值守自动处置；白名单默认开启。
- 外部 Agent 接入作为目标（副产品即可）。
- 拓扑关系可视化、服务图谱。
- 移动端、国际化、自定义主题。
- 细粒度 K8s RBAC（平台持 cluster-admin，护栏在代码）。

## Further Notes

- pi SDK 需在实现时核对的点：`createMcpExtension()` + `pi.registerMcpServer` 的 headers 是否支持按会话注入；`toolExposure` hidden 在 SDK 会话中的设置方式；从条目重建 in-memory SessionManager 的 API；DeepSeek 自定义 provider 配置；pi SDK 对 Node 版本要求。核对结果写回 `docs/DESIGN.md` §6。
- Kafka 集群外访问必须配 advertised.listeners；WSL2 mirrored networking 需 Win11 22H2+ 与 WSL 2.0+（本机满足）。
- 简历措辞：“自治”须写成“可控自治（human-in-the-loop）”，与 ADR-0001 一致。
- 切换到 GitHub Issues 的时机与做法见 `docs/agents/issue-tracker.md` 末节。
