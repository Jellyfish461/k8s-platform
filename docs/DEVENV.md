# 开发环境事实

更新时间：2026-12-09（Asia/Shanghai）。

## 结论

- **开发真源在 WSL2 distro `k8s-dev`**：Ubuntu 24.04.5 LTS，普通用户 `dev`，仓库位于 `/home/dev/k8s-platform`。
- Windows 侧通过 `\\wsl.localhost\k8s-dev\home\dev\k8s-platform` 访问同一份文件；`D:\xiangmu-study\k8s-platform` 是迁移前副本，**不再作为开发目录**。
- 所有命令统一经 `wsl.exe -d k8s-dev --exec bash -lc '<command>'` 执行。不要修改 `warden-dev`；它属于另一个项目且当前停止。
- 仓库已推送到公开 GitHub 仓库 `Jellyfish461/k8s-platform`；`gh` 已在 `k8s-dev` 登录；CI 全绿，GHCR 已发布三张镜像。
- Docker Desktop 的 WSL integration 已启用，`k8s-dev` 内可直接使用 `docker` 与 `docker compose`。

## 工具版本

| 工具 | 版本 / 状态 |
|---|---|
| WSL | 2.7.14，`k8s-dev` 运行中 |
| Ubuntu | 24.04.5 LTS |
| Go | 1.24.6 linux/amd64 |
| Node.js | 22.20.0 |
| pnpm | 10.34.6（由 `package.json` 的 `packageManager` 与 Corepack 锁定） |
| kubectl | v1.36.1，context `k8s-business` 指向 `k8s-master` |
| Helm | v3.17.3 |
| GitHub CLI | 2.45.0（Ubuntu 包），已登录 `Jellyfish461` |
| Git | 2.43.0 |
| Docker CLI | 29.9.3（来自 Docker Desktop） |
| Docker daemon | 可用；WSL integration 仅对 `k8s-dev` 开启，`docker compose` v5.7.0 |

## 目录

| 位置 | 说明 |
|---|---|
| `/home/dev/k8s-platform` | WSL 内开发真源 |
| `\\wsl.localhost\k8s-dev\home\dev\k8s-platform` | Windows 资源管理器 / 编辑器路径 |
| `D:\xiangmu-study\k8s-platform` | 迁移前副本，保留只读参考 |

从 PowerShell 进入 WSL 仓库：

```powershell
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform && bash'
```

## 运维机 k8s-ops

- `k8s-dev` 的 `~/.ssh/config` 已配置别名 `k8s-ops`（用户见本地 `env/README.local.md`），`ssh k8s-ops` 免密；真实内网地址只记录在本地未跟踪的 `env/README.local.md`，不提交到公开仓库。
- Docker Engine 29.1.3、Compose v2.40.3 已安装；项目用户在 `docker` 组，`docker ps` 不需要 sudo。
- 项目用户已配置免密 sudo，仅用于本项目 VM 的自动化安装与巡检。
- Docker Hub 直连在此网络会 IPv6 超时，`/etc/docker/daemon.json` 已配置 registry mirror `https://docker.m.daocloud.io`。
- 仓库部署副本位于 `~/k8s-platform`，通过 `rsync` 从 `k8s-dev` 同步；`deploy/.env` 只在运维机本地生成，权限 `0600`。

compose 底座（PostgreSQL 16 + Redis 7）：

```sh
ssh k8s-ops 'cd ~/k8s-platform && docker compose --project-name k8s-platform -f deploy/docker-compose.yml up -d postgres redis'
ssh k8s-ops 'cd ~/k8s-platform && docker compose --project-name k8s-platform -f deploy/docker-compose.yml ps'
```

2026-12-09 已验证两个服务 `healthy`，命名卷为 `k8s-platform_platform_pg_data`，PG/Redis 只暴露容器端口，不发布宿主端口。

## 网络

