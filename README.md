# k8s-platform

云原生运维智能诊断与自治平台：把告警、Kubernetes 事件和巡检发现收敛成故障，以规则诊断和内置 Agent 辅助定位，并让所有写入操作经过护栏与人工审批。

## 架构

```mermaid
flowchart TB
  user["用户浏览器"] -->|REST / SSE| web["React SPA"]
  web --> api["platform\nGo API · 收敛 · 规则 · 巡检 · 审批"]
  api <--> pg[("PostgreSQL + pgvector")]
  api <--> rd[("Redis")]
  api --> agent["agent\nNode + pi SDK"]
  agent -->|MCP + 会话 token| mcp["mcp-server\n工具 · 护栏 · 执行器"]
  mcp -->|client-go| k8s["业务 K3s 集群（可多个）"]
  mcp -->|PromQL / LogQL| obs["Prometheus / Loki"]
  api -->|OpenAI-compatible embedding| emb["Embedding 服务"]
  am["Alertmanager"] -->|目标专属 webhook| api
  k8s -->|Warning events| api
```

## 拓扑

```mermaid
flowchart LR
  dev["WSL2 k8s-dev\n开发机"] -->|deploy / env| ops["k8s-ops\n平台管理面"]
  ops -->|kubeconfig / NodePort| master["k8s-master\nK3s server"]
  ops -->|kubeconfig| second["第二集群\n开发机单节点 K3s 容器"]
  master --> worker1["k8s-worker1\n业务工作负载"]
  master --> worker2["k8s-worker2\n业务工作负载"]
  worker1 --> mw["business / middleware / monitoring"]
  worker2 --> mw
```

一个仓库包含四个部署单元：

- `cmd/platform`：Go API、收敛、规则、巡检、会话与审批入口
- `cmd/mcp-server`：MCP 工具面、护栏与执行器
- `agent/`：Node 22 + pi SDK 的 Agent 运行时
- `web/`：React SPA；生产镜像由 Nginx 同源托管并反代 API / SSE

前端位于 `web/`，OpenAPI 契约位于 `api/openapi.yaml`。管理面运行在业务集群之外。

## 快速开始

开发机约定为 WSL2 distro `k8s-dev`，完整步骤见 `docs/DEVENV.md`。环境就绪后：

```sh
make env-init
make deps
make dev
```

本地依赖固定使用 PostgreSQL `15432` 与 Redis `16379`，compose 项目名固定为 `k8s-platform`。健康检查：

打开 `http://127.0.0.1:5173`。首次部署时页面会引导创建首位管理员；之后可登录，
并在“使用指南”查看从接入信号到审批处置的完整路径。

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8081/healthz
curl -fsS http://127.0.0.1:8090/healthz
```

常用循环：

```sh
make lint
make test
make validate-env
make fake-alert SCENARIO=single
make seed-rules
make deploy OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform IMAGE_TAG=<commit-sha> SMOKE_EMAIL=<admin> SMOKE_PASSWORD=<password>
make rollback OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform IMAGE_TAG=<previous-sha>
make release-order RELEASE_VERSION=<version> ORDER_IMAGE_SHA=<commit-sha>
make deploy-build OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform   # 显式授权的就地构建例外；默认使用 make deploy
make env
```

MCP 默认按发起者限流 60 次/分钟，可用 `MCP_RATE_LIMIT_RPM` 调整；超限返回
`rate_limited` 结构化错误，不会创建操作审计。内置规则当前为 10 条诊断规则、
2 条拓扑抑制规则；巡检检查项为 7 个。5 个演示脚本见 `docs/DEMO.md`；Web 是 6 页。

运维机部署后，浏览器只访问 `http://<ops-ip>:8080`：Nginx 提供纯前端静态资源，
`/api` 与 `/healthz` 反代到 internal platform。生产构建强制关闭 mock，不包含
演示账号、演示数据开关或 `.env` 提示。

## 边界

- 所有写入操作默认审批；低风险白名单自动执行默认关闭。
- 受保护命名空间 `kube-system`、`monitoring` 的写入由代码硬拒绝，审批不可绕过。
- 中间件凭据只存在于业务集群 Secret；平台自身凭据只在运维机 `.env`。
- platform 的 Go 代码不包含任何 LLM 调用；Agent 通过 MCP 使用工具。

更完整的设计见 `docs/DESIGN.md`，术语见 `GLOSSARY.md`，不可逆决策见 `docs/adr/`。
