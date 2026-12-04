# 单机一键部署形态与平台可观测性方案

Type: grilling
Status: resolved
Blocked by: 06, 07, 09, 14

## Question

结合已确定的全 Go 后端 + TypeScript SPA 技术栈（[核心技术栈与 Problem Plugin 运行形态决策](./05-tech-stack-and-plugin-execution-model.md)）、`Panel` 与 `Judge Node` 严格同契约的 gRPC 双向流通信模型（[Panel 与 Judge Node 结构化通信协议及调度架构设计](./06-panel-node-protocol-and-scheduling.md)），以及沙箱权限（[Linux 沙箱隔离分层与执行原语设计](./07-sandbox-isolation-and-toolchain-runtime.md)）与本地存储策略（[测试数据与构建产物的多节点分发与缓存策略](./09-test-data-and-artifact-distribution.md)），明确自托管单机一键部署与可观测性规格：

1. **单机一体化编排形态**：面向课程/社团自托管单机部署，采用何种交付与拉起形态（例如单进程/双进程组合、`docker compose` vs 裸机 systemd 服务包，以及 `Panel` 与本地 `Judge Node` 共享插件目录、本地 UDS/回环端点与零拷贝存储目录的默认布局）？如何在容器化部署与 Linux cgroups v2 沙箱权限要求间取得可落地的平衡？
2. **节点健康、队列与熔断可观测性**：需要暴露哪些核心运行指标与管理面板视图（如各 `Execution Class` 队列深度/等待时长、在线 `Judge Node` 资源池 Credit 利用率、`Draining` 状态、插件熔断隔离状态、无匹配节点 `Pending` 超时告警）？采用何种轻量化指标与健康探针标准（如 Prometheus `/metrics` + 结构化健康端点）？
3. **评测审计日志与排障链路**：围绕 `Submission`、`Evaluation`、`Work Unit`（含 `lease_id`、`attempt_no`）与 `Review Record`，明确结构化日志的最小关联字段、留存与轮转边界，以及管理员在线排查 `SystemError`（插件崩溃、沙箱异常、节点断连）时的诊断信息呈现方式。

## Answer

高转换成本架构取舍已记录于 [ADR-0010](../../../docs/adr/0010-single-node-deployment-and-lightweight-observability.md)（本次决策属部署编排与运维可观测性工程契约，不新增核心业务领域术语，[GLOSSARY.md](../../../GLOSSARY.md) 保持不变）。

### 1. 单机一体化交付形态、端口拓扑与引导/备份契约

- **双静态二进制与双轨官方交付分档**：
  - 发布两个静态 Go 二进制：**`simulsys-panel`**（内嵌前端 TypeScript SPA 静态资产与前向 SQL 迁移）与 **`simulsys-node`**（内置极简题型 `Problem Plugin`、外置插件进程监督器与 `Host Sandbox Broker`）。
  - **一键开箱/常规教学档（`Docker Compose`）**：官方 `docker-compose.yml` 一键拉起 `postgres`（16+）+ `panel` + `judge-node` + `go-judge` 边车 4 个服务，全部以非 root 运行；仅 `go-judge` 边车按 [ADR-0004](../../../docs/adr/0004-tiered-sandbox-isolation-and-execution-primitives.md) 持有受控沙箱权限且强制独立 cgroup namespace，硬性禁止 `--cgroupns=host` 与挂载宿主机 `docker.sock`（杜绝 Docker-in-Docker），开箱完整覆盖客观题、简答题及常规 OI 编程/交互题（Tier 0/1）。
  - **生产高精度/重型工具链档（裸机 `systemd`）**：提供官方 `systemd` 单元模板（`simulsys-panel.service`、`simulsys-node.service`、`go-judge.service`）及 cgroup v2 slice 配置，作为 `isolated_single` 独占物理核精准计时与 Tier 2（Verilator/Chisel + Rootless Podman/`crun`）的推荐生产形态；Compose 部署如需重型仿真能力，通过裸机或独立 VM 挂载远端 `Judge Node` 接入同一 `Panel`。
- **单机本地通信、幂等首启引导与共享目录布局**：
  - **同协议本地传输**：单机 `Panel ↔ Judge Node` 走 UDS 或回环/Compose 私有网络 gRPC（支持显式 `local_insecure_transport` 仅限 UDS/回环/内网地址免自签证书；任何跨主机节点端口强制 TLS，可选 mTLS），但**始终强制 `Node Credential` 完整鉴权**，不设单机免鉴权后门。
  - **零手工首启引导**：
    - 首个 `Admin`：数据库无管理员时支持经环境变量/引导配置幂等创建（或运行 `simulsys-panel bootstrap-admin`），完成后自动锁定失效。
    - 本地 `Judge Node` 注册：支持通过共享单次引导令牌（如 `SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN` 或只读令牌文件）在首次启动时走标准注册流自动换取持久化 `Node Credential` 落盘，换取成功后立即作废该引导令牌。
  - **共享目录布局**（裸机默认 `/var/lib/simulsys/`，Compose 同名卷映射）：
    - `storage/blobs/`（`Panel` RW，本地 `Judge Node` `:ro`）；
    - `storage/datasets/`（`Panel` 同属主预装配硬链接只读视图 RW，本地 `Judge Node` `:ro`）；
    - `storage/staging/<node_id>/`（同卷暂存区，`Judge Node` 写入后交由 `Panel` 校验并原子移入 `blobs/`）；
    - `plugins/`（单机共享 `Plugin Package` 安装目录，解包一次后经 `Panel` 显式注册与 `Judge Node` 显式重载生效，保持双端显式确认边界）。
