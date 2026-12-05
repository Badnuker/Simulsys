# 统一 PostgreSQL、首期零 Redis 与高频写放大防护

Status: accepted

`Panel` 侧结构化持久化统一收敛至单一 **PostgreSQL（16+）** 数据库，首期坚持**零 Redis**（调度公平队列、节点路由、SSE/WebSocket 广播、登录限流与短 TTL 会话读缓存全部驻留 `Panel` 进程内存，并通过独立长连接会话级 PG Advisory Lock 在数据库层强保证单活），配合 `pgx/v5` SQL-first 强类型仓储（`sqlc` 为可选项，Slice 1–2 动态查询路径统一采用手写 `pgx/v5` 仓储）、内嵌前向 SQL 迁移与原生 `UUIDv7` 主键；通过“状态跃迁写库 + 内存态 5s 租约续约 + 重启 30s 对账宽限窗”、“窄表 `evaluations` + 调度粒度 `work_units` + 1:1 `evaluation_reports` JSONB”、“独立 `blob_objects`/`blob_references` GC 索引表”及“`rejudge_batches` 分批入队 + 同事务生效得分投影”系统性消除高频写放大与重查询瓶颈。

## Considered Options

- **双关系型引擎（单机 SQLite WAL + 多节点 PostgreSQL）**：虽可让极简单机部署免去独立数据库进程，但 SQLite 单写者锁在提交峰值、批量 `Rejudge` 与 GC 扫描并发下极易触发 `SQLITE_BUSY` 抖动，且会分裂 SQL 方言、事务隔离语义、迁移脚本与测试矩阵。
- **首期强制引入 Redis 承担队列、会话、限流与 Pub/Sub**：可为多活扩展提前铺路，但在首期已确立单活动调度 `Panel`（[ADR-0003](./0003-panel-node-protocol-and-dag-scheduling.md)）的前提下会徒增单机自托管运维组件与跨库一致性复杂度，且易与数据库中的调度/会话真源产生状态漂移。
- **每次 5s 双向流心跳批量 `UPDATE work_units.lease_expires_at`**：实现直观，但在百节点、千级并发 `Work Unit` 场景下会制造持续高频率 WAL 写入与 PostgreSQL MVCC 死元组膨胀（表膨胀与 autovacuum 抖动），而单活 `Panel` 重启本身即依赖节点重连握手对账，并不需要把 5s 稳态续约刷盘。
- **全范式拆分 `stages`/`case_runs`/`score_items` 或无索引表靠全表扫描 `JSONB` 做 GC**：全范式拆表会让单次百测试点评测触发数百行写入与级联索引维护；反之若只存 `JSONB` 而不建独立引用索引表，Mark-and-Sweep GC 与 90 天大附件裁剪将退化为昂贵的全历史报告扫描。
- **统一 PostgreSQL 16+、零 Redis 单活护栏、跃迁写库 + 混合文档表 + 独立 `blob_references` 索引（采用）**：将全平台持久状态收敛至 **PostgreSQL + `BlobStore`** 两个存储面，兼顾单机自托管简洁性、千级并发写入稳定性与清晰备份恢复边界。

## Consequences

- `Panel` 启动时必须在独立长连接上独占获取会话级 `pg_try_advisory_lock` 并持有至进程退出；一旦检测到同库已有活跃 `Panel` 实例立即快速失败，防止误启动双活导致内存调度队列、5s 租约定时器或会话驱逐缓存脑裂。
- `Work Unit` 仅在离散状态跃迁时写库（派发前 Write-Ahead 写入 `node_id`/`attempt_no`/`lease_id` 确保 Fencing 崩溃安全，以及终态/取消/改派时落库）；`Panel` 重启后统一开启等于 Lease TTL（`30s`）的启动对账宽限窗，交由重连节点握手认领在途 `lease_id`。
- `Grade Report` 落入 1:1 附表 `evaluation_reports`（单条 `report_json` 硬上限 `4MB`、常规软目标 `< 256KB`，超限输出溢出为 `ArtifactRef`），所有受管对象引用同步登记于 `blob_references`，由周期性 GC 按索引推进过期清理与大附件 `pruned_at` 墓碑标记，零 `JSONB` 扫描。
- 业务代码层须将 `EventBroker`、`RateLimiter` 与 `SessionCache` 隔离在清晰 Go 接口后，以便未来演进横向多活 `Panel` 时按需接入外部消息/缓存中间件；`submissions` 生效投影列与 `assessment_item_scores` 与主事务同步维护并支持基于不可变 `Evaluation` / `Review Record` 全量重建。
- Slice 1–2 数据访问层统一采用手写 SQL-first 强类型 `pgx/v5` 仓储（零 ORM 抽象），以直接支持动态过滤条件、显式 `FOR UPDATE` / `FOR NO KEY UPDATE` / `SKIP LOCKED` 行锁及事务内组合写入；`sqlc` 作为可选代码生成工具不作强制前置依赖。
