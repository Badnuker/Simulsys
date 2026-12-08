# 08: 真实浏览器 Playwright 全角色闭环与沙箱安全隔离 E2E 门禁

**What to build:** 建立面向真实浏览器引擎的 Playwright（Chromium）端到端测试套件，不 mock 后端接口，直接驱动真实编译并内嵌 Web SPA 的 `simulsys-panel` 与真实 `simulsys-node`（含真实外置 `plugin.oi_coding` 进程与 `fakegojudge`），在真实浏览器安全模型下验证全角色教学与运维主链路、Variant A 交互规范、Opaque Origin 与 `connect-src 'none'` 沙箱隔离不变量、`MessageChannel` Range 零拷贝传输、主题/语言零重载同步及 `5s` 超时/报错确定性降级，并将其纳入 GitHub Actions CI 必跑门禁。

**Blocked by:** 06: 零外联 MessageChannel Bridge SDK、沙箱 Plugin UI Slot 容器与双验证载体落地, 07: 管理员实时运维页（5 类红灯）、治理后台与 SystemError 排障工作台

**Status:** resolved

- [ ] **真实前后端 E2E 测试引导夹具**：提供自动构建离线 SPA、编译启动真实 `simulsys-panel`（连接隔离 PostgreSQL 16+）与真实 `simulsys-node`（接入 `builtin.objective`、`builtin.short_answer`、`plugin.oi_coding` 及其交互回放 `report_viewer` 与全槽位参考测试 `Plugin Package`）的 Playwright E2E 启动脚手架，零后端 JSON mock。
- [ ] **全角色教学与运维主链路实测**：在真实 Chromium 中端到端跑穿：`Admin` 登录并导入/创建 `Instructor` 与 `Student` → `Instructor` 在等高三栏工作台发布客观题（`inline_sheet`）、主观简答题（`split` + Rubric）与 OI 编程/交互题（验证 `x-student-visible` 预览与 `ValidateProblem` 诊断）并创建 `Assessment` → `Student` 依次在统一三子页完成 3 类题型作答（验证客户端 JSON Schema 校验、附件上传、SSE 实时进度过渡至全宽 `Grade Report`、提交历史与顶部 `Assessment` 倒计时）→ `Assessment Grader` 在三栏工作台提交 Rubric `Review Record`（并验证 `internal_note` 对考生不可见）→ `Admin` 在实时运维页确认节点/队列/红灯状态并在排障页查看 `SystemError` `Work Unit` 尝试时间线。
- [ ] **真实浏览器 Opaque Origin 与 `connect-src 'none'` 安全隔离实测**：在真实 Chromium 中加载沙箱 `Plugin UI Slot` `iframe`（断言 `sandbox="allow-scripts"` 且不含 `allow-same-origin`），通过页面内探针硬性验证：① `iframe` 内 `window.origin === "null"`、`document.cookie === ""`、访问 `window.parent.document` 抛出跨源安全异常；② `iframe` 内调用 `fetch('/api/v1/auth/me')` 与外部 URL 均被浏览器 `connect-src 'none'` CSP 硬拦截；③ 离线 ES Module 跨 `Origin: null` 借助 `Access-Control-Allow-Origin: *` 正常加载执行，且 `needs_wasm: true` 参考槽位成功编译执行离线 WASM 模块。
- [ ] **真实 `MessageChannel` 交互、零重载同步与 `5s` 确定性降级实测**：验证 `plugin.oi_coding` `report_viewer` 经 `readArtifact` Range 零拷贝读取 `interactive-*.log` 渲染交互时间线、参考测试包 `answer_input` 经 `uploadBlob` 上传附件并提交成功；切换 Light/Dark 主题与 `zh-CN`/`en-US` 语言后确认活跃 `iframe` 未发生重载且实时收到 `UPDATE_CONTEXT` 更新外观与单语文案；触发 `5s` 握手超时与运行时 `ERROR` 后确认 `iframe` 立即卸载并确定性降级至宿主基础视图，点击“切换基础视图”与“重试加载”均可正常切换与恢复。
- [ ] **CI 门禁集成**：将 Vitest 前端单元测试与 Playwright 真实 Chromium E2E 接入 GitHub Actions CI 工作流（失败时保留 Playwright trace/截图产物供排障），确保主干持续全绿。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `e95c5ac`, review polish `c97f8e5`). Verified with `pnpm --filter @simulsys/e2e test:e2e` (2/2 real Chromium specs passing in headless mode).
