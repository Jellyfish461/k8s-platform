# 14: 拓扑抑制

**What to build:** 收敛的第二步——抑制：YAML 抑制规则描述“上游信号出现时压掉下游信号”（首条：`KubeNodeNotReady` → 抑制该节点上 Pod 的 `KubePod*` 告警）；平台通过 K8s API 把 Pod 映射到节点并缓存；被抑制的信号**仍记录**但标记 suppressed 并指向抑制者，不参与严重级别派生；故障详情以“已抑制”样式展示。验证方式：对 worker 执行 `kubectl cordon` + 停止 kubelet（或 `kubectl drain` 后制造节点 NotReady），观察该节点上 Pod 的告警被抑制。

**Blocked by:** 11, 12

**Status:** done

- [x] 节点 NotReady 期间，该节点上 Pod 的告警在故障中显示为已抑制，节点本身的告警保持可见且严重级别由它决定
- [x] 抑制规则以 YAML 定义并可 seed 更新；Pod→节点映射有缓存与失效策略
- [x] 表驱动单测：抑制匹配、非匹配、抑制者消失后新信号不再被抑制
- [x] 故障详情页区分正常/已抑制信号；`get_incident` 返回 suppressed 标记
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- 2026-12-09 19:10 +08:00: 实现完成。新增 `suppression_rules` 表（migration 00008）与独立 YAML 规则目录，`platform --seed-rules` 同时刷新诊断/抑制规则；内置“同节点 `KubeNodeNotReady` 抑制 `KubePod*` 告警”。抑制在信号落库后、规则诊断前执行，被抑制信号保留完整记录并写入 `suppressed_by` / `suppression_reason`，从严重级别派生与规则诊断证据中排除。抑制写入与严重级别重算在同一事务内完成，并重新校验上下游信号仍 active 且未被抑制；Pod→节点解析在成组前通过真实 K8s API 完成，缓存 2 分钟，未调度 Pod 不缓存，过期条目自动清理，并提供显式 `Invalidate`。
- 2026-12-09 19:10 +08:00: 真实链路验证。向 `k8s-worker2` 发送 `KubeNodeNotReady`（critical）与未带 node 的 podinfo Pod `KubePodNotReady`（critical），故障 `inc-20261209-4fb3a902` 中节点告警保持可见，Pod 告警 `suppressed=true`、`suppressed_by=sig-20261209-090f4a79`，MCP `get_incident` 返回相同标记；重复 Pod 告警后 `count=2`，验证重复信号路径正常。另以 `k8s-master` 节点 warning + coredns Pod critical 验证故障严重级别为 warning（`inc-20261209-bfc83c93`），证明被抑制信号不参与严重级别派生；恢复节点告警后新 Pod 信号保持 active 且未被旧抑制者抑制。按要求未 cordon / 停 kubelet，未改动既有 VM；使用真实 Alertmanager 等价 webhook 与真实 Pod API 映射完成验证。
- 2026-12-09 19:10 +08:00: 回归通过：`gofmt`、`go test -count=1 ./...`、`go vet ./...`、`go test -race -count=1 ./...`、OpenAPI 44 operations 校验、web typecheck/test/build、agent typecheck。
