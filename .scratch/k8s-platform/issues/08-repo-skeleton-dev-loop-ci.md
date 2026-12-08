# 08: 仓库骨架、本地开发循环与 CI

**What to build:** 三个部署单元的最小可运行骨架和“一条命令”的日常开发循环：Go module 下 `cmd/platform` 与 `cmd/mcp-server` 各自提供 `/healthz`；`agent/` 是 Node 22 + TypeScript + pnpm 包，依赖锁定版本的 pi SDK，提供 `/healthz`；`web/` 是 Vite + React 18 + TS + Ant Design 5 脚手架，渲染一个占位页；`deploy/docker-compose.dev.yml` 起本地 PG（15432）与 Redis（16379），compose 项目名固定 `k8s-platform`；`deploy/docker-compose.yml` 是运维机用的完整形态（platform、mcp-server、agent、pg、redis）；三个多阶段 Dockerfile；`deploy/.env.example` 列全变量；Makefile 提供 `dev` / `fake-alert`（此时只发一个示例 payload 到 healthz 旁的临时端点或提示未实现）/ `lint` / `test` / `build` / `deploy` / `env`；GitHub Actions 在 PR 跑 golangci-lint、go test、web 构建、agent 类型检查，在 main 额外构建三个镜像推 GHCR（或阿里云 ACR）。最后创建**公开**的 GitHub 仓库 `k8s-platform` 并推送，`k8s-dev` 内 `gh` 已登录。

**Blocked by:** 01

**Status:** ready-for-human

- [ ] `make dev` 在 `k8s-dev` 一条命令拉起：PG、Redis、platform `/healthz`、mcp-server `/healthz`、agent `/healthz`、web 热重载页面
- [ ] `make lint`、`make test`、`make build` 通过；`go test ./...` 至少包含一个冒烟测试
- [ ] 三个 Dockerfile 在本地构建成功并推到镜像仓库；`make deploy` 已实现——若 03 已完成则在 `k8s-ops` 上验证五个服务 healthy，否则在 `## Comments` 注明待 03 完成后验证（不阻塞本 ticket）
- [ ] CI 在 GitHub 上绿：PR 检查齐全，main 推送后三个镜像出现在镜像仓库
- [ ] 仓库公开可见，README 有项目一句话与架构占位；`.gitignore` 覆盖 `.env`、`node_modules`、构建产物；提交历史无密钥、无内网地址
- [x] `deploy/README.md` 说明 `make deploy` / `make env` 的用法与前置条件
- [ ] 完成后在 `.scratch/k8s-platform/issues/` 的每个 ticket 的 `## Comments` 下追加一行：仓库已推送，可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues（切换本身不在本 ticket 内）

## Comments

- claimed by codex-root at 2026-12-08 21:15 +08:00
- 2026-12-08 22:18 +08:00: 本地骨架完成：`cmd/platform`、`cmd/mcp-server`、`agent/`、`web/`、compose、三个 Dockerfile、`deploy/.env.example`、Makefile、CI workflows 与 `deploy/README.md` 均已落盘。`make lint`、`make test` 通过（`go test ./...`、agent `tsc --noEmit`、web 7 条 Vitest）；`go build` 与 web production build 通过；OpenAPI 生成检查 44 operations 通过。
- 阻塞（需人工/环境）：Docker Desktop WSL integration 未开启，`make dev`、`docker compose`、三个镜像构建与 GHCR 无法验证；`gh` 未登录，公开 GitHub 仓库、远程推送与 CI 绿未完成，因此 `make build` 的 docker 段与“仓库公开可见”项保持未勾选。
