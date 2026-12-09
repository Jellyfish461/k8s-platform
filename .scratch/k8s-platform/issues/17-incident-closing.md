# 17: 告警恢复 → 自动关闭、手动关闭、复发开新

**What to build:** 故障生命周期的收尾：处理 Alertmanager 的 `resolved`（endsAt）把信号标记 resolved；故障内全部告警信号 resolved 且 10 分钟无新信号 → 故障自动 closed；用户可手动关闭并填写结论；关闭后同组再来信号 → 新故障并链接旧故障（11 已实现封口链接，这里补齐关闭态的行为）；故障列表按状态过滤，已关闭列表可查；详情页显示关闭方式与结论；“沉淀为案例”按钮存在但禁用（25 实现）。

**Blocked by:** 11

**Status:** done

- [x] 清理 06 的 chaos 后告警 resolved，故障在 10 分钟内自动关闭，详情显示“自动关闭”
- [x] 手动关闭需要填写结论，详情显示“手动关闭 + 结论”
- [x] 已关闭故障的同组新信号开新故障并链接旧故障
- [x] 列表页 open / diagnosed / closed 过滤正确；closed 故障不再接收新信号
- [x] API 缝测试覆盖三条路径；MCP 缝 `list_incidents` 按状态过滤
- [x] 若 09b 已完成：关闭 / 手动关闭 / 链接旧故障的界面从 mock 切到真实数据；否则做最小页面
## Comments

- 2026-12-09 21:45 +08:00: 实现迁移 `00010`、自动关闭 sealer、管理员/approver 手动关闭 API、关闭方式与结论展示、关闭态复发链接和 `list_incidents` 状态过滤。真实 E2E 验证自动关闭（`inc-20261209-613286d0`，automatic）、手动关闭（`inc-20261209-4ffec590`，manual，空结论返回 400）、同组复发开新故障并链接旧故障（`inc-20261209-7013b987` → `inc-20261209-4ffec590`）。`make lint`、`make test`、`make build`、Web production build 通过。

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
