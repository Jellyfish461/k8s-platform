# 12: Warning 事件接入与目标（cluster）

**What to build:** 第二种信号来源与多集群的目标抽象：目标注册表（kind=cluster：名称、kubeconfig 路径、Prometheus / Loki 地址）以迁移 seed 一个 `business` 集群，K8s 客户端工厂按目标创建客户端（集群外 kubeconfig）；用 client-go informer 监听事件，**只接 type=Warning**，按 reason + involvedObject 去重并同步 count 变化与 last_seen，持久化为信号（kind=event），进入收敛管道与告警成组；`get_events` 工具（namespace / pod、时间范围）。

**Blocked by:** 10, 02

**Status:** ready-for-agent

- [ ] 06 的 CrashLoop 场景下，BackOff 等 Warning 事件作为信号出现并与同 workload 的 `KubePodCrashLooping` 告警归同一故障；Normal 事件不入库
- [ ] 同一 Pod 反复 BackOff 只产生一条信号，count 随之增长
- [ ] `get_events` 工具返回指定范围事件；鉴权与操作记录同 10
- [ ] fake clientset 驱动的测试覆盖过滤、去重与 count 同步；API 缝测试覆盖事件与告警成组
- [ ] 目标管理页能看到 `business` 集群及其连通状态（K8s API 可达 / 不可达）——若 09b 已完成则切到真实数据，否则做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claimed by codex-root at 2026-12-09 17:03 +08:00
