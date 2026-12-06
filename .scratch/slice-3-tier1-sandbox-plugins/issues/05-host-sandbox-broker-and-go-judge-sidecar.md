# 05: Host Sandbox Broker（go-judge gRPC 边车、RunProcess / RunProcessGroup / FileHandle 与安全护栏）

**What to build:** 在非特权 `Judge Node` 内交付完整的 `Host Sandbox Broker`（统一 `HostService` 本地 gRPC 回调面）及其对接独立 `criyle/go-judge` 边车的 gRPC 客户端：为外置 `Problem Plugin` 提供受路径白名单、单一并发源、`FileHandle` 自动回收、可选物理核 `cpuset` 绑定、交互题 `RunProcessGroup` 宽限清理与边车健康联动保护的 Tier 1 沙箱执行原语，同时接通 `ReportProgress` 进度聚合与 `ExportArtifact`，并配套进程内假 `go-judge` gRPC 服务端完成全平台自动化验收。

**Blocked by:** 01: staged_dag 与 HostService Protobuf 契约重构及最小 staged_dag 探针闭环; 03: 跨阶段 intermediate 产物（blob / dir_archive）双模式传输、配额与 24h GC 闭环

**Status:** resolved

- [x] **统一 `HostService` 本地 gRPC 回调面与 `task_token` 绑定**：`Judge Node` 在本地 UDS（Linux 权限 `0600`，Windows 开发兼容 UDS/回环）暴露完整 `HostService` 服务端，覆盖 `RunProcess`、`RunProcessGroup`、`StageFile`、`ReportProgress`（接入节点 `200ms` 合并 + 单单元 `64KB` 硬上限进度聚合器）与 `ExportArtifact`（复用工单 03 的双模式产物导出组件）；所有调用强制校验活跃 `task_token`，非法或已过期/已取消租约的 `task_token` 一律拒绝。
- [x] **任务目录路径白名单与符号链接硬防线**：对 `copy_in`、`copy_out`、`stdin_path`、`stdout_path`、`stderr_path`、`StageFile` 与 `ExportArtifact` 的所有宿主机路径执行严格规范化边界校验——只读源仅允许位于当前任务的 `{dataset_dir, resolved_inputs_dir, task_work_dir}` 内，写目标仅允许位于当前 `task_work_dir` 内；路径穿越（`..`）、越权绝对路径或任何符号链接逃逸一律拒绝返回错误。
- [x] **单一并发源硬强制（`ADR-0005`）**：Broker 为每个活跃 `task_token` 施加沙箱执行互斥护栏——同一 `task_token` 同时仅允许 1 个在途 `RunProcess` 或 `RunProcessGroup` 调用，若插件尝试并发发起第二个沙箱执行立即拒绝返回 `FAILED_PRECONDITION`，同时允许同一任务并发调用 `ReportProgress`。
- [x] **`RunProcess`、`StageFile` 与 `FileHandle` 托管回收**：通过可替换接口封装 `criyle/go-judge` gRPC 客户端（支持 `unix://` UDS 生产默认与 `tcp://` 兼容）；`RunProcess` 精确映射 `cpu_limit_ms`、`clock_limit_ms`、cgroup v2 物理内存 `memory_limit_mb`（默认禁用紧绷 `RLIMIT_AS`，仅显式传 `strict_address_space_limit = true` 时启用）、`pids_limit`、`max_output_bytes`（超限标 `ole = true`）、`copy_in`、`copy_out`（受 `copy_out_max_bytes` 约束）与 `copy_out_cached`，并返回规范化状态枚举与完整原始计量事实；`StageFile` 与 `copy_out_cached` 托管至 `go-judge` 文件存储返回任务私有 `file_handle`，在 `Work Unit` 结束或取消时自动逐一 `DeleteFile` 彻底回收（严禁跨任务复用或泄露）。
- [x] **`RunProcessGroup` 交互编排与可选物理核 `cpuset` 绑定**：`RunProcessGroup` 强制校验进程数 `≥ 2`、管道拓扑无自环/越界且 `clock_limit_ms > 0`（受节点硬上限封顶），支持默认 `2000ms`（上限钳制 `5000ms`）宽限期，透传 `pipeMapping` 与严格单调 `exit_order` 并在任务 `Context` 取消时立即触发边车中止与进程树清空；支持节点可选配置 `SIMULSYS_ISOLATED_CPUS`（非空时每个 `isolated_single` 槽位独占分配 1 个物理核透传 `cpuSetLimit`，留空则省略以兼容本地与默认容器）及可选 `SIMULSYS_PIPE_PROXY_CPU`。
- [x] **`go-judge` 边车健康联动与全平台假边车验收**：节点周期探活 `go-judge` 边车并在 5 秒心跳上报 `sidecar_healthy`；边车失活时自动摘除 `sandbox:precision_sandbox` 能力（启用 Tier 1 时 `/readyz` 同步标未就绪），恢复后自动重新上报；配套实现讲真实 `go-judge` gRPC 协议的进程内假边车测试服务端，在全平台（Windows + Linux）验证全部安全边界、单并发源拦截、`FileHandle` 清理、独占核分配、交互 `exit_order` 透传、边车宕机恢复及 `ReportProgress` 端到端推送。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`b2c4159`，原始实现 `dfb9a67`/`7561a86`；审查加固 `9059c96`）。完成 `internal/node/broker`（`HostService` 本地 gRPC、路径白名单与符号链接守卫、单并发源互斥、`criyle/go-judge/pb` 客户端、`FileHandle` 回收、`RunProcessGroup`、可选 `cpuset` 与边车健康联动）及可复用假边车 `internal/testkit/fakegojudge`。
- 审查加固（`9059c96`）：Broker 显式拒绝非 Tier 1 `sandbox_profile` 与非空 `toolchain_image`（`InvalidArgument`），并在代码与文档中明确 `grace_period_ms`/`SIMULSYS_PIPE_PROXY_CPU` 透传给真实 `go-judge` 的尽力而为边界及新增节点参数说明。
