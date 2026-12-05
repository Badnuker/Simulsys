# 06: 客观题 (builtin.objective) 端到端评测闭环与核心派发回执

**What to build:** 打通平台首个完整的“学生提交 → 调度派发 → `Judge Node` 执行内置插件 → 不可变报告落库与回执 → 查询成绩与报告”端到端闭环：学生可对已发布的 `public` 客观题发起开放题库自由练习提交（`Assessment = null`），`Panel` 经真实 gRPC 双向流派发至启用了 `builtin.objective` 的 `Judge Node` 在 `lightweight` 池 1-RTT 执行 `EvaluateSingleShot`，完成客观题（单选/多选/填空）自动判分、双端不变量校验、不可变 `Grade Report` 落库与同事务生效得分投影，并确保已被 `Submission` 引用的 `Problem Revision` 不可硬删除。

**Blocked by:** 05: Plugin Manifest 管理、题库、Problem Revision、配置裁剪与 ValidateProblem (FP-1)

**Status:** resolved

- [x] **不可变 `Submission` 与首条 `Evaluation` 持久化**：支持开放题库自由练习提交（`Assessment = null`、`Assessment Attempt = null`）；`Submission` 落库不可变、永久绑定提交时刻对应的 `Problem Revision`，承载统一 `Answer Payload = { schema_version, content, attachments[] }` 并经服务端 `answer_payload_schema` 强校验（不合法载荷直接 4xx 拒收）；同事务在 `Submission` 行锁下分配 `eval_seq = 1` 的首条 `Evaluation`（初始 `Pending`、顶层 `verdict = null`）并立即置为 `Submission.active_evaluation_id`；同步启用 `Problem Revision` 被 `Submission` 引用后禁止硬删除的约束。
- [x] **表结构与 `evaluation_plans` 预留**：落地 `submissions`（含同事务维护的生效得分投影列）、窄行主表 `evaluations`、`evaluation_reports`（1:1 附表存不可变 `report_json`）、`work_units` 与 `evaluation_plans`（为 Slice 3 预留 1:1 附表结构）。
- [x] **基础两步硬过滤、Write-Ahead 派发、`Work Unit` 数据面令牌与提交后回执**：`Panel` 按 `(plugin_id, ^major.minor.0)`、在线非 `Draining`、未触发红线及目标 `Execution Class`（`lightweight`）总容量/实时可用 Credit 筛选节点；派发前先 Write-Ahead 持久化 `work_units(node_id, attempt_no=1, lease_id, Dispatched)` 并将 `Evaluation` 置 `Running`，再随 `DispatchWorkUnit` 签发绑定至该 `Work Unit` 的短时数据面作用域令牌（严格限定目标 `dataset_digest` 清单与该单元产物范围，严禁跨题遍历，产物写回走鉴权暂存/上传接口）；收到终态回报后在包含 `work_units`、`blob_references`、`evaluations`、`evaluation_reports` 与 `submissions` 投影的数据库事务**成功提交后**才发送 `WorkUnitAck(ACCEPTED)`，节点收到回执后释放本地缓存与槽位。
- [x] **静态内置 `builtin.objective`（同 `ProblemPluginService` 契约）**：在非特权 `Judge Node` 内以标准 `ProblemPluginService` 契约静态注册并受配置显式启用（`execution_mode = single_shot`，Tier 0 零沙箱、严禁执行不可信代码，严禁 `Panel` 进程内直调）：
  - `ValidateProblem` 校验 `items` 非空、`item_id` 唯一、`points > 0`、单选/多选选项与 `answer_key` 匹配、填空答案非空，非法返回 `PROBLEM_CONFIG_INVALID`；
  - `EvaluateSingleShot` 1-RTT 逐项判分（合法载荷中缺填项记 0 分；单选精确匹配；多选 `partial_credit = false` 仅全对满分、`partial_credit = true` 无错选按 `选对项数 / 标准答案项数` 折算且含任意错选记 0 分；填空支持首尾空白规范化与可选忽略大小写），产出逐空 `Score Item`、`raw_score / raw_max_score`、`normalized_score ∈ [0, 1]` 与顶层 `Verdict`（全对 `Accepted`、部分分 `Partial`、零分 `WrongAnswer`），以 `completion_mode = COMPLETED` 返回。
- [x] **双端基础输出不变量校验**：`Judge Node` 与 `Panel` 双端校验插件产出满足 `normalized_score ∈ [0, 1]`、合法 `Verdict`、顶层自动结果严禁返回 `Skipped` 或 `Graded`、处于非终态时 `verdict = null`；非法输出在 `Panel` 侧拒收并归因 `Failed (SystemError)`，提交事务后仍回执 `ACCEPTED`。
- [x] **自由练习视图、真实发版闭环与安全裁剪**：以真实启用了 `builtin.objective` 的 `Judge Node` 跑通“建题 → `ValidateProblem` 发布 `Problem Revision` → 自由练习提交 → 1-RTT 判分 → 查看报告”端到端闭环；考生查询本人提交与 `Grade Report` 时，自由练习场景仅放行 `public` 明细与产物（永不放行 `hidden` 与 `after_close`），且题目详情经 `x-student-visible` 剥离嵌套 `items[].answer_key`；其他 `Student` 不可访问他人提交；通过 `ProblemPluginService` 表驱动测试补充客观题计分与非法配置边界用例。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`fe331df`）。使用真实节点的客观题闭环、派发前租约落库及事务提交后回执测试通过。
