# 09: 主观简答题 (builtin.short_answer)、AwaitingReview 与 Review Record 人工评阅改分闭环 (FP-3)

**What to build:** 完整落地主观简答题（`builtin.short_answer`）从带附件作答、自动预检与释槽挂起 `AwaitingReview` 到人工 `Review Record` 首次定分（`initial_review`）及全题型事后改分（`score_override`）的端到端闭环：确保预检失败直返终态不误占评阅队列、Rubric 细则以冻结版本为真源归一化校验、原始 `evaluation_reports.report_json` 永不原地改写并按 `FP-3` 确定性叠加渲染，并强制执行防自评、`waive_late_penalty` 权限隔离与 `internal_note` 考生不可见红线。

**Blocked by:** 07: 公平调度、Fencing 容错自愈、重启对账、无 Credit 取消与诊断脱敏；08: Assessment 活动策略、双阶段可见性、/data/v1/ 鉴权网关与成绩册投影

**Status:** resolved

- [x] **静态内置 `builtin.short_answer`（同 `ProblemPluginService` 契约）**：在非特权 `Judge Node` 内显式配置启用（`execution_mode = single_shot`，Tier 0 零沙箱）；`ValidateProblem` 校验 `min_words <= max_words`、Rubric 条目 ID 唯一且分值 `> 0`，不合法返 `PROBLEM_CONFIG_INVALID`；`problem_config_schema` 区分考生可见字段（`min_words`、`max_words`、`allow_attachments`、`max_attachments`、`rubric`）与默认拒绝的评阅参考字段（`reference_solution`、`grading_notes`）。
- [x] **托管附件上传与自动预检双分流**：学生可先上传受管 `Submission` 附件（同步登记 `blob_references` 并受 `50MB` 配额与鉴权保护）再提交 `Answer Payload`；`EvaluateSingleShot` 执行字数（`min_words` / `max_words`）、格式与附件（允许开关、数量上限、引用合法性）预检——
  - 预检通过：返回 `completion_mode = AWAITING_REVIEW` 与按冻结 `rubric` 预填的 `Score Item` 草案，`Evaluation` 进入 `AwaitingReview`（顶层 `verdict = null`）并**立即释放 `Judge Node` 的 `lightweight` Credit 槽位**；
  - 预检失败：直接以 `completion_mode = COMPLETED`、`verdict = WrongAnswer`（`normalized_score = 0`，含清晰预检失败 `Case Run` 明细）终结，**绝不误入 `AwaitingReview`**。
- [x] **追加式不可变 `Review Record`、`initial_review` 与冻结 Rubric 真源校验**：`Admin`、目标 `Assessment` 的 `Assessment Manager` / `Assessment Grader`（及自由练习场景该题 `Problem Maintainer`）可对 `AwaitingReview` 写入 `kind = initial_review` 记录，推动 `AwaitingReview → Completed`、置 `evaluations.verdict = Graded` 并同事务更新 `submissions` 与 `assessment_item_scores` 投影（强制写 `Audit Log`）；传入 `score_item_scores[]` 时服务端以冻结 `Problem Revision.rubric` 为唯一真源：校验无重复 `score_item_id`、完整覆盖全部 Rubric 条目、每项 `max_score` 与冻结值严格一致且 `0 <= score <= max_score`，并将各分项得分之和除以冻结 Rubric 总满分归一化后与 `normalized_score` 在浮点容差内校验一致。
- [x] **并发唯一 `review_seq`、`score_override` 与不可变报告叠加（`FP-3`）**：并发追加 `Review Record` 按固定锁序（`Submission → Evaluation`）在行级锁下串行落库并分配每 `Evaluation` 严格单调递增的 `review_seq` 唯一确定 `latest_review_id`；`evaluation_reports.report_json` 落盘后永不原地改写；全题型（客观题与主观题）在 `Completed` 后支持追加 `kind = score_override` 事后改分；读取端组装生效 `Grade Report` 视图时以 `evaluations.verdict` 与 `evaluations.effective_normalized_score` 为顶层权威值，并显式验收两条叠加分支：① 最新 `Review Record` 携带 `score_item_scores[]` 时直接叠加回填至生效视图的 `score_items[]`；② 后续纯标量 `score_override` 未提供 `score_item_scores[]` 时保留最近一次带分项明细的 Rubric 记录作历史参考并显式标注 `score_overridden_by = latest_review_id`。
- [x] **活动取消权限与 `AwaitingReview → Canceled` 扩展**：在 #07 取消能力基础上补齐所属活动的 `Assessment Manager` 取消权限（`Assessment Grader` 与 `Student` 返回 403），并支持将处于 `AwaitingReview` 的 `Evaluation` 取消推进至 `Canceled`（写 `Audit Log`）。
- [x] **防自评、迟交豁免与 `internal_note` 隔离**：`Assessment Grader` 对本人提交写入 `Review Record` 一律硬拒绝（403）；`Assessment Manager` 与 `Admin` 自评允许留痕且服务端强制标记 `self_review = true`；仅 `Admin` 与 `Assessment Manager` 可设置 `waive_late_penalty = true`（`Assessment Grader` 设置返回 403），生效后迟交扣分归零并同事务重算 `submissions` 与 `assessment_item_scores`；`internal_note` 严禁出现在任何考生响应中；同时补充 `builtin.short_answer` 契约表驱动边界测试。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`30885d3`）。简答题预检、不可变评阅、活动取消和成绩投影的插件契约及集成测试通过。
