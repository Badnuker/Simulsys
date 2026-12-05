# 04: Protobuf v1 契约、Judge Node 注册接入、双向控制流与节点运维

**What to build:** 冻结控制面与插件层 `v1` Protobuf 契约，并交付可独立运行的非特权 `simulsys-node` 二进制及其与 `simulsys-panel` 的真实 gRPC 双向控制流闭环：管理员可签发 `15 分钟` 单次有效 `Enrollment Token`（含首启引导令牌）供 `Judge Node` 凭 `Enroll` 换取持久化 `Node Credential`，`Judge Node` 主动建立 `NodeControlService.Connect` 长连接并按 5 秒周期纯内存上报三类 `Execution Class` 容量池与健康遥测；管理员可实时查看在线节点容量、切换 `Draining` 或吊销节点凭证触发即时断流，且所有节点管控动作留痕 `Audit Log`。

**Blocked by:** 02: 用户管理、PAT、三主体凭证隔离与不可变 Audit Log

**Status:** resolved

- [x] **`v1` Protobuf 契约一次性冻结**：完整定义并生成 `NodeControlService`（`Enroll`、`Connect`，含 `NodeHello`、`PanelWelcome`、`CreditAndHeartbeat`、`DispatchWorkUnit`、`CancelWorkUnit`、`WorkUnitProgress` 含 `200ms` 短窗合并与单 `Work Unit` `LogChunk ≤ 64KB` 上限约束、`WorkUnitCompleted`、`WorkUnitAck`、`DispatchValidateProblem`、`ValidateProblemResponse` 以及 `PrefetchDataset` 线格式预留）、`ProblemPluginService`（6 个无状态 Unary RPC + `grpc.health.v1.Health`）与 `HostService`（`RunProcess`、`RunProcessGroup`、`StageFile`、`ReportProgress`、`ExportArtifact`）。
- [x] **短时 `Enrollment Token` 与 `Enroll` 鉴权**：`Admin` 可签发 `15 分钟` 单次有效 `Enrollment Token`（亦支持首启一次性单机引导令牌）；`Judge Node` 调用 `Enroll` 换取持久化 `Node Credential`（数据库仅存哈希），令牌消费后立即作废且超过 `15 分钟`（可控 `Clock` 验证）拒绝兑换。
- [x] **传输安全与凭证隔离**：跨主机 `Enroll` 与 `Connect` 强制 TLS（支持可选 mTLS）；仅当同主机部署经 UDS、`127.0.0.1` 或不暴露至宿主机公网/局域网接口的私有网络且显式配置 `local_insecure_transport` 时允许豁免 TLS（监听公网/局域网地址开启时启动拒绝），且始终强制 `Enrollment Token` / `Node Credential` 完整鉴权；`Node Credential` 调用人类 HTTP API 返回 401/403，人类 Cookie/PAT 调用 `NodeControlService` 被拒。
- [x] **双向流握手与 5s 内存态心跳遥测**：`Judge Node` 维护 `lightweight`、`isolated_single`、`heavy_parallel` 三类 `Execution Class` 资源池，建连后经 `NodeHello` / `PanelWelcome` 完成能力与总容量注册，每 `5s` 经 `CreditAndHeartbeat` 上报可用 Credit 与遥测；遥测仅驻留 `Panel` 内存，稳态心跳零 PostgreSQL 写盘。
- [x] **`Judge Node` 运维探针与优雅排空**：`simulsys-node` 以非特权运行并在 `127.0.0.1:2080` 暴露 `/healthz` 与 `/readyz`（实测控制流连接、本地目录可访问性与磁盘余量）；收到 `SIGTERM` 时主动将可用 Credit 置 `0` 并在 `drain_timeout` 内排空在途 `Work Unit` 后退出。
- [x] **`Admin` 节点运维与审计留痕**：`Admin` 可查询在线节点列表及实时三池容量/红线状态、将节点置为 `Draining`（停止接新单）、以及吊销 `Node Credential` 并使该节点既有 gRPC 双向流即时断开且无法重连；节点注册、`Draining` 切换与凭证吊销均强制写入 `Audit Log`。

## Comments

- 已合入 `feat/slice-1-2-core-loop`（`98993fc`）。Protobuf v1 契约、节点 CLI、真实 gRPC 控制流及 TLS/mTLS 定向测试通过。
