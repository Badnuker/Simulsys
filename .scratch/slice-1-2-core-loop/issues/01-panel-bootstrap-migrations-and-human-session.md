# 01: 单活 Panel 底座、前向迁移、首启引导与 HumanSession 认证

**What to build:** 让系统管理员（`Admin`）与本地用户能够独立启动 `simulsys-panel` 并接入真实 PostgreSQL 16+ 数据库：启动时通过数据库会话级 Advisory Lock 强保证单活防脑裂、自动执行内嵌前向 SQL 迁移、物理隔离业务/节点控制/运维三面端口并暴露准确的健康与就绪探针、在空库时幂等创建首个 `Admin` 账号，并支持用户使用 `Argon2id` 本地凭据登录、登出、改密与可撤销 `HumanSession` Cookie 会话管理（含 CSRF 防护、15 分钟滑动续期防抖与改密即时失效）。同时建立面向外部 HTTP 边界、使用真实 PostgreSQL 16+ 与可控 `Clock` 的端到端集成测试基础设施。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [x] **单活 PG Advisory Lock**：`simulsys-panel` 启动时在独立长连接独占获取会话级 `pg_try_advisory_lock` 并持有至进程退出；对同一测试数据库并发启动第二个 `Panel` 实例时，第二个实例立即快速失败退出且不影响首个实例正常运行。
- [x] **内嵌前向迁移与 CLI 开关**：获取单活锁后自动执行内嵌前向 SQL 迁移（全库原生 `UUIDv7` 主键）；显式 `migrate` 子命令可独立执行迁移且幂等；传入 `--skip-auto-migrate` 时跳过启动自动迁移。
- [x] **三面端口隔离与运维探针**：业务与数据面（默认 `:2077`）、节点控制面（默认 `:2078`）与本机运维面（默认 `127.0.0.1:2079`）物理分离；`/healthz` 返回存活状态，`/readyz` 实测 PostgreSQL 与单活锁健康并在数据库不可用时返回非就绪状态。
- [x] **优雅停机**：收到 `SIGTERM` 时 `Panel` 停止接收新请求并优雅释放单活 Advisory Lock，释放后新的 `Panel` 实例可立即接管同一数据库启动。
- [x] **幂等首启首个 `Admin`**：数据库无管理员账号时可通过首启引导配置创建首个 `Admin`；重复以相同引导配置重启不会报错或创建重复账号。
- [x] **本地登录、登出与 `HumanSession` 安全属性**：支持 `Argon2id` 密码校验登录，下发服务端可撤销的不透明 Cookie（`HttpOnly; Secure; SameSite=Lax`，支持 `TRUSTED_PROXIES` 透传反代 TLS 判定），变更状态类请求强制执行 CSRF 校验；登出后旧 Cookie 立即失效。
- [x] **15 分钟滑动防抖与 `SessionCache` 改密即时驱逐**：进程内短 TTL `SessionCache` 隔离在接口后；借助注入的可控 `Clock` 推进时间，验证 `15 分钟` 内的重复认证请求不触发 `user_sessions` 滑动续期写库、超过 `15 分钟` 后才落库刷新；用户修改密码后同步驱逐 `SessionCache` 并使该用户全部既有 `HumanSession` 即时失效。
- [x] **可复用端到端测试底座**：所有验收均通过 `Panel` 外部 HTTP API 与探针驱动、连接真实 PostgreSQL 16+ 测试库运行，不 mock 数据库仓储。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`e664546`）。单活接管、锁连接丢失后的停机、前向迁移和 HumanSession 集成测试通过。
- 审查加固：`/readyz` 主动执行 PostgreSQL `SELECT 1` 探活，并补充真实 PG 池不可用时 `/readyz` 返回 `503`（`postgres` 项不健康）且 `/healthz` 保持 `200` 的集成测试，同时保留单活锁丢失致命停机机制。
