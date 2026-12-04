# 核心领域模型与评测生命周期设计

Type: grilling
Status: resolved

## Question

在不绑定具体语言和传输实现的前提下，确定平台的核心领域模型与评测状态机，并同步沉淀进 `GLOSSARY.md`：

1. **核心实体与边界**：明确 `Problem`（含不可变版本/快照以防止改题破坏历史提交）、`Assessment`（作业与考试统一的策略模型：时间窗口、迟交/补交策略、提交次数上限、测试点与分数可见性）、`Submission`（提交记录与作答载荷）、`Evaluation` / `Stage` / `Case`（或 `Subtask`）的分层抽象。
2. **评测结果与评分模型**：如何用统一的结构化结果模型同时表达客观题对错、部分分/子任务得分、OI 编程/交互题的 verdict（AC/WA/TLE/MLE/RE/CE/SE）与资源消耗、Verilog/Chisel 的编译/仿真阶段输出，以及主观简答题的评分明细。
3. **评测生命周期状态机**：明确提交从入队、分发、多阶段执行、自动出分、**挂起等待人工评阅**、人工改分/覆盖、到异常重试与管理员触发重测（Rejudge）的完整状态流转与不变量。

## Answer

核心术语已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，关键取舍记录于 [ADR-0001](../../../docs/adr/0001-core-domain-model-and-evaluation-lifecycle.md)。

### 1. 核心实体与边界

- **`Problem` 与不可变 `Problem Revision`**：
  - `Problem` 维护稳定的逻辑标识、元信息与可反复编辑的草稿态；仅当显式发布（Publish）时冻结生成只读、版本号单调递增的 `Problem Revision`（固化题面、所选 `Problem Plugin` 及配置、测试数据包摘要与默认评分规则）。
  - 已被任意 `Submission` 或锁定 `Assessment Item` 引用的 `Problem Revision` 禁止硬删除（仅允许归档）。
  - 每份 `Submission` 永久绑定提交当下对应的 `Problem Revision`；`Assessment Item` 默认追踪最新已发布版本，并支持显式锁定到指定历史版本。改题修 bug 后，新提交立即生效，旧提交由管理员按需触发 `Rejudge`。
- **`Assessment`、`Assessment Item`、`Assessment Attempt` 与自由练习**：
  - `Assessment` 统一建模作业与考试，`Assessment Item` 承载单题权重满分（`max_points`）、排序、版本绑定及局部策略覆盖，`Assessment Attempt` 表示参与者在活动中的单次作答会话（作业场景在首次访问/提交时隐式创建唯一场次，限时考试场景记录个人 `started_at` 与有效截止时间 `min(started_at + duration, ends_at)`）。
  - `Submission` 的 `Assessment` / `Assessment Attempt` 归属可为空，原生承载开放题库自由练习。
  - `Assessment` 统一策略旋钮（可按题局部覆盖）：
    1. **时间窗口与迟交策略**：`starts_at`、`ends_at`、可选个人限时 `duration`；迟交模式支持 `reject`、`accept_with_penalty`（在 `late_deadline` 前按固定/阶梯规则扣减比例，最低扣至 0）、`accept_no_penalty`（仅标记迟交）。
    2. **提交配额与取分策略**：每题 `max_submissions`（可空表示不限；**`SystemError` 不消耗提交次数**）与可选提交冷却间隔；多提交聚合支持 `best_score` 与 `latest_submission`。
    3. **双阶段分级可见性**：分别配置 `during_assessment` 与 `after_assessment` 的可见级别——`none`、`score_and_verdict_only`、`case_summary`、`full_feedback`；测试点与产物自身可带 `public` / `hidden` / `after_close` 标签，与活动策略**取更严格交集生效**。
- **`Submission` 与 `Answer Payload`**：
  - `Submission` 一经落库即不可变，记录提交者、上下文、时间戳、绑定的 `Problem Revision` 与 `Answer Payload`。
  - `Answer Payload` 统一为 `{ schema_version, content (结构化 JSON), attachments[] (零或多个内容寻址的不可变附件引用) }`，覆盖选项、单文件代码、多文件 HDL 工程与简答题附件。
  - `Submission` 与 `Evaluation` 为 **1:N** 关系，通过 `active_evaluation` 指向当前生效的 `Evaluation`。

### 2. 评测结果与评分模型

