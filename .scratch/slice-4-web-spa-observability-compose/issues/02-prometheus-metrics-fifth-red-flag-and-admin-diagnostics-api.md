# 02: 双端低基数 Prometheus /metrics、第 5 类红灯、OpsStatus 队列快照与排障时间线 API

**What to build:** 兑现 `ADR-0010` 全部后端与节点轻量化可观测性契约：在 `Panel`（默认 `127.0.0.1:2079`）与 `Judge Node`（默认 `127.0.0.1:2080`）运维面暴露基于独立 Registry 的低基数 Prometheus `/metrics` 及可选 Bearer Token 保护，补齐双端结构化日志级别/格式配置；扩展 `GET /api/v1/admin/ops/status` 增加逐 `Execution Class` 队列深度/最老等待时长与中央 `BlobStore` GC/存储空间第 5 类红灯；新增仅 `Admin` 可访问的 `Work Unit` 排障时间线接口与溢出诊断附件下载权，使运维状态与故障排障可经外部 HTTP 全面观测和自动化验证。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [ ] **双端独立 Registry Prometheus `/metrics`**：引入 `prometheus/client_golang` 并在 `Panel` 与 `Judge Node` 各自创建独立 `prometheus.Registry`（不污染全局默认 Registry），挂载于双端运维端口 `GET /metrics`：
  - `Panel` 导出：`simulsys_queue_depth{execution_class}`、`simulsys_queue_wait_seconds{execution_class}`、`simulsys_evaluations_total{plugin_id, verdict}`、`simulsys_evaluation_duration_seconds{plugin_id}`、`simulsys_node_credits_available{node_id, execution_class}`、`simulsys_node_credits_used{node_id, execution_class}`、`simulsys_node_online{node_id, state}`、`simulsys_pending_unmatchable_evaluations`、`simulsys_blob_gc_runs_total{outcome}` 与 `simulsys_db_pool_*`（通过连接池实时 Collector 采集）；
  - `Judge Node` 导出：`simulsys_sandbox_executions_total{sandbox_profile, outcome}`、`simulsys_sandbox_duration_seconds{sandbox_profile}`、`simulsys_cache_bytes_used`、`simulsys_cache_bytes_free`、`simulsys_cache_hits_total`、`simulsys_cache_misses_total`、`simulsys_plugin_restarts_total{plugin_id, plugin_version}`、`simulsys_plugin_circuit_state{plugin_id, plugin_version}`（`0=closed`、`1=half_open`、`2=open`）。
- [ ] **严格低基数守卫**：自动化测试解析双端 `/metrics` 全部输出指标与标签，硬性断言不存在任何 `submission_id`、`evaluation_id`、`work_unit_id`、`problem_id`、`user_id`、`assessment_id` 或 `lease_id` 高基数标签。
- [ ] **运维端口 Bearer Token 鉴权与日志配置**：双端支持 `SIMULSYS_OPS_BEARER_TOKEN`；配置非空时，`GET /metrics` 强制以常数时间比对校验 `Authorization: Bearer <token>`（缺省或错误令牌返 `401`），同时保持 `/healthz` 与 `/readyz` 默认免鉴权兼容容器编排探针；双端支持 `SIMULSYS_LOG_LEVEL`（`debug`/`info`/`warn`/`error`，默认 `info`）与 `SIMULSYS_LOG_FORMAT`（`json` 默认 | `text`）。
- [ ] **`OpsStatus` 队列快照与第 5 类红灯**：扩展 `GET /api/v1/admin/ops/status` 响应，在零破坏现有字段的前提下新增：
  - `queues`：按 `lightweight`、`isolated_single`、`heavy_parallel` 汇报内存调度队列实时 `depth` 与 `oldest_wait_seconds`；
  - `blob_gc`：记录最近一次后台 GC 的 `last_run_at`、`last_outcome` 与 `consecutive_failures`；
  - `storage_free_bytes` 与 `storage_free_percent`（采用可注入 `FreeDiskFn` 接缝便于跨平台确定性测试）；
  - `red_flags` 补齐 `blob_gc_failing`（连续失败 `≥ 2` 点亮、一次成功清零）与 `panel_storage_low_space`（低于 `SIMULSYS_MIN_FREE_STORAGE_BYTES` 默认 `1 GiB` 或占比 `< 10%` 点亮），与既有 4 类红灯合齐 `ADR-0010` 全部 5 类红灯。
- [ ] **管理员 `Work Unit` 排障时间线与溢出诊断附件下载**：新增 `GET /api/v1/admin/evaluations/{evaluation_id}/work-units`（仅 `Admin` 可访问，非 `Admin` 返 `403`），按 `stage_id`、`unit_id`、`attempt_no` 返回全部 `Work Unit` 尝试时间线（含 `work_unit_id`、`kind`、`execution_class`、`status`、`node_id`、`lease_id`、`attempt_no`、起止时间、脱敏后完整 `DiagnosticSummary` 及可选 14 天 TTL 溢出诊断 `ArtifactRef` 下载引用），并允许 `Admin` 经数据面下载对应溢出诊断附件（其他角色继续拒绝）。
- [ ] **双端集成测试验收**：通过 `PanelHarness` + `NodeHarness`（含 `FreeDiskFn` 注入）端到端验证双端 `/metrics` 数值随真实评测/沙箱/熔断/GC 准确增长、低基数断言通过、Bearer Token 鉴权正确、第 5 类红灯点亮与自愈、以及排障时间线与三级脱敏边界。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `d755166`, review polish `c97f8e5`). Verified with `.\scripts\check.ps1 -ProtoCheck` and `bash ./scripts/compose-smoke.sh`.
