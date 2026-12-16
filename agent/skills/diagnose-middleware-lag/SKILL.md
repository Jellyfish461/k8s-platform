---
name: diagnose-middleware-lag
description: 排查 Redis、Kafka、MySQL 或 Nginx 的延迟、慢查询、堆积和复制延迟。适用于从中间件目标和所属集群寻找证据时。
---

# 中间件延迟与堆积排查

1. 当前中间件目标已在上下文中，不要先调用 `get_incident` 或目标列表工具。
2. 用 `middleware_status` 读取目标状态、最近检查和采集摘要。
3. 按目标类型选择指标：
   - Redis：内存、连接数、复制延迟。
   - Kafka：消费组 lag、分区滞后。
   - MySQL：慢查询、连接数、复制延迟。
   - Nginx：请求量、错误率、上游延迟。
4. 用 `promql_query` 查询与当前故障时间窗一致的趋势，step 先用 `30s` 或 `1m`。
5. 用 `logql_query` 查询所属集群中对应 Pod 的错误日志，带上 namespace 和 pod。
6. 用 `k8s_get` 读取关键 Pod，核对重启、资源限制和当前状态；需要时用 `k8s_list` 查 Warning events。
7. 查看上下文中的最近变更，确认是否有配置、扩缩容或发布同时发生。
8. 两个独立证据指向同一目标/依赖后停止，调用 `submit_diagnosis`；不要枚举同类中间件。
