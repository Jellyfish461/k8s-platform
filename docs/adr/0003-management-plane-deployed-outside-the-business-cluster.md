---
status: accepted
---

# 管理面独立于业务集群部署

`platform`、`mcp-server` 及其自有的 PostgreSQL / Redis 运行在业务集群之外的运维机（docker-compose），通过 kubeconfig 访问集群，Alertmanager 通过 webhook 把告警推到运维机。平台不部署在被它监控的集群里。

## Why

- 观察者独立于被观察系统：业务集群整体故障时平台仍然可用。
- 与真实运维管理面的形态一致，多集群支持成为天然能力（Target = cluster，带 kubeconfig）。
- 演示环境网络扁平（VM 同网段），不需要 NAT 穿透。

## Consequences

- 必须保证运维机到集群 API 与各 NodePort 的可达性，以及集群到运维机 webhook 的可达性。
- 不再使用 in-cluster ServiceAccount；凭据以 kubeconfig 文件形式存在于运维机。
