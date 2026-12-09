# 12: Warning 事件接入与目标（cluster）

**What to build:** 第二种信号来源与多集群的目标抽象：目标注册表（kind=cluster：名称、kubeconfig 路径、Prometheus / Loki 地址）以迁移 seed 一个 `business` 集群，K8s 客户端工厂按目标创建客户端（集群外 kubeconfig）；用 client-go informer 监听事件，**只接 type=Warning**，按 reason + involvedObject 去重并同步 count 变化与 last_seen，持久化为信号（kind=event），进入收敛管道与告警成组；`get_events` 工具（namespace / pod、时间范围）。

**Blocked by:** 10, 02

**Status:** done

- [x] 06 的 CrashLoop 场景下，BackOff 等 Warning 事件作为信号出现并与同 workload 的 `KubePodCrashLooping` 告警归同一故障；Normal 事件不入库
- [x] 同一 Pod 反复 BackOff 只产生一条信号，count 随之增长
- [x] `get_events` 工具返回指定范围事件；鉴权与操作记录同 10
- [x] fake clientset 驱动的测试覆盖过滤、去重与 count 同步；API 缝测试覆盖事件与告警成组
- [x] 目标管理页能看到 `business` 集群及其连通状态（K8s API 可达 / 不可达）——若 09b 已完成则切到真实数据，否则做最小页面
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claimed by codex-root at 2026-12-09 17:03 +08:00
- 2026-12-09 17:45 +08:00: 实现与真实验收完成。新增 `00004_targets.sql`（seed `tgt-business`）与 `00005_event_raw_count.sql`；client-go 客户端工厂强制 kubeconfig context `k8s-business`；Warning informer 按 `target + reason + involvedObject UID` 生成 fingerprint，同步 `count` / `last_seen`，启动回看 `PLATFORM_EVENT_LOOKBACK`（默认 15m，必须为正）；同一 fingerprint 的 Event 对象重建时 count 继续累加。事件信号进入收敛管道，`get_events`（namespace / pod / from / to / limit）沿用内部 token / 会话 token 与操作审计。目标页的目标列表、详情、CRUD、连接测试与状态查询默认切到真实后端。真实环境验证：`tgt-business` status=`connected`（Kubernetes API v1.37.3+k3s1，约 1–7ms）；创建 `ticket12-e2e` CrashLoop 后，BackOff 信号仅 1 条且 count 从 3 增至 4，随后持续增长；同 workload 的 `KubePodCrashLooping` 告警进入同一故障 `inc-20261209-a79672dc`（事件信号 `sig-20261209-62ab1c54`、告警信号 `sig-20261209-dbff750c`）；Normal 事件未入库；手工创建同 fingerprint 的新 Event 对象（count=1）后 count 从 8 增至 9。MCP `get_events` 返回 business 的 BackOff 事件（total=1，count=9），operations 为 `get_events / system / succeeded`；无 token 与错误 token 均返回 401。测试：`go test -count=1 ./...`、`go vet ./...`、Web `tsc`/Vitest/Vite build、Agent `tsc`、OpenAPI `--check` 全部通过；新增 fake clientset 过滤/回看/count、`nextEventCount` 表驱动、target URL 凭据校验、client context、API 事件+告警成组测试。提交：`cb4e0f7`（tickets 10–12）与 `a5b6ef4`（收尾修复）。本地 `deploy/.env` 未配置 Prometheus / Loki URL，目标详情对应字段为空；compose 部署时由运维机 `.env` 注入。本轮未部署到 `k8s-ops`；MCP 仍为自实现 JSON-RPC 子集，官方 Go MCP SDK 迁移未纳入本 ticket。
