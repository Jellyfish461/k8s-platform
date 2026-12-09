# 01: `k8s-dev` 开发机与仓库迁移

**What to build:** 一个与 `warden-dev` 完全隔离的 WSL2 开发环境，成为仓库的唯一所在地：新建 Ubuntu 24.04 distro `k8s-dev`，装齐 Go 1.24+、kubectl、helm、Node 22、pnpm、gh；开启 WSL2 mirrored networking；把仓库从 `D:\xiangmu-study\k8s-platform` 迁入 WSL2 文件系统 `~/k8s-platform` 并 `git init` 提交；Windows 侧能经 UNC 路径读写、经 `wsl -d k8s-dev -- ...` 执行。写 `docs/DEVENV.md` 记录全部事实（distro 名、路径、工具版本、UNC 路径、mirrored 验证方式、Docker Desktop integration 只对 `k8s-dev` 开启）。

**Blocked by:** None (can start immediately)

**Status:** done

- [x] `wsl -l -v` 显示 `k8s-dev`，`warden-dev` 的文件、安装的软件、`.wslconfig` 之外的一切未被改动
- [x] 在 `k8s-dev` 内 `go version`、`kubectl version --client`、`helm version`、`node -v`（≥22）、`pnpm -v`、`gh --version`、`docker version` 均可用（Docker 经 Docker Desktop WSL integration，仅对 `k8s-dev` 开启）
- [x] `%USERPROFILE%\.wslconfig` 含 mirrored networking，`k8s-dev` 内 `ip addr` 能看到宿主机局域网 IP；重启 WSL 后仍生效（已于 2026-12-09 执行 `wsl --shutdown` 后验证）
- [x] 仓库位于 `~/k8s-platform`（ext4），`git log` 有首个提交，`D:\` 原目录保留只读副本或已删除并在 DEVENV.md 注明
- [x] 一个临时 Go 程序与一个临时 Node 脚本在 `k8s-dev` 内编译/运行成功，然后删除
- [x] 从 Windows PowerShell 能 `Get-ChildItem \\wsl.localhost\k8s-dev\home\<user>\k8s-platform`
- [x] `docs/DEVENV.md` 完整，`AGENTS.md` 的隔离约束与之一致

## Comments

- 2026-12-08 22:18 +08:00: `k8s-dev`（Ubuntu 24.04.5，用户 `dev`）与 `/home/dev/k8s-platform` 已就绪；Go 1.24.6、Node 22.20.0、pnpm 10.34.6、kubectl 1.31.14、helm 3.17.3、gh 2.45.0 可用；临时 Go/Node 程序均通过；Windows UNC 访问已验证；`D:\xiangmu-study\k8s-platform` 保留为迁移前只读副本。
- 待人工完成：Docker Desktop 仅对 `k8s-dev` 开启 WSL integration；执行 `wsl --shutdown` 后复核 mirrored networking；`gh auth login`。前两项会短暂中断当前 Vite 服务。
- 2026-12-08 23:00 +08:00: 复核：Go 1.24.6 / Node 22.20.0 / kubectl 1.31.14 / helm 3.17.3 与 mirrored `.wslconfig` 仍在；`docker` 在 `k8s-dev` 内仍不可用（Docker Desktop WSL integration 未启用），`gh` 未登录。保持 ready-for-human，待完成 Docker integration、`wsl --shutdown` 后网络复核与 `gh auth login`。
- 2026-12-09 10:15 +08:00: 用户完成 Docker Desktop WSL integration（仅 `k8s-dev`）。codex 复核：`docker` 29.9.3 / `docker compose` 5.7.0 在 `k8s-dev` 内可用；`wsl --shutdown` 重启后 `eth3` 仍与 Windows WLAN 同网段，mirrored networking 生效；Go 1.24.6、kubectl 1.36.1、Helm 3.17.3、Node 22.20.0、pnpm 10.34.6、gh 2.45.0 均可用。01 完成；`gh auth login` 属 08 前置，仍待完成。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
