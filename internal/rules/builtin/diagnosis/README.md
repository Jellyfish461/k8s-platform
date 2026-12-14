# 内置诊断规则

每个 `.yaml` 文件是一条规则。`platform` 启动或 `make seed-rules` 时按 `id`
upsert 到 PostgreSQL；`PLATFORM_RULES_DIR` 可追加挂载目录。

## 字段

- `id` / `name` / `cause` 必填；`id` 是 upsert 主键。
- `enabled` 可选，默认 `true`。
- `priority` 影响同置信度排序；数值越大越靠前。
- `match` 支持 `all`、`any`、`alertname`、`event_reason`、`labels`、
  `message_contains`、`target_type`、`check_item`、`change_within_minutes`
  和 `change_kind`；同一层级不能混用组合与叶子条件。变更条件只读取故障前
  时间窗内的 change_events，不把变更事件当作信号。
- `confidence` 取 0–1；`summary` 作为最高命中规则的诊断摘要。
- `steps[*].title` 必填；`remediation[*].description` 必填。
- 建议携带 `tool` 的写入处置必须保持默认高危审批；`kb_refs` 指向知识库 SOP。

## 内置规则

应用侧：CrashLoop、OOMKilled、镜像拉取、Deployment 副本不足。  
节点侧：NodeNotReady、DiskPressure。  
中间件与巡检：Kafka 消费延迟、MySQL 慢查询、Redis 内存、Nginx 配置校验。
