# 持久化与存储引擎选型

Type: grilling
Status: resolved
Blocked by: 04, 05, 06, 09

## Question

结合已落定的全 Go 后端技术栈（[核心技术栈与 Problem Plugin 运行形态决策](./05-tech-stack-and-plugin-execution-model.md)）、单活动调度 `Panel` 与持久化 Lease 状态机（[Panel 与 Judge Node 结构化通信协议及调度架构设计](./06-panel-node-protocol-and-scheduling.md)），以及可插拔 `LocalFS`/`S3` `BlobStore` 与 Mark-and-Sweep GC 方案（[测试数据与构建产物的多节点分发与缓存策略](./09-test-data-and-artifact-distribution.md)），敲定 `Panel` 侧结构化数据持久化与内存/外部缓存队列边界：

1. **关系型数据库选型与部署形态**：自托管单机一键部署与千级并发多节点部署是否统一要求 PostgreSQL（充分利用 `JSONB`、`FOR UPDATE SKIP LOCKED`、事务与索引能力），还是同时维护 SQLite 极简单文件模式？数据库迁移与数据访问层遵循何种约束？
2. **是否引入外部队列 / 缓存组件（如 Redis）**：鉴于首期 `Panel` 为单活动调度实例、调度队列与前端 SSE/WebSocket 实时进度广播均可在 `Panel` 进程内维护并由数据库持久化兜底，首期架构是否坚持**零 Redis / 单一数据库**极简依赖，还是为会话存储、限流或异步任务引入独立内存组件？
3. **关键表模型与高频写放大防护**：针对高频状态更新（`Evaluation`、`Work Unit` 租约续约、批量 `Rejudge`、`Grade Report` 落库、`Blob` 引用与 Mark-and-Sweep GC 扫描），如何避免租约心跳与实时进度事件压垮数据库写入并保持查询效率？

## Answer

高转换成本架构取舍已记录于 [ADR-0009](../../../docs/adr/0009-postgresql-only-zero-redis-and-write-amplification-guards.md)（本次决策属持久化实现与工程契约层，不新增领域术语，[GLOSSARY.md](../../../GLOSSARY.md) 保持不变）。

### 1. 统一 PostgreSQL 16+ 与工程访问契约

- **单一关系型引擎**：单机一键部署与千级并发多节点部署统一仅支持 **PostgreSQL（最低 16+）**，不维护 SQLite 双引擎，彻底规避单写者锁抖动、SQL 方言/隔离语义割裂与测试矩阵翻倍。全平台持久化状态严格收敛至 **PostgreSQL + `BlobStore`（`LocalFS`/`S3`）** 两个存储面，无隐藏状态分散在外部缓存或节点本地磁盘，为后续单机部署与备份恢复提供清晰边界。
- **数据访问层**：Go 后端统一采用 **`pgx/v5`（`pgxpool`）+ `sqlc`**（SQL 优先、编译期强类型代码生成，充分使用 `JSONB`、部分索引、`FOR UPDATE SKIP LOCKED`、Advisory Lock 与批量 `COPY`，避免重型 ORM 隐式查询与 N+1 陷阱）。
- **内嵌前向迁移**：Schema 迁移采用内嵌于 `Panel` 二进制（`go:embed`）的**纯前向（Forward-Only）版本化 SQL 文件**（如 `goose`），支持 `panel migrate` 显式子命令或启动自动执行，迁移前通过 PG Advisory Lock 防并发冲突。
- **主键规范**：核心领域实体主键统一采用 **UUIDv7**（PostgreSQL 原生 `uuid` 类型），兼顾时间局部性（避免随机 UUID 引发 B-Tree 页分裂）、应用侧预生成及外部不可枚举安全性。
- **单活 `Panel` 数据库级防脑裂锁**：`Panel` 启动时在独立长连接上独占获取会话级 **`pg_try_advisory_lock`** 并持续持有至退出；若同库已有活跃 `Panel` 实例，新实例立即快速失败，从数据库层杜绝误启双活导致内存态调度队列、租约定时器或会话缓存在途脑裂。

### 2. 首期“零 Redis”边界与未来扩展接口

- **单一数据库 + 进程内运行态**：首期不引入 Redis 等外部队列/缓存/Pub-Sub 中间件。四类动态状态驻留 `Panel` 进程内存并由 PostgreSQL 兜底：
  1. 调度四级公平优先级队列与活跃 `Judge Node` 能力/Credit 路由表（重启自愈见下节）；
  2. 前端实时评测进度 SSE/WebSocket Fan-out Hub；
  3. 登录接口 IP + 账号退避限流计数（重启清零可接受）；
  4. 人类 Web Session 进程内有界短 TTL 读缓存（如 `60s`，登出/改密/停用账号时同进程立即同步驱逐）。
- **清晰抽象边界**：在 Go 代码层将 `EventBroker`、`RateLimiter` 与 `SessionCache` 封装于内部接口之后，未来如需横向扩展为多活 `Panel`，可无缝替换为外部中间件而不侵入核心领域逻辑。

### 3. 关键表切分模型与高频写放大防护

