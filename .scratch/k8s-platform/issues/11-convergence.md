# 11: 收敛——去重、成组、封口、严重级别

**What to build:** 把“一对一故障”变成真正的收敛：去重（Redis 中 fingerprint → 首见/次数，TTL 等于去重窗口，默认 5 分钟；命中则更新 last_seen 与 count 而不新建信号）；成组（group_key 由 namespace / workload / node 共享决定，窗口 3 分钟内的相关信号归同一 open 故障）；封口（故障空闲 10 分钟后 sealed，之后同组新信号开新故障并链接旧故障）；严重级别派生为故障内信号最高级；全部参数可配置；`make fake-alert` 支持脚本化场景（重复告警、相关告警、空闲后复发）；故障详情显示信号次数与 group_key。

**Blocked by:** 10

**Status:** done

- [x] 同一 fingerprint 在窗口内发 N 次 → 一条信号 count=N，last_seen 更新；窗口过后再来 → 新信号并归入同组（或新）故障
- [x] 共享 workload 的告警与事件（事件来自 12，可先用两条告警验证）在窗口内归同一故障；严重级别 = 最高级
- [x] 故障空闲超过封口窗口后再来同组信号 → 新故障，`links_to_previous` 指向旧故障
- [x] 三个窗口与级别映射在配置中可改，默认值与 `docs/DESIGN.md` §5.1 一致
- [x] Redis 中只有窗口状态：清空 Redis 后，已有故障与信号不受影响（用测试证明）
- [x] 表驱动单测覆盖去重/成组/封口/级别决策；API 缝测试覆盖 fake-alert 场景的端到端结果
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claimed by codex-root at 2026-12-09 16:05 +08:00
- 2026-12-09 16:45 +08:00: 聚合收敛完成。新增 `internal/convergence/`（可配置窗口、严重级别映射/顺序/默认值、Redis 窗口缓存、从 PG 回退重建、后台封口器），扩展 `internal/store` 的故障/信号事务与管理查询；`make fake-alert SCENARIO=single|repeat|related|recurrence` 可复现四类场景。已用短窗口真实 PG/Redis 验证：重复告警同一信号 `count=3`、相关告警同一故障且级别升为 critical、清空 Redis 后重复告警仍命中同一信号 `count=2`、封口后复发创建新故障并链接旧故障；随后恢复本地 platform 默认窗口。`go test ./...`、`go vet ./...`、Web `tsc`/Vitest/Vite build、Agent `tsc`、OpenAPI 生成检查均通过。尚未提交、推送或在 `k8s-ops` 部署本轮新镜像。
