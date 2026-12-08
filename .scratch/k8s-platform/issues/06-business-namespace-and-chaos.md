# 06: 业务命名空间与故障源

**What to build:** 前期演示用的“业务应用”和可控故障源：在 `business` 命名空间用 Helm 安装 podinfo（2 副本，自带指标与 UI）；在 `env/business/chaos/` 放一个 `crashloop.yaml`——一个 busybox Deployment，容器执行 `sleep 5; exit 1`——作为最简单可控的 CrashLoop 故障源。应用后能观察到大纲：Warning 事件（BackOff）与 kube-prometheus-stack 自带的 `KubePodCrashLooping` 告警在 Alertmanager 中 firing。用法写入 `env/business/README.md`。

**Blocked by:** 04

**Status:** ready-for-agent

- [ ] podinfo 在 `business` 命名空间 Running 2 副本，Service 可访问
- [ ] `kubectl apply -f env/business/chaos/crashloop.yaml` 后 Pod 进入 CrashLoopBackOff；`kubectl get events -n business --field-selector type=Warning` 出现 BackOff 事件
- [ ] 约 5–15 分钟内 Alertmanager 出现 `KubePodCrashLooping`（firing）；删除清单后告警 resolved
- [ ] `env/business/README.md` 说明如何制造与清理故障
