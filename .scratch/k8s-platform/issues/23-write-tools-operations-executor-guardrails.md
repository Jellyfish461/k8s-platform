# 23: 写入工具、操作生命周期、执行器与护栏

**What to build:** 让平台“能动手”但被约束：`mcp-server` 新增写入工具 `scale_workload`、`restart_workload`、`delete_pod`、`rollback_workload`、`exec_in_pod`，全部标注 `destructiveHint` 并声明 high_risk；写入调用立即创建 pending_approval 操作并返回 `{operation_id, status}`；Operation 状态机完整实现（只读 executing → succeeded / failed；高危 pending_approval → approved / rejected → executing → succeeded / failed）；**护栏**：受保护命名空间 `kube-system`、`monitoring` 硬编码，写入工具对它们的调用在创建操作前即被拒绝且不可被审批绕过；`mode=diagnose` 的会话 token 调用写入工具一律拒绝（19 已建机制，这里覆盖全部真实写入工具）；mcp-server 内的执行器负责真正执行（client-go），执行前二次校验护栏；`get_operation` 工具；操作列表 API；与故障关联的操作出现在故障时间线。

**Blocked by:** 10, 12

**Status:** done

- [x] 五个写入工具在 tools/list 中可见并带 destructiveHint；调用后立即返回 operation_id，操作状态 pending_approval，故障时间线出现“待审批”条目
- [x] 对 `kube-system` / `monitoring` 的写入调用被立即拒绝，不创建操作，返回可读原因；审批接口对这类操作 id 不存在
- [x] `mode=diagnose` 的会话调用任一写入工具被拒绝并记录失败操作
- [x] 内部触发执行接口（供 24 调用）执行成功 / 失败都写回结果；执行前护栏二次校验有测试（操作创建后目标命名空间被改为受保护的情况）
- [x] `get_operation` 返回状态、结果摘要、发起者；操作列表 API 可按工具 / 状态 / 发起者 / 时间过滤
- [x] 表驱动单测覆盖状态机全部合法与非法迁移；MCP 缝测试覆盖每条护栏规则、每条拒绝路径
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-10 22:09 +08:00: claimed by /root/ticket23_impl
- 2026-12-10 23:02 +08:00: Live acceptance passed. Five destructive tools expose `destructiveHint=true`; protected-namespace and diagnose-mode writes create zero operations or a persisted failed operation; chat write `op-20261210-8df91e45` was approved and executed to `succeeded`, setting `business/podinfo` replicas to 1/1. Also fixed incident-operation scanning after migration 00014 and corrected runtime `PLATFORM_MCP_URL` to use the compose service name.
