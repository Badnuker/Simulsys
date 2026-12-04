# 核心领域模型解耦与不可变评测审计链

Status: accepted

将 `Submission` 与 `Evaluation` 拆分为 1:N 不可变模型，将评测执行拓扑（`Stage` / `Case Run`）与评分拆分（`Score Item`）正交解耦，并以追加式不可变 `Review Record` 统一承载主观题人工评阅与全题型事后人工改分。同时以归一化得分率（`[0, 1]`）配合 `Assessment Item` 权重缩放，使同一道 `Problem Revision` 能在不同 `Assessment` 中复用而无需修改插件评分逻辑。

## Considered Options

- **1:1 可变提交评测模型 + 固定 `Subtask → Case` 三级树**：实现简单，但重测会覆盖历史结果或难以保护已人工评阅分数；且编译/综合阶段与无子任务概念的主观题、客观题被迫套用伪 Subtask，导致语义扭曲。
- **1:N 不可变 `Evaluation` + 执行层/评分层解耦 + 追加式 `Review Record`（采用）**：执行层忠实表达多阶段 DAG 与单步运行结果，评分层按题型表达 Subtask / 逐空明细 / Rubric；重测新建 `Evaluation` 并在就绪后原子切换 `active_evaluation`，人工评阅与事后改分以统一审计链留存且受批量重测默认保护。

## Consequences

- 查询与读写模型需始终区分 `Submission`（不可变作答）与 `active_evaluation`（当前生效评测），并按固定公式结合 `Review Record`、`Assessment Item.max_points` 与迟交规则计算活动得分。
- 基础设施瞬态故障重试被约束在单条 `Evaluation` 内部（`Stage` / `Case Run` 级尝试计数），与业务级 `Rejudge`（新建 `Evaluation`）边界清晰，不会污染重测历史或重复消耗用户提交配额。
- `Verdict` 与 `Evaluation` 生命周期状态（`Pending` / `Running` / `AwaitingReview` / `Completed` / `Failed` / `Canceled`）严格正交，下游协议与 `Problem Plugin` 契约无需在两者间做重复编码。
