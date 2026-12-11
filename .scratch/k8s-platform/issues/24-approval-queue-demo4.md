# 24: 审批队列、发起处置、聊天审批卡片、白名单开关 → 演示 #4

**What to build:** 可控自治的闭环：审批队列页列出 pending_approval 操作（工具、参数、目标、发起者、关联故障 / 会话）；approver / admin 可批准或拒绝（拒绝必须填理由），**发起者 ≠ 审批者**由后端强制；批准后 platform 调 mcp-server 内部接口执行，操作状态变化（经 PG 通知）实时推到聊天工具卡片（“等待审批” → “已执行 / 已拒绝 / 失败”）与故障时间线；故障页 Agent 诊断的 remediation 提供“发起处置”按钮，经 platform API 创建操作进入审批；管理员设置页提供“低风险白名单自动执行”开关（默认关）与白名单（工具 + 参数模式），命中且开关开时直接执行并标记 `auto=true`。**演示 #4（终极剧本）**：给 web-api 注入错误环境变量 → CrashLoop → 故障 → 一键诊断定位 → 从 remediation 发起处置 → 审批 → 执行 → Agent 经 `get_operation` 看到结果 → 故障自动关闭。

**Blocked by:** 19, 23

**Status:** done

- [x] 演示 #4 在运维机部署形态下完整跑通，记录进 `docs/DEMO.md`
- [x] 发起者尝试审批自己的操作 → 403；viewer 无法审批；拒绝必须带理由
- [x] 批准后操作 executed，聊天卡片与时间线在 3 秒内更新；拒绝同理
- [x] 白名单开关默认关；开启并把某工具加入白名单后，匹配的操作自动执行且 `auto=true`，不匹配的仍进审批
- [x] 从 remediation 发起的操作携带故障关联与原诊断引用
- [x] 测试（API 缝）：发起者≠审批者、批准→执行→通知、拒绝、白名单开关两条；（MCP 缝）`get_operation` 反映最终状态
- [x] 若 09b 已完成：审批队列页、设置页、聊天工具卡片的审批状态从 mock 切到真实数据；否则做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-11 10:25 +08:00: claimed by /root at 2026-12-11 10:25 +08:00
- 2026-12-11 11:52 +08:00: Deployed `6ae923196233cabb89f7e23117d5b540a28619bb`; settings GET returned 200. Live approval `op-20261211-7a5b6e39` linked incident `inc-20261210-3f65456a` and diagnosis `diag-20261210-faa3b0ca`, rejected self-approval/viewer/missing-reason paths, then executed as `succeeded` with `auto=false`; incident timeline exposes the operation. Matching whitelist call `op-20261211-a58f8a27` executed with `auto=true`; unmatched call `op-20261211-f5539a68` stayed pending and was rejected. CI run `48705921453` is green, and the API suite covers PG notification plus tool-card `tool.finished` updates.
