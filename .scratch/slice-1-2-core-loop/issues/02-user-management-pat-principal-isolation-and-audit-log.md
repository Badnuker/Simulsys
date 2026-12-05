# 02: 用户管理、PAT、三主体凭证隔离与不可变 Audit Log

**What to build:** 让系统管理员（`Admin`）能够批量导入与管理高校师生账号及全局角色（`Admin` / `Instructor` / `Student`）、控制自注册开关并即时停用违规账号；让已认证用户能够签发与吊销作用域受限的个人 API Token（PAT）；在认证中间件层建立 `HumanSession`、`PersonalAPIToken` 与 `NodePrincipal` 的硬隔离，并建立应用层严格追加式的 `Audit Log` 记录与按时间窗导出能力。

**Blocked by:** 01: 单活 Panel 底座、前向迁移、首启引导与 HumanSession 认证

**Status:** resolved

- [x] **用户批量导入与自注册开关**：`Admin` 可通过 CSV/JSON 批量导入用户账号并指定全局角色（`Admin` / `Instructor` / `Student`）；数据模型解耦 `users` 与 `user_identities`（预留 OIDC/OAuth2 扩展点）；自注册开关默认关闭，关闭时拒绝匿名注册请求、开启时允许注册为 `Student`。
- [x] **账号停用即时踢出**：`Admin` 停用目标用户账号后，该用户的全部活跃 `HumanSession` 与 `SessionCache` 条目及全部 PAT 即时失效，后续任意 API 请求均返回未认证/拒绝，且无法再次登录。
- [x] **全局角色边界校验**：仅 `Admin` 可执行用户管理、全局角色变更与审计导出；`Instructor` 与 `Student` 访问管理员端点一律返回 403；登录接口受接口隔离的内存 `RateLimiter` 退避限流保护。
- [x] **个人 API Token（PAT）生命周期**：已认证用户可创建带过期时间与粗粒度作用域收窄的 PAT（数据库仅存哈希），请求头携带 PAT 访问允许作用域接口时继承该用户全局/资源权限上限；超出声明作用域、已过期（经可控 `Clock` 推进验证）或被吊销后立即拒绝访问。
- [x] **三类主体凭证硬隔离**：认证中间件严格区分 `HumanSession`、`PersonalAPIToken` 与 `NodePrincipal`；人类凭证（Cookie 与 PAT）绝不可通过节点主体校验，`NodePrincipal` 凭证访问任意人类业务或管理 API 一律被拒。
- [x] **不可变 `Audit Log` 落库与导出**：账号停用、全局角色变更等高危控制面操作强制写入追加式 `audit_logs`（提供统一审计写入服务供后续票复用，应用层不暴露修改/删除接口）；`Admin` 可按时间窗查询与导出审计记录，非 `Admin` 禁止访问。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`0733f80`）。用户管理和追加式审计已实现；PAT 与三主体隔离定向回归通过。
