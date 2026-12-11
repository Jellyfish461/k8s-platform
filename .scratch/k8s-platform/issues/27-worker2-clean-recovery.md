# 27: worker2 clean install 后按序恢复环境

**What to build:** 用户已明确授权在 ticket 21 完成后恢复 clean install 快照恢复的 `k8s-worker2`。先检查 worker2 可达性与当前集群成员状态，再重新安装/重加入业务 k3s 节点；确认节点 Ready 后恢复 ticket 04 monitoring 栈与 ticket 05 middleware 栈，最后重新验证 ticket 20 迷你订单系统与 ticket 21 四类中间件目标。全过程不得修改 `warden-dev`，不得打印或提交凭据与内网地址。

**Blocked by:** 21

**Status:** done

- [x] worker2 重新加入 `k8s-business` 集群并 Ready
- [x] monitoring 栈恢复：Prometheus、Loki、Grafana、Alertmanager 正常
- [x] middleware 栈恢复：MySQL、Redis、Kafka、Nginx 正常，Secret 可读
- [x] ticket 20：`make env` 后订单系统 Running，订单经 Nginx 入库，指标/告警链路可查
- [x] ticket 21：四类中间件目标真实测试连接与状态验收通过，Nginx 坏配置失败路径可读
## Comments

- 2026-12-10 10:10 +08:00: 用户明确授权“按顺序恢复，就在 21 完成之后”。ticket 21 已推送，进入本工单。
- 2026-12-10 11:20 +08:00: worker2 Ready；worker1 未用镜像/包缓存/日志清理后可用空间约 1.1 GiB，DiskPressure=False。Grafana PVC 重建并 Bound；kube-state-metrics 改用 DaoCloud 镜像源并 Ready；Prometheus/Loki/Alertmanager/Grafana 正常。middleware 四类 Secret 可读、目标验收通过；业务 worker 已恢复 1 副本。
- 2026-12-11 11:52 +08:00: Read-only recheck after console blackout: SSH reachable, `k3s-agent` active, node Ready, Memory/Disk/PID pressure all false, business/middleware/monitoring workload pods Running, and no recent k3s-agent warning journal entries. Root disk usage is about 82%; monitor before cleanup. Console-only symptom requires VM console/display follow-up, but no VM changes were made.
