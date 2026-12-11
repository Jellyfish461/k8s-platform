---
status: accepted
---

# 首次注册创建管理员，之后的自助注册可关闭

空平台不再依赖预置账号：用户表为空时，`POST /api/v1/auth/register` 的第一个账号自动成为 `admin`；此后只有在 `PLATFORM_ALLOW_REGISTRATION=true` 时才允许自助注册，默认角色为 `viewer`。`PLATFORM_ADMIN_EMAIL` / `PLATFORM_ADMIN_PASSWORD` 退化为可选种子，启动时仅对不存在的邮箱建号，**不会重置既有密码**。

## Why

- 运维机交付给使用者时不应把演示账号、`.env` 变量名或默认密码写进登录页。
- 首次注册在可串行化事务 + advisory lock 内完成，避免并发注册产生两个管理员。
- 关闭自助注册后，账号只能由管理员在“团队成员”中创建/调整；角色变更在下一次请求即生效（JWT 只用于身份，不缓存权限）。

## Consequences

- 首个管理员必须通过 UI 注册（或由旧的种子变量预先创建），部署文档不再假设存在默认密码。
- 最后一个管理员不能被降级，避免平台失去管理入口（`ErrLastAdmin`）。
- 注册与登录都有进程内失败限流；多副本部署前需要把限流状态迁移到 Redis。
