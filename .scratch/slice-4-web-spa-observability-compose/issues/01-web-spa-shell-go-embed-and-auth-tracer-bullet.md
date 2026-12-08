# 01: Web SPA 骨架、Go 静态内嵌与认证/个人中心端到端探针闭环

**What to build:** 搭建离线自包含的 TypeScript Web SPA（React 19 + TypeScript + Vite + Tailwind CSS，由 `pnpm` workspace 统一管理），并将其内嵌至 `simulsys-panel` 静态二进制中实现无阻断构建与路由回退；同步补齐公开认证配置端点，交付确认的 Variant A 结构化侧边栏应用外壳、纯单语 `zh-CN`/`en-US` 国际化与 Light/Dark 双主题，以及端到端可用的登录、受控自注册、登出、改密与个人 API Token（PAT）管理闭环。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [ ] **前端工作区与无阻断 Go 静态内嵌**：建立统一 `pnpm` workspace（承载宿主 Web SPA 与后续 Bridge SDK）；SPA 静态构建产物完全离线自包含（严禁引用外部 CDN），经 `go:embed` 内嵌于 `simulsys-panel`；保留极简无阻断占位回退，确保在未执行 Node 构建的环境下 `go test ./...` 依然稳定全绿；支持本地 Vite 开发代理对接 `Panel` HTTP 端口。
- [ ] **SPA 路由回退与严格 `404` 边界**：`Panel` HTTP 业务面仅对非 `/api/*`、非 `/data/*`、非 `/plugin-assets/*` 的静态缺失 GET 请求回退返回 SPA `index.html`；任意未知 `/api/*`、`/data/*`、`/plugin-assets/*` 路径一律返回标准 `404`（绝不误返 HTML），并通过 Go 集成测试锁定该不变量。
- [ ] **公开认证配置端点**：新增 `GET /api/v1/auth/config`（公开只读，无需认证），实时返回 `{ "self_registration_enabled": bool }`，使未登录页面准确决定是否展示自注册入口。
- [ ] **确认的 Variant A 结构化侧边栏外壳与顶栏实用工具**：落地固定 `256px` 角色自适应左侧导航栏（按“学习与作答 / 题库与评阅 / 系统运维”分组显示，仅呈现当前角色可访问入口）、吸顶面包屑与右侧工具栏，以及全宽响应式工作区（无窄 `max-width` 导致宽屏右侧大面积留白，基准正文 `15px`）；正文按钮、标签与提示严禁使用卡通 Emoji，统一使用文字或极简线性单色 SVG 图标；顶部右侧工具栏提供单色日月 Light/Dark 主题切换、国旗 `zh-CN`/`en-US` 语言切换与单色登出按钮（预留 `Assessment` 倒计时时钟位）。
- [ ] **纯单语双语字典与主题状态**：界面默认简体中文（`zh-CN`）并可一键切换为纯英文（`en-US`），同一语言下所有 UI 文案、角色名称、判定标签与状态提示严格纯单语（严禁混排双语标签），仅协议/代码标识符原样保留；Vitest 自动化校验 `zh-CN` 与 `en-US` 字典键 100% 对齐无缺失。
- [ ] **端到端认证、CSRF 与个人中心闭环**：统一前端 HTTP 客户端自动携带 `HumanSession` Cookie 并在所有写操作（`POST`/`PUT`/`PATCH`/`DELETE`）自动附带 `X-CSRF-Token` 请求头；完整交付登录页、受控自注册页、密码修改表单以及 PAT 列表/创建（展示一次性明文与粗粒度作用域/过期时间）/吊销流程，通过 Go 集成测试（覆盖 `/api/v1/auth/config` 与 SPA 回退/`404`）与 Vitest 测试验收。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `94a62e8`, review polish `c97f8e5`). Verified with `pnpm -r build`/`typecheck`/`test`, Playwright E2E, and `.\scripts\check.ps1 -ProtoCheck`.
