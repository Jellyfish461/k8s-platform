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

## 迷你订单系统

`business` chart 还包含 `demo/order-system` 的 web-api、order-worker、load-gen、初始化
Job、Nginx 与 PrometheusRule。默认镜像为
`ghcr.io/jellyfish461/k8s-platform-order-system:dev`。构建并发布镜像：

```sh
docker build -t ghcr.io/jellyfish461/k8s-platform-order-system:dev demo/order-system
docker push ghcr.io/jellyfish461/k8s-platform-order-system:dev
```

如果只能本地导入镜像，保持 tag 为 `dev` 并把镜像导入 `k8s-worker1` 后再用 Helm 部署。
中间件连接只使用集群内服务名；MySQL/Redis 密码只引用 `middleware` 命名空间的
`middleware-credentials` Secret 及 README 中已记录的键名，清单中不含凭据。

重复部署：

```sh
helm upgrade --install business env/business -n business --wait --timeout 15m
```

接口和验收步骤见 `demo/order-system/README.md` 与 `docs/DEMO.md`。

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

## 故障库

工单 33 的可重复故障库位于 `env/business/chaos/` 与 `scripts/fault-library.sh`，包含坏环境变量、
坏 ConfigMap、错误镜像标签、HPA 下调、跨中间件链、OOMKilled、镜像拉取失败和节点磁盘压力。
每条故障的注入/恢复命令、标准根因与安全约束见 `env/business/chaos/README.md`。