- `C:\Users\<user>\.wslconfig` 已写入 `networkingMode=mirrored`、`dnsTunneling=true`、`firewall=true`、`autoProxy=true`，以及 `hostAddressLoopback=true`。
- **已验证 mirrored 生效**：2026-12-09 执行 `wsl --shutdown` 并重启后，`k8s-dev` 的 `eth3` 与 Windows WLAN 处于同一局域网；`hostname -I` 返回该地址。文档与提交中不记录具体内网地址。
- Windows 侧通过 `http://127.0.0.1:5173` 访问 WSL 内 Vite；若使用 NAT 回退模式且 localhost 转发失效，可用 `wsl.exe -d k8s-dev --exec bash -lc 'hostname -I'` 取得地址，并以 `pnpm dev --host 0.0.0.0` 启动 Vite。
- mirrored 模式下 WSL 出站正常，但 **LAN → WSL 入站默认被 Windows 防火墙拦截**。ticket 07 验证时已添加仅放行宿主机 LAN 网段 TCP 8080 的入站规则；规则名 `k8s-platform dev webhook 8080`。
- Docker Desktop 的 `docker run -p 8080:8080` 只在 WSL 命名空间内可见，VM 侧无法直连。需要在 `k8s-dev` 内直接监听（如 `python3 env/monitoring/tools/webhook-echo.py 8080`），不要用 Docker 端口发布验证 LAN 入站。

## 本地网页开发

```bash
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm install'
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm dev --host 0.0.0.0'
```

- Vite 默认端口 `5173`；前端默认启用 MSW，所有接口由 OpenAPI mock 提供，不依赖 02–07 的 VM。
- 关闭 mock 后，`/api` 代理到 `VITE_PLATFORM_URL`（默认 `http://127.0.0.1:8080`）；后端未就绪时页面显示统一错误态。
- 质量命令：`pnpm typecheck`、`pnpm test`、`pnpm build`、`node ../scripts/openapi-generate.mjs --check`。
- `make dev` 只用一条命令拉起 PostgreSQL/Redis（15432/16379）、platform（8080）、mcp-server（8081）、agent（8090）与 web（5173）。`dev-infra` 使用 `docker compose up -d --wait`，依赖 healthy 后才启动 Go/Node 进程。
- 如果 `deploy/.env` 被重新生成，而 Docker Desktop 里仍保留旧的 `k8s-platform_platform_pg_data` 卷，PostgreSQL 密码会与 `.env` 不一致。仅清理本地开发数据：

```sh
docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env down -v
make dev
```

- Docker Desktop 直连 Docker Hub 在部分网络下会走 IPv6 超时。可先从 `docker.m.daocloud.io/library/<image>:<tag>` 拉取并 `docker tag` 成 Dockerfile 需要的名字。
- Go Dockerfile 默认 `GOPROXY=https://proxy.golang.org,direct`（GitHub CI 使用）；`make build` 通过 `GO_DOCKER_PROXY` build-arg 覆盖为 `https://goproxy.cn,direct`，适配本地网络。

## 隔离与固定值

- 只允许本项目使用 `k8s-dev`；**不得修改 `warden-dev`**，不得改动任何既有 VM。
- compose 项目名固定 `k8s-platform`；本地 PostgreSQL / Redis 宿主端口固定 `15432` / `16379`。
- 业务集群 VM 命名固定 `k8s-master`、`k8s-worker1`、`k8s-worker2`；运维机固定 `k8s-ops`。
- kubeconfig context 固定 `k8s-business`。
- 中间件密码只在业务集群 Secret；平台凭据只在 `deploy/.env`；`.env` 已被 `.gitignore` 覆盖，永不提交。

## 仓库与交付状态

- 仓库：https://github.com/Jellyfish461/k8s-platform （公开，默认分支 `main`）。
- CI：run `48245312832` 全绿；go、agent、web 与三个镜像矩阵均通过。
- GHCR：`ghcr.io/jellyfish461/k8s-platform-{platform,mcp-server,agent}:<sha>` 已发布，`k8s-ops` 可匿名拉取。
- 部署：`make deploy OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform` 已在运维机验证，五个服务 healthy。
- tickets 01–09b 已完成；10 起仍为 `ready-for-agent`，按 `.scratch/k8s-platform/issues/` 的 frontier 继续。
