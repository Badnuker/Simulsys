# 04: 学生统一三子页、ui_schema 6 类内置 Widget、SSE 实时进度与提交历史闭环

**What to build:** 打通 `Student` 从浏览公开题库、按 `ui_schema` 零自定义前端作答 3 类现役题型（`builtin.objective`、`builtin.short_answer`、`plugin.oi_coding`）、提交前客户端 JSON Schema 二次校验、经受鉴权 SSE 实时追踪评测进度，到查看全宽 `Grade Report` 与原始 `ArtifactRef` 下载及历史 `Submission` 列表的完整端到端闭环。

**Blocked by:** 01: Web SPA 骨架、Go 静态内嵌与认证/个人中心端到端探针闭环, 03: Plugin Package 前端资产托管、/plugin-assets/ 零外联 CSP/CORS、ui_schema 与 UI 描述符解析

**Status:** resolved

- [ ] **分页提交列表接口**：新增 `GET /api/v1/submissions`（游标分页，支持按 `problem_id`、`assessment_id`、`status`、`verdict` 过滤）：普通用户仅返回本人提交；`Assessment Manager`/`Assessment Grader` 按其有权的 `assessment_id` 可筛选该活动提交；`Admin` 可全局筛选；所有返回项严格应用既有角色与可见性裁剪。
- [ ] **受鉴权实时评测 SSE 端点与可见性守卫**：激活 `Panel` 既有 `EventBroker`，在调度器与评测状态机发生状态跃迁及内存 `live_progress` 更新时向 `evaluation:<id>` 主题发布轻量事件（零数据库写盘）；新增 `GET /api/v1/evaluations/{evaluation_id}/events`（`text/event-stream`），复用 `GetEvaluation` 权限校验与双阶段可见性裁剪，建连即推首帧裁剪后快照，随后增量推送允许字段（当 `during_assessment = none` 时绝不推送隐藏进度/日志/`Verdict`），周期发注释心跳防反代断连，终态推送末帧后关闭；前端遇 SSE 断流自动无缝退回短轮询直至终态。
- [ ] **6 类宿主原生内置 Widget 与 `ui_schema` 驱动渲染**：在 Web SPA 完整落地 `ADR-0008` 规定的 6 类原生内置 Widget：① 基础表单与选项组（单选/多选/填空矩阵/键值对/分组）；② **CodeMirror 6** 多语言代码编辑器（按 `allowed_languages` 联动语言切换、行号、只读态）；③ **KaTeX + DOMPurify** 安全 Markdown+LaTeX 编辑器与预览；④ 托管多附件上传器（对接数据面上传端点并校验类型/大小）；⑤ 只读文本 Diff 与滚动日志查看器；⑥ 通用 `Grade Report` 视图（顶层 `Verdict`/分值、`Score Item` 树、`Stage`/`Case Run` 明细、`Review Record` 公开评语与改分提示、原始 `ArtifactRef` 下载列表）。
- [ ] **学生端统一三子页与等高视口锁定布局**（严格按确认的 Variant A 原型落地）：所有题目详情页统一呈现 **题目与作答**、**评测报告**、**提交历史** 三子页：
  - `workspace_layout = "split"`（用于 `plugin.oi_coding`、`builtin.short_answer`）：等高视口锁定双栏（左栏滚动展示安全渲染的题目正文与 `public_problem_config` 公开约束；右栏展示代码/Markdown 编辑器与附件上传器，底部固定最新结果与提交按钮）；
  - `workspace_layout = "inline_sheet"`（用于 `builtin.objective`）：左侧宽栏连续呈现题干与题项卡片，右侧窄栏展示答题卡完成进度、最新结果与底部固定提交按钮；
  - 提交前客户端独立使用 `answer_payload_schema` 执行 JSON Schema 二次校验并在字段级提示错误；提交成功后自动跳转至全宽“评测报告”子页实时展示 SSE 进度并过渡到最终报告；“提交历史”子页与全局“我的提交”页面支持分页与一键打开任意历史 `Grade Report`。
- [ ] **自动化验收**：Go 集成测试覆盖 `GET /api/v1/submissions` 权限过滤与 `GET /api/v1/evaluations/{id}/events` 实时状态/进度流、越权 `403` 及 `during_assessment = none` 防泄露；Vitest 覆盖 6 类内置 Widget 对 3 类现役题型 `ui_schema`（`split` 与 `inline_sheet`）的渲染、客户端 JSON Schema 拦错及 SSE 断线降级轮询逻辑。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `38fcf29`, review polish `c97f8e5`). Verified with `pnpm -r test`, Playwright E2E, and `.\scripts\check.ps1 -ProtoCheck`.
