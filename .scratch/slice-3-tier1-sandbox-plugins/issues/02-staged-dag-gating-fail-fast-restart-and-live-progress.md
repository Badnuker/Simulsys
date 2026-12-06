# 02: staged_dag 阶段门控、fail_fast_group 跨节点早停、重启自愈与内存 live_progress

**What to build:** 补齐 `staged_dag` 控制面生产级多阶段调度、早停止损、故障重启自愈与零写盘实时进度能力：支持多阶段 `gate_policy` 门控与级联跳过、同 `fail_fast_group` 的跨节点在途取消早停、不可恢复系统/配置错误即时取消全单且不派发 `Aggregate`、`Panel` 在半程 DAG 状态重启后无损续接，以及 `WorkUnitProgress` 接入内存态供 `GET /api/v1/evaluations/{id}` 按角色可见性裁剪返回 `live_progress`。

**Blocked by:** 01: staged_dag 与 HostService Protobuf 契约重构及最小 staged_dag 探针闭环

**Status:** resolved

- [x] **多阶段 `gate_policy` 门控与级联 `Skipped`**：当某 `Stage` 全部单元进入终态时，按 `all_units_passed`（全部 `Succeeded` 且 `PASSED`）、`any_unit_passed`（至少 1 个 `PASSED`）与 `always`（恒通过）评估门控；不满足依赖的下游 `Stage` 级联标为 `Skipped`（不再派发且将跳过状态传入 `Aggregate`），满足的下游 `Stage` 按 `(evaluation_id, stage_id, unit_id)` 幂等展开为 `Queued` 进入公平调度；全部计划阶段结算后必定派发隐式 `Aggregate`。
- [x] **`fail_fast_group` 跨节点早停**：当声明了非空 `fail_fast_group` 的 `Stage Unit` 正常返回 `unit_outcome = FAILED` 时，`Panel` 在同一事务中将同组其余 `Queued` 单元置为 `Skipped`，将同组在途 `Dispatched` 单元标记取消并于事务提交后即时广播 `CancelWorkUnit`（不受节点 Credit 限制）；后续来自已取消早停单元的迟到回报被安全围栏忽略，最终按 `Skipped` 计入阶段结算而不误标系统失败。
- [x] **不可恢复系统/配置错误整单止损**：当任意 `Work Unit` 遭遇不可恢复故障（`PROBLEM_CONFIG_INVALID`、瞬态故障重试耗尽、无匹配在线节点超时或非法插件输出不变量违规）时，`Panel` 同事务取消该 `Evaluation` 下所有剩余开放单元并广播 `CancelWorkUnit`，直接将 `Evaluation` 转入 `Failed (SystemError)` 且绝不派发 `Aggregate`。
- [x] **`Panel` 半程 DAG 重启自愈与重试 `dispatch_attempt` 归属**：`Panel` 重启恢复阶段加载所有未终态 `Evaluation` 对应的 `evaluation_plans` 与全量 `work_units`（含已完成的上游单元），重建完整 DAG 就绪态并沿用 `30s` 启动对账宽限窗；经协议故障注入客户端与 `Panel` 重启实测，验证重启发生在 `plan` 已完、部分 `execute_unit` 已完/在途或待 `aggregate` 任一节点时均无损续跑且不重复创建单元，同时验证单个 `ExecuteUnit` 断连重试后最终 `Grade Report` 保留该单元真实 `dispatch_attempt = 2` 及正确的 `Stage` 级 `max(attempt_no)`。
- [x] **零写盘内存 `live_progress` 快照与可见性裁剪**：`Panel` 接收来自 `Judge Node` 的 `WorkUnitProgress`（已按 `200ms` 合并与单单元累计 `64KB` 上限封顶）并仅在内存中聚合维护活跃 `Evaluation` 的实时进度快照（严守 `ADR-0009` 零数据库写盘，终态后自动回收）；`GET /api/v1/evaluations/{id}` 按既有角色与活动可见性策略裁剪返回可选 `live_progress`（例如 `none` 档位隐藏详细进度，评阅/管理角色可见全量阶段进度与滚动日志尾部）。
- [x] **双节点早停与 `Rejudge` 回归验证**：在真实 `Panel` + 2 台 `Judge Node` 闭环中验证跨节点 `fail_fast_group` 广播取消、`gate_policy` 级联跳过（如模拟 `build` 失败直接跳过 `run` 并经 `Aggregate` 输出 `CompileError`），以及对 `staged_dag` 提交发起单条/批量 `Rejudge` 时既有 `active_evaluation_id` 切换与已评阅保护规则保持完全一致。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`78a727c`，原始实现 `0f82011`）。完成 `gate_policy` 级联跳过、跨节点 `fail_fast_group` 广播早停、不可恢复错误整单止损、`Panel` 半程 DAG 重启自愈以及零写盘内存 `live_progress` 与角色可见性裁剪，全量 `-race` 集成测试通过。
