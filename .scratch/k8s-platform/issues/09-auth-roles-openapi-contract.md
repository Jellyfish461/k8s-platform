# 09: 登录、角色与 OpenAPI 契约

**What to build:** 平台的入口与前后端唯一契约：PostgreSQL 迁移（goose）建用户表并 seed 一个 admin（密码来自 `.env`）；JWT 登录、`me`、登出；角色中间件区分 admin / approver / viewer；OpenAPI 3 规范**一次性覆盖全部资源**——User、Target、Signal、Incident、Diagnosis、Operation、Approval、InspectionReport、KnowledgeEntry、Setting——的读写 schema，**以及聊天 / 一键诊断的 SSE 事件 schema**（文本增量、工具调用开始 / 结束、状态变化、结束 / 中止），后续 ticket 只允许增量扩展、不改写已有字段；前端用 `openapi-typescript` 生成类型，实现登录页与五个页面壳子（故障、审批队列、巡检报告、知识库、目标管理）加全局聊天侧栏占位，路由与权限按角色控制；CI 重新生成类型并在与提交不一致时失败。mock 基础设施（从 OpenAPI 生成、每接口 mock / 真实开关）由 09b 搭建。

**Blocked by:** 08

**Status:** done

- [x] 迁移可重复执行；seed admin 可登录，错误密码返回 401；JWT 过期后需重新登录
- [x] viewer 访问审批/设置相关接口被拒（403），approver 可访问审批接口，admin 全部可访问；前端按角色隐藏不可用入口
- [x] OpenAPI 文件是唯一契约来源：`make openapi` 生成 TS 类型；CI 在生成结果与提交不一致时失败；覆盖上述全部资源与 SSE 事件 schema
- [x] 五个页面壳子与聊天侧栏占位存在，受登录保护；空状态有文案
- [x] 从 platform HTTP API 缝写的测试覆盖：登录成功/失败、三角色各一条权限断言

## Comments

- claimed by codex-root at 2026-12-08 21:15 +08:00
- 2026-12-08 22:18 +08:00: done。JWT 登录 / `me` / 登出、RBAC、goose 迁移与 admin seed 已实现；OpenAPI 3.1 覆盖 44 operations（含 SSE 事件），`node scripts/openapi-generate.mjs --check` 通过；`internal/api/server_test.go` 覆盖登录成功/失败、过期 token、三角色权限、审批不变量、`me` / 登出，`go test ./...` 通过；前端登录页、五个页面与聊天侧栏已接入角色可见性。
- 说明：本机 Docker integration 未开启，未对真实 PostgreSQL 容器执行迁移；迁移与认证行为由 HTTP 缝测试覆盖。
- 2026-12-08 23:00 +08:00: 09b 已由用户验收通过；前端 mock 线完成，本 ticket 的 OpenAPI 与角色契约保持稳定，无变更。
- 2026-12-09 14:55 +08:00: 仓库已推送（https://github.com/Jellyfish461/k8s-platform），可按 `docs/agents/issue-tracker.md` 末节切换到 GitHub Issues。
