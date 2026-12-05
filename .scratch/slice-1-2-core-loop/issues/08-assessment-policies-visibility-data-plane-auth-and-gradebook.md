# 08: Assessment 活动策略、双阶段可见性、/data/v1/ 鉴权网关与成绩册投影

**What to build:** 建立统一覆盖作业与考试的 `Assessment` 业务闭环：教师可创建活动并配置准入模式、时间与迟交规则、配额与取分聚合、四档双阶段可见性及 `Assessment Manager` / `Assessment Grader` 资源级协作角色（允许学生兼任他课助教），挂载跨作者 `public` 题或自维护 `private` 题作为 `Assessment Item`；学生在有效时间窗内通过 `Assessment Attempt` 提交并受配额与迟交策略约束；所有报告接口与 `/data/v1/` 数据面下载强制执行按角色与双阶段可见性交集裁剪（严格遵循 `FP-6` 权限拆分），并同事务维护可全量重建的 `assessment_item_scores` 活动成绩册。

**Blocked by:** 06: 客观题 (builtin.objective) 端到端评测闭环与核心派发回执

**Status:** resolved

- [x] **`Assessment` 组织与资源级协作角色**：`Instructor` 创建 `Assessment` 自动获授 `Assessment Manager`；支持授予/撤销其他用户为 `Assessment Manager` 或 `Assessment Grader`（含普通 `Student` 兼任他课 `Assessment Grader`，角色变更写 `Audit Log`）；支持 `public`、`invite_code`、`roster_only` 三种准入模式并在进入/提交时强制校验。
- [x] **`Assessment Item` 跨作者引用边界与锁定保护**：`Assessment Manager` 仅可引用自维护的 `private` 题或任意 `public` 题作为 `Assessment Item`，配置 `Problem Revision` 绑定、分值权重 `max_points`、排序与题项级策略覆盖（显式覆盖活动级默认配置）；引用他人 `public` 题绝不隐式获得 `Problem Maintainer` 或原始数据包下载权；已被锁定 `Assessment Item` 引用的 `Problem Revision` 禁止硬删除。
- [x] **`Assessment Attempt` 时间窗、迟交与配额策略**：`Student` 开启 `Assessment Attempt` 按 `min(started_at + duration, ends_at)` 计算个人有效截止时间（可控 `Clock` 推进验证）；严格执行三种迟交模式（`reject` 拒收、`accept_with_penalty` 在 `late_deadline` 前按固定/阶梯扣减至最低 0、`accept_no_penalty` 不扣分）；严格执行 `max_submissions` 与提交冷却间隔，且因 `SystemError` 失败的提交**不消耗提交配额**。
- [x] **双阶段可见性与 `/data/v1/` 两步鉴权网关（`FP-6`）**：
  - `during_assessment` 与 `after_assessment`（活动关闭/超过 `ends_at` 切换）均支持 `none` / `score_and_verdict_only` / `case_summary` / `full_feedback` 四档；
  - 报告查询与 `/data/v1/` 数据面下载及人类附件上传入口统一执行主体认证与两步校验：① 提交/活动访问权校验；② 角色裁剪——`Admin`、该活动 `Assessment Manager` / `Assessment Grader`（以及自由练习场景该题 `Problem Maintainer`）可访问该提交的全量报告与 `public`/`after_close`/`hidden` 报告产物，且在活动评阅上下文可读所引用 `Problem Revision` 的非 `x-student-visible` 评阅参考字段，但跨作者原始数据包下载权严格仅归该题 `Problem Maintainer` 与 `Admin`；普通参与者/`Student` 按活动当前阶段策略 ∩ 产物/测试点可见性标签取更严格交集放行（自由练习仅放行 `public`）。
- [x] **多提交聚合与 `assessment_item_scores` 同事务成绩册投影**：按 `Assessment Item.max_points` 缩放 `effective_normalized_score` 并叠加迟交扣分，按 `best_score` 或 `latest_submission` 同事务更新 `assessment_item_scores`；支持 `Assessment Manager` / `Admin` 查询活动成绩册，并提供基于不可变 `Evaluation` 与 `Review Record` 全量重建 `assessment_item_scores` 的运维能力（验证清空投影后重建结果与实时投影完全一致）。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`30b1731`）。活动权限与提交策略、报告和附件分级授权，以及成绩册投影与重建的集成测试通过。
