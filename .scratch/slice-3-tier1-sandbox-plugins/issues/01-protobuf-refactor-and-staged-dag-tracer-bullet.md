# 01: staged_dag 与 HostService Protobuf 契约重构及最小 staged_dag 探针闭环

**What to build:** 在完全保留 Slice 1 + Slice 2 已稳定使用的字段与行为前提下，将尚未落地的 `staged_dag` 控制面调度与 `HostService` 占位契约重构清晰；同时在 `Panel` 与 `Judge Node` 上激活 `execution_mode = "staged_dag"`，打通首个从提交/重测到 `Plan → ExecuteUnit → 隐式 Aggregate` 并落库不可变 `Grade Report` 的最小端到端垂直闭环，验证 `Execution Plan` 静态强校验、惰性阶段展开与 `Case Run.dispatch_attempt` 精确归属。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [x] **Protobuf 契约干净重构与生成漂移校验**：保留 Slice 1 + Slice 2 已用字段零破坏；在 `NodeControlService` 的 `DispatchWorkUnit` / `WorkUnitCompleted` 补齐 `staged_dag` 强类型字段（`stage_id`、`unit_id`、`resolved_inputs`、`stage_results_json`、`artifact_refs`、`execution_plan_json`、`named_outputs`、`unit_metadata_json`）；在 `ProblemPluginService` 补齐 `task_work_dir` 与物化后本地只读路径映射（`FP-2`）；将 `HostService` 的 `RunProcessRequest` 重构为直接复用统一 `ProcessSpec`，补齐 `max_output_bytes`、`pids_limit`、`copy_in`、`copy_out`、`copy_out_cached` 及含规范执行状态枚举、`exit_order` 与 `cached_file_handles` 的统一 `ProcessResult`；通过 `buf lint`、生成桩漂移检查与全部 Slice 1 + Slice 2 既有测试回归全绿。
- [x] **提交与 `Rejudge` 激活 `staged_dag`**：在开放题库自由练习、测评活动提交及单条/批量 `Rejudge` 中解除 `staged_dag` 门禁；当绑定 `Problem Revision` 的 `Plugin Manifest` 声明 `execution_mode = "staged_dag"` 时，同事务创建初始 `kind = "plan"`、`execution_class = "lightweight"` 的 `Work Unit`，后续展开的 `execute_unit` 与 `aggregate` 单元全程继承所属 `Evaluation` 的四级调度优先级。
- [x] **`Execution Plan` 静态强校验与 `evaluation_plans` 持久化**：`plan` 单元完成回报后，调度器在单事务内严格校验 `Execution Plan` JSON（`stages[]` 非空且 ≤ `64`、总 `Stage Unit` ≤ `2048`、单 `unit_payload ≤ 64KB`、`stage_id` 与 `(stage_id, unit_id)` 唯一、禁止显式声明 `stage.kind = "aggregate"`、`depends_on[]` 无环、`gate_policy` 合法、`input_artifacts` 仅引用拓扑严格祖先阶段、各单元 `Execution Class` 与 `resource_budget` 合法）；非法计划直接以 `INVALID_PLUGIN_OUTPUT` 终结 `Evaluation` 为 `Failed (SystemError)` 且不重试；合法计划一次持久化至 `evaluation_plans`，仅对无前置依赖的初始就绪 `Stage` 按 `(evaluation_id, stage_id, unit_id)` 幂等创建 `status = 'Queued'` 的 `work_units` 行（保持既有 `work_units.status` 枚举不变）。
- [x] **按单元需求路由与 `Judge Node` `staged_dag` 分发**：`Panel` 派发 `execute_unit` 时从所属 `evaluation_plans` 读取该单元声明的 `resource_budget` 与附加 `required_capabilities` 参与两步硬过滤路由；`Judge Node` 扩展执行器完整处理 `plan`、`execute_unit` 与 `aggregate` 三类 `Work Unit`，为每次派发创建独立 `task_work_dir` 并在租约结束或取消时自动清理。
- [x] **隐式 `Aggregate` 派发与 `dispatch_attempt` 精确归属**：当计划阶段全部结算后，调度器按 `(evaluation_id, stage_id, unit_id)` 幂等创建并派发唯一隐式 `kind = "aggregate"`、`execution_class = "lightweight"` 的 `Work Unit`，仅向其传递全量阶段结果与 `ArtifactRef` 元数据描述符（零大文件下载，符合 `FP-2`）；每个 `ExecuteUnit` 提交终态时由 `Panel` 将该单元的 `attempt_no` 盖章写入其 `Case Run.dispatch_attempt`，最终 `Aggregate` 回报 `Grade Report` 时由 `Panel` 校验保留各上游真实 `dispatch_attempt`（绝不被 `aggregate` 的尝试号覆写）并记录 `Stage` 级 `max(attempt_no)`，沿用既有双端不变量校验、4MB 内部溢出保护与 Commit-Before-ACK 边界。
- [x] **端到端探针闭环验收**：经由真实 `Panel`（PostgreSQL 16+）与真实 `Judge Node`（接入一个最小可测 `staged_dag` 插件）从 `Panel` 外部 HTTP API 跑通“注册 `staged_dag` `Plugin Manifest` → 建题发版 → 提交 → `Plan → ExecuteUnit → Aggregate` → 查询 `Grade Report` 与成绩投影”全链路，同时验证非法 `Execution Plan`（含环路、显式 `aggregate`、非祖先产物引用与超配额）被准确拒收并转 `Failed (SystemError)`。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`70e31ad`，原始实现 `1dd26df`）。完成 `NodeControlService`/`ProblemPluginService`/`HostService`/`NodeTelemetry` Protobuf 重构与零漂移校验、迁移 `0013`、`Execution Plan` 静态强校验、惰性阶段展开、隐式 `Aggregate` 与 `dispatch_attempt` 精确归属，全量 `-race` 集成测试通过。
