# 设计共识 — 云原生运维智能诊断与自治平台

本文是 2026-12 设计访谈（grill-with-docs）达成的全部共识的唯一汇总，是后续 spec、tickets 和实现的依据。术语以 `GLOSSARY.md` 为准，不可逆决策见 `docs/adr/`。本文与它们冲突时，以 GLOSSARY 和 ADR 为准并修正本文。

---

## 1. 定位与边界

- **按生产形态设计，按多集群、单租户、角色化权限实现**，留扩展点（多租户 / HA / SSO 不做）。业务主集群仍是 `k8s-business`；第二个集群只用于验证跨集群隔离，开发期用容器里的单节点 K3s，不新增 VM。
- **智能 = 内置 Agent（pi agent 运行时，ADR-0005）+ 规则引擎基线**。规则引擎秒级、零成本、可解释地给出规则诊断；Agent 按需（一键诊断 / 聊天）做深度诊断。两者产出并列展示。
- **自治 = 可控自治**：所有写入操作默认进入审批，由人批准后由平台执行器执行；“低风险白名单自动执行”是默认关闭的开关（ADR-0001）。
- 平台**不是**TSDB / 日志存储：指标与日志只在查询时实时调 Prometheus / Loki，平台自身只持久化信号、故障、诊断、操作、巡检报告、知识条目、规则、会话。

## 2. 术语

见 `GLOSSARY.md`。核心链：**信号**（告警 | 事件 | 巡检发现）→ **收敛**（去重 | 抑制 | 成组）→ **故障** → **诊断**（规则诊断 | Agent 诊断）→ **操作**（高危 → **审批**，全程受**护栏**约束）。

## 3. 环境拓扑

五处运行，三种角色，代码只在一处。

| 机器 | 角色 | 规格 | 跑什么 | 代码 |
|---|---|---|---|---|
| WSL2 distro `k8s-dev`（本机） | 开发机 | — | 编辑 / 编译 / 测试；`make dev`；kubectl / helm | **仓库唯一所在地** `~/k8s-platform` |
| `k8s-ops`（第 4 台 VM） | 运维机：演示 / “生产” | 2C/4G | docker-compose：`web` + `platform` + `mcp-server` + `agent` + 平台自有的 PG + Redis | 默认只拉镜像；`make deploy-build` 是显式授权的就地构建例外 |
| `k8s-master` | 业务集群控制面 | 2C/4G | K3s server，taint 不调度业务 | 无 |
| `k8s-worker1` / `k8s-worker2` | 业务集群工作节点 | 2C/8G ×2 | 全部工作负载 | 无 |
| 开发机容器 `k8s-platform-k3s-2` | 第二集群（验收用） | 单节点 K3s 容器 | 只承载跨集群验收的 `business` 工作负载 | 无 |

- VMware **桥接网络**，四台 VM 同网段；宿主机 16C/47G，Win11 build 26300，WSL 2.7.14。
- 业务集群命名空间：`business`（演示业务应用 + 故障源）、`middleware`（Nginx / MySQL / Redis / Kafka KRaft 单 broker）、`monitoring`（kube-prometheus-stack + Loki + Promtail）、`kube-system`。
- 对运维机暴露：K8s API `master:6443`；Prometheus / Alertmanager / Loki / 中间件走 NodePort（Kafka 必须配 `advertised.listeners` 指向节点 IP）。
- 入站路径：Alertmanager → webhook → 运维机。开发期 WSL2 开 **mirrored networking** 让 Alertmanager 也能推到本机。

```mermaid
flowchart LR
  subgraph host["本机 Windows（宿主机）"]
    wsl["WSL2 k8s-dev\n开发机：代码 / make dev"]
  end
  subgraph lan["VMware 桥接网段"]
    ops["k8s-ops 运维机\nweb + platform + mcp-server + agent + PG + Redis"]
    m["k8s-master"]
    w1["k8s-worker1"]
    w2["k8s-worker2"]
  end
  wsl -- "kubectl / helm / make deploy" --> ops
  wsl -- "kubectl / helm / make env" --> m
  ops -- "kubeconfig → 6443 / NodePort" --> m
  w1 -. "Alertmanager webhook" .-> ops
  w2 -. "Alertmanager webhook" .-> ops
```

### 3.1 隔离约束（硬性）

