# 03: 运维机 docker-compose 底座

**What to build:** 平台将来运行的地方：在 VMware 桥接网络里新建 `k8s-ops`（Ubuntu 24.04，2C/4G），安装 Docker Engine + compose 插件，非 root 用户可用的 docker；仓库里的 `deploy/docker-compose.yml` 此时只包含平台自有的 PostgreSQL 16 与 Redis 7（带数据卷与健康检查），`deploy/.env.example` 列出全部变量，真实 `.env` 由运维机本地生成（随机密码）；`k8s-dev` 到 `k8s-ops` 的 SSH 免密配置好（供 `make deploy`）。IP、SSH 用户、compose 用法写入 `docs/DEVENV.md` 与 `deploy/README.md`。

**Blocked by:** None (can start immediately)

**Status:** done

- [x] `k8s-ops` 存在，桥接网络，IP 固定并记录；`docker compose version` 可用；`docker ps` 不需要 sudo
- [x] `deploy/docker-compose.yml` 含 `postgres:16` 与 `redis:7` 服务，命名卷持久化，健康检查通过；`docker compose ps` 全部 healthy
- [x] `.env` 不在 git 中（`.gitignore` 覆盖 `.env`），`.env.example` 与真实变量一一对应
- [x] PG 与 Redis 只监听运维机内网地址与默认容器端口（不对公网），`k8s-dev` 内 `ssh k8s-ops docker compose ps` 成功
- [x] 没有任何既有 VM 被改动

## Comments

- claimed by codex-root at 2026-12-09 10:25 +08:00
- 2026-12-09 11:10 +08:00: `k8s-ops` 已安装 Docker Engine 29.1.3 与 Compose 2.40.3，`admin1` 在 docker 组。`deploy/.env` 在运维机本地生成（0600，未跟踪）；`postgres:16-alpine` 与 `redis:7-alpine` 均 healthy；命名卷 `k8s-platform_platform_pg_data` 已创建；容器不发布宿主端口；`ssh k8s-ops docker compose ps` 成功。Docker Hub 直连 IPv6 超时，已配置 registry mirror。运维机自带的 PostgreSQL 16 仅监听 `127.0.0.1:5432`，未改动。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
