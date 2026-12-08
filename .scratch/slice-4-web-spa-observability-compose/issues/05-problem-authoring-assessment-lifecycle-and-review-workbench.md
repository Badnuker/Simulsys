# 05: 题库三栏编排、Assessment 全生命周期与宿主独占 Review Record 评阅工作台

**What to build:** 补齐面向出题人、活动管理者与评阅人的最小只读列表/摘要接口，并在 Web SPA 完整交付等高三栏题库编排工作台、`Assessment` 全生命周期管理与作答倒计时，以及等高三栏人工评阅工作台（由宿主 SPA 原生独占掌控 `Review Record` Rubric 表单与防自评边界），使高校课程作业与校内考试的出题、组织、作答与人工阅卷全流程在浏览器内完整闭环。

**Blocked by:** 04: 学生统一三子页、ui_schema 6 类内置 Widget、SSE 实时进度与提交历史闭环

**Status:** resolved

- [ ] **只读 `Dataset Manifest` 摘要与 `Assessment` 列表后端接口**：
  - 新增 `GET /api/v1/problems/{problem_id}/dataset/summary?revision_id=<optional>`：仅允许该题 `Problem Maintainer` 与 `Admin` 读取（严格遵循 `FP-6`，非该题维护者的 `Assessment Grader` 与 `Student` 返回 `403`），仅返回规范化文件清单 `{ path, size_bytes, mode, sha256 }` 与摘要统计，不含文件内容且不触发高危“原始数据包下载”审计；
  - 新增 `GET /api/v1/assessments`（游标分页）：`Admin` 见全量；其余用户仅见已加入、任 `Assessment Manager`/`Assessment Grader` 或 `access_mode = public` 的 `Assessment`。
- [ ] **等高三栏题库编排工作台（`Problem Maintainer` / `Instructor`）**：支持新建题目草稿、管理 `Problem Maintainer` 协作者名单，并在视口等高对齐三栏中同时呈现：① 左栏只读 `Dataset Manifest` 文件摘要与数据包上传/原始打包下载（受 `Audit Log` 保护）；② 中栏基于 `ui_schema` 的 `problem_config` 表单编辑与 JSON 源码编辑切换（含客户端 JSON Schema 校验）；③ 右栏实时 `x-student-visible` 考生视角预览（清晰标示被默认拒绝剥离的敏感字段）；宿主独占发起 `ValidateProblem` 发布，结构化展示逐条 `ValidationDiagnostic` 拦错信息，并支持查看不可变 `Problem Revision` 历史、归档与未引用版本删除。
- [ ] **`Assessment` 列表、作答倒计时与活动治理**：
  - 学生视角：浏览可见 `Assessment` 列表、凭公开或邀请码加入、开启个人 `Assessment Attempt`、在顶部工具栏以单色时钟实时展示个人有效截止倒计时，倒计时归零自动将当前作答界面切换为 `readonly`；
  - 管理者视角（`Assessment Manager` / `Admin`）：创建与配置 `Assessment` 全部策略旋钮（时间窗口、个人限时、迟交模式、配额、聚合与双阶段可见性）、引用自维护 `private` 题或任意 `public` 题添加 `Assessment Item`、管理参与者与 `Assessment Manager`/`Assessment Grader` 协作者、关闭活动、查看与重建成绩册（Gradebook）以及发起单条、批量与强制 `Rejudge`（强制重测必填非空 `reason` 并提示已评阅保护）。
- [ ] **等高三栏人工评阅工作台（`Assessment Grader` / `Assessment Manager`）**：按活动筛选 `AwaitingReview` 待评阅及全部提交队列（左栏）、查阅学生 `Answer Payload`、托管附件、自动预检 `Grade Report` 及按 `FP-6` 授权可见的 `reference_solution`/Rubric 参考（中栏），并在右栏呈现**宿主 SPA 独占掌控的 `Review Record` 表单**：支持 `initial_review` 逐项填写 Rubric `score_item_scores`（实时校验分项之和与归一化总分一致）、`score_override` 事后改分、公开评语、永不下发考生的 `internal_note`、仅 `Assessment Manager`/`Admin` 可见的迟交豁免 `waive_late_penalty`，以及对 `Assessment Grader` 本人提交的硬禁止自评保护。
- [ ] **自动化验收**：Go 集成测试验证 `dataset/summary` 的 `FP-6` 权限隔离与零下载审计、`GET /api/v1/assessments` 角色可见性过滤；Vitest 验证三栏出题/评阅表单的 Rubric 总分一致性校验、迟交豁免权限显隐与倒计时截止自动切 `readonly` 行为。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `8ad80ce`, review polish `c97f8e5` adding `inline_sheet` + 3-subpages in `AssessmentDetailPage`). Verified with `pnpm -r test`, Playwright E2E, and `.\scripts\check.ps1 -ProtoCheck`.