- 本项目的 WSL2 distro 是**新建的 `k8s-dev`**，不得修改 `warden-dev` 的任何内容；Go / kubectl / helm / Node / pnpm / gh 只装在 `k8s-dev`。
- Docker Desktop 的 WSL integration 对两个 distro 是**同一个 daemon**：本项目 compose 项目名固定为 `k8s-platform`，本地 PG / Redis 使用**非默认宿主端口**（15432 / 16379），避免与 warden 项目的容器冲突；Docker Desktop 的 WSL integration 只对 `k8s-dev` 开启（如已对 `warden-dev` 开启则不动它）。
- 例外：`scripts/acceptance-web-fresh.sh` 的一次性验收栈使用 `k8s-platform-fresh-<pid>` 隔离卷和网络，脚本退出时删除整栈；常规本地 / 运维栈仍固定为 `k8s-platform`。
- 四台 VM 命名固定为 `k8s-master` / `k8s-worker1` / `k8s-worker2` / `k8s-ops`；创建前检查 VMware 现有 VM 与 DHCP 已分配地址，**不得改动任何既有 VM**；主业务集群的 kubeconfig context 仍命名 `k8s-business`，但 context 已属于目标属性，接入其他集群时可取任意名字。
- 不复用 warden 的任何凭据、仓库、镜像仓库命名空间。

## 4. 架构

```mermaid
flowchart TB
  u["用户（浏览器）"] -->|REST / SSE| web["React SPA（Nginx 托管）\n故障 / 巡检 / 知识 / 目标 / 指南 / 设置 + 全局聊天"]
  web --> api["platform（Go）\nGin API · 收敛 · 巡检调度 · 规则引擎 · 审批 UI\n会话 / 消息持久化"]
  api <--> pg[("PostgreSQL（平台自有）")]
  api <--> rd[("Redis（平台自有，易失）")]
  api -->|"内部 HTTP + SSE\n会话 token"| ag["agent（Node，pi SDK）\nAgent 循环 · 提示模板 · 循环边界 · JSON 契约\n= MCP Host + Client"]
  ag -->|"LLM（pi provider）"| llm["DeepSeek"]
  ag -->|"MCP Streamable HTTP\nBearer 会话 token"| mcp["mcp-server（Go）\n工具实现 · 护栏 · 审批判定 · 审计 · 执行器"]
  api -->|"内部接口：批准后触发执行"| mcp
  mcp -->|client-go| k8s["业务集群 API"]
  mcp -->|go-redis / sarama / go-sql-driver / stub_status + exec| mw["中间件"]
  mcp -->|PromQL / LogQL| obs["Prometheus / Loki"]
  api -->|"Embedding（OpenAI 兼容）"| emb["SiliconFlow bge-m3"]
  am["Alertmanager"] -->|webhook| api
  k8s -->|informer: Warning 事件| api
```

- **一个仓库，四个部署单元**：`cmd/platform`、`cmd/mcp-server`（Go，共享 `internal/` 领域包）、`agent/`（TypeScript，pi SDK）、`web/`（React SPA，生产由 Nginx 托管）。**platform 的 Go 代码里没有任何 LLM 代码。**
- **agent 服务是 MCP Host + Client，mcp-server 是 MCP Server**；内置 Agent 通过 MCP 调用工具而不是进程内直调（ADR-0002）。LLM 从不直接触碰集群：pi 内置工具全部关闭，LLM 只有 `mcp__platform__*`。
- **执行器在 mcp-server**：审批在 platform 的 UI 完成，批准后 platform 调 mcp-server 内部接口触发执行，执行前再过一次护栏。
- 管理面独立于业务集群部署（ADR-0003）；护栏在代码中实施（ADR-0004）。

### 4.1 仓库布局

```
k8s-platform/
├── GLOSSARY.md  AGENTS.md  docs/{DESIGN.md, agents/, adr/, DEVENV.md, DEMO.md}
├── .scratch/k8s-platform/{spec.md, issues/}      ← 本地 issue tracker
├── cmd/platform  cmd/mcp-server                  ← Go，同一 module
├── internal/{api,auth,convergence,rules,inspection,agentclient,mcp,store,kube,obs,middleware/*}
├── agent/                                        ← TypeScript，pi SDK，独立 package.json
├── web/                 React 18 + Vite + TS + Ant Design 5 + TanStack Query + openapi-typescript；聊天用 Ant Design X
                         mock 从 OpenAPI 生成（Prism / MSW），每接口带 mock / 真实开关
├── migrations/          goose
├── deploy/              Dockerfile ×4、docker-compose.yml（运维机）、docker-compose.dev.yml（WSL2）、.env.example
├── env/                 业务集群定义：Helm values、business 清单、PrometheusRule、Alertmanager 配置、chaos/
└── demo/order-system/   迷你订单系统，独立 Go module
```

