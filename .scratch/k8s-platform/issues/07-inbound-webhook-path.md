# 07: 入站 webhook 通路验证

**What to build:** 在写任何平台代码之前，把整条最关键、最容易翻车的入站路径——Alertmanager → webhook 接收端——用临时接收器验证到两条目的地：(a) 运维机 `k8s-ops` 上的一个临时 HTTP echo 容器（监听 8080）；(b) 开发机 `k8s-dev`（WSL2 mirrored networking）上的同一 echo 容器，Alertmanager 指向宿主机局域网 IP。用 06 的故障触发真实告警，确认 POST 到达、payload 是 Alertmanager 格式。把可用的 URL、mirrored 的注意事项、失败时的排查步骤写入 `env/monitoring/README.md` 与 `docs/DEVENV.md`。验证完移除临时接收器，Alertmanager 配置保留指向运维机 URL（10 实现真正的接收端）。

**Blocked by:** 01, 03, 06

**Status:** done

- [x] 运维机路径：Alertmanager → `http://<k8s-ops-ip>:8080/webhook`，echo 容器日志中出现告警 POST 与 payload
- [x] 开发机路径：Alertmanager → `http://<host-lan-ip>:8080/webhook`，`k8s-dev` 内 echo 容器收到 POST；记录 mirrored networking 的前置条件
- [x] `make` 目标尚未存在时，README 给出等价的 `kubectl`/`curl` 命令
- [x] 临时接收器已移除；Alertmanager 最终配置指向运维机 URL 并在 `env/monitoring/` 中版本化
- [x] 两条路径的耗时（告警 firing → POST 到达）记录在 README，供后续验收参考

## Comments

- claimed by codex-root at 2026-12-09 12:15 +08:00
- 2026-12-09 12:56 +08:00: 完成。临时 receiver `echo-ops` / `echo-dev` 同时路由 `KubePodCrashLooping`（`continue: true`）。运维机路径在 firing 后 30.1s 收到标准 Alertmanager payload（startsAt 04:44:56.923Z → POST 04:45:27Z）；开发机路径首次尝试因 Windows 防火墙拦截在 04:47:42 失败，放行仅 LAN 网段的 TCP 8080 后，Alertmanager 重试于 04:48:18 成功，同一条告警两条路径均到达。payload 含 receiver/status/alerts[]、namespace=business、reason=CrashLoopBackOff。已验证 Docker Desktop 端口发布不会暴露到 LAN，开发机必须直接监听；mirrored 前置条件、防火墙规则、排查步骤与耗时写入 `env/monitoring/README.md` 和 `docs/DEVENV.md`。最后已删除两个 echo 与临时 values overlay，Alertmanager 恢复仅 `platform-webhook` 指向运维机 URL（Helm revision 3）。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
