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

收敛窗口与级别映射也由 `deploy/.env` 配置：

```sh
PLATFORM_CONVERGENCE_DEDUP_WINDOW=5m
PLATFORM_CONVERGENCE_GROUP_WINDOW=3m
PLATFORM_CONVERGENCE_SEAL_WINDOW=10m
PLATFORM_CONVERGENCE_SEVERITY_MAP=critical=critical,crit=critical,page=critical,warning=warning,warn=warning,info=info,information=info
PLATFORM_CONVERGENCE_SEVERITY_ORDER=critical,warning,info
PLATFORM_CONVERGENCE_DEFAULT_SEVERITY=warning
```

通知与收敛时限同样在 `deploy/.env` 配置；批准 / 拒绝链接的签名密钥必须让
`platform` 与 `mcp-server` 使用同一个值：

```sh
PLATFORM_PUBLIC_BASE_URL=http://<ops-ip>:8080
PLATFORM_NOTIFICATION_TOKEN_SECRET=<random>
MCP_NOTIFICATION_TOKEN_SECRET=<same-random>
MCP_CONVERGENCE_TIMEOUT=2m
MCP_CONVERGENCE_POLL=2s
```

未显式设置时两者回退到 `MCP_INTERNAL_TOKEN`，便于本地兼容；部署到运维机时应生成独立随机值。

巡检调度、保留期与阈值使用 5 字段 cron 与 Go duration：

```sh
PLATFORM_INSPECTION_SCHEDULE=*/5 * * * *
PLATFORM_INSPECTION_RETENTION=720h
PLATFORM_INSPECTION_THRESHOLDS={"redis.memory_used_ratio":{"Warn":80,"Crit":90},"redis.connected_clients":{"Warn":200,"Crit":500},"kafka.consumer_group_lag":{"Warn":1000,"Crit":10000},"kafka.under_replicated_partitions":{"Warn":1,"Crit":3},"mysql.slow_query_count":{"Warn":10,"Crit":50},"mysql.connected_threads":{"Warn":150,"Crit":300}}
```

Redis 只保存可重建的去重 / 成组窗口；信号与故障事实始终以 PostgreSQL 为准。

## 业务集群接入

`platform` 和 `mcp-server` 需要一个指向业务集群的 kubeconfig。Compose 将该文件只读挂载到
`/run/secrets/kubeconfig`；宿主路径由 `deploy/.env` 的
`PLATFORM_KUBECONFIG_PATH` 指定，未设置时 compose 会直接报错，避免静默挂载
错误路径。

```sh
PLATFORM_KUBECONFIG_PATH=/home/<ops-user>/.kube/k8s-business.yaml
PLATFORM_BOOTSTRAP_CLUSTER_ID=tgt-cluster
PLATFORM_BOOTSTRAP_CLUSTER_NAME=business
PLATFORM_BOOTSTRAP_CLUSTER_CONTEXT=k8s-business
PLATFORM_PROMETHEUS_URL=
PLATFORM_LOKI_URL=
```

`PLATFORM_BOOTSTRAP_CLUSTER_ID` 留空时不自动创建目标。context 留空时使用 kubeconfig 的 current-context。事件 informer 只接 `type=Warning`，首次同步按
`PLATFORM_EVENT_LOOKBACK`（默认 `15m`）过滤更早的历史事件；同一
`reason + involvedObject` 只保留一条事件信号并同步 `count` / `last_seen`。

## 完整形态

`docker-compose.yml` 包含 `web`、`platform`、`mcp-server`、`agent`、`postgres`、`redis` 六个常驻服务，以及一次性的 `migrate` 服务。PostgreSQL、Redis、`platform`、`mcp-server`、`agent` 不发布宿主端口；只有 `web` 的 `8080` 对外。`web` 是 Nginx 托管的纯前端，同源反代 `/api` 与 `/healthz`，并关闭 SSE 缓冲。

首次打开 `http://<ops-ip>:8080` 时，页面会引导创建首位管理员。`deploy/.env` 中的 `PLATFORM_ADMIN_EMAIL` / `PLATFORM_ADMIN_PASSWORD` 是可选的兼容 seed：两者都为空时不会预置账号；非空时只在该邮箱不存在时创建，不会在重启时重置已有密码。后续自助注册由 `PLATFORM_ALLOW_REGISTRATION` 控制，默认关闭；管理员可在设置页调整成员角色。

数据库迁移不再由应用启动执行：`migrate` 服务运行
`platform --migrate` 后退出，`platform` 与 `mcp-server` 启动时只校验 schema
版本等于嵌入迁移的最新版本，不一致即拒绝启动并提示运行 `platform --migrate`。
`mcp-server` 使用 `MCP_DATABASE_URL`（compose 内指向 `postgres:5432`）连接同一个数据库。

```sh
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env config
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env up -d --build
docker compose --project-name k8s-platform -f deploy/docker-compose.yml --env-file deploy/.env ps
```

健康检查：

```sh
curl -fsS http://127.0.0.1:8080/healthz
```

返回 `version` 与 `commit`，二者在部署时都等于所部署的提交 sha；侧边栏底部也显示这两个值。

## 数据库迁移：expand / contract

