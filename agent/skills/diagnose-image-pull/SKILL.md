---
name: diagnose-image-pull
description: 排查 ImagePullBackOff、ErrImagePull 或镜像拉取失败。适用于核对事件、镜像名、拉取凭据和节点可达性时。
---

# 镜像拉取失败排查

1. 从上下文中的 Pod/工作负载开始，不要先调用 `get_incident`。
2. 用 `k8s_get` 读取 Pod，查看 `containerStatuses` 和 events 中的拉取错误原文。
3. 用 `k8s_list` 查该 namespace 的 Warning events，确认错误是 404、认证失败、网络超时还是磁盘不足。
4. 用 `k8s_get` 读取所属 Deployment/StatefulSet，核对镜像仓库、标签拼写和 `imagePullSecrets` 名称。
5. 若错误指向节点，用 `k8s_get` 读取该节点，检查节点状态与已报告的问题。
6. 若上下文已有相关变更，检查是否刚修改镜像标签或凭据引用；不要重复查同一变更。
7. 两个独立证据指向同一原因后停止：
   - 404/标签不存在：事件原文 + 工作负载镜像标签。
   - 认证失败：事件原文 + imagePullSecrets 引用缺失或名称不符。
   - 超时：多 Pod 同类事件 + 节点/网络状态。
8. 调用 `submit_diagnosis` 提交结论；不要枚举全部 Pod。
