---
name: k8s-tools
description: 使用 k8s_get 与 k8s_list 读取 Kubernetes 对象、相关 Pod 和事件。适用于检查工作负载、Pod、节点、PVC、HPA、ConfigMap 或 events 时。
---

# Kubernetes 只读工具

故障上下文已经包含起始对象，不要先调用 `get_incident`。

- 读取单个对象及关联信息：`k8s_get`
  - 必填 `kind`、`name`；namespaced 资源还要传 `namespace`。
  - 例如 `{"namespace":"business","kind":"Deployment","name":"checkout-api"}`。
  - 返回 `resource`、`related_pods`、`events`；先看状态、条件、容器状态和 events。
- 列出一类资源或读取真实 Kubernetes events：`k8s_list`
  - 必填 `kind`；namespaced 资源传 `namespace`。
  - 例如 `{"kind":"pods","namespace":"business","status":"CrashLoopBackOff"}`。
  - 事件用 `{"kind":"events","namespace":"business","status":"Warning"}`。
  - 返回 `{kind, namespace, total, items}`，每行是紧凑摘要。
- 常用 kind：`pods`、`deployments`、`statefulsets`、`daemonsets`、`services`、
  `configmaps`、`persistentvolumeclaims`、`nodes`、`events`、`horizontalpodautoscalers`。
- 常见简写：`pod`、`deploy`、`pvc`、`svc`、`node`、`hpa`、`ev`。
- 目标已由会话作用域确定，通常不需要传 `target_id`。
- 先看返回中的 `status`、`reason`、`message`、重启次数、节点和事件时间；不要重复查询同一结果。
- 工具不读取 Secret，也不要尝试绕过。