迁移与应用分离后，回滚镜像不能回滚 schema。每次 schema 变更按两阶段发布：

1. **expand**：只新增表 / 列 / 索引，旧应用仍可运行；随新镜像一起部署。
2. **contract**：等所有实例都升级并稳定后，再删除旧列 / 旧表。

`internal/store/schema_migration_test.go` 断言过期 schema 被拒绝、迁移可重复执行且迁移后校验通过。

## 镜像

- `Dockerfile.platform`
- `Dockerfile.mcp-server`
- `Dockerfile.agent`
- `Dockerfile.web`

四个镜像均从仓库根目录构建。Go / Agent 镜像使用多阶段构建与非 root 运行用户；Web 镜像由 Nginx 托管静态资源。

## 部署到运维机

前置条件：`k8s-dev` 到 `k8s-ops` 已配置 SSH 免密；运维机已安装 Docker Engine 与 compose 插件；`deploy/.env` 已在运维机本地生成。真实内网地址只记录在本地未跟踪的 `env/README.local.md`，不提交到公开仓库。

```sh
make deploy OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform IMAGE_TAG=<commit-sha> \
  SMOKE_EMAIL=<admin> SMOKE_PASSWORD=<password>
```

`make deploy` 先把运维机 `deploy/.env` 中四个镜像的 tag 替换为 `IMAGE_TAG`，按序
拉起 `postgres/redis → migrate → platform → mcp-server → agent → web`，等待
`/healthz`，再运行 `scripts/smoke-auth.sh`。任一步失败都会恢复更新前的镜像并再次
等待健康；镜像与版本号只写 `deploy/.env`，不输出凭据。

回滚必须显式给出目标提交：

```sh
make rollback OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform IMAGE_TAG=<previous-sha>
```

若要从当前源码在运维机构建（首次部署或未发布镜像时）：

```sh
make deploy-build OPS_HOST=k8s-ops OPS_DIR=/home/<ops-user>/k8s-platform
```

两个命令都只更新 compose 服务，不修改业务集群，也不接触中间件凭据。

运维机磁盘紧张或无法直连 Go 模块代理时，可在开发机构建后传输镜像（`k8s-dev` 与 `k8s-ops` 同为 amd64）：

```sh
docker build --build-arg VERSION=<sha> --build-arg COMMIT=<sha> -f deploy/Dockerfile.platform -t k8s-platform/platform:<sha> .
docker build --build-arg VERSION=<sha> --build-arg COMMIT=<sha> -f deploy/Dockerfile.mcp-server -t k8s-platform/mcp-server:<sha> .
docker build -f deploy/Dockerfile.agent -t k8s-platform/agent:<sha> .
docker build -f deploy/Dockerfile.web -t k8s-platform/web:<sha> .
docker save k8s-platform/platform:<sha> k8s-platform/mcp-server:<sha> \
  k8s-platform/agent:<sha> k8s-platform/web:<sha> | ssh k8s-ops docker load
```

随后把运维机 `deploy/.env` 中 `PLATFORM_IMAGE` / `MCP_SERVER_IMAGE` / `AGENT_IMAGE` / `WEB_IMAGE` 指向 `:<sha>` 镜像，并同步 `PLATFORM_VERSION` / `PLATFORM_COMMIT` / `MCP_*` / `AGENT_*`，再执行 `docker compose up -d --remove-orphans`。

## 业务发布通道

迷你订单系统通过 Helm 发布，镜像 tag 必须是提交 sha：

```sh
make release-order RELEASE_VERSION=v2026.12.14 ORDER_IMAGE_SHA=<commit-sha> \
  PLATFORM_ADMIN_EMAIL=<admin> PLATFORM_ADMIN_PASSWORD=<password>
```

发布前创建 `release_records`，发布结果通过 `GET /api/v1/releases?kind=order-system`
查询。`helm upgrade --atomic` 在等待超时时自动回到上一个 release；记录状态为
`rolled_back`，并保留上一版本与镜像 sha。

## 被管环境校验

CI 的 `env` 作业和本地都运行同一条命令：

```sh
make validate-env
```

它执行 Helm lint / 渲染、kubeconform 清单 schema 校验，并用 `promtool check rules`
校验渲染出的 PrometheusRule。任一失败即退出非零。

## 供应链

CI 在 push 到 `main` 时把五个镜像推送到 GHCR，并附带 SBOM 与 provenance；
Trivy 对每个镜像扫描 `HIGH` / `CRITICAL` 漏洞，发现即失败。GitHub Actions 全部固定到
提交 sha，释放产物包含提交号与 `SHA256SUMS`。

部署后做黑盒验收：

```sh
BASE_URL=http://<ops>:8080 SMOKE_EMAIL=<admin> SMOKE_PASSWORD=<password> sh scripts/smoke-auth.sh
make web-acceptance   # 全新 volume + 真实 web 镜像，验证注册/登录/RBAC/SPA
```

运维机首次准备：

```sh
ssh k8s-ops 'sudo mkdir -p ~/k8s-platform'
rsync -az --delete --exclude deploy/.env --exclude node_modules --exclude bin --exclude web/dist \
  ./ k8s-ops:~/k8s-platform/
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
