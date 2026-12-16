---
name: diagnose-hpa
description: 排查 HPA 不扩缩容、副本数异常或指标不可用。适用于核对 HPA 状态、目标工作负载、指标和事件时。
---

# HPA 排查

1. 从上下文中的 HPA、工作负载或故障对象开始，不要先调用 `get_incident`。
2. 用 `k8s_list` 列出 `horizontalpodautoscalers`，或用 `k8s_get` 读取上下文给出的 HPA。
3. 核对 HPA 的 `scaleTargetRef`、当前副本数、最小/最大副本数、目标指标和 `conditions`。
4. 用 `k8s_get` 读取目标 Deployment/StatefulSet，核对实际副本数是否与 HPA 状态一致。
5. 用 `k8s_list` 查该 namespace 的 Warning events，重点看 `FailedGetResourceMetric`、`FailedComputeMetricsReplicas` 和扩容失败。
6. 按 HPA 引用的指标，用 `promql_query` 核对对应指标是否存在且时间范围覆盖故障窗口。
7. 查看上下文已有变更，确认是否刚修改 HPA、资源 requests 或 workload 名称。
8. 两个独立证据指向同一原因后停止，调用 `submit_diagnosis`；不要枚举全部 HPA。
