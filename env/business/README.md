# 业务命名空间

`business` 命名空间放两类对象：

- `podinfo`：演示业务，2 副本，Service `podinfo:9898`，自带 `/healthz`、`/readyz`、`/metrics` 与 UI。
- `crashloop-demo`：**按需创建**的故障源，容器执行 `sleep 5; exit 1`，用于触发 CrashLoopBackOff 与告警。

## 安装 podinfo

```sh
helm upgrade --install business env/business -n business --wait --timeout 10m
kubectl get pods,svc -n business
```

验证 Service：

```sh
kubectl port-forward -n business svc/podinfo 9898:9898
curl -fsS http://127.0.0.1:9898/healthz
```

## 制造 CrashLoop 故障

```sh
kubectl apply -f env/business/chaos/crashloop.yaml
kubectl get pods -n business -l app.kubernetes.io/name=crashloop-demo -w
kubectl get events -n business --field-selector type=Warning --sort-by=.lastTimestamp
```

预期：Pod 进入 `CrashLoopBackOff`，事件中出现 `BackOff`；约 5–15 分钟后 Alertmanager
（`monitoring` 命名空间，NodePort 30093）出现 `KubePodCrashLooping` firing。

## 清理故障

```sh
kubectl delete -f env/business/chaos/crashloop.yaml
```

删除后等待下一次评估，`KubePodCrashLooping` 应转为 resolved。故障源不要常驻，避免告警噪声。
