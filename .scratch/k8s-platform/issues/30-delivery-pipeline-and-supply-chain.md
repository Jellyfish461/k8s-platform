# 30: 交付通道——平台 CD、业务发布流水线与供应链

**What to build:** 平台自己发版不再靠人记 tag：每次部署都能回答“跑的是哪个提交”，发完自动冒烟，冒烟不过自动回到更新前的版本。业务应用（迷你订单系统）有一条真实的发布通道，每次发布留下版本与时间，为工单 33 的“变更可见”提供变更来源。被管环境的定义（helm chart、清单、告警规则）改坏了在 CI 就暴露，而不是部署时。镜像产出附带 SBOM 与来源证明并经过扫描。

**Blocked by:** None (can start immediately)

**Status:** done

所属规范：`spec-02-scope-closure-knowledge.md`

## 怎么做这张票

- 纪律同工单 29：按阶段、单独提交、证据入评论、只认外部证据、过不去就停。
- 部署动作不得打印或提交凭据与内网地址；运维机上的操作须用户授权（沿用既有做法）。
- “自动部署”在本票指一条从开发机发起、幂等、失败自动回滚的命令；CI 只负责构建与校验并产出 sha。

## 通过点

### 阶段 1 · 版本可追溯

- [x] 镜像以提交 sha 作为唯一部署标识；可变 tag 不再用于部署
- [x] 各服务的健康检查返回版本与提交号；界面可见
- [x] 部署与回滚各是一条命令，回滚目标显式给出；compose 的默认值不再把版本留成 `dev`

### 阶段 2 · 平台 CD

- [x] 一条命令完成：拉取指定 sha 的镜像、按序更新、等待健康、运行既有冒烟脚本；任一步失败自动回到更新前的镜像并报告
- [x] 数据库迁移从应用启动中分离为部署流程里的一次性任务；应用启动时校验 schema 已是最新，不一致则拒绝启动并报错；expand / contract 约定写进部署说明并有迁移测试佐证
- [x] CI 在 main 上构建并产出 sha 与校验和

### 阶段 3 · 业务发布通道

- [x] 迷你订单系统经一条命令完成 `helm upgrade`；发布记录（版本、镜像 sha、时间、操作者）可经 HTTP 接口查询
- [x] 发布失败（等待超时）自动回滚到上一个 release 版本，并留下记录
- [x] 经该通道发布一次后，集群里可观察到对应的版本变化（为工单 33 的变更事件做铺垫）

### 阶段 4 · 被管环境校验

- [x] CI 对 `env/` 执行 helm 渲染与 lint、清单 schema 校验、告警规则语法校验；任一失败即红
- [x] 故意提交一处坏清单或坏规则时 CI 失败（留一次证据后还原）

### 阶段 5 · 供应链

- [x] 镜像推送附带 SBOM 与 provenance
- [x] 镜像扫描进 CI，高危发现使作业失败；GitHub Actions 固定到提交 sha

## 测试标准

- CI 输出、镜像仓库里的标注、部署命令的输出是证据；运维栈上的部署与回滚实况记录是证据。
- 迁移的 expand / contract 用迁移测试与真实 PG 夹具验证。
- 不为发布通道新增测试缝；它的可观察面是 HTTP 接口与集群里的版本变化。

## 待确认的默认决定

1. 部署与发布的触发点：开发机命令（GitHub 托管 runner 到不了家庭网络）。自托管 runner 作为可选后续。
2. 迁移分离后，应用启动仍校验 schema 版本，不一致即拒绝启动。
3. 镜像扫描的阈值：高危即失败，中危告警。
4. 业务发布记录先存平台 PG，不引入新的存储。

## 范围外

- 多环境（开发 / 预发 / 生产）晋升流程。
- GitOps 工具接入。
- 变更事件的采集与使用（工单 33）。

## Comments