- **执行层与评分拆分层解耦**：
  - **执行层**：`Evaluation → Stage (kind: precheck | build | run | aggregate) → Case Run`，忠实表达多阶段 DAG 与原子执行单元的运行判定、资源指标、日志及中间产物。
  - **评分拆分层**：`Score Item` 统一表达面向得分解释与汇总的分项（编程题 `Subtask` 引用一组 `Case Run`、客观题逐空明细、主观题 `Rubric` 细则）。
- **归一化评分与活动分值缩放**：
  - `Problem Plugin` 产出归一化得分率 `normalized_score ∈ [0, 1]`（及可选的题内原始得分/满分），再按 `Assessment Item.max_points` 缩放并叠加迟交策略得出活动得分。
- **规范 `Verdict` 枚举（11 个，与生命周期状态及分值正交）**：
  - 通用自动判定：`Accepted`、`Partial`、`WrongAnswer`、`CompileError`、`TimeLimitExceeded`、`MemoryLimitExceeded`、`OutputLimitExceeded`、`RuntimeError`、`SystemError`；
  - 执行单元专用：`Skipped`（仅用于 `Stage` / `Case Run`，如前置阶段失败或 Subtask 早停跳过）；
  - 主观人工评阅专用：`Graded`（用于无二元对错语义的主观人工打分完成）。
  - `Evaluation` 未出最终结果前（如 `Pending` / `Running` / `AwaitingReview`），顶层 `verdict` 为空。
- **统一 `Grade Report` 结构**：
  - 顶层：`verdict`、`normalized_score`、可选 `raw_score / raw_max_score`、`summary`；
  - 明细：`stages[]`（含 `case_runs[]`）与 `score_items[]`；
  - 扩展层：结构化 `metrics`（标准 CPU/挂钟耗时、峰值内存 + 题型自定义键值如仿真周期/资源占用/字数）及带可见性标签的 `artifacts[]`（编译输出、diff、波形等不可变引用）。

### 3. 评测生命周期状态机与核心不变量

- **6 个单调演进状态**：
  - `Pending`：已创建入队，等待调度；可迁移至 `Running` 或 `Canceled`。
  - `Running`：已进入多阶段 DAG 执行；可迁移至 `Completed`、`AwaitingReview`、`Failed` 或 `Canceled`。
  - `AwaitingReview`：自动预检/评测完成并已释放 `Judge Node` 槽位，在 `Panel` 侧挂起等待人工评阅；可迁移至 `Completed`（提交首次 `Review Record`）或 `Canceled`。
  - `Completed`（终态）：自动出分或人工评阅完成；后续人工改分仅追加 `Review Record`，状态保持 `Completed` 不变。
  - `Failed`（终态）：不可恢复系统故障或耗尽内部重试上限，对应 `Verdict = SystemError`。
  - `Canceled`（终态）：管理员取消或被新触发的 `Rejudge` 抢占终止。
- **核心不变量**：
  1. **全题型统一走 `Judge Node` 并及时释放资源**：所有题型（含轻量客观题与主观简答题）均先派发至 `Judge Node` 执行插件流程；若插件返回“需人工评阅”，立即结束节点侧执行并释放槽位，由 `Panel` 置为 `AwaitingReview`。
  2. **瞬态故障重试内聚于单条 `Evaluation`**：节点断连、Lease 超时等基础设施故障仅在同一 `Evaluation` 内部递增受影响 `Stage` / `Case Run` 的执行尝试计数并重新调度，`Evaluation` 宏观保持 `Running`（不回退至 `Pending`、不新建 `Evaluation`）。
  3. **`Rejudge` 始终新建不可变 `Evaluation`**：重测执行期间，`Submission.active_evaluation` 保留原有已完成结果对外可见（辅以“重测进行中”提示）；新 `Evaluation` 进入 `Completed` 或 `AwaitingReview` 时原子切换 `active_evaluation`；若新运行最终 `Failed` 或 `Canceled`，不覆盖原有正常结果。
  4. **统一不可变 `Review Record` 审计链与 Rejudge 保护**：主观题首次人工评阅（`initial_review`）与针对任意题型的事后人工改分（`score_override`）统一建模为附着于 `Evaluation` 的追加式不可变 `Review Record`（记录评阅人、时间、原因、分项/覆写得分及可选 `waive_late_penalty`）。生效得分遵循：`effective_normalized_score = latest(ReviewRecord).normalized_score ?? auto.normalized_score`，再经 `Assessment Item.max_points` 与迟交规则（未豁免时）计算活动最终得分。批量 `Rejudge` 默认跳过保护已有 `Review Record` 的提交，仅在管理员显式指定强制重测时新建 `Evaluation`，且历史人工记录仍完整留存可查。
