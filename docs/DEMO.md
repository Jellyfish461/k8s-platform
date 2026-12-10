# 演示脚本

本文件给出可复现的演示路径。演示 0 只依赖前端 mock；演示 1–5 需要 tickets 02–07 的真实集群环境。

## 0. 纯前端演示（mock）

**目标**：不创建任何 VM、不连接真实集群，完整走一遍「故障 → 信号 → 规则诊断 / Agent 诊断 → 处置提议 → 审批 → 巡检 / 知识 / 目标 → 聊天」。

### 启动

```bash
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm install'
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm dev --host 0.0.0.0'
```

浏览器打开 Vite 输出的地址（默认 `http://localhost:5173`；若 WSL 仍为 NAT，使用 WSL 地址并保持 `--host 0.0.0.0`）。页面默认启用 MSW，不需要后端、数据库或 Redis。

### 演示账号

| 角色 | 邮箱 | 密码 | 可见范围 |
|---|---|---|---|
| 管理员 | `admin@kubesignal.local` | `demo-pass` | 全部页面、审批、设置白名单 |
| 审批者 | `approver@kubesignal.local` | `demo-pass` | 故障、审批、巡检、知识、目标 |
| 只读 | `viewer@kubesignal.local` | `demo-pass` | 故障、巡检、知识、目标；无审批与设置 |

### 主演示数据

- 主故障：`inc-20261208-0042`（checkout-api CrashLoopBackOff）。
- 主信号：`KubePodCrashLooping` 等 4 条，其中 1 条被上游 NodeNotReady 拓扑抑制。
- 规则诊断：`diag-rules-42`；Agent 诊断：`diag-agent-42`。
- 待审批操作：`op-20261208-0118`（回滚 checkout-api 到 revision 41）。
- 主会话：`conv-20261208-03`；五个工具卡片状态分散在主会话与存档会话中。

### 走查步骤

1. **登录与角色**：用 admin 登录，侧栏出现审批队列与设置；退出后换 viewer，审批、设置入口消失，故障页的关闭 / 发起处置按钮不可用。
2. **故障列表**：查看顶部统计；按严重级别、状态、namespace、信号类型筛选；搜索 `checkout`；清空筛选，确认空态文案与恢复路径。
3. **故障详情**：打开 `inc-20261208-0042`；核对信号表的重复次数、首末时间、抑制样式与原因；对比规则诊断与 Agent 诊断的根因候选、置信度、步骤与处置建议。
4. **一键诊断**：点「一键诊断」，观察 Agent 文本增量、`get_incident → query_logs → describe_resource` 工具卡片依次进入 running / executed，最后出现 Agent 诊断与完成状态；中途点「中止」验证 aborted。
5. **处置与审批**：在 Agent 诊断的处置提议点「发起处置」，确认后得到操作编号；用 approver 登录，在审批队列打开该操作，查看参数 JSON、发起者、关联故障；批准一次；再用另一条 pending 操作演示拒绝必填理由与「发起者不能审批自己的操作」。
6. **巡检**：巡检列表查看 ok / warn / crit 分布；打开 Redis 内存报告，查看检查项阈值与关联故障。
7. **知识库**：搜索 `CrashLoop`；打开 SOP 预览；关闭故障后新建一条 Markdown 草稿并预览；用 viewer 确认编辑入口隐藏。
8. **目标管理**：查看集群与四个中间件目标；打开 Kafka 目标详情，测试连接并观察 degraded；以 admin 新增一个只填 Secret 引用的中间件目标，确认表单没有密码字段。
9. **聊天侧栏**：在故障详情点「问 Agent」，确认上下文提示“当前针对故障 #…”；发送“解释这个故障的根因”，观察文本与工具卡片；再发送“回滚到 revision 41”，验证 waiting_approval 卡片与操作链接；刷新页面，确认会话与消息仍在。
10. **三态与 mock 开关**：打开「演示控制」，把数据状态依次切到空 / 加载 / 错误，确认列表与详情都有对应状态；按接口关闭 mock，确认页面显示后端未就绪错误态而不崩溃。

### 截图与验收

截图已落盘到 `docs/assets/demo-web/`：

| 登录 | 故障列表 |
|---|---|
| ![登录](assets/demo-web/login.png) | ![故障列表](assets/demo-web/incidents.png) |

| 故障详情与一键诊断 | 聊天侧栏与工具卡片 |
|---|---|
| ![故障详情](assets/demo-web/incident-detail.png) | ![聊天](assets/demo-web/chat.png) |

| 审批队列 | 设置 |
|---|---|
| ![审批](assets/demo-web/approvals.png) | ![设置](assets/demo-web/settings.png) |

| 巡检列表 | 巡检详情 |
|---|---|
| ![巡检](assets/demo-web/inspections.png) | ![巡检详情](assets/demo-web/inspection-detail.png) |

| 知识库 | 目标管理 |
|---|---|
| ![知识库](assets/demo-web/knowledge.png) | ![目标](assets/demo-web/targets.png) |

- 录屏：按用户 2026-12-08 指示改为**现场验收**，不提交视频。
- 验收方式：启动后由验收人直接按上面的 1–10 步点击走查。

## 1. 演示 #1：信号 → 故障 → Agent

前置：tickets 02–06 完成，业务 namespace 已部署迷你订单系统与 podinfo。步骤见 `spec.md` 用户故事 1–17：制造 Pod 崩溃 → Alertmanager webhook → 故障带规则诊断 → 聊天提问 → Agent 调只读工具后回答。

