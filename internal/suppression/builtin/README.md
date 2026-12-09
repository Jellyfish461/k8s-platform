# 内置拓扑抑制规则

每个 `.yaml` 文件是一条抑制规则。`platform` 启动时或执行 `platform --seed-rules`
（运维栈 `make seed-rules`）时，会按 `id` upsert 到 PostgreSQL 的
`suppression_rules` 表，原始 YAML 保存在 `suppression_rules.yaml` 列。

## 字段

- `id`：必填，全局唯一，也是 upsert 主键。
- `name`：必填，规则名称。
- `description`：可选，维护者说明。
- `enabled`：可选，默认 `true`；`false` 时保留规则但不参与求值。
- `priority`：可选，多条规则同时命中时数值越大越先采用。
- `trigger`：必填，匹配“上游”信号。
- `target`：必填，匹配“下游”信号。
- `scope`：必填，目前只支持 `node`。
- `reason`：必填，写入信号的 `suppression_reason`。

## 匹配条件

`trigger` 与 `target` 共用同一套匹配语法：

- `all`：子条件全部命中。
- `any`：任一子条件命中。
- `alertname`：告警名精确匹配（仅 `kind=alert`）。
- `alertname_prefix`：告警名前缀匹配（仅 `kind=alert`）。
- `event_reason`：Kubernetes 事件 reason 精确匹配（仅 `kind=event`）。
- `kind`：信号类型 `alert` / `event` / `finding`。
- `labels`：信号标签等值匹配；告警的 `alertname`、事件的 `event_reason`、信号的
  `node` / `namespace` / `workload` / `pod` 也可直接作为 label 匹配。

同一层级内，各字段是 AND；`all` / `any` 与叶子字段不能混用。

## 求值语义

1. 只在故障内查找 `status=active` 且本身未被抑制的上游信号。
2. 上游信号命中 `trigger`、下游信号命中 `target`，且满足 `scope` 关系时，下游信号
   被标记 `suppressed=true`。
3. `suppressed_by` 指向上游信号的 ID，`suppression_reason` 取规则的 `reason`。
4. 被抑制信号仍完整入库，但不参与故障严重级别派生和规则诊断。
5. 上游信号恢复后，已有的抑制记录保留；之后到达的新信号不会再被该信号抑制。

## Pod → Node 映射

告警没有 `node` 标签但带 `pod` / `namespace` 时，收敛层通过 Kubernetes API 解析
Pod 所在节点，并缓存结果（默认 2 分钟 TTL）。仅缓存已调度到节点的 Pod；未调度 Pod、
过期条目不会留在缓存中，`PodResolver.Invalidate` 可显式失效单个 Pod。解析发生在
成组之前，因此 Pod 告警能够与同节点的上游故障归入同一故障。

## 扩展

新增规则只需复制 YAML、修改 `id` 后重新 seed；设置
`PLATFORM_SUPPRESSION_RULES_DIR` 可追加或覆盖挂载目录中的外部规则，不需要改 Go 代码。
