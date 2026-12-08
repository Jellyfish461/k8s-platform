# 开发环境事实

更新时间：2026-12-08（Asia/Shanghai）。

## 结论

- **开发真源在 WSL2 distro `k8s-dev`**：Ubuntu 24.04.5 LTS，普通用户 `dev`，仓库位于 `/home/dev/k8s-platform`。
- Windows 侧通过 `\\wsl.localhost\k8s-dev\home\dev\k8s-platform` 访问同一份文件；`D:\xiangmu-study\k8s-platform` 是迁移前副本，**不再作为开发目录**。
- 所有命令统一经 `wsl.exe -d k8s-dev --exec bash -lc '<command>'` 执行。不要修改 `warden-dev`；它属于另一个项目且当前停止。
- 仓库已完成本地 `git init` 与首次提交；`gh` 未登录；GitHub 远程仓库与 CI 尚未创建。

## 工具版本

| 工具 | 版本 / 状态 |
|---|---|
| WSL | 2.7.14，`k8s-dev` 运行中 |
| Ubuntu | 24.04.5 LTS |
| Go | 1.24.6 linux/amd64 |
| Node.js | 22.20.0 |
| pnpm | 10.34.6（由 `package.json` 的 `packageManager` 与 Corepack 锁定） |
| kubectl | v1.31.14，**无 context** |
| Helm | v3.17.3 |
| GitHub CLI | 2.45.0（Ubuntu 包），**未登录** |
| Git | 2.43.0 |
| Docker CLI | 29.9.3（来自 Docker Desktop 的 Windows CLI） |
| Docker daemon | **WSL integration 未启用**：`docker info` 报 “docker could not be found in this WSL 2 distro” |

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

## 网络

- `C:\Users\<user>\.wslconfig` 已写入 `networkingMode=mirrored`、`dnsTunneling=true`、`firewall=true`、`autoProxy=true`，以及 `hostAddressLoopback=true`。
- **配置尚未生效**：当前 `k8s-dev` 仍为 NAT 网络（`eth0` 为 WSL 私有地址），Windows 侧存在对应的 `vEthernet (WSL)` 适配器。验证 mirrored 需要 `wsl --shutdown` 后重新启动所有 distro；这会同时停止 `docker-desktop`，因此安排在无并行任务时执行。
- 当前 NAT 下 Windows 已实测可通过 `http://127.0.0.1:5173` 访问 WSL 内的 Vite（WSL localhost forwarding）。若该转发失效，可用 `wsl.exe -d k8s-dev --exec bash -lc 'hostname -I'` 取得地址，并以 `pnpm dev --host 0.0.0.0` 启动 Vite；或临时配置 Windows `netsh interface portproxy`。文档与提交中不记录具体内网地址。

## 本地网页开发

```bash
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm install'
wsl.exe -d k8s-dev --exec bash -lc 'cd ~/k8s-platform/web && pnpm dev --host 0.0.0.0'
```

- Vite 默认端口 `5173`；前端默认启用 MSW，所有接口由 OpenAPI mock 提供，不依赖 02–07 的 VM。
- 关闭 mock 后，`/api` 代理到 `VITE_PLATFORM_URL`（默认 `http://127.0.0.1:8080`）；后端未就绪时页面显示统一错误态。
- 质量命令：`pnpm typecheck`、`pnpm test`、`pnpm build`、`node ../scripts/openapi-generate.mjs --check`。

## 隔离与固定值

- 只允许本项目使用 `k8s-dev`；**不得修改 `warden-dev`**，不得改动任何既有 VM。
- compose 项目名固定 `k8s-platform`；本地 PostgreSQL / Redis 宿主端口固定 `15432` / `16379`。
- 业务集群 VM 命名固定 `k8s-master`、`k8s-worker1`、`k8s-worker2`；运维机固定 `k8s-ops`。
- kubeconfig context 固定 `k8s-business`。
- 中间件密码只在业务集群 Secret；平台凭据只在 `deploy/.env`；`.env` 已被 `.gitignore` 覆盖，永不提交。

## 尚未完成

1. 在 Docker Desktop → Settings → Resources → WSL Integration 中只勾选 `k8s-dev`，不勾选也不修改 `warden-dev`；随后验证 `docker info` 与 `docker compose config`。
2. 在无并行任务时执行 `wsl --shutdown`，重新启动 `k8s-dev`，验证 mirrored networking 与 Windows `localhost` 直达。
3. 在 Windows 与 `k8s-dev` 各完成一次 `gh auth login`，创建公开仓库 `k8s-platform`，推送后验证 CI 与 GHCR 镜像。
4. tickets 02–07 的 VMware VM、K3s、监控栈、中间件、业务 namespace、webhook 入站仍未创建；网页线不依赖这些环境。