- **三面端口拆分、反代边界与双基址配置**：
  - `Panel` 物理拆分三个监听地址：
    1. **Web / API / 数据面 HTTP**：默认 **`:2077`**（承载 SPA、REST/SSE、`/plugin-assets/` 与 `/data/v1/`）；
    2. **节点控制面 gRPC**：默认 **`:2078`**（专供 `Judge Node` 双向流与注册，便于防火墙独立限内网/校园网段，避免与通用 HTTP 反代混杂踩坑）；
    3. **内部运维监控端口**：`Panel` 默认 **`127.0.0.1:2079`**，`Judge Node` 默认 **`127.0.0.1:2080`**（提供 `/healthz`、`/readyz`、`/metrics`，可配内网监听或 Bearer Token 保护）。
  - 官方 Compose 默认直出 `:2077` 以兼容既有 Nginx/Traefik/校园网关，同时提供可选 `--profile tls`（Caddy 自动 HTTPS）与 `TRUSTED_PROXIES` 配置；区分 `PUBLIC_BASE_URL` 与可选 `INTERNAL_DATA_BASE_URL`（如 `http://panel:2077`）避免内网节点发夹弯（Hairpin NAT）。
- **锁后自动迁移、优雅停机与最小灾备恢复边界**：
  - **迁移顺序**：`simulsys-panel` 启动先独占获取会话级 PG Advisory Lock，再自动执行内嵌前向 SQL 迁移（同时提供独立 `simulsys-panel migrate` 与 `--skip-auto-migrate`）。
  - **优雅停机（`SIGTERM`）**：`Panel` 停止派发新任务并优雅关闭连接释放 Advisory Lock，在途 `Judge Node` 不中断沙箱并于重启后 30s 对账宽限窗内凭 `lease_id` 续接；`Judge Node` 收到 `SIGTERM` 自动将 Credit 置 `0` 进入排空，等待在途 `Work Unit` 完成（默认 `drain_timeout = 60s`），超时由 `Host Sandbox Broker` 执行 `cgroup.kill` 清理后退出。
  - **最小备份边界**：仅需备份 **(1) PostgreSQL（`pg_dump`）**、**(2) `BlobStore` 原始对象（`storage/blobs/` 或 S3）** 与配置/密钥/`plugins/`；`storage/datasets/`、`storage/staging/` 及所有节点本地缓存均为**纯可重建派生目录**（恢复后支持惰性重装配或 `simulsys-panel rebuild-datasets` 一键重建）。

### 2. 节点健康、队列与熔断可观测性

- **标准探针与零外部强依赖设计**：首期不要求部署 OpenTelemetry Collector 或独立时序数据库，也不在 PostgreSQL 内自建时序监控表。
  - `/healthz`：存活探针（进程及核心事件循环未死锁）。
  - `/readyz`：就绪探针（`Panel` 检查 PG 连通、单活 Advisory Lock 持有与 `BlobStore` 可写；`Judge Node` 检查 `go-judge` 边车可达、磁盘未达硬红线且控制面流就绪）。
  - `/metrics`：标准 Prometheus OpenMetrics 文本格式，**严格禁止高基数业务 ID**（`submission_id`/`evaluation_id`/`problem_id`/`user_id`）进入标签。
- **5s 心跳随路遥测（零 DB 写放大）**：复用既有 5s 控制面心跳帧，由 `Judge Node` 随路附带 CPU/内存占用、缓存盘剩余空间与水位（`ok`/`soft_evict`/`hard_stop`）、`go-judge` 边车健康状态及各 `(plugin_id, version)` 熔断状态（`closed`/`open`/`half_open` + 最近错误码）。`Panel` 仅驻留内存驱动管理后台实时展示与 `/metrics` 导出，绝不落库 PostgreSQL。
- **核心 Prometheus 指标族**：
  - `Panel`：`queue_depth{execution_class}`、`queue_wait_seconds{execution_class}`（Histogram）、`evaluations_total{plugin_id, verdict}`、`evaluation_duration_seconds{plugin_id}`、`node_credits_available/used{node_id, execution_class}`、`node_online{node_id, state}`、`pending_unmatchable_evaluations`、`blob_gc_runs_total{outcome}`、`db_pool_*`。
  - `Judge Node`：`sandbox_executions_total{sandbox_profile, outcome}`、`sandbox_duration_seconds{sandbox_profile}`、`cache_bytes_used/free`、`cache_hits_total`/`cache_misses_total`、`plugin_restarts_total{plugin_id, plugin_version}`、`plugin_circuit_state{plugin_id, plugin_version}`。
