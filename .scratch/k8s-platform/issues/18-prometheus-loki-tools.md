# 18: Prometheus / Loki 查询工具与日志面板

**What to build:** 可观测查询门面（不落盘、实时查）：目标（cluster）配置中含 Prometheus 与 Loki 地址；`mcp-server` 提供 `query_metrics`（PromQL、start/end/step）与 `query_logs`（LogQL、namespace / pod / 时间范围、条数上限）两个只读工具，带超时与结果截断；platform 提供按故障作用域的代理接口（故障内 workload × 故障时间窗）；故障详情页新增“相关日志”与“关键指标”两个面板（默认时间窗为故障打开前后 30 分钟，可调）。

**Blocked by:** 10, 04

**Status:** done

- [x] 从故障详情点开“相关日志”能看到该故障 Pod 的日志；“关键指标”显示重启次数 / CPU / 内存三条曲线
- [x] `query_metrics`、`query_logs` 经 MCP 调用可用，鉴权与操作记录同 10；非法 PromQL/LogQL 返回结构化错误
- [x] 超时（默认 10s）与截断（日志 500 条、指标点数上限）生效并有提示
- [x] Prometheus / Loki 不可达时工具返回可读错误，页面面板显示“不可用”而非崩溃
- [x] 测试（MCP 缝，Prometheus / Loki 用接口替身）：成功、非法查询、超时
- [x] 若 09b 已完成：故障详情的“相关日志” / “关键指标”面板从 mock 切到真实数据；否则做最小面板
## Comments

- 2026-12-09 22:02 +08:00: 新增 Prometheus/Loki 查询门面、MCP 只读工具、platform 故障作用域代理，并让故障详情日志/指标面板走真实 API。测试覆盖成功、非法查询、超时、不可达、500 条日志与 1000 点指标截断。通过临时本地 port-forward 做只读真实集群冒烟（未改动任何 VM）：incident `inc-20261209-cc098537` 返回重启/CPU/内存三条曲线，点数分别为 69/64/70，日志命中 500 条并带截断提示，随后手动关闭清理。兼容真实集群无 `app` label 但有精确 `pod` 的指标数据，以及 Prometheus 数字时间戳。`make lint`、`make test`、`make build` 通过。

- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
