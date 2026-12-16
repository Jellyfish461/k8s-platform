---
name: diagnose-crashloop
description: 排查 Pod CrashLoopBackOff 或反复重启。适用于从故障对象出发核对事件、退出原因、日志、配置和最近变更时。
---

# CrashLoopBackOff 排查

1. 从上下文中的 Pod 或工作负载开始，不要先调用 `get_incident`。
2. 用 `k8s_get` 读取 Pod，核对容器状态、最后一次退出码、重启次数和关联 events。
3. 用 `k8s_get` 读取所属 Deployment/StatefulSet，核对镜像、命令、环境变量来源、探针和挂载。
4. 有 Warning events 且尚未定位原因时，用 `k8s_list` 查该 namespace 的 events，并加上对象名或状态过滤。
5. 用 `logql_query` 查该 Pod 当前日志；若重启后没有日志，查前一个容器实例的退出提示。
6. 检查上下文中已给出的最近变更；需要更多细节时再调用 `get_incident`，不要重复查已经给出的变更。
7. 常见证据：
   - `CreateContainerConfigError` + 缺失的 ConfigMap/Secret 引用。
   - `OOMKilled` + 内存峰值或重启时间吻合。
   - 非零退出码 + 日志中的启动错误。
   - 探针失败 + events 中的 `Unhealthy`。
8. 两个独立证据指向同一原因后停止，调用 `submit_diagnosis`；不要枚举同类 Pod。
9. 修复建议只提交为待审批处置，不执行写操作。
