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

前置条件：`k8s-dev` 到 `k8s-ops` 已配置 SSH 免密；运维机已安装 Docker Engine 与 compose 插件；`deploy/.env` 已在运维机本地生成。

```sh
make deploy OPS_HOST=<ssh-host> OPS_DIR=<deploy-dir>
```

该命令只更新 compose 服务，不修改业务集群，也不接触中间件凭据。
