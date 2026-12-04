# 双轨单机交付、三面端口隔离与零写放大轻量可观测性

Status: accepted

平台采用双静态 Go 二进制（`simulsys-panel` 与 `simulsys-node`）并划分双轨官方部署形态：**`Docker Compose`** 作为默认一键开箱与常规教学档（拉起 `postgres` + `panel` + `judge-node` + 独立 cgroupns `go-judge` 边车，覆盖 Tier 0/1 且严禁 Docker-in-Docker 或挂载宿主机 `docker.sock`），**裸机 `systemd`** 作为高精度 `isolated_single` 独占核与 Tier 2 重型容器（Rootless Podman/`crun`）推荐生产档；`Panel` 拆分 Web/API/数据面（默认 `:2077`）、节点控制面 gRPC（默认 `:2078`）与本机运维端口（默认 `127.0.0.1:2079`，`Judge Node` 为 `127.0.0.1:2080`）；单机共享目录与幂等一次性首启引导在不绕过 `Node Credential` 鉴权的前提下消除部署摩擦；可观测性坚持低基数 Prometheus `/metrics` + `/healthz`/`/readyz` + 内存态心跳随路遥测与 `Panel` 内置实时运维视图，配合 `slog` JSON 标准输出、`audit_logs` 分离及 `Work Unit` 有界 `DiagnosticSummary` 三级脱敏裁切，兼顾自托管零外部监控栈开销与防数据库写放大底线。

## Considered Options

- **纯 `Docker Compose` 单轨并向容器内挂载宿主机 `docker.sock` 或特权 Docker-in-Docker 承载 Tier 2**：表面上可把重型 HDL 容器一并塞进单份 Compose，但暴露 `docker.sock` 等价于向容器授予宿主机 root 等效权限，且嵌套 cgroup v2 与 OverlayFS 运维极脆弱，直接违背 [ADR-0004](./0004-tiered-sandbox-isolation-and-execution-primitives.md) 的最小权限边界。
- **单机 `Panel ↔ Judge Node` 跳过 `Node Credential` 鉴权或合并为单进程直调**：虽可减少首次引导步骤，但会破坏控制面/执行面协议一致性并埋下本地提权与两套代码路径漂移风险。
- **在 PostgreSQL 内自建时序监控表或每 5s 心跳 upsert 节点状态，或强制部署 OpenTelemetry/Prometheus 全家桶**：高频写入节点指标会直接破坏 [ADR-0009](./0009-postgresql-only-zero-redis-and-write-amplification-guards.md) 的写放大防护；反之若仅提供 `/metrics` 而不内置管理视图，则强迫所有课程单机部署额外运维监控栈。
- **把 `storage/datasets/` 硬链接视图纳入备份范围，且不做插件 stderr 限流与脱敏**：备份预装配硬链接视图会导致恢复时硬链接断裂或备份体积倍增；不加限流的异常插件输出则会迅速撑爆宿主机 `journald`/Docker 日志盘，未脱敏的诊断信息也会泄露宿主机路径或凭证。
- **双轨交付（Compose Tier 0/1 + 裸机 `systemd` 高精度/Tier 2）+ 三面端口拆分 + 幂等首启引导 + 内存态随路遥测与有界三级脱敏诊断（采用）**：同时满足课程单机“一条命令跑起来”和校内集群“高安全、可观测、易备份、防写放大”的工程要求。

## Consequences

- `Panel` 监听面默认拆分 `:2077`（Web/API/数据面 HTTP）、`:2078`（`Judge Node` 双向流 gRPC，建议防火墙仅放行内网/节点网段）与 `127.0.0.1:2079`（`/healthz`、`/readyz`、`/metrics`，`Judge Node` 对应 `127.0.0.1:2080`）；官方 Compose 默认直出 HTTP 端口以兼容现有反代，提供可选 `--profile tls`（Caddy）与 `PUBLIC_BASE_URL` / `INTERNAL_DATA_BASE_URL` / `TRUSTED_PROXIES` 避免内网回环 Hairpin NAT。
- `simulsys-panel` 启动时在独占获取会话级 PG Advisory Lock 后自动执行内嵌前向迁移（支持 `simulsys-panel migrate` 与 `--skip-auto-migrate`）；优雅停机时 `Panel` 依赖既有 30s 启动对账宽限窗无损续接在途任务，`Judge Node` 在 `SIGTERM` 下自动将 Credit 置 `0` 并按 `drain_timeout`（默认 `60s`）排空后由 `Host Sandbox Broker` 执行 `cgroup.kill`。
- 灾备真源严格收敛为 **PostgreSQL（`pg_dump`）+ `BlobStore` 原始对象（`storage/blobs/` 或 S3）+ 配置/密钥/`plugins/`**；`storage/datasets/`、`storage/staging/` 与节点本地缓存均为可重建派生目录（支持惰性重装配与 `simulsys-panel rebuild-datasets`）。
- 节点 5s 心跳随路携带的 CPU/内存/磁盘水位、`go-judge` 边车健康与插件熔断状态仅驻留 `Panel` 内存供内置运维页（含 5 类高危红灯）与低基数 Prometheus 指标导出，绝不落库 PG；运行日志统一走 Go `log/slog` JSON 到 `stdout`/`stderr`（轮转委托 Docker `json-file` 上限 / `journald`），外置插件 `stdout`/`stderr` 由监督器截断限流与凭证脱敏后桥接；`Work Unit` 失败落盘 `≤ 16KB` 的 `DiagnosticSummary`（随终态 `work_units` 90 天清理，溢出附件 `ArtifactRef` 14 天 TTL），由 `Panel` 服务端按 `Student` / `Problem Maintainer & Assessment Manager` / `Admin` 三级严格裁切。