- **`Panel` 管理后台内置实时运维页与 5 类故障红灯**：基于内存调度器快照 + PG 聚合开箱呈现节点在线/`Draining`/Credit/磁盘水位、各 `Execution Class` 队列深度与最老等待时长、插件熔断状态，并内置 5 类高危状态告警横幅：
  1. 存在无匹配在线节点的 `Pending` 评测滞留超过阈值（默认 `> 60s`）；
  2. 任一在线节点触及磁盘硬红线导致可用 Credit 归零；
  3. 任一节点外置 `Problem Plugin` 触发熔断（`Circuit Open`）；
  4. 任一节点 `go-judge` 边车失活或节点非预期失联；
  5. 中央 `BlobStore` GC 连续失败或本地存储剩余空间跌破阈值。

### 3. 结构化日志分层、脱敏限流与 `SystemError` 在线排障链路

- **运行态日志 vs 业务安全审计日志双轨分离**：
  - **运行态日志**：`Panel`、`Judge Node` 与插件监督器统一采用 Go `log/slog` 输出 JSON（开发模式可选 text）至 `stdout`/`stderr`，进程内不做自研文件轮转，交由 Docker logging driver（官方 Compose 显式配置 `json-file` `max-size`/`max-file`）或裸机 `systemd-journald` 管理留存与轮转；绝不写入 PostgreSQL。
  - **统一强制关联字段**：HTTP 层携带 `request_id`、`actor_id`；调度与评测链路携带 `submission_id`、`evaluation_id`、`work_unit_id`、`attempt_no`、`lease_id`、`node_id`、`plugin_id`、`plugin_version`、`execution_class`；人工评阅链路携带 `review_record_id`。
  - **业务安全审计日志**：继续严格落入 PostgreSQL 只追加 `audit_logs` 表（覆盖账号/角色变更、节点注册与吊销、插件安装/卸载、`Rejudge`、原始测试数据包导出及 `Review Record` 写入），支持按时间窗口导出归档。
- **插件日志监督采集、限流与统一脱敏**：
  - `Judge Node` 插件监督器接管外置插件进程的 `stdout`/`stderr`，附加 `plugin_id`/`plugin_version`（业务执行期经 `HostService` 日志桥接附带 `evaluation_id`/`work_unit_id`/`lease_id`）后汇入 `slog` JSON 流，并实施单行截断（`4KB`）与令牌桶限流（记录丢弃计数），防止异常插件刷屏打爆日志盘。
  - 写入 `slog` 与持久化诊断摘要前统一脱敏掩码 `Authorization`、`Cookie`、`Enrollment Token`、`Node Credential`、`task_token` 及签名查询串（`X-Amz-Signature`、`sig=`）。
- **`Work Unit` 有界诊断摘要与三级角色可见性隔离**：
  - 每次 `Work Unit` 失败（含重试前历史 `attempt` 与最终 `SystemError`/`PROBLEM_CONFIG_INVALID`）均在 PostgreSQL 持久化受限诊断摘要 `DiagnosticSummary`（上限 **`≤ 16KB`**），记录 `error_category`（`PLUGIN_CRASH`/`PLUGIN_TIMEOUT`/`SANDBOX_INTERNAL`/`NODE_DISCONNECTED`/`DATA_FETCH_FAILED`/`PROBLEM_CONFIG_INVALID` 等）、`node_id`、`plugin_id@version`、`attempt_no`、`lease_id`、`exit_code`/`signal` 与经脱敏截断的插件/沙箱 `stderr` 尾部（如最后 `4KB`）；超出上限时可选溢出为受管诊断附件 `ArtifactRef`（登记于 `blob_references` 并按 **14 天短 TTL** 由 GC 自动回收）；`DiagnosticSummary` 随终态 `work_units` 按可配 **90 天**周期统一清理。
  - **`Panel` 服务端强制三级可见性裁切**：
    1. **`Student`**：仅见标准化 `Verdict=SystemError`、安全提示文案与 `evaluation_id`，绝不暴露 `node_id`、宿主机路径、调用栈或插件 `stderr`；
    2. **`Problem Maintainer` / `Assessment Manager`**：对 `PROBLEM_CONFIG_INVALID` 可见完整题目级配置/数据包错误说明以便修题；对基础设施 `SystemError` 仅见脱敏故障类别与 `evaluation_id`；
    3. **`Admin`**：在 `Panel` 评测排障页直接查看完整 `Work Unit` 尝试时间线、`node_id`/`lease_id`/`attempt_no`、脱敏后的 `stderr` 尾部与可选诊断 `ArtifactRef`，并可按 `evaluation_id` 快速关联节点原生日志。
