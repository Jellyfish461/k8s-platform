# 01: `k8s-dev` 开发机与仓库迁移

**What to build:** 一个与 `warden-dev` 完全隔离的 WSL2 开发环境，成为仓库的唯一所在地：新建 Ubuntu 24.04 distro `k8s-dev`，装齐 Go 1.24+、kubectl、helm、Node 22、pnpm、gh；开启 WSL2 mirrored networking；把仓库从 `D:\xiangmu-study\k8s-platform` 迁入 WSL2 文件系统 `~/k8s-platform` 并 `git init` 提交；Windows 侧能经 UNC 路径读写、经 `wsl -d k8s-dev -- ...` 执行。写 `docs/DEVENV.md` 记录全部事实（distro 名、路径、工具版本、UNC 路径、mirrored 验证方式、Docker Desktop integration 只对 `k8s-dev` 开启）。

**Blocked by:** None (can start immediately)

**Status:** ready-for-human

- [x] `wsl -l -v` 显示 `k8s-dev`，`warden-dev` 的文件、安装的软件、`.wslconfig` 之外的一切未被改动
- [ ] 在 `k8s-dev` 内 `go version`、`kubectl version --client`、`helm version`、`node -v`（≥22）、`pnpm -v`、`gh --version`、`docker version` 均可用（Docker 经 Docker Desktop WSL integration，仅对 `k8s-dev` 开启）
- [ ] `%USERPROFILE%\.wslconfig` 含 mirrored networking，`k8s-dev` 内 `ip addr` 能看到宿主机局域网 IP；重启 WSL 后仍生效（配置已写入，待 `wsl --shutdown` 后验证）
- [x] 仓库位于 `~/k8s-platform`（ext4），`git log` 有首个提交，`D:\` 原目录保留只读副本或已删除并在 DEVENV.md 注明
- [x] 一个临时 Go 程序与一个临时 Node 脚本在 `k8s-dev` 内编译/运行成功，然后删除
- [x] 从 Windows PowerShell 能 `Get-ChildItem \\wsl.localhost\k8s-dev\home\<user>\k8s-platform`
- [x] `docs/DEVENV.md` 完整，`AGENTS.md` 的隔离约束与之一致

## Comments

- 2026-12-08 22:18 +08:00: `k8s-dev`（Ubuntu 24.04.5，用户 `dev`）与 `/home/dev/k8s-platform` 已就绪；Go 1.24.6、Node 22.20.0、pnpm 10.34.6、kubectl 1.31.14、helm 3.17.3、gh 2.45.0 可用；临时 Go/Node 程序均通过；Windows UNC 访问已验证；`D:\xiangmu-study\k8s-platform` 保留为迁移前只读副本。
- 待人工完成：Docker Desktop 仅对 `k8s-dev` 开启 WSL integration；执行 `wsl --shutdown` 后复核 mirrored networking；`gh auth login`。前两项会短暂中断当前 Vite 服务。
