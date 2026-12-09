# 08: 仓库骨架、本地开发循环与 CI

**What to build:** 三个部署单元的最小可运行骨架和“一条命令”的日常开发循环：Go module 下 `cmd/platform` 与 `cmd/mcp-server` 各自提供 `/healthz`；`agent/` 是 Node 22 + TypeScript + pnpm 包，依赖锁定版本的 pi SDK，提供 `/healthz`；`web/` 是 Vite + React 18 + TS + Ant Design 5 脚手架，渲染一个占位页；`deploy/docker-compose.dev.yml` 起本地 PG（15432）与 Redis（16379），compose 项目名固定 `k8s-platform`；`deploy/docker-compose.yml` 是运维机用的完整形态（platform、mcp-server、agent、pg、redis）；三个多阶段 Dockerfile；`deploy/.env.example` 列全变量；Makefile 提供 `dev` / `fake-alert`（此时只发一个示例 payload 到 healthz 旁的临时端点或提示未实现）/ `lint` / `test` / `build` / `deploy` / `env`；GitHub Actions 在 PR 跑 golangci-lint、go test、web 构建、agent 类型检查，在 main 额外构建三个镜像推 GHCR（或阿里云 ACR）。最后创建**公开**的 GitHub 仓库 `k8s-platform` 并推送，`k8s-dev` 内 `gh` 已登录。

**Blocked by:** 01

**Status:** done

- [x] `make dev` 在 `k8s-dev` 一条命令拉起：PG、Redis、platform `/healthz`、mcp-server `/healthz`、agent `/healthz`、web 热重载页面
- [x] `make lint`、`make test`、`make build` 通过；`go test ./...` 至少包含一个冒烟测试
- [x] 三个 Dockerfile 本地构建成功并推送 GHCR；`make deploy` 在 `k8s-ops` 验证五个服务 healthy
- [x] CI 在 GitHub 上绿：PR 检查齐全，main 推送后三个镜像出现在镜像仓库
- [x] 仓库公开可见，README 有项目一句话与架构占位；`.gitignore` 覆盖 `.env`、`node_modules`、构建产物；提交历史无密钥、无内网地址
- [x] `deploy/README.md` 说明 `make deploy` / `make env` 的用法与前置条件
- [x] 完成后在 `.scratch/k8s-platform/issues/` 的每个 ticket 的 `## Comments` 下追加一行：仓库已推送，可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues（切换本身不在本 ticket 内）

## Comments

- claimed by codex-root at 2026-12-08 21:15 +08:00
- 2026-12-08 22:18 +08:00: 本地骨架完成：`cmd/platform`、`cmd/mcp-server`、`agent/`、`web/`、compose、三个 Dockerfile、`deploy/.env.example`、Makefile、CI workflows 与 `deploy/README.md` 均已落盘。`make lint`、`make test` 通过（`go test ./...`、agent `tsc --noEmit`、web 7 条 Vitest）；`go build` 与 web production build 通过；OpenAPI 生成检查 44 operations 通过。
- 阻塞（需人工/环境）：Docker Desktop WSL integration 未开启，`make dev`、`docker compose`、三个镜像构建与 GHCR 无法验证；`gh` 未登录，公开 GitHub 仓库、远程推送与 CI 绿未完成，因此 `make build` 的 docker 段与“仓库公开可见”项保持未勾选。
- 2026-12-08 23:00 +08:00: 复核：此前 `make lint` / `make test` / Go 与 Web build 已通过；当前 `k8s-dev` 内仍无 `docker`（Docker Desktop integration 未启用），`gh` 未登录且 `git remote` 为空，因此 `make dev`、镜像推送、GitHub CI 与公开仓库仍未验证。保持 ready-for-human。
- 2026-12-09 10:15 +08:00: Docker Desktop integration 已由用户启用，`k8s-dev` 内 `docker` 29.9.3 与 `docker compose` 5.7.0 可用。08 剩余阻塞为 `gh` 登录、公开仓库、远程推送、CI 与镜像验证。
- 2026-12-09 13:10 +08:00: 本地闭环完成。`make lint`、`make test`、`make build` 全绿；三张镜像本地构建成功（`k8s-platform/platform:dev`、`k8s-platform/mcp-server:dev`、`k8s-platform/agent:dev`）。`make dev` 一条命令验证：PG/Redis healthy，platform 8080、mcp-server 8081、agent 8090、web 均返回 200；web 因手动预览占用 5173 自动落在 5174。修复了两个真实问题：`dev-infra` 改为 `up -d --wait` 避免 platform 先于 PG 启动；Dockerfile 增加 `GOPROXY=https://goproxy.cn,direct`，agent 基础镜像固定到 `node:22.20-alpine`（满足 engines >=22.19）。仍阻塞：`gh` 未登录、`git remote` 为空，因此公开仓库、推送、CI 绿与 GHCR 镜像未完成，`make deploy` 也未验证（依赖已推送镜像）。需人工在 Windows 与 `k8s-dev` 执行 `gh auth login` 后继续。
- 2026-12-09 14:55 +08:00: 完成。公开仓库 https://github.com/Jellyfish461/k8s-platform 已推送；CI run `48245312832` 全绿（go、agent、web、images 三矩阵）。GHCR 三镜像已推送并由 `k8s-ops` 匿名拉取验证：`ghcr.io/jellyfish461/k8s-platform-platform:d3caa668d036d0475d3a48bca36d570fa9df78d8`、`...-mcp-server:...`、`...-agent:...`。`make deploy OPS_HOST=k8s-ops OPS_DIR=/home/admin1/k8s-platform` 在运维机完成 pull + up，platform / mcp-server / agent / postgres / redis 五个服务全部 healthy，0 restarts。仓库审计：166 个跟踪文件，无 `.env`、`node_modules`、构建缓存、私钥或真实内网 IP；`deploy/README.md` 的运维机用户名已改为占位符。可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
