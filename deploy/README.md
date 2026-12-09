# 部署

平台自身与被管理的集群严格分离：本目录只描述运行在运维机 `k8s-ops` 上的容器，不包含任何业务集群清单。

## 本地依赖

开发用的 PostgreSQL 16 与 Redis 7 由 `docker-compose.dev.yml` 提供，compose 项目名固定为 `k8s-platform`，宿主端口固定为 `15432` / `16379`。

```sh
./scripts/bootstrap-env.sh
docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env up -d
docker compose --project-name k8s-platform -f deploy/docker-compose.dev.yml --env-file deploy/.env ps
```

`deploy/.env` 由脚本在本地生成随机值，`.gitignore` 已覆盖，禁止提交。`.env.example` 与真实变量一一对应。

## 完整形态

`docker-compose.yml` 包含 `platform`、`mcp-server`、`agent`、`postgres`、`redis` 五个服务。PostgreSQL 与 Redis 不暴露宿主端口；只有 `platform` 的 `8080` 对外。

```sh
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env config
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env ps
```

健康检查：

```sh
curl -fsS http://127.0.0.1:8080/healthz
```

## 镜像

- `Dockerfile.platform`
- `Dockerfile.mcp-server`
- `Dockerfile.agent`

三个镜像均从仓库根目录构建，使用多阶段构建与非 root 运行用户。

## 部署到运维机

前置条件：`k8s-dev` 到 `k8s-ops` 已配置 SSH 免密；运维机已安装 Docker Engine 与 compose 插件；`deploy/.env` 已在运维机本地生成。真实内网地址只记录在本地未跟踪的 `env/README.local.md`，不提交到公开仓库。

```sh
make deploy OPS_HOST=k8s-ops OPS_DIR=/home/admin1/k8s-platform
```

该命令只更新 compose 服务，不修改业务集群，也不接触中间件凭据。

运维机首次准备：

```sh
ssh k8s-ops 'sudo mkdir -p /home/admin1/k8s-platform'
rsync -az --delete --exclude deploy/.env --exclude node_modules --exclude bin --exclude web/dist \
  ./ k8s-ops:/home/admin1/k8s-platform/
ssh k8s-ops 'cd ~/k8s-platform && sh scripts/bootstrap-env.sh'
```

基础依赖只启动 PostgreSQL 与 Redis：

```sh
ssh k8s-ops 'cd ~/k8s-platform && docker compose --project-name k8s-platform -f deploy/docker-compose.yml up -d postgres redis'
ssh k8s-ops 'cd ~/k8s-platform && docker compose --project-name k8s-platform -f deploy/docker-compose.yml ps'
```

Docker Hub 直连不稳定时，运维机 `/etc/docker/daemon.json` 使用 registry mirror：

```json
{
  "registry-mirrors": ["https://docker.m.daocloud.io"]
}
```

修改后 `sudo systemctl restart docker`。PG/Redis 不发布宿主端口，命名卷为 `k8s-platform_platform_pg_data`。