- 2026-12-14 10:33 +08:00: 由 2026-12 的多轮讨论与代码走查综合而成，所属规范 `spec-02-scope-closure-knowledge.md`；用户已确认拆分粒度、阻塞边与规范文件名。
- 2026-12-14 15:20 +08:00: 阶段 1–3 已由运维机实况与提交 `d74a036b553beb51bdb2235339e6d68f230d5513` 验证：成功发布 `rel-20261214-9cbbcd32` / `v20261214a`，失败发布 `rel-20261214-43a94ee4` / `v20261214-fail` 自动回滚；HTTP 发布记录含 `rel-20261214-804c35ff`、`rel-20261214-ee3836f4`；旧 agent 镜像失败 job `151417604381`、web 镜像失败 job `151433022155`；当前运维栈 6 个服务 healthy，镜像均为 `d74a036...`。
- 2026-12-14 15:20 +08:00: 阶段 4 外部证据：临时分支 `ci-bad-manifest-evidence` 在 `env/business/templates/podinfo.yaml` 注入非法 YAML，PR #2 / workflow run `49232592335` 的 `env` job 失败；随后关闭 PR 并删除临时分支，未合入任何环境。正常分支的 `env` job 在 run `49232003219` 中成功。
- 2026-12-14 15:20 +08:00: 阶段 5 扫描证据：PR #1 / run `49232003219` 的 `images (order-system, ...)` job 由 Trivy 检出 3 个 HIGH（含 busybox CVE-2026-140044、Go 依赖 CVE-2026-116591 等）并以 exit code 1 失败；`images (agent)`、`images (web)` 通过，证明高危发现会使作业失败。GitHub Actions 均已固定到提交 sha，`sbom` 与 `provenance` 已配置在 main push 分支。
- 2026-12-14 15:20 +08:00: 未完成项如实说明：`sbom: true` 与 `provenance: mode=max` 只在 `push` 到 `main` 时启用；本轮未合并 main，因此没有可引用的 main push 运行来证明镜像推送附带的 SBOM/provenance。该外部证据需在正式合并 main 后补一次运行记录；其余通过点均已有 CI、HTTP 或运维机实况证据。
- 2026-12-14 16:40 +08:00: 阶段 5 补齐。`workflow_dispatch` 运行 `49243862682`（ref `publish-ticket28`，commit `752f39d69f1f04855181dea60c7ddfe443abbbb3`，`push_images=true`）全绿，5 个镜像均推送 GHCR 并生成 attestation manifest。逐镜像验证结果（registry manifest 索引中的 attestation manifest 含两类 in-toto predicate）：
  - `platform@sha256:9ae1973277f8bc2ad8f80cd9c9814eceb51ff08c9c3cf72cc6ebdd9f67a605df`，attestation `sha256:0fe5d8b95c3eab2d52c75b65d7df4c95f0fe10ee7c43972002d2d3af1bc98676`
  - `mcp-server@sha256:202a13bf98ca0d36f7265f807ab47490479dc675c24f626889d8dd8495dd84d2`，attestation `sha256:0e2d7fe46eac47956314b1ec7b14729528a2fccebe7628929c57b7494d2ec344`
  - `order-system@sha256:367ff9d146f390b09492d121bba981d32741d6fc1cc76b0316b31abbd3079f34`，attestation `sha256:047df726aa7a211ccbb03e0b66d67b12a4833da02da71581fee3662f1d4561f5`
  - `agent@sha256:e6cf2c78b376c26676a768e9ca779771974ec610750485361a988406d9768708`，attestation `sha256:39637eac9a4a6fe614fa26365beef585faed7c44be9a486b2f0baa7e9390f77a`
  - `web@sha256:c74c3f2615a44a9dd50b19d325321eda86b6843086bf44276beb2804a6a78acc`，attestation `sha256:99c232828d07910b6a9add42bf38ebf6163783adacae7343f1975a3ff0f08e41`
- 2026-12-14 16:40 +08:00: 每个 attestation manifest 的 layer 均含 `https://spdx.dev/Document`（SBOM）与 `https://slsa.dev/provenance/v1`（provenance）。镜像 digest 来自 run 产物 `image-<name>-752f39d...txt`，attestation predicate 由 GHCR registry manifest 直读验证；镜像扫描与 Actions sha 固定证据见上方 15:20 评论。
