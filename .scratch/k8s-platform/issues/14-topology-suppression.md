# 14: 拓扑抑制

**What to build:** 收敛的第二步——抑制：YAML 抑制规则描述“上游信号出现时压掉下游信号”（首条：`KubeNodeNotReady` → 抑制该节点上 Pod 的 `KubePod*` 告警）；平台通过 K8s API 把 Pod 映射到节点并缓存；被抑制的信号**仍记录**但标记 suppressed 并指向抑制者，不参与严重级别派生；故障详情以“已抑制”样式展示。验证方式：对 worker 执行 `kubectl cordon` + 停止 kubelet（或 `kubectl drain` 后制造节点 NotReady），观察该节点上 Pod 的告警被抑制。

**Blocked by:** 11, 12

**Status:** ready-for-agent

- [ ] 节点 NotReady 期间，该节点上 Pod 的告警在故障中显示为已抑制，节点本身的告警保持可见且严重级别由它决定
- [ ] 抑制规则以 YAML 定义并可 seed 更新；Pod→节点映射有缓存与失效策略
- [ ] 表驱动单测：抑制匹配、非匹配、抑制者消失后新信号不再被抑制
- [ ] 故障详情页区分正常/已抑制信号；`get_incident` 返回 suppressed 标记
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
