# 35: 审查收敛——作用域、护栏、运行时会话与闭环补齐

**What to build:** 收敛2026-12-15合并后两轮代码评审发现的问题，并把重复契约和浅层解析入口收回到单一来源。范围涵盖作用域与知识过滤、写入护栏与收敛判断、Agent会话和超时配置、通知与聊天作用域、处置定义引用、SOP分块，以及最终代码结构复核。

**Blocked by:** 无

**Status:** done

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- 只修既有ADR与spec要求的实现偏差，不重开ADR-0001～0011。
- 每个阶段先补外部可观察行为的测试，再修改实现。
- 不把内网地址、凭据或真实环境信息写进测试和证据。
- 完成后先跑lint，再跑全量测试；Docker/testcontainers不可用时记录阻塞，并运行所有无需Docker的替代检查。

## 阶段1 · 作用域、知识与契约结构

- [x] 删除没有真实适配器的 `store.Repository` 聚合interface
- [x] 所有读取工具共用目标解析入口；多集群歧义返回候选，唯一候选落为作用域
- [x] knowledge的target/environment同时存在时必须逐项匹配，正文、检索与详情遵循同一规则
- [x] Web写工具状态由生成的 `operationTools` 派生，删除三处硬编码集合
- [x] 补多集群歧义、组合知识作用域与Web派生测试

## 阶段2 · 安全与收敛正确性

- [x] 只读exec白名单拒绝会写文件的参数，包括 `sort -o` 与 `find -fprint*`
- [x] StatefulSet收敛按 `AvailableReplicas` 判断，不用 `ReadyReplicas` 代替
- [x] 两种行为都有表驱动单测覆盖

## 阶段3 · Agent runtime硬化

- [x] 会话保活键只包含稳定身份与模式，不因档案、态势卡、故障或页面实时上下文变化而销毁会话
- [x] 研究超时无效或空白时回退默认值，不产生 `NaN`
- [x] runtime测试覆盖稳定会话复用和研究超时回退

## 阶段4 · 闭环与UI缺口

- [x] 浏览器创建待审批操作时也发送待审批通知
- [x] 聊天可选择并切换目标与namespace，后续运行携带新作用域
- [x] Agent诊断的处置提议可携带处置定义ID，并能进入有效性评估
- [x] SOP按步骤标题分块，案例按复盘章节分块
- [x] 每项都有外部可观察测试

## 阶段5 · 验证与第二轮审查

- [x] 先跑 `make lint`
- [x] 再跑全量Go、Agent、Web测试与OpenAPI漂移检查
- [x] 有条件时跑严格端到端套件；无条件时记录准确阻塞
- [x] 以本轮开始前的main提交为固定点再跑一次Standards/Spec代码评审
- [x] 根据第二轮审查继续做高价值代码结构优化并复验

## 测试标准

- 作用域与知识隔离从platform HTTP与MCP协议面验证。
- exec护栏与StatefulSet收敛通过外部可观察结果和表驱动单测验证。
- Agent会话复用、超时回退通过runtime测试与假LLM脚本验证。
- 通知、聊天切换、处置定义与SOP分块从UI/HTTP/MCP契约验证。
- 第二轮评审仍保持Standards与Spec两轴独立。

## 范围外

- 不新增ADR；不改已有ADR的安全边界。
- 不部署到运维机，不修改任何VM、业务集群或既有环境。
- 不重构整个Agent运行编排或故障详情页；只做本票直接相关且低风险的module收口。

## Comments

- 2026-12-15: claimed by codex at 2026-12-15，按阶段实现并记录证据。
- 2026-12-15: 实现完成并收敛第二轮 Standards/Spec 发现：MCP 读取工具统一目标解析与候选返回；知识列表/Search/正文注入逐项匹配 target+environment；聊天作用域按页面→显式→故障→会话→唯一集群解析，并将解析后的作用域同步到页面上下文与 Agent 上下文；复用 pi 会话系统提示仅保留稳定模式/角色/规则/输出契约，作用域、故障、页面、知识、档案与态势卡逐轮注入；处置定义 ID 在诊断写回、浏览器创建与 MCP 执行前校验；exec 护栏拒绝 `sort -o` 捆绑短参数与 `find -fprint*` 等写文件参数；StatefulSet 收敛按 `AvailableReplicas`；待审批通知统一为共享事件；SOP 按步骤标题、案例按复盘章节分块。
- 2026-12-15: 结构收口：删除死代码 `store.Repository` 与旧 `ChunkKnowledge` 入口；Web 写工具集合由生成 `operationTools` 派生；Agent 会话键改名为 `modeKey`/`sessionModeKey`；ChatDrawer 测试走真实 `useAgentRun` 并断言 HTTP `startAgentRun` 请求体。
- 2026-12-15: 验证证据：WSL `k8s-dev` 内 Docker 可用（server 29.9.3）；`make lint` 通过；`node scripts/openapi-generate.mjs --check` 通过（61 operations 当前）；全量 `make test` 通过（Go 全部包含 `internal/e2e` 严格套件、demo 测试、Agent typecheck/contracts/runtime、Web 11 个测试文件 20 个测试）。未修改 `warden-dev` 或任何既有 VM，未提交改动。
