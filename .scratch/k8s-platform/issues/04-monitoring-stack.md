# 04: 监控栈（kube-prometheus-stack + Loki）

**What to build:** 业务集群的可观测基础，供平台按需查询与接收告警：用 Helm 在 `monitoring` 命名空间安装 kube-prometheus-stack（Prometheus、Alertmanager、Grafana、node-exporter、kube-state-metrics）与 Loki（单副本，filesystem 存储）+ Promtail（DaemonSet，采集容器日志）；Prometheus、Alertmanager、Loki 以 NodePort 暴露给运维机；Alertmanager 配置一个默认 webhook receiver 指向 `http://<k8s-ops-ip>:8080/api/v1/webhooks/alertmanager`（接收端在 10 实现，07 用临时接收器验证）。全部 values 与 Alertmanager 配置放 `env/monitoring/`。

**Blocked by:** 02, 03

**Status:** done

- [x] `monitoring` 命名空间内 Prometheus / Alertmanager / Grafana / Loki / Promtail 全部 Running；Loki 已收到容器日志（查询 `{namespace="kube-system"}` 有结果）
- [x] 从 `k8s-ops` 能打开 Prometheus（NodePort 30090）、Alertmanager（30093）、Loki（3100 `/ready`）、Grafana（任一 NodePort）
- [x] Alertmanager 的默认路由指向上述 webhook URL；配置来自 `env/monitoring/`，`helm upgrade` 可重复应用
- [x] Prometheus 保留期设为 7 天、Loki 设为 7 天，资源 requests/limits 已设置以适配 8G 节点
- [x] `env/monitoring/README.md` 记录安装命令、NodePort、receiver 配置与注意事项

## Comments

- claimed by codex-root at 2026-12-09 11:15 +08:00
- 2026-12-09 11:35 +08:00: kube-prometheus-stack 94.6.0、Loki 7.7.0、Promtail 6.17.1 已部署到 `monitoring`。Prometheus、Alertmanager、Grafana、Loki、Promtail、kube-state-metrics、node-exporter、operator 全部 Running；Loki 查询 `{namespace="kube-system"}` 已返回 CoreDNS 日志。ops 验收：30090 / 30093 / 3100 / 30030 均返回 200。Alertmanager 默认 receiver `platform-webhook` 指向 `http://<ops-ip>:8080/api/v1/webhooks/alertmanager`。Prometheus retention `7d`，Loki `retention_period: 168h`，资源限制集中到 `k8s-worker2`。为满足 Loki NodePort 3100，K3s server 的 NodePort 范围扩展为 `3000-32767`（默认 30000-32767 不允许 3100）。Grafana 首次启动在 2 vCPU 节点上较慢，已调大 liveness 启动窗口与资源上限。
- 2026-12-09 12:56 +08:00: 06/07 压测后复核。worker2 实际只有 2 vCPU / 4 GiB（且承载 Kafka 与监控栈），Prometheus Operator 因 liveness 探针超时反复重启；已将 operator 调度到 `k8s-worker1`，关闭自身 TLS（`prometheusOperator.tls.enabled=false`）并把 liveness/readiness 放宽到 20s 周期、5s 超时、6 次失败，同时提高 limits 到 300m/384Mi。Helm revision 3 后 operator 1/1 Running（0 restarts），Prometheus/Alertmanager 保持 Running；Alertmanager 最终配置仍是唯一 `platform-webhook`，无临时 receiver。MySQL 也已因同样原因迁出 worker2。README 已同步实际资源布局与 07 的入站验证说明。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
