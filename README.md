# k8s-platform

云原生运维智能诊断与自治平台：把告警、Kubernetes 事件和巡检发现收敛成故障，以规则诊断和内置 Agent 辅助定位，并让所有写入操作经过护栏与人工审批。

## 当前形态

一个仓库、三个部署单元：

- `cmd/platform`：Go API、收敛、规则、巡检、会话与审批入口
- `cmd/mcp-server`：MCP 工具面、护栏与执行器
- `agent/`：Node 22 + pi SDK 的 Agent 运行时

前端位于 `web/`，OpenAPI 契约位于 `api/openapi.yaml`。管理面运行在业务集群之外。

## 快速开始

开发机约定为 WSL2 distro `k8s-dev`，完整步骤见 `docs/DEVENV.md`。环境就绪后：

```sh
make env-init
make deps
make dev
```

本地依赖固定使用 PostgreSQL `15432` 与 Redis `16379`，compose 项目名固定为 `k8s-platform`。健康检查：

```sh
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8081/healthz
curl -fsS http://127.0.0.1:8090/healthz
```

## 边界

- 所有写入操作默认审批；低风险白名单自动执行默认关闭。
- 受保护命名空间 `kube-system`、`monitoring` 的写入由代码硬拒绝，审批不可绕过。
- 中间件凭据只存在于业务集群 Secret；平台自身凭据只在运维机 `.env`。
- platform 的 Go 代码不包含任何 LLM 调用；Agent 通过 MCP 使用工具。

更完整的设计见 `docs/DESIGN.md`，术语见 `GLOSSARY.md`，不可逆决策见 `docs/adr/`。

## 文档

- `docs/DEVENV.md`：开发环境事实与交付状态
- `deploy/README.md`：本地依赖、完整 compose 与运维机部署
- `.scratch/k8s-platform/`：本地 spec 与 tickets