## 2. 演示 #2：收敛与拓扑抑制

前置：tickets 11、14 完成。制造节点 NotReady → 同节点 Pod 告警进入同一故障并标记 suppressed → 恢复后自动关闭。

## 3. 演示 #3：一键诊断与处置审批

前置：tickets 18、19、23、24 完成。一键诊断 → Agent 提议回滚 → 发起高危操作 → 审批者批准 → 执行器回写故障时间线与聊天卡片；再演示受保护命名空间被硬拒绝。

## 4. 演示 #4：巡检发现进入故障

前置：tickets 21、22 完成。降低 Redis maxmemory 触发巡检 warn → 巡检发现成为信号 → 归入故障 → 报告中可追溯。

## 5. 演示 #5：知识沉淀与复用

前置：tickets 17、25、26 完成。关闭故障 → 一键沉淀案例草稿 → 编辑发布 → 下一次诊断引用 SOP 正文与案例。

## Ticket 19 现场验收（待用户授权部署）

当前代码已在 `k8s-dev` 通过假 LLM / MCP 测试；未执行 `make deploy`，未改动 `k8s-ops` 或任何既有 VM。用户授权部署后按以下步骤验收：

1. 在运维机栈登录，打开 06 制造的 CrashLoop 故障详情，确认规则诊断已存在。
2. 点「一键诊断」，确认真实 SSE 实时显示 `get_incident`、`get_events`、`query_logs`、`get_resource` / `describe_resource` 工具卡片；运行中文本与状态变化不丢失。
3. 运行结束后确认故障页出现 `source=agent` 的诊断，并与规则诊断并列；其“已执行步骤”数量、`tool_call_id` 与工具卡片一致，每步可追溯到 MCP 操作记录。
4. 确认 Agent 诊断的处置只显示提议；ticket 24 未上线前「发起处置」按 UI 策略禁用或不可见。
5. 用假 LLM 环境分别注入一次非法 JSON 和两次非法 JSON：第一次应自动重试并写回；第二次应显示明确“诊断失败”提示，且故障不产生空白 Agent 诊断。
6. 检查 `tools/list` 在 diagnose 会话中不含写入工具；直接调用写入工具返回失败，并且 MCP 操作审计中留下一条 `failed` 记录。

## Ticket 20 现场验收（待用户授权部署）

迷你订单系统代码已在 `k8s-dev` 通过模块单元测试、编译和 Helm 模板渲染检查；未执行 `make env`，
未修改业务集群。用户授权部署后按以下步骤验收：

1. 发布 `ghcr.io/jellyfish461/k8s-platform-order-system:dev`，或在 `k8s-worker1` 导入同名本地镜像。
2. 执行 `make env` 并等待 Helm 完成；确认 `business` 中 web-api、order-worker、load-gen、Nginx
   Running，初始化 Job Completed，`order-system` PrometheusRule 已创建。
3. 经 Nginx NodePort `30081` 调用 `POST /api/orders`，再调用 `GET /api/orders/<id>`；用临时容器查询
   `platform.orders`，确认事件最终变为 `COMPLETED`。检查密码只引用 Secret，不在输出中展开。
4. 在 Prometheus 验证 `rate(loadgen_requests_total[5m])`、`histogram_quantile(0.95, sum by (le) (rate(order_api_request_duration_seconds_bucket[5m])))`、
   `order_worker_consumer_lag_seconds` 和缓存命中率曲线；在 Grafana 创建或打开对应面板。
5. 执行 `kubectl scale deployment/order-worker -n business --replicas=0`；等待
   `OrderConsumerLagHigh` 在 Alertmanager firing，并确认 Alertmanager webhook 已推送。ticket 10
   已部署时，确认平台故障列表出现对应信号/故障。
6. 恢复 `order-worker --replicas=1`，确认告警 resolved、订单继续入库；再执行一次 `make env` 验证
   Helm 可重复部署且中间件 Secret 未被业务 chart 改写。

## Ticket 25 现场验收（待用户授权部署）

知识库 API、pgvector 迁移、混合检索、MCP 工具、SOP 注入、案例草稿和真实 UI 已在 `k8s-dev` 完成自动化验证；
未执行 `make deploy`，未改动 `k8s-ops` 或任何既有 VM。用户授权部署后按以下步骤验收：

1. 确认平台 PG 运行 `pgvector/pgvector:pg16`，迁移版本为 15，五篇内置 SOP 只在首次迁移插入；编辑一篇 SOP 后重启或迁移，确认用户修改不被覆盖。
2. 在知识库页分别用中文关键词、类型 / 标签 / 中间件过滤检索；配置 `EMBEDDING_*` 后确认条目变为 embedding ready，检索结果合并关键词与语义命中。
3. 停用或填错 embedding endpoint 后新建 / 更新条目，确认条目仍保存但 embedding failed；检索返回明确的“仅关键词”降级提示。
4. 在 diagnose 会话调用 `tools/list` 确认 `search_knowledge` 只读；调用后检查操作审计的发起者、参数、状态和结果摘要。
5. 关闭一个 CrashLoop 故障，点「沉淀为案例」，确认预填信号、诊断、处置和关联故障；编辑发布后重新触发同类故障。
6. 触发一键诊断，用假 LLM 捕获请求体或检查 Agent 运行上下文，确认 `kb_refs` 对应 SOP 正文已注入且超过 6000 字符时截断；最终 Agent 回答引用知识条目。
