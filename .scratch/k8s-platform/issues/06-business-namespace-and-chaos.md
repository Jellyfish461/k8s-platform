# 06: 业务命名空间与故障源

**What to build:** 前期演示用的“业务应用”和可控故障源：在 `business` 命名空间用 Helm 安装 podinfo（2 副本，自带指标与 UI）；在 `env/business/chaos/` 放一个 `crashloop.yaml`——一个 busybox Deployment，容器执行 `sleep 5; exit 1`——作为最简单可控的 CrashLoop 故障源。应用后能观察到大纲：Warning 事件（BackOff）与 kube-prometheus-stack 自带的 `KubePodCrashLooping` 告警在 Alertmanager 中 firing。用法写入 `env/business/README.md`。

**Blocked by:** 04

**Status:** done

- [x] podinfo 在 `business` 命名空间 Running 2 副本，Service 可访问
- [x] `kubectl apply -f env/business/chaos/crashloop.yaml` 后 Pod 进入 CrashLoopBackOff；`kubectl get events -n business --field-selector type=Warning` 出现 BackOff 事件
- [x] 约 5–15 分钟内 Alertmanager 出现 `KubePodCrashLooping`（firing）；删除清单后告警 resolved
- [x] `env/business/README.md` 说明如何制造与清理故障

## Comments

- claimed by codex-root at 2026-12-09 12:11 +08:00
- 2026-12-09 12:56 +08:00: 完成。新增自包含 chart `env/business`（podinfo 2 副本、ClusterIP `podinfo:9898`）与 `env/business/chaos/crashloop.yaml`。podinfo 使用 `ghcr.io/stefanprodan/podinfo:6.7.1`：daocloud 的 docker.io 代理对该仓库返回 403，GHCR 直连可用。两个副本 Running，经 Service 验证 `/healthz` 与 `/version`。应用 chaos 后 Pod 进入 Error/CrashLoopBackOff，Warning `BackOff` 事件出现；`KubePodCrashLooping` 于 04:44:56Z 进入 firing，两个临时 echo 接收端均收到 payload。删除 Deployment 后，等待 `max_over_time[5m]` 窗口结束，Prometheus `ALERTS` 查询为 0，Alertmanager 中告警消失。README 已写明制造/清理步骤与 5–15 分钟告警窗口。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