`env/` 是“被管理的环境”，`deploy/` 是“平台自身”，永不混放。仓库公开；CI 为 GitHub Actions（lint + test + build，三个镜像推 GHCR 或阿里云 ACR）；`make deploy` 更新运维机，`make env` 更新业务集群。

## 5. 领域模型（概念层）

| 概念 | 关键属性 | 说明 |
|---|---|---|
| **信号** Signal | kind: alert / event / finding；fingerprint；labels；severity；first_seen / last_seen；count；resolved_at；suppressed_by；incident_id | 原始观测，不单独被查询，只通过故障取 |
| **故障** Incident | status: open / diagnosed / closed；severity（派生 = 内信号最高级）；group_key；opened_at / sealed_at / closed_at；closed_by；links_to_previous | 排障单元；封口后同组再来信号 → **开新故障并链接旧故障**（复发 ≠ 未恢复） |
| **诊断** Diagnosis | source: rules / agent；root_causes[]（cause、confidence、evidence[]）；steps[]；remediation[]（description、tool?、params?）；summary | 故障至少始终有一个规则诊断（零命中 → “原因未知 + 通用步骤”） |
| **目标** Target | kind: cluster（kubeconfig 路径、可选 context、告警入站路径与凭据哈希、Prometheus / Loki 地址）/ middleware（类型、地址、`secretRef`、所属 cluster） | 中间件凭据**只**存于所属集群 Secret，平台连接时按 `cluster_id` 现取 |
| **工具** Tool | name；read / write；high_risk；MCP 注解 readOnlyHint / destructiveHint | MCP 唯一工具面 |
| **操作** Operation | tool；params；target；initiator（用户、Agent 会话或 system）；status；result；auto；remediation_id；effectiveness（effective / ineffective / unknown）；effectiveness_detail；policy_note；approval_notified_at；escalated_at | 可执行调用记一条；只读直接 executing → succeeded / failed；高危走 pending_approval → approved / rejected → executing → succeeded / failed；护栏拦截与模式拒绝直接落终态 failed；参数非法不建操作 |
| **审批** Approval | operation；approver；decision；reason | 审批者 ≠ 发起者，后端强制 |
| **巡检** Inspection / **巡检报告** InspectionReport | target 类型；检查项；排期 / 结果 | 巡检发现越阈值 → 合成为信号注入收敛管道 |
| **变更事件** ChangeEvent | target；kind（workload / config / hpa / node / event）；对象；时间；摘要；发起者 | 只作为故障上下文与时间线条目，不进入收敛；规则可按故障前时间窗引用 |
| **知识条目** KnowledgeEntry | type: sop / case；title；body；tags；embedding(1024)；incident_ref | 案例由已关闭故障一键沉淀 |
| **规则** Rule（含抑制规则） | YAML：match → cause / confidence / steps / remediation / kb_refs | 存 PG，migration 从文件 seed |
| **会话** Conversation / Message / **Agent 运行** AgentRun | user；页面上下文；作用域（目标 / 命名空间 / 故障）；mode: chat / diagnose / research；messages；run 事件 | 发起者上下文；运行事件流持久化；作用域见 ADR-0008 |
| **用户** User | role: admin / approver / viewer | 空平台首个注册账号自动为 admin，之后是否开放自助注册由 `PLATFORM_ALLOW_REGISTRATION` 决定（ADR-0006）；JWT（用户）与**会话 token**（platform 签发给 agent → mcp-server 的短期 JWT：conversation_id / user_id / mode / scope）是两套凭据 |

### 5.1 收敛参数（默认，可配置）

