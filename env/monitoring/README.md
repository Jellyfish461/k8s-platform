# 监控栈

`monitoring` 命名空间包含 kube-prometheus-stack、Loki（SingleBinary）与 Promtail。

## 安装

```sh
helm upgrade --install kps prometheus-community/kube-prometheus-stack \
  --namespace monitoring --version 94.6.0 \
  -f env/monitoring/values-kube-prometheus-stack.yaml \
  -f env/monitoring/values-kube-prometheus-stack.local.yaml \
  --wait --timeout 15m

helm upgrade --install loki grafana/loki \
  --namespace monitoring --version 7.7.0 \
  -f env/monitoring/values-loki.yaml \
  --wait --timeout 15m

helm upgrade --install promtail grafana/promtail \
  --namespace monitoring --version 6.17.1 \
  -f env/monitoring/values-promtail.yaml \
  --wait --timeout 10m
```

`values-kube-prometheus-stack.local.yaml` 未跟踪，保存真实运维机地址与 Grafana 初始密码。公开仓库中的 values 只含 `__OPS_IP__` / `__GRAFANA_ADMIN_PASSWORD__` 占位符。

## NodePort

| 组件 | NodePort | 路径 |
|---|---|---|
| Prometheus | `30090` | `/` |
| Alertmanager | `30093` | `/` |
| Grafana | `30030` | `/` |
| Loki | `3100` | `/ready`、`/loki/api/v1/push` |

## Alertmanager

- 默认 receiver `platform-webhook` 指向 `http://<ops-ip>:8080/api/v1/webhooks/alertmanager`，`send_resolved: true`。
- `Watchdog` 仍走 `null` receiver，避免常驻噪声。
- 04 只配置 receiver；真正的接收端在 ticket 10 实现，07 用临时 echo 容器验证。

## 资源

- Prometheus 保留 7 天，PVC 1 GiB；Loki 保留 168h，PVC 1 GiB。
- Prometheus、Alertmanager、Grafana、Loki、kube-state-metrics 调度到 `k8s-worker2`。
- Prometheus Operator 调度到 `k8s-worker1`。worker2 只有 2 vCPU / 4 GiB，Operator 在该节点会因
  liveness 探针超时反复重启；因此关闭 Operator 自身 TLS（`prometheusOperator.tls.enabled=false`），
  并把 liveness/readiness 放宽到 20s 周期、5s 超时、6 次失败。admission webhook 仍由 chart 管理。
- node-exporter 与 Promtail 是 DaemonSet，容忍 master 的 control-plane taint。
- 所有组件都设置 requests/limits，适配现有约 3–4 GiB 内存节点。

## 入站 webhook 验证（ticket 07）

临时接收器脚本在 `env/monitoring/tools/webhook-echo.py`，每个请求输出一行 JSON 并返回 200。

开发机路径不能依赖 Docker Desktop 的端口发布：`-p 8080:8080` 只在 WSL 命名空间内可见，VM 侧
连接会超时。正确做法是在 `k8s-dev` 内直接监听：

```sh
cd ~/k8s-platform
python3 env/monitoring/tools/webhook-echo.py 8080 >/tmp/alert-echo-dev.log 2>&1 &
```

运维机路径用临时容器：

```sh
scp env/monitoring/tools/webhook-echo.py k8s-ops:/tmp/webhook-echo.py
ssh k8s-ops "docker run -d --rm --name alert-echo -p 8080:8080 \
  -v /tmp/webhook-echo.py:/echo.py:ro python:3.11-slim python /echo.py"
```

WSL mirrored networking 的入站连接默认被 Windows 防火墙拦截。需要在**管理员 PowerShell**中为
宿主机 LAN 网段放行 TCP 8080（示例中的网段用实际 LAN 网段替换，不要提交到仓库）：

```powershell
New-NetFirewallRule -DisplayName 'k8s-platform dev webhook 8080' -Direction Inbound `
  -Action Allow -Protocol TCP -LocalPort 8080 -RemoteAddress <host-lan-subnet> -Profile Any
```

验证时临时把 `KubePodCrashLooping` 同时路由到 `echo-ops` 与 `echo-dev`（`continue: true`），
触发 ticket 06 的 CrashLoop。实测：

| 路径 | firing → POST | 说明 |
|---|---|---|
| 运维机 | 30.1 s | `startsAt` 04:44:56.923Z，POST 04:45:27Z；即 group_wait 30s |
| 开发机 | 201 s | 首次连接被防火墙拦截（04:47:42 失败）；放行后 Alertmanager 重试于 04:48:18 成功 |

payload 为标准 Alertmanager webhook 格式：顶层 `receiver` / `status` / `alerts[]`，告警含
`alertname=KubePodCrashLooping`、`namespace=business`、`reason=CrashLoopBackOff`。

排查顺序：

1. `k8s-dev` 内 `ss -lntp | grep 8080` 确认进程在 `0.0.0.0` 监听；本机 `curl 127.0.0.1:8080`。
2. 从 worker2 执行 `curl -m 5 -X POST http://<host-lan-ip>:8080/webhook`。若超时，检查 Windows
   防火墙规则；宿主机自己能访问不代表 LAN 能访问。
3. Alertmanager 日志搜 `Notify attempt failed` / `Notify success`，确认 receiver 与重试。

验证完删除两个 echo、删除临时 values overlay，并用 `env/monitoring/values-*.yaml` 重新
`helm upgrade kps`，最终只保留 `platform-webhook` 指向运维机 URL。

## 验收

```sh
kubectl get pods -n monitoring -o wide
curl -fsS http://<worker2-ip>:30090/-/ready
curl -fsS http://<worker2-ip>:30093/-/ready
curl -fsS http://<worker2-ip>:3100/ready
```

从 `k8s-ops` 执行上述 curl；Grafana 登录密码从 `monitoring/kps-grafana` Secret 的 `admin-password` 键读取，不在仓库中记录。
