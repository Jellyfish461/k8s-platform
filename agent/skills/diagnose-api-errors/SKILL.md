---
name: diagnose-api-errors
description: 排查 API 5xx、连接失败、超时或错误率升高。适用于围绕入口工作负载、依赖和最近变更收集证据时。
---

# API 错误排查

1. 从上下文中的工作负载、Pod 或入口对象开始，不要先调用 `get_incident`。
2. 用 `k8s_get` 读取 API 工作负载和关键 Pod，核对外部状态、容器状态、端口和 events。
3. 用 `promql_query` 查询请求错误率、延迟、CPU/内存和重启趋势，时间范围覆盖故障窗口。
4. 用 `logql_query` 查 API Pod 的错误日志，先看重复模式，再展开最相关模式。
5. 用 `k8s_list` 查该 namespace 的 Warning events，排除调度、探针、配置和镜像问题。
6. 查看上下文中的最近变更；若指向配置或发布，用 `k8s_get` 核对当前 Deployment/ConfigMap。
7. 判断是否需要查看下游依赖；只查故障对象直接依赖，不要枚举全部服务。
8. 两个独立证据指向同一工作负载或依赖后停止，调用 `submit_diagnosis`。
9. 重启、回滚或扩缩容只作为待审批处置提交，不直接执行。