去重窗口 **5 分钟**（同 fingerprint 合并，count+1；fingerprint 带目标前缀）；成组窗口 **3 分钟**（成组键含目标，且只有同目标的 namespace / workload / node 共享才归同一故障，按最近信号滑动）；故障空闲 **10 分钟**封口；严重级别 = 故障内信号最高级（默认 critical > warning > info）。三个窗口、级别别名、级别顺序与默认级别分别由 `PLATFORM_CONVERGENCE_DEDUP_WINDOW`、`PLATFORM_CONVERGENCE_GROUP_WINDOW`、`PLATFORM_CONVERGENCE_SEAL_WINDOW`、`PLATFORM_CONVERGENCE_SEVERITY_MAP`、`PLATFORM_CONVERGENCE_SEVERITY_ORDER`、`PLATFORM_CONVERGENCE_DEFAULT_SEVERITY` 配置。拓扑抑制：Node NotReady 时压掉该节点上 Pod 的告警。

### 5.2 故障生命周期

`open` → `diagnosed`（存在任一诊断）→ `closed`。自动关闭：故障内全部告警收到 Alertmanager `resolved`，且封口窗口内无新信号；事件与巡检发现不阻塞关闭。封口窗口由 `PLATFORM_CONVERGENCE_SEAL_WINDOW` 配置，默认 10 分钟。手动关闭由用户触发；关闭时可一键沉淀为案例。

### 5.3 事件接入范围

只接 `type=Warning` 的 K8s 事件，按 `reason + involvedObject` 去重并同步 count 变化。同一 fingerprint 下 Event 对象被重建时，count 继续累加而不是被重置。informer 首次同步会拿到集群内已有事件，因此只回放 `PLATFORM_EVENT_LOOKBACK`（默认 15 分钟，必须为正）内仍有更新的 Warning；更早的历史事件不入库，后续再次更新时仍会被采集。

### 5.4 多维查询

查询对象 = 故障（主）+ 操作。维度：时间范围、状态、严重级别、namespace、workload、node、目标、信号类型、**来源**（告警 / 事件 / 巡检发现）、根因标签。

## 6. Agent 设计（pi agent 运行时，ADR-0005）

