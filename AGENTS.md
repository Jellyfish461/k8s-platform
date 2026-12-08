# k8s-platform — agent instructions

云原生运维智能诊断与自治平台。开始任何工作前，按顺序读：`docs/DESIGN.md` → `GLOSSARY.md` → `docs/adr/` → 相关 ticket。

## Hard constraints

- 隔离：WSL2 只用 distro `k8s-dev`；**不得修改 `warden-dev`**；compose 项目名固定 `k8s-platform`，本地 PG/Redis 端口 15432/16379；VM 命名 `k8s-master` / `k8s-worker1` / `k8s-worker2` / `k8s-ops`；kubeconfig context `k8s-business`；不改动任何既有 VM。
- 凭据永不入库、永不提交：中间件密码只在业务集群 Secret；平台凭据只在运维机 `.env`。
- 写入类工具调用一律经护栏与审批（ADR-0001、ADR-0004）；护栏清单不可配置化。
- 仓库公开：提交前检查无密钥、无内网地址。

## Agent skills

### Issue tracker

Issues and specs live as local markdown under `.scratch/k8s-platform/` (spec at `spec.md`, one file per ticket under `issues/`). See `docs/agents/issue-tracker.md`.

### Domain docs

Single-context: `GLOSSARY.md` + `docs/adr/` + `docs/DESIGN.md` at the repo root. See `docs/agents/domain.md`.