- **Lease 心跳零刷盘（状态跃迁写库 + 重启 30s 对账窗）**：
  - `work_units` 表仅承载调度与 Fencing 所需精简行（按 `Stage Unit` 1:1 建行，不拆细粒度 `Case Run`），**仅在离散状态跃迁时写库**：派发前先 Write-Ahead 落库 `node_id`、`attempt_no`、`lease_id` 与 `Dispatched` 状态再发送 gRPC（保障 Fencing 崩溃安全），以及在收到终态、取消或超时改派时写库；
  - 节点每 `5s` 的双向流批量续约完全在 `Panel` 内存态刷新租约定时器，**稳态零 DB 写入**（仅可选每 `30s–60s` 粗粒度异步更新节点表 `last_seen_at` 单行供管理界面展示）；
  - `Panel` 崩溃重启时加载所有未终态 `work_units` 并统一开启等于 Lease TTL（`30s`）的**启动对账宽限窗**，重连节点在握手中上报在途 `lease_id` 无缝续跑，宽限窗到期未认领者统一过期改派。
- **混合范式 `Grade Report` 存储**：
  - `evaluations` 主表保持窄行，以强类型关系列承载状态机、顶层 `verdict`、`auto_normalized_score`、`effective_normalized_score`、`latest_review_id`、起止时间与简短 `summary`；
  - 完整不可变 `Grade Report`（`stages[]`、`case_runs[]`、`score_items[]`、`metrics`、`artifacts[]`）以单个 `JSONB` 文档落入 **1:1 附表 `evaluation_reports`**，避免列表页扫描触碰大列，单次评测终态仅需一次原子写入；对单条 `report_json` 施加 **`4MB` 硬上限**（软目标 `< 256KB`，超长输出强制溢出为 `ArtifactRef`）保护 PG TOAST 与 WAL。
- **零 `JSONB` 扫描的 Mark-and-Sweep GC 索引（`blob_objects` + `blob_references`）**：
  - `blob_objects`（`sha256` PK、`size_bytes`、`media_type`、`storage_backend`、`created_at`）记录受管物理对象；
  - `blob_references`（`blob_sha256`、`owner_type` ∈ `{dataset_manifest, draft_dataset, submission_attachment, intermediate_artifact, report_attachment}`、`owner_id`、`expires_at`、`pruned_at`）独立索引所有存活引用，建 `(blob_sha256)` 索引与 `(expires_at) WHERE expires_at IS NOT NULL AND pruned_at IS NULL` 部分索引；
  - `Evaluation` 终态时一条索引 `UPDATE` 将 `intermediate_artifact` 设为 `finished_at + 24h` 过期，超限（如 `>10MB`）`report_attachment` 按策略设 `finished_at + 90d`；后台周期性 GC（持独立非阻塞 PG Advisory Lock，按 `500` 条/批推进）先处理到期引用（对裁剪的 `report_attachment` 置 `pruned_at` 墓碑以便前端展示“已过期归档”而不篡改不可变成绩），再将 `created_at < now() - 1h` 且无未裁剪引用的孤儿 `blob_objects` 先删 `BlobStore` 对象、成功后删元数据行。
- **批量 `Rejudge` 写入节流与成绩册同事务投影**：
  - **批量 `Rejudge`（`rejudge_batches`）**：API 仅同步落库持久化任务记录（含范围、`force_override_reviewed`、`reason`、游标与计数）并立即返回 `202 Accepted`；后台协程按主键游标以 **`50–100` 份提交/事务**的小批次异步建单并推入低优先级 `batch_rejudge` 队列（默认跳过已有 `Review Record` 的提交），支持 `Panel` 重启断点续跑，不锁表阻塞实时交题；
  - **生效得分同事务反范式投影**：`Evaluation` 与 `Review Record` 保持不可变审计真源；在切换 `Submission.active_evaluation_id` 或追加 `Review Record` 的同一 ACID 事务内，同步更新 `submissions` 生效结果投影列（`effective_status`、`effective_verdict`、`effective_normalized_score`、`effective_points`、`has_review_record`、`late_waived`）及按 `(assessment_id, user_id, assessment_item_id)` 聚合的 **`assessment_item_scores`** 投影表（当管理者修改 `Assessment Item` 权重、迟交规则或计分模式时，触发受影响题项投影的确定性重算），使提交列表与课程成绩册全部走轻量索引查询。
- **会话防抖、`Audit Log` 与历史调度表容量治理**：
  - `user_sessions` 滑动过期与 `last_seen_at` 落库实施 **`15 分钟` 防抖阈值**（距上次持久化不足 `15 分钟` 仅走内存缓存不写库），后台定时清理过期会话；
  - `audit_logs` 应用层严格 Append-Only，建 `(created_at DESC)`、`(actor_user_id, created_at DESC)` 与 `(target_type, target_id, created_at DESC)` 索引；
  - 核心不可变业务表（`submissions`、`evaluations`、`evaluation_reports`、`review_records`、`audit_logs`）永久保留；终态 `work_units` 调度表默认保留 **`90 天`**（可配，支持设为永久），超期由后台分批清理以保持调度表长期紧凑。
