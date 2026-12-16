---
name: diagnose-pvc
description: 排查 PVC 接近写满、挂载失败或 Pod 因存储问题无法启动。适用于核对 PVC、Pod 事件、容量和写入进程时。
---

# PVC 存储问题排查

1. 从上下文中的 PVC、Pod 或故障对象开始，不要先调用 `get_incident`。
2. 用 `k8s_get` 读取 PVC，核对 `phase`、容量、访问模式、StorageClass 和 events。
3. 用 `k8s_list` 查该 namespace 的 Warning events，重点看挂载、调度、绑定和磁盘压力。
4. 用 `k8s_get` 读取使用该 PVC 的 Pod，核对挂载点、容器状态和退出原因。
5. 用 `logql_query` 查相关 Pod 日志，寻找 ENOSPC、write error 或写入任务提示。
6. 若有容量指标模板，用 `promql_query` 核对存储使用趋势，时间范围覆盖故障发生前。
7. 查看了上下文中最近一小时变更后，再判断是容量增长、挂载配置还是注入任务造成。
8. 两个独立证据指向同一 PVC/Pod 后停止，调用 `submit_diagnosis`；不要遍历全部 PVC。
