# 10: 单条与批量 Rejudge、eval_seq 原子切换与已评阅双阶段竞态保护

**What to build:** 补齐面向管理员、测评管理者与自由练习题目维护者的单条及批量 `Rejudge` 闭环：为既有 `Submission` 新建不可变 `Evaluation` 而不覆写历史记录，利用 `eval_seq` 保证 `active_evaluation_id` 仅由更新且就绪的新单原子推进（执行期失败或取消绝不破坏原有效成绩），通过持久化 `rejudge_batches` 异步游标分批建单支持重启断点续跑，并在建单与切换两个阶段严格保护已有 `Review Record` 的提交免受误覆写，仅在显式授权强制重测时留痕放行。

**Blocked by:** 07: 公平调度、Fencing 容错自愈、重启对账、无 Credit 取消与诊断脱敏；09: 主观简答题 (builtin.short_answer)、AwaitingReview 与 Review Record 人工评阅改分闭环 (FP-3)

**Status:** resolved

- [x] **单条 `Rejudge` 权限、优先级与审计**：`Admin`、所属 `Assessment` 的 `Assessment Manager`（以及自由练习的 `Problem Maintainer`）可触发单条 `Rejudge`（`Assessment Grader` 与 `Student` 返回 403），强制写入 `Audit Log`；新 `Evaluation` 在目标 `Submission` 行锁下分配单调递增的 `eval_seq` 并按 `single_rejudge` 优先级入队。
- [x] **`active_evaluation_id` 原子切换、保活与乱序防护**：
  - 新 `Evaluation` 处于 `Pending` / `Running` 期间保持原 `active_evaluation_id` 对外可见（附“重测进行中”状态提示）；
  - 若新单在执行期间最终 `Failed` 或 `Canceled`，绝不覆写既有正常 `active_evaluation_id` 与成绩册投影；
  - 仅当新单进入 `Completed` 或 `AwaitingReview` 且其 `eval_seq` 严格大于当前 `active_evaluation.eval_seq` 时原子切换 `active_evaluation_id` 并同事务重算 `submissions` 与 `assessment_item_scores` 投影（通过构造并发双 `Rejudge` 乱序完成验证旧重测绝不回滚新重测结果）；
  - 若新单已合法切为 `active_evaluation_id` 并进入 `AwaitingReview`，随后被显式取消则停留在 `Canceled`（不再隐式回滚旧单）。
- [x] **批量 `Rejudge` 异步游标分批与重启续跑**：批量 `Rejudge` 接口落库 `rejudge_batches` 后立即返回 `202 Accepted`（写 `Audit Log`），后台工作协程按主键游标每事务原子推进游标并创建 `50–100` 条 `Evaluation` 与初始 `Work Unit`（按 `batch_rejudge` 优先级入队）；模拟建单中途 `Panel` 重启，验证新实例从持久游标断点续跑直至批次完成且不重复建单。
- [x] **已评阅提交的双阶段竞态保护与强制重测**：
  - 默认 `force_override_reviewed = false` 时跳过已有 `Review Record` 的提交：与评阅写入按相同锁序锁目标 `Submission` 行，在**后台分批建单事务**与**新单就绪切换 `active_evaluation_id` 事务**两处均校验该 `Submission` 下任意 `Evaluation` 是否存在 `Review Record`（`has_review_record`）——即使建单时尚未评阅、执行期间另一条评测被人工评阅，新单完成后也绝不覆写已评阅结果，仅作为历史 `Evaluation` 留存；
  - 仅当具备权限的调用方显式传入 `force_override_reviewed = true` 且非空 `reason`（空 `reason` 返回 400）时允许为已评阅提交新建并在就绪后切换 `active_evaluation_id`，历史 `Evaluation` 与全部 `Review Record` 永久留存可查，且记录强制重测 `Audit Log`。
- [x] **端到端综合回归闭环**：在真实 `Panel + Judge Node` + PostgreSQL 16+ + `LocalFS` 测试闭环中连贯验证：在维持 `Submission` 永久绑定提交时刻原 `Problem Revision` 的前提下对客观题触发单条/批量 `Rejudge`（即使题目后续发布了新版 `Problem Revision`，重测仍严格按原绑定版本执行）、主观简答题已评阅保护与强制重测、以及重测故障保活原成绩与成绩册一致性。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`55be29c`）。单条与批量重测、重启续跑、评阅保护和生效结果保活的 6 项 `TestPanel_Rejudge` 用例通过。