- **运行时**：`agent` 服务用 pi SDK `createAgentSession`，`SessionManager.inMemory()`，**内置工具全部关闭**，`cwd` 为空工作区，系统提示由 agent 服务按模板拼出；pi 会话按会话保活（空闲 30 分钟），过期后由 platform 的消息记录重建。
- **已核实 SDK 行为**：`noTools: "builtin"` 关闭默认读写/bash 工具并保留扩展注册的 MCP 工具；每个会话用隔离临时 cwd/agent dir 和内存 settings。MCP 在扩展工厂内动态 `registerMcpServer` 后再挂载 `createMcpExtension()`；绑定后用 `getActiveToolNames()` 校验只存在 `mcp__platform__*`。`message_update/text_delta`、`message_end`、`tool_execution_start/end`、`agent_settled` 可直接映射为 OpenAPI 运行事件。
- **内部 API（platform → agent）**：`POST /runs`（mode、会话 id、上下文、会话 token、prompt）、`GET /runs/{id}/events`（SSE）、`POST /runs/{id}/abort`。pi 事件（`text_delta`、工具执行开始 / 结束、`agent_settled`）映射为 SSE；platform 转发给浏览器并持久化。
- **LLM 供应商**：pi 的 provider 配置，DeepSeek 为自定义 OpenAI 兼容 provider，key 走环境变量。**Embedding 不经 pi**：SiliconFlow `BAAI/bge-m3`（1024 维，OpenAI 兼容），备用 Ollama `bge-m3`。
- **MCP 接入**：agent 服务用 `createMcpExtension()` + `pi.registerMcpServer("platform", { url, headers: Bearer 会话 token, exposure: "direct" })`；mcp-server 校验会话 token，把发起者记为 `agent:<conversation_id>`；agent 服务不持有长期内部凭据。
- **MCP 传输与审计**：mcp-server 在 `POST /mcp` 暴露 MCP Streamable HTTP；内部调用用 `MCP_INTERNAL_TOKEN`（发起者 `system`），Agent 调用用 platform 签发的短期会话 token（发起者 `agent:<conversation_id>`）。可执行 `tools/call` 先建操作，再按结果补成 `succeeded` / `failed`；护栏拦截与模式拒绝直接落终态 `failed` 并保留原因；参数非法不建操作。会话 token 默认 30 分钟过期，签名密钥与 platform 共享。`tools/call` 按发起者做每分钟限流（默认 60，`MCP_RATE_LIMIT_RPM` 可调），超限返回结构化 `rate_limited` 错误且不写操作审计。
- **三种运行模式**：`chat`（自由问答，全部工具，写入照常进审批）；`diagnose`（一键诊断，只给只读工具与 `submit_diagnosis`，通过带 schema 的工具提交诊断；处置只是提议，用户点“发起处置”才创建操作）；`research`（平台编排的只读研究子运行，检索知识库与故障史，产出带引用的研究笔记，不对用户直接开放）。
- **工具策略双重实施**：diagnose / research 模式下 agent 服务把写入工具设为 `hidden`；mcp-server 也根据会话 token 的 `mode` 拒绝写入工具。
- **研究子运行编排**：`PLATFORM_RESEARCH_ENABLED=true` 时，一键诊断先创建 queued 的 diagnose 主运行与 running 的 research 子运行；research 完成后笔记落 PG `incident_research_notes` 并注入主运行，故障页与会话可见；研究失败、超时或没有有效引用时主诊断直接降级继续。研究运行默认工具与超时预算为主运行的一半，工具调用仍经 MCP。阶段 3 对照评测显示研究子运行未提升首位/前三命中却显著增加总耗时与 token 成本，因此 `PLATFORM_RESEARCH_ENABLED` 默认关闭；关闭时直接启动主诊断，不创建研究子运行，显式设为 `true` 时启用研究子运行。
- **一键诊断上下文与提交**：第一条消息给出信号 labels / annotations、最近一小时相关变更、本故障已有诊断与操作、内置处置定义、当前作用域目标档案和指标模板，并写明起始对象与停止规则；输出通过 `submit_diagnosis` 按 schema 提交，校验失败在运行内让模型改正一次，最终文本是合法 JSON 时仍可兜底解析。诊断步骤由 platform 从运行事件生成，模型不再复述 `steps_taken`。
- **循环边界（agent 服务实施）**：每轮 ≤ 20 次调查工具调用、≤ 3 分钟；到 20 次后禁用在途之外的调查工具并保留 `submit_diagnosis` 收口，已经开始的调用允许完成并计入。每用户并发 1、全局并发 4 由 platform 控制。
- **审批流**：写入工具调用 → mcp-server 判定高危 → 创建 pending_approval 操作并**立即返回** `{operation_id, status}` → 审批队列 → 批准则 platform 触发 mcp-server 执行 → 结果写回，Agent 从运行上下文或 `get_incident` 的结果中查看；拒绝带理由。管理员显式开启自动执行后，命中低风险白名单（工具 + `key=value;key=value` 参数模式）的 chat 写入会直接执行并标记 `auto=true`；不匹配仍进入审批，受保护命名空间和诊断模式拒绝永远优先。
- **护栏**：受保护命名空间 `kube-system`、`monitoring` 硬编码；写入工具对受保护命名空间一律拒绝，审批不可绕过，执行前二次校验；每条护栏规则有测试。
- **处置闭环**：写入操作的成功条件是变更在集群里收敛（观测到的代与期望一致、可用副本达到期望值），超时写明卡住的 Pod 与原因；扩缩容走 scale 子资源，受 HPA 管理时拒绝；删 Pod 走 eviction。处置定义 = 工具 + 参数 + 后置条件（告警恢复、指标回到阈值内、重启率归零），执行后回写 `effective` / `ineffective` / `unknown`；故障恢复时记录有效操作，无效时给出下一步建议。
- **爆炸半径**：管理员可配置变更冻结窗口与单命名空间并发上限；冻结期内的写入仍进入审批并标注 `policy_note`，超限写入排队。容器内执行命令使用硬编码只读白名单，非白名单命令在创建操作前被拒绝，输出留痕进操作记录。
- **通知与升级**：故障产生、诊断就绪、待审批三类事件推送通用 Webhook；批准 / 拒绝链接使用一次性、限时的签名令牌，回调复用既有审批接口并照常执行审批者、护栏与模式策略；待审批超时按提醒间隔与升级对象配置升级，通知失败不阻塞主流程。
- **UI**：React 聊天侧栏（Ant Design X），带页面上下文（在故障页附该故障、在目标页附该目标）；工具卡片显示名称 / 参数 / 状态 / 结果摘要，审批中显示“等待审批”，批准后自动变“已执行”。

### 6.1 工具清单

