# 07: 公平调度、Fencing 容错自愈、重启对账、无 Credit 取消与诊断脱敏

**What to build:** 在已跑通的评测闭环上落地完整的控制面公平调度、租约 Fencing 容错、重启 30 秒无损对账、无视 Credit 约束的即时取消、超限报告溢出保护与三级脱敏诊断能力，并通过复用对外 `NodeControlService` gRPC 契约的故障注入测试接缝对全部协议与容错不变量进行确定性验收。

**Blocked by:** 06: 客观题 (builtin.objective) 端到端评测闭环与核心派发回执

**Status:** resolved

- [x] **四级公平优先级队列与 Per-User 轮转**：调度器严格按 `interactive_realtime` > `normal_submission` > `single_rejudge` > `batch_rejudge` 优先级出队，同级执行 Per-User 公平轮转并对低优先级施加老化防饿死；通过多用户并发提交验证单用户高频提交不会饿死其他用户。
- [x] **两步硬过滤与无匹配节点告警/超期兜底**：兼容节点满载排队（步骤 B 无剩余 Credit）保持正常等待不触发无匹配超时；仅当步骤 A 兼容集为空（无满足版本/能力/总容量的在线非 `Draining` 非红线节点）时记录 `unmatchable_since`，经可控 `Clock` 推进验证滞留 `> 60s` 在 `Panel` 运维状态 JSON 端点暴露 `unmatchable_work_units` 红灯告警，超过可配无匹配等待阈值后自动转 `Failed (SystemError)`（且已进入 `Running` 的 `Evaluation` 绝不回退 `Pending`）；节点心跳上报磁盘红线/`Credit = 0` 时停止派发新单。
- [x] **瞬态故障同 `Evaluation` 重试与 `dispatch_attempt`**：节点断连、插件返回 `TRANSIENT_INFRA_ERROR` 或超过 `30s` 内存 Lease TTL（可控 `Clock` 验证）时，仅在同一 `Evaluation` 内递增 `work_units.attempt_no`（默认最多重试 2 次、共 3 次尝试）重新排队，`Evaluation` 宏观保持 `Running` 且不新建 `Evaluation`；最终成功尝试号记入所产出 `Case Run.dispatch_attempt`；题目配置缺陷 `PROBLEM_CONFIG_INVALID` 不重试、直接转 `Failed (SystemError)`。
- [x] **Fencing `STALE_LEASE` 与 ACK 丢失重传完整序列**：
  - 过期 `lease_id` 的任何回报均收到 `WorkUnitAck(STALE_LEASE)` 并下推 `CancelWorkUnit`，节点收到后清理本地重传缓存且不覆写新结果；
  - 完整验收“终态事务已提交但 `WorkUnitAck(ACCEPTED)` 丢失 → `Panel` 停机并同库重启新实例 → 节点重连执行 `NodeHello` / `PanelWelcome` 握手（待回执终态不放入 `inflight_lease_ids`）→ 节点重传同 `(lease_id, seq_no)` → 即使所属 `Evaluation` 已终态，`Panel` 仍识别为已提交回报并重发 `WorkUnitAck(ACCEPTED)`，不重复落库、不误判为 `STALE_LEASE`”。
- [x] **`Panel` 重启 `30s` 启动对账宽限窗**：`Panel` 重启时加载所有未终态 `evaluations` 关联的全部 `work_units` 并开启 `30s` 宽限窗，根据重连节点 `NodeHello` 上报的在途 `inflight_lease_ids[]` 精确回复 `keep_lease_ids[]` 与 `cancel_lease_ids[]`；宽限窗结束后仍未被认领的在途 `Work Unit` 按瞬态故障触发重试；同时支持针对已终态 `Evaluation` 关联 `work_units` 的默认 90 天清理作业（绝不清理未终态 `Evaluation` 下的行）。
- [x] **不受 Credit 约束的即时取消**：`Admin` 或有权限的 `Problem Maintainer`（自由练习）可取消处于 `Pending` 或 `Running` 的 `Evaluation`；即使目标 `Judge Node` 处于槽位全满、`Draining` 或磁盘红线 `Credit = 0` 状态，`CancelWorkUnit`（以及 `WorkUnitAck`）仍立即下推并触发插件 `Context` 取消与终态 `Canceled`。
- [x] **超限报告内部溢出保护与 `DiagnosticSummary` 三级脱敏裁切**：`evaluation_reports.report_json` 超过 `4MB` 且 `≤ 64MB` 时自动将完整自动报告 JSON 存为 `Panel` 内部只读 `ArtifactRef`（同步登记 `blob_references`、严禁作为普通用户附件直出、仅由 `Panel` 服务端在执行角色裁剪与叠加后提供受控查询）并在 `report_json` 内保留顶层摘要与 `internal_full_report_ref`；超过 `64MB` 直接拒收归因 `Failed (SystemError)`。失败 `Work Unit` 持久化 `≤ 16KB` `DiagnosticSummary`（溢出附件 14 天 TTL），由 `Panel` 按 `Student`（仅见 `SystemError` 安全提示与 `evaluation_id`）、`Problem Maintainer` / `Assessment Manager`（`PROBLEM_CONFIG_INVALID` 见完整题目错误诊断）与 `Admin`（完整尝试时间线、`node_id`/`lease_id` 与脱敏明细）三级严格裁切。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`f7e1608`）。公平调度、租约重试与重启对账、取消、溢出报告和诊断脱敏的协议故障注入测试通过。
- 审查加固：排队中 `Work Unit` 的冻结插件被禁用时按无兼容节点路径处理（记录 `unmatchable_since`、`>60s` 运维红灯告警、超 `UnmatchableTimeout` 转 `Failed (SystemError)` 且不再每 250ms 重复写锁）；补齐跨租约伪造 `ArtifactRef` 拒收（`INVALID_ARTIFACT_REF`）测试；移除 Slice 5 范围外的后台磁盘水位自动撤回 Credit 逻辑，保留显式 `Pool.SetDiskRedline` 与 `/readyz` `disk_space` 探针。
