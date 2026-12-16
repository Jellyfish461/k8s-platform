---
name: middleware-tools
description: 使用 middleware_status 读取 Redis、Kafka、MySQL 或 Nginx 的只读状态。适用于中间件故障和所属集群关联排查时。
---

# 中间件只读工具

当前目标及所属集群已在运行上下文中，先读上下文，不要调用已下线的列表工具。

- 中间件状态：`middleware_status`
  - 参数：`{"target_id":"目标 ID"}`；会话作用域已确定目标时可省略。
  - 返回目标状态、最近检查时间、采集指标和问题摘要。
  - 先看是否有采集失败、连接失败、延迟、慢查询、复制延迟或消息堆积。
- 关联集群对象：使用 `k8s_get`、`k8s_list`，通常传所属集群的目标 ID 与对应 namespace。
- 关联指标：使用 `promql_query`，只查询上下文指标模板中与当前中间件类型相关的 key。
- 关联日志：使用 `logql_query`，优先带 namespace、pod 和时间范围。
- 目标定义、指标模板和处置定义已经在第一条消息中，不需要调用工具获取。
- 两个独立证据指向同一对象或依赖关系后停止调查，调用 `submit_diagnosis` 提交结论。
