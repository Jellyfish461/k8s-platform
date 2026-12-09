# 业务集群环境

本目录描述被管理的 K3s 业务集群。真实内网地址只记录在本地未跟踪的 `env/README.local.md`，公开仓库中一律使用占位符。

## 节点

| 角色 | 主机名 | SSH 别名 | 登录用户 | 地址 |
|---|---|---|---|---|
| server | `k8s-master` | `k8s-master` | `user` | `<master-ip>` |
| agent | `k8s-worker1` | `k8s-worker1` | `user` | `<worker1-ip>` |
| agent | `k8s-worker2` | `k8s-worker2` | `user1` | `<worker2-ip>` |
| 运维机 | `k8s-ops` | `k8s-ops` | `<ops-user>` | `<ops-ip>` |

`k8s-dev` 的 `~/.ssh/config` 已为四个别名配置免密登录。三台业务节点与运维机都使用项目专用用户，已配置免密 sudo（仅用于本项目自动化）。

## 集群

- K3s `v1.37.3+k3s1`，containerd `2.3.7-k3s1`。
- `k8s-master` 为 server，带 `node-role.kubernetes.io/control-plane:NoSchedule` taint；`k8s-worker1` / `k8s-worker2` 为 agent。
- 加入方式：master 的 `/var/lib/rancher/k3s/server/node-token` 作为 token，agent 使用 `K3S_URL=https://<master-ip>:6443` 与 `INSTALL_K3S_EXEC="agent --node-ip=<node-ip> --flannel-iface=ens33"`。
- 三台节点使用静态地址、网关 `<gateway>`、DNS `223.5.5.5` / `1.1.1.1`；cloud-init 网络配置已禁用。
- Docker Hub 直连会 IPv6 超时，三台节点均配置 `/etc/rancher/k3s/registries.yaml`，将 `docker.io` 指向 `https://docker.m.daocloud.io`。

## kubeconfig

- `k8s-dev` 的 `~/.kube/config` 已包含 context `k8s-business`，server 指向 `https://<master-ip>:6443`。
- 该文件的证书来自 master 的 `/etc/rancher/k3s/k3s.yaml`，权限 `0600`；不要把 kubeconfig 提交到仓库。

## 命名空间与默认组件

- 已创建空命名空间：`business`、`middleware`、`monitoring`。
- 默认 StorageClass：`local-path`（`rancher.io/local-path`）。
- Traefik 保留并运行；未强制使用。
- 系统组件：CoreDNS、metrics-server、local-path-provisioner、Traefik、svclb 全部 `Running`。
- K3s server 的 `/etc/rancher/k3s/config.yaml` 将 NodePort 范围扩展为 `3000-32767`，以便 Loki 使用 NodePort `3100`；这是对默认 `30000-32767` 的有意偏离。

## 资源差异

实际 VM 规格与 ticket 02 的原始设想不同，按现有预留资源直接使用：

| 节点 | vCPU | 内存 | 根磁盘 |
|---|---|---|---|
| `k8s-master` | 2 | 约 3 GiB | 约 9.8 GiB |
| `k8s-worker1` | 2 | 约 3 GiB | 约 9.8 GiB |
| `k8s-worker2` | 2 | 约 4 GiB | 约 20 GiB |

因此后续监控与中间件必须压低 requests/limits，**不要继续把重负载堆到 worker2**。实际分布：
MySQL 在 `k8s-worker1`，Kafka 在 `k8s-worker2`，Prometheus/Alertmanager/Grafana/Loki 在
`k8s-worker2`，Prometheus Operator 在 `k8s-worker1`。worker2 已禁用 `gdm3` 桌面会话以释放
CPU/内存；不要在该节点再调度 MySQL 级别的初始化负载。

`k8s-worker2` 的 VMware display name 仍是 `test-k3s-worker2`，但 guest hostname、K3s 节点名与 SSH 别名均为 `k8s-worker2`。

## 快照

三台业务节点均已创建名为 `clean-install` 的 VMware 快照。不要在没有确认的情况下回滚；回滚会丢失集群后续状态。

## 常用命令

```sh
export KUBECONFIG="$HOME/.kube/config"
kubectl get nodes -o wide
kubectl get pods -A
kubectl get storageclass
ssh k8s-master 'sudo systemctl status k3s --no-pager'
ssh k8s-worker1 'sudo systemctl status k3s-agent --no-pager'
```
