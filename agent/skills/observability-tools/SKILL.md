---
name: observability-tools
description: 使用 promql_query 与 logql_query 读取指标和日志。适用于确认内存、CPU、重启、延迟或应用错误日志时。
---

# 指标与日志只读工具

先检查上下文里的指标模板、故障信号和已有证据，再决定是否查询。

- 指标：`promql_query`
  - 必填 `query`、`start`、`end`、`step`；时间统一用 RFC3339，例如 `2026-12-14T00:00:00Z`。
  - 示例：`{"query":"rate(container_cpu_usage_seconds_total[5m])","start":"2026-12-14T00:00:00Z","end":"2026-12-14T00:10:00Z","step":"30s"}`。
  - 返回 `series`，重点看标签、峰值、趋势和异常时间点。
  - 超时提示缩小时间范围或降低 step 时，按提示缩小一次，不要原样重查。
- 日志：`logql_query`
  - 必填 `query`、`start`、`end`；可加 `namespace`、`pod`、`container`、`limit`。
  - 示例：`{"query":"{namespace=\"business\"}","namespace":"business","pod":"checkout-api-1","start":"2026-12-14T00:00:00Z","end":"2026-12-14T00:10:00Z","limit":200}`。
  - 返回 `total_entries`、`patterns` 和样例；先看重复模式，再用 `pattern` 精确展开一次。
  - 超时提示缩小时间范围或增加 namespace/pod 过滤时，按提示缩小一次。
- Kubernetes events 不属于日志，请用 `k8s_list` 的 `kind=events`。
- 一个指标异常和一个日志/事件证据指向同一对象即可停止，不要遍历同类对象。
