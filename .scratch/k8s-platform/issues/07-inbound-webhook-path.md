# 07: 入站 webhook 通路验证

**What to build:** 在写任何平台代码之前，把整条最关键、最容易翻车的入站路径——Alertmanager → webhook 接收端——用临时接收器验证到两条目的地：(a) 运维机 `k8s-ops` 上的一个临时 HTTP echo 容器（监听 8080）；(b) 开发机 `k8s-dev`（WSL2 mirrored networking）上的同一 echo 容器，Alertmanager 指向宿主机局域网 IP。用 06 的故障触发真实告警，确认 POST 到达、payload 是 Alertmanager 格式。把可用的 URL、mirrored 的注意事项、失败时的排查步骤写入 `env/monitoring/README.md` 与 `docs/DEVENV.md`。验证完移除临时接收器，Alertmanager 配置保留指向运维机 URL（10 实现真正的接收端）。

**Blocked by:** 01, 03, 06

**Status:** ready-for-agent

- [ ] 运维机路径：Alertmanager → `http://<k8s-ops-ip>:8080/webhook`，echo 容器日志中出现告警 POST 与 payload
- [ ] 开发机路径：Alertmanager → `http://<host-lan-ip>:8080/webhook`，`k8s-dev` 内 echo 容器收到 POST；记录 mirrored networking 的前置条件
- [ ] `make` 目标尚未存在时，README 给出等价的 `kubectl`/`curl` 命令
- [ ] 临时接收器已移除；Alertmanager 最终配置指向运维机 URL 并在 `env/monitoring/` 中版本化
- [ ] 两条路径的耗时（告警 firing → POST 到达）记录在 README，供后续验收参考
