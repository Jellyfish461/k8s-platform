---
name: diagnose-oom
description: 排查 OOMKilled 或容器内存反复触顶。适用于核对 Pod 退出原因、内存限制、指标峰值和最近变更时。
---

# OOMKilled 排查

1. 从上下文中的 Pod/工作负载开始，不要先调用 `get_incident`。
2. 用 `k8s_get` 读取 Pod，确认 `lastState.terminated.reason` 是否为 `OOMKilled`，记录退出码与重启次数。
3. 用 `k8s_get` 读取所属 Deployment/StatefulSet，检查容器 `resources.requests/limits.memory` 与启动命令。
4. 用 `promql_query` 查询该 Pod/容器的内存使用趋势，时间范围覆盖重启前，step 从 `30s` 或 `1m` 开始。
5. 对比内存峰值与容器 limit，核对重启时间；不要重复查询同一时间范围。
6. 用 `logql_query` 查重启前日志；若日志里有内存分配、大批量处理或加载错误，将其作为第二条证据。
7. 查看上下文中最近一小时变更，重点看镜像、启动参数、并发配置和内存 limit 是否刚变化。
8. 两个独立证据指向同一对象后停止，调用 `submit_diagnosis`；不要遍历同类 Pod。
9. 调整 limit 或配置的修复只作为待审批处置提交。
