# 07: 管理员实时运维页（5 类红灯）、治理后台与 SystemError 排障工作台

**What to build:** 在 Web SPA 完整交付面向 `Admin` 的内置轻量化运维与平台治理后台：5s 自动刷新实时运维页（醒目呈现 `ADR-0010` 全部 5 类高危红灯、逐 `Execution Class` 队列深度/最老等待时长与全量 `Judge Node` 健康/Credit/熔断总览）、节点/插件/用户/审计一站式管理界面，以及对接三级脱敏 `DiagnosticSummary` 与 `Work Unit` 尝试时间线的 `SystemError` 在线排障工作台，使自托管实例无需额外部署监控栈即可闭环日常运维与故障定位。

**Blocked by:** 02: 双端低基数 Prometheus /metrics、第 5 类红灯、OpsStatus 队列快照与排障时间线 API, 04: 学生统一三子页、ui_schema 6 类内置 Widget、SSE 实时进度与提交历史闭环

**Status:** resolved

- [ ] **内置实时运维页与 5 类红灯横幅**：每 5 秒自动轮询（支持手动刷新与暂停）`GET /api/v1/admin/ops/status` 与 `GET /api/v1/admin/nodes`；在顶部以醒目告警横幅分别提示 5 类高危红灯：① 无匹配在线节点 `Work Unit` 滞留超阈值；② 任一在线节点触及磁盘红线致可用 Credit 归零；③ 任一节点外置 `Problem Plugin` 处于 `open` 熔断态；④ 任一节点 `go-judge` 边车失活或活跃节点非预期失联；⑤ 中央 `BlobStore` GC 连续失败 `≥ 2` 次或 `Panel` 本地 `storage/` 剩余空间跌破阈值；卡片直观展示 `lightweight`、`isolated_single`、`heavy_parallel` 三类 `Execution Class` 实时队列深度、最老等待时长及集群总体/可用 Credit。
- [ ] **`Judge Node` 治理操作**：在节点总览表格展示每台节点的在线/`Draining`/已吊销状态、三类池总容量与剩余 Credit、CPU/内存/磁盘水位、`go-judge` 边车健康与已加载插件熔断状态；支持签发 15 分钟单次 `Enrollment Token`（一次性复制提示）、切换 `Draining` 状态及带二次确认的即时吊销 `Node Credential`。
- [ ] **`Problem Plugin` 管理页**：列表展示全部已注册 `Plugin Manifest`（按 `(plugin_id, version)`、执行模式、启用态与 `ui_slots` 摘要），支持上传 `.tar.gz`/`.zip` `Plugin Package`（及回退纯 JSON 清单注册）、启停切换与未引用版本卸载，并对归档安全拒收给出清晰错误反馈。
- [ ] **用户批量导入与全局设置管理**：支持查看/按角色和活跃态筛选用户、修改全局角色（`Admin`/`Instructor`/`Student`）与停用/启用账号（提示停用将即时失效全部会话）、通过 CSV 或 JSON 批量导入课程名单，以及切换站点自注册开关（对接 `/api/v1/admin/settings`）。
- [ ] **不可变 `Audit Log` 检索与多格式导出**：支持按时间范围（`from`/`to`）、`action`、`target_type`、`target_id`、`actor_user_id` 检索追加式 `Audit Log` 明细，并一键触发 `JSON`、`NDJSON` 或 `CSV` 归档下载。
- [ ] **`SystemError` 故障排障工作台与三级脱敏验证**：支持按 `status=Failed` 筛选故障评测列表，展开调用 `GET /api/v1/admin/evaluations/{evaluation_id}/work-units` 呈现完整 `Work Unit` 尝试时间线（`stage_id`、`unit_id`、`attempt_no`、`lease_id`、`node_id`、`error_category`、脱敏后 `DiagnosticSummary` 尾部日志及 14 天 TTL 溢出诊断附件查看/下载），同时通过 Vitest 组件测试验证 5 类红灯横幅条件渲染、排障时间线展示及纯单语 `zh-CN`/`en-US` 切换无混排。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `135e5b1`, review polish `c97f8e5`). Verified with `pnpm -r test`, Playwright E2E, and `.\scripts\check.ps1 -ProtoCheck`.
