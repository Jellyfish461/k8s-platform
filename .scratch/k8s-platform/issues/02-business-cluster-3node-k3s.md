# 02: 业务集群三节点 K3s

**What to build:** 被管理的微缩业务环境的基础：在 VMware 桥接网络里新建三台 Ubuntu 24.04 VM——`k8s-master`（2C/4G）、`k8s-worker1`、`k8s-worker2`（各 2C/8G）——组成一个 K3s 集群：master 为 server 并 taint 不调度业务，两个 worker 以 token 加入；kubeconfig 以 context `k8s-business` 提供给开发机。创建前检查 VMware 现有 VM 与 DHCP 已分配地址，不与任何既有 VM（含 warden 相关）冲突、不改动它们。IP、节点角色、加入方式写入 `env/README.md`。

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

- [ ] 三台 VM 名称、规格如上，桥接网络，IP 固定（静态或 DHCP 保留）并记录在 `env/README.md`
- [ ] `kubectl get nodes -o wide` 显示三个 `Ready` 节点；master 带 control-plane taint，`business` / `middleware` / `monitoring` 三个命名空间已创建（空）
- [ ] K3s 自带的 local-path 存储类为默认；Traefik 保留（不强求使用）
- [ ] kubeconfig 以 context `k8s-business` 存在于 `k8s-dev`（若 01 尚未完成，先存于 master 并在 `env/README.md` 注明，01 完成后补迁）
- [ ] 没有任何既有 VM 的配置被改动；VM 快照“clean-install”已创建
