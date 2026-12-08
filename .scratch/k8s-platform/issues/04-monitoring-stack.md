# 04: 监控栈（kube-prometheus-stack + Loki）

**What to build:** 业务集群的可观测基础，供平台按需查询与接收告警：用 Helm 在 `monitoring` 命名空间安装 kube-prometheus-stack（Prometheus、Alertmanager、Grafana、node-exporter、kube-state-metrics）与 Loki（单副本，filesystem 存储）+ Promtail（DaemonSet，采集容器日志）；Prometheus、Alertmanager、Loki 以 NodePort 暴露给运维机；Alertmanager 配置一个默认 webhook receiver 指向 `http://<k8s-ops-ip>:8080/api/v1/webhooks/alertmanager`（接收端在 10 实现，07 用临时接收器验证）。全部 values 与 Alertmanager 配置放 `env/monitoring/`。

**Blocked by:** 02, 03

**Status:** ready-for-agent

- [ ] `monitoring` 命名空间内 Prometheus / Alertmanager / Grafana / Loki / Promtail 全部 Running；Loki 已收到容器日志（查询 `{namespace="kube-system"}` 有结果）
- [ ] 从 `k8s-ops` 能打开 Prometheus（NodePort 30090）、Alertmanager（30093）、Loki（3100 `/ready`）、Grafana（任一 NodePort）
- [ ] Alertmanager 的默认路由指向上述 webhook URL；配置来自 `env/monitoring/`，`helm upgrade` 可重复应用
- [ ] Prometheus 保留期设为 7 天、Loki 设为 7 天，资源 requests/limits 已设置以适配 8G 节点
- [ ] `env/monitoring/README.md` 记录安装命令、NodePort、receiver 配置与注意事项