- 只读：`k8s_get`、`k8s_list`、`promql_query`、`logql_query`、`middleware_status`、`list_incidents`、`get_incident`、`search_knowledge`。
- 诊断提交：`submit_diagnosis`，仅在 `diagnose` 模式暴露。
- 写入：`scale_workload`、`restart_workload`、`delete_pod`、`rollback_workload`、`exec_in_pod`。
- 旧工具名在 MCP 层保留一个版本的改名或下线提示；目标清单、目标档案、指标模板、处置定义和原始操作记录已进入运行上下文或 `get_incident` 返回结果。

## 7. 规则引擎

YAML 规则存 PG（migration seed），每条：`match`（alertname / label 条件 / event reason / 目标类型 + 检查项）→ `cause`、`confidence`、`steps`、`remediation`、`kb_refs`。在故障创建和每条新信号到达时求值，多命中按 confidence 排序，零命中也产出诊断。抑制规则同为 YAML。

内置诊断规则位于 `internal/rules/builtin/diagnosis/*.yaml`，字段说明见同目录 `README.md`。platform 启动时按 `id` 将 YAML 与解析后的匹配字段 upsert 到 `rules` 表（原始 YAML 保存在 `rules.yaml` 列）；设置 `PLATFORM_RULES_DIR` 时可再加载一个挂载目录中的 YAML。`platform --seed-rules`（运维栈 `make seed-rules`）可只重新 seed 而不重启服务，因此新增规则只需新增 YAML 并重新 seed，不改 Go 代码。规则求值发生在信号已落库之后：命中与零命中都会写一条 `source=rules` 的诊断，并把 `open` 故障推进为 `diagnosed`；启动时会对缺少规则诊断的历史故障做一次回填。`target_type` / `check_item` 从信号标签读取，供巡检发现等非告警信号匹配。

拓扑抑制规则使用独立 YAML（`internal/suppression/builtin/*.yaml`），按同一 seed 命令
upsert 到 `suppression_rules` 表；设置 `PLATFORM_SUPPRESSION_RULES_DIR` 可加载外部
规则。`trigger` 匹配活跃且自身未被抑制的上游信号，`target` 匹配下游信号，`scope: node`
要求两者位于同一节点。信号落库后、规则诊断前求值：被抑制信号保留完整记录，
`suppressed_by` 指向上游信号，`suppression_reason` 记录原因，并从故障严重级别派生与
规则诊断证据中排除。告警缺少 `node` 标签时，收敛层在成组前通过 Kubernetes API 把
Pod 映射到节点；解析结果在进程内缓存 2 分钟。上游信号恢复后已有抑制记录保留，之后
到达的新信号不会再被该信号抑制。抑制写入与严重级别重算在同一个数据库事务内完成，
并重新校验上下游信号仍为活跃且未被抑制；Pod 映射只缓存已调度 Pod，过期条目会清理。

## 8. 巡检

进程内调度（cron）+ Redis leader 锁；每种巡检是注册在代码里的检查项，排期由 `PLATFORM_INSPECTION_SCHEDULE` 配置，默认每 5 分钟：Redis 内存与连接、Kafka 消费延迟与未同步副本分区、MySQL 慢查询与连接数、Nginx `nginx -t`（经 client-go exec）。结果写巡检报告；越阈值合成为巡检发现注入收敛管道。

## 9. 知识库

SOP + 案例两种知识条目；混合检索（PG 全文 + pgvector）；Agent 通过 `search_knowledge` 按需检索，不做每轮 RAG 注入；规则 `kb_refs` 与一键诊断 prompt 直接附 SOP 正文；知识库页面负责浏览、编辑、被引用；已关闭故障一键沉淀为案例草稿。

## 10. 存储

- **PG（持久）**：用户、目标、信号（30 天）、故障、诊断、操作、审批、巡检定义与报告（90 天）、知识条目、规则、会话 / 消息 / Agent 运行；pgvector。
- **Redis（易失，单副本）**：fingerprint → signal_id / window_start / count（TTL = 去重窗口）；group_key → open incident_id / last_signal_at（TTL = 空闲超时）；调度器 leader 锁；MCP 按客户端限流。count 是 PG 事实的缓存副本，故障事实都在 PG；缓存丢失时从 signal 的 `fingerprint_window_start` 与未封口故障重建。**Redis 里没有任何不可重建的东西。**

## 11. 凭据

