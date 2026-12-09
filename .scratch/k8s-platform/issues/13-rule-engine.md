# 13: 规则引擎与规则诊断

**What to build:** 不依赖 LLM 的第一层诊断：规则以 YAML 存 PG（迁移从文件 seed），结构为 match（alertname 集合 / label 条件 / event reason / 目标类型 + 检查项，支持 all / any）→ cause、confidence、steps、remediation、kb_refs；故障创建与每条新信号到达时求值；多命中按 confidence 排序产出规则诊断（source=rules）；零命中产出“原因未知 + 通用排查步骤”的兜底诊断，保证每个故障始终有诊断；故障状态因诊断存在变为 diagnosed。首批 3–5 条规则：应用 CrashLoop、OOMKilled、Node NotReady、Deployment 副本不足。故障详情页展示根因候选、置信度、步骤与处置建议；`get_incident` 返回同一诊断。

**Blocked by:** 10

**Status:** done

- [x] 06 的 CrashLoop 告警 + BackOff 事件触发“应用 CrashLoop”规则，故障详情与 `get_incident` 都显示根因候选（含 confidence）与步骤
- [x] 不匹配任何规则的故障显示兜底诊断，状态为 diagnosed
- [x] 新增一条规则只需加一份 YAML 并重新 seed，不需要改代码
- [x] 表驱动单测覆盖 all/any 匹配、label 条件、排序与零命中；API 缝与 MCP 缝各一条断言诊断存在
- [x] 规则文件有注释说明每个字段，后续 ticket 可照抄扩展
- [x] 若 09b 已完成：故障详情的诊断区块从 mock 切到真实规则诊断；否则按本 ticket 原样展示
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
- claimed by codex-root at 2026-12-09 17:50 +08:00
- 2026-12-09 17:58 +08:00: 实现完成。
  - 新增迁移 `00006_rules_diagnoses.sql`（`rules` / `diagnoses`）；platform 启动时从 `internal/rules/builtin/diagnosis/*.yaml` seed，可选 `PLATFORM_RULES_DIR` 追加或覆盖外部 YAML。
  - `internal/rules` 支持 all/any、alertname、labels、event_reason、target_type、check_item；多命中按 confidence / priority 排序，零命中生成“原因未知 + 通用排查步骤”兜底诊断。
  - 收敛在故障创建与每条新信号落库后同步求值，写 `diagnoses(source=rules)` 并把 `open` 故障推进为 `diagnosed`；重复信号会刷新同一份规则诊断与证据。
  - `GET /api/v1/incidents/{id}` 与 MCP `get_incident` 返回同一份诊断；详情页复用现有 `detail.diagnoses` 区块，无需改前端。
  - 真实 E2E：business 中临时 Deployment `ticket13-e2e` 产生 BackOff 事件，生成 `inc-20261209-4f101353`，status=`diagnosed`；根因“Pod 容器反复退出，触发 CrashLoopBackOff” confidence=0.82，含 3 条步骤、2 条处置建议与 `SOP-CrashLoop`；MCP `get_incident` 返回同一诊断。
  - KubePodCrashLooping 告警也命中同一规则；ticket 12 旧故障 `inc-20261209-a79672dc` 的规则诊断 evidence 同时包含告警与事件（该故障是本地测试数据）。
  - 兜底 E2E：`Ticket13FallbackAlert` 在 `ticket13-unknown` 生成 `inc-20261209-a720551a`，status=`diagnosed`，`root_causes=[]`，含 4 条通用步骤。
  - 规则扩展 E2E：向 `PLATFORM_RULES_DIR` 新增一份 YAML 并重启后 seed count=5，`Ticket13ExtraRuleAlert` 命中临时规则（confidence=0.99）；验证后已删除临时规则与测试故障。
  - 校验：`go test -count=1 ./...`、`go vet ./...`、web `pnpm typecheck/test/build`、agent `pnpm typecheck`、`node scripts/openapi-generate.mjs --check`（44 operations）全绿。
  - 清理：临时 Deployment 已删除，business 仅剩 podinfo；本地 platform / mcp-server 已用新二进制重启。
- 2026-12-09 18:22 +08:00: 收尾审查与复验完成。
  - 新增 `00007_rule_yaml.sql` 保存原始规则 YAML；本地库已迁移到 version 7，4 条内置规则均有非空 YAML。
  - `platform --seed-rules` 独立执行成功：迁移到 7、seed count=4；`make seed-rules` 可在不重启服务时刷新规则。
  - 启动 Backfill 复验：删除本地测试故障 `inc-20261209-a720551a` 的规则诊断后重启，日志显示 `diagnosis backfill complete count=1`，API 恢复为 `diagnosed` 且返回兜底诊断。
  - 审查修复：诊断刷新失败向收敛调用方返回；resolved 信号按其 `incident_id` 刷新诊断；suppressed 信号不参与规则匹配；重复信号只更新同一条 `(incident_id, source)` 诊断并保留 `created_at`。
  - 最终校验：`gofmt`、`go test -count=1 ./...`、`go vet ./...`、web `pnpm typecheck/test/build`、agent `pnpm typecheck`、OpenAPI 44 operations 一致性检查全部通过。
