# 规则 YAML 字段说明

诊断规则放在 `internal/rules/builtin/diagnosis/`，一份 YAML 对应一条规则。platform 每次启动会把全部 YAML upsert 到 PostgreSQL 的 `rules` 表（按 `id` 覆盖，原始 YAML 也保存在 `rules.yaml` 列），因此新增规则只需要新增 YAML 并重新 seed / 重启，不需要改 Go 代码。设置 `PLATFORM_RULES_DIR` 指向一个额外目录时，platform 会在内置规则之后继续 upsert 该目录中的 YAML，同名 `id` 以后加载的为准；运维机上把该目录挂进容器即可扩展规则。

不重启服务也可以只重新 seed：本地 `go run ./cmd/platform --seed-rules`，运维 compose 栈 `make seed-rules`。该命令只要求 `PLATFORM_DATABASE_URL`，会执行迁移并加载内置规则与 `PLATFORM_RULES_DIR`。

## 完整示例

```yaml
# 规则 ID：必填，全局唯一，seed 时作为 upsert 主键。
id: example-rule
# 规则名称：必填，展示用短名称。
name: 示例规则
# 规则说明：可选，给维护者看的用途说明。
description: 说明这条规则覆盖什么场景。
# 是否启用：可选，默认 true；false 时保留规则但不参与求值。
enabled: true
# 排序优先级：可选，默认 0；confidence 相同时 priority 大的根因候选靠前。
priority: 100
# 匹配条件：必填。对故障内每条信号分别求值，任意一条信号命中即规则命中。
match:
  # all：所有子条件必须命中；可与 any 嵌套，但同一层不能同时写 all 和 any。
  all:
    # alertname：告警名集合；标量或列表均可。
    - alertname: [KubePodCrashLooping]
    # labels：标签等值条件；键和值都必须非空，同一叶子内多个标签是 AND。
    - labels:
        namespace: business
  # any：任一子条件命中即可。
  # any:
  #   - event_reason: [BackOff, CrashLoopBackOff]
  #   - message_contains: [restarting failed container]
  #   - target_type: [cluster]
  #   - check_item: [disk_usage]
# 根因候选标题：必填。
cause: 示例根因候选
# 置信度：必填，0–1；多命中时按它降序排序。
confidence: 0.8
# 诊断摘要：可选；最高置信度规则的 summary 作为整份规则诊断摘要。
summary: 示例诊断摘要。
# 排查步骤：可选；按数组顺序展示，状态固定为 skipped（规则不执行动作）。
steps:
  - title: 第一步标题
    detail: 可选的步骤说明
# 处置建议：可选；description 必填，title 省略时用 description。
remediation:
  - title: 建议标题
    description: 建议正文
    # tool/params/risk 用于未来接入执行器的规则；只读 tool 的 risk 写 read，
    # 写入 tool 的 risk 写 write / high_risk 且 requires_approval 必须为 true。
    # tool: restart_workload
    # params:
    #   namespace: business
    # risk: high_risk
    # requires_approval: true
# 关联知识条目：可选；展示为 kb_refs，供后续 Agent 诊断引用 SOP。
kb_refs:
  - SOP-Example
# 集群范围：可选；不写表示全局规则。
# target_id 只在该集群目标的故障上求值；environment 与目标档案的环境标签匹配才求值；
# 两者同时写时都必须匹配。
scope:
  target_id: tgt-business
  environment: prod
```

## 匹配语义

- 一个 `match` 节点只能是「组」（`all` 或 `any`）或「叶子条件」二选一，不能混写。
- 叶子条件 `alertname`、`event_reason`、`message_contains`、`target_type`、`check_item`、`labels` 之间是 AND。
- `alertname` 匹配告警名（信号缺失时取 `signal.name`）；`event_reason` 匹配事件 reason。
- `message_contains` 匹配信号 message 的子串，列表内任一子串命中即可；常用于区分同 reason 的不同事件。
- `target_type` 与 `check_item` 从信号标签读取，供后续巡检发现使用（例如 `target_type=cluster`、`check_item=disk_usage`）。
- 平台会自动把 `namespace` / `workload` / `node` / `pod` / `target_id` 补进匹配标签，因此规则可以直接写这些 label。
- `scope` 在匹配之前过滤规则：未写表示全局；写 `target_id` 只对故障所属目标生效；写 `environment` 时按目标档案里的环境标签匹配。
- 零命中时平台仍写一条 source=rules 的兜底诊断（原因未知 + 通用排查步骤），并把故障状态推进到 `diagnosed`。
