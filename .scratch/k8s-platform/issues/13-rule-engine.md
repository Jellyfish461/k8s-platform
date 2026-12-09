# 13: 规则引擎与规则诊断

**What to build:** 不依赖 LLM 的第一层诊断：规则以 YAML 存 PG（迁移从文件 seed），结构为 match（alertname 集合 / label 条件 / event reason / 目标类型 + 检查项，支持 all / any）→ cause、confidence、steps、remediation、kb_refs；故障创建与每条新信号到达时求值；多命中按 confidence 排序产出规则诊断（source=rules）；零命中产出“原因未知 + 通用排查步骤”的兜底诊断，保证每个故障始终有诊断；故障状态因诊断存在变为 diagnosed。首批 3–5 条规则：应用 CrashLoop、OOMKilled、Node NotReady、Deployment 副本不足。故障详情页展示根因候选、置信度、步骤与处置建议；`get_incident` 返回同一诊断。

**Blocked by:** 10

**Status:** ready-for-agent

- [ ] 06 的 CrashLoop 告警 + BackOff 事件触发“应用 CrashLoop”规则，故障详情与 `get_incident` 都显示根因候选（含 confidence）与步骤
- [ ] 不匹配任何规则的故障显示兜底诊断，状态为 diagnosed
- [ ] 新增一条规则只需加一份 YAML 并重新 seed，不需要改代码
- [ ] 表驱动单测覆盖 all/any 匹配、label 条件、排序与零命中；API 缝与 MCP 缝各一条断言诊断存在
- [ ] 规则文件有注释说明每个字段，后续 ticket 可照抄扩展
- [ ] 若 09b 已完成：故障详情的诊断区块从 mock 切到真实规则诊断；否则按本 ticket 原样展示
## Comments

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