- 集群：kubeconfig 文件放运维机，compose 挂载；每个 cluster 目标指向路径与可选 context，留空时使用 kubeconfig 的 current-context。
- 中间件：唯一真源是业务集群 Secret，目标只记 `secretRef`，连接时经 client-go 现取；平台 PG / `.env` 不存中间件密码。
- 告警入站：每个 cluster 目标一条专属路径，凭据只在轮换时显示一次，平台只存 SHA-256 哈希；旧的无目标路径只在恰好一个 cluster 目标时保留。
- 平台自身：PG / Redis DSN、LLM key、embedding key、`platform ↔ mcp-server` 内部 token、用户 JWT 密钥、会话 token 签名密钥、`platform ↔ agent` 内部 token，全部在运维机 `.env`，永不入库。
- 平台账号：首个管理员由首次注册创建（ADR-0006），密码只存 bcrypt 哈希；`PLATFORM_ADMIN_*` 只是可选种子，不会在重启时重置密码。

## 12. 开发环境与循环

- 新建 WSL2 distro `k8s-dev`（Ubuntu 24.04）；装 Go、kubectl、helm、Node 22、pnpm、gh（Docker 走 Docker Desktop integration）；仓库放 WSL2 文件系统 `~/k8s-platform`，VS Code Remote-WSL；Windows 侧 pi 经 `\\wsl.localhost\k8s-dev\...` 读写、`wsl -d k8s-dev -- ...` 执行。
- `.wslconfig` 开 mirrored networking。
- `make dev`：本地 compose 起 PG / Redis，`go run` 两个二进制，`agent` 用 `tsx --watch`，vite 热重载；本地 platform 经 kubeconfig **连真实业务集群**（出站全部可达，只有入站 webhook 特殊）。
- `make fake-alert SCENARIO=single|repeat|related|recurrence|cross-cluster`：向 localhost 发 Alertmanager 格式假告警，覆盖去重、成组、封口后复发与两个集群的同名故障隔离场景。
- `make deploy` / `make env`。

## 13. 开发顺序与演示里程碑

| Step | 退出条件（演示） |
|---|---|
| 0 环境 | WSL `kubectl get nodes` 通；Prometheus UI 从运维机可开；Alertmanager 能 POST 到运维机临时接收器与 WSL2 |
| 1 骨架 + 契约 | `make dev` 全栈起、登录成功、空故障页渲染；CI 绿 |
| 1b Web 全量（mock） | 6 页 + 聊天侧栏对着 OpenAPI 生成的 mock 完整可点、三态齐全、录屏；**网页线（01 → 08 → 09 → 09b）不依赖任何 VM**，后端 tickets 完成时把对应页面从 mock 切到真实 |
| 2 信号 → 故障 → Agent | **演示 #1**：弄崩 Pod → 告警 → 故障带规则诊断 → 聊天问“现在有什么故障” → Agent 调工具后中文回答 |
| 3 可观测查询门面 | **演示 #2**：一键诊断，Agent 查日志说出 Pod 为何重启 |
| 4 订单系统 + 目标 + 巡检 | **演示 #3**：worker 缩到 0 → 巡检发现消费延迟 → 故障 → 报告 |
| 5 写入 + 审批 + 执行器 + 护栏 | **演示 #4（终极）**：坏环境变量 → CrashLoop → 一键诊断 → 发起处置 → 审批 → 执行 → 恢复 |
| 6 知识库 | **演示 #5**：关闭故障沉淀案例；下次诊断引用 SOP |
| 7 加深 | 拓扑抑制、更多规则、README 架构图、演示脚本、测试 |

## 14. 实现默认值

Go 1.24+；Gin；goose 迁移；`slog` 结构化日志；JWT + bcrypt；配置全部走环境变量；`testcontainers-go` 起 PG / Redis 做集成测试；`k8s.io/client-go/kubernetes/fake` 做集群侧测试替身；golangci-lint；`agent/` 用 Node 22 + TypeScript + pnpm，pi SDK 锁定版本；前端 TS 严格模式，类型由 OpenAPI 生成并在 CI 校验同步。

## 15. 测试缝

系统有两个外部协议面，测试只从这两处驱动，不测内部实现：
1. **platform HTTP API（含聊天 SSE）**——UI 可见的一切行为，包括 Agent：LLM 用一个脚本化的 OpenAI 兼容假服务替代，pi 指向它。
2. **MCP 工具调用**——Agent 可做的一切，含护栏、模式策略与审批判定。
纯逻辑（收敛决策、规则匹配、护栏谓词）允许表驱动单测作为廉价补充。
