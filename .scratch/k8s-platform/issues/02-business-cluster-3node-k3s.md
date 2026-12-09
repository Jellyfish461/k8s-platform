# 02: 业务集群三节点 K3s

**What to build:** 被管理的微缩业务环境的基础：在 VMware 桥接网络里新建三台 Ubuntu 24.04 VM——`k8s-master`（2C/4G）、`k8s-worker1`、`k8s-worker2`（各 2C/8G）——组成一个 K3s 集群：master 为 server 并 taint 不调度业务，两个 worker 以 token 加入；kubeconfig 以 context `k8s-business` 提供给开发机。创建前检查 VMware 现有 VM 与 DHCP 已分配地址，不与任何既有 VM（含 warden 相关）冲突、不改动它们。IP、节点角色、加入方式写入 `env/README.md`。

**Blocked by:** None (can start immediately)

**Status:** done

- [x] 三台 VM 名称、规格如上，桥接网络，IP 固定（静态或 DHCP 保留）并记录在 `env/README.md`
- [x] `kubectl get nodes -o wide` 显示三个 `Ready` 节点；master 带 control-plane taint，`business` / `middleware` / `monitoring` 三个命名空间已创建（空）
- [x] K3s 自带的 local-path 存储类为默认；Traefik 保留（不强求使用）
- [x] kubeconfig 以 context `k8s-business` 存在于 `k8s-dev`（若 01 尚未完成，先存于 master 并在 `env/README.md` 注明，01 完成后补迁）
- [x] 没有任何既有 VM 的配置被改动；VM 快照“clean-install”已创建

## Comments

- claimed by codex-root at 2026-12-09 10:35 +08:00
- 2026-12-09 11:05 +08:00: K3s `v1.37.3+k3s1` 三节点全部 `Ready`；`k8s-master` 带 control-plane taint；`business` / `middleware` / `monitoring` 已创建；local-path 为默认 StorageClass；Traefik 运行；`k8s-dev` 的 `~/.kube/config` 已配置 context `k8s-business`。三台业务节点均创建 `clean-install` 快照。实际规格为 master/worker1 约 3 GiB、worker2 约 4 GiB/20 GiB，按现有预留资源使用并记录在 `env/README.md`。Docker Hub IPv6 超时，三节点已配置 registry mirror。未改动任何既有 VM。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
