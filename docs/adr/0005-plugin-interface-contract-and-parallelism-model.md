# 无状态三段式插件契约、单一并发源与统一 HostService 回调面

Status: accepted

`Problem Plugin` 对外暴露无状态且幂等的极简 gRPC 契约（`GetManifest`、`ValidateProblem`、`EvaluateSingleShot` 与 `Plan` / `ExecuteUnit` / `Aggregate`），所有跨用例并行（无论单机多核还是跨节点集群）严格服从**单一并发源原则**——仅通过 `Execution Plan` 拆分为多个 `Stage Unit` 交由 `Panel` 与 `Judge Node` 按 `Execution Class` 并发调度，禁止插件在单次 `ExecuteUnit` 内部私自并发起多沙箱；同时通过 `Judge Node` 暴露的统一 `HostService` 回调面托管沙箱执行、进度/日志上报与跨阶段命名产物物化。

## Considered Options

- **允许插件在单次 `ExecuteUnit` 内自建线程池并发调用 `Host Sandbox Broker`**：看似可让插件自行控制单机多核测试点并发，但会绕过 `Judge Node` 的 `Execution Class` 资源池计量（尤其会破坏 `isolated_single` 的独占物理核隔离与内存上限），并导致单机多线程与多节点分布式出现两套不同并行写法。
- **由 `Panel` 根据平铺用例列表启发式自动打包 `case_batch`，或支持运行期动态 `re-plan`**：自动打包无法获知不同题型的 `FileHandle` 复用收益与单测点耗时量级；运行期动态 `re-plan` 会显著抬升控制面 DAG 状态机、取消与进度分母计算复杂度，而绝大多数题型在单次 `Plan`（可读 `problem_config`、数据包与 `Answer Payload`）中已足以静态展开。
- **将 `ExecuteUnit` 设为 Server-Streaming RPC，或让插件直接访问对象存储传递中间产物**：Server-Streaming 提高了跨语言插件实现与本地单元测试复杂度；让插件直连 CAS/对象存储会迫使插件感知部署拓扑与存储凭证，破坏插件沙箱/零网络访问边界。
- **无状态 Unary 契约 + 单一并发源 + 隐式终结 `Aggregate` + 统一 `HostService` 托管物化（采用）**：插件代码零修改即可在单机多核与异构多节点间透明扩展；核心协议保持极简正交，SPJ/Interactor/分批器与离线 `FakeHostService` 统一下沉至官方 Go/Python SDK，大幅降低插件作者门槛并避免配置错误误触发节点熔断。

## Consequences

- `Plan`、`ExecuteUnit`、`Aggregate` 可能被调度至不同 `Judge Node` 或在故障重试时重放，插件实现必须保持严格无状态与幂等，跨阶段数据仅允许经声明式命名产物插槽（`named_outputs` / `resolved_inputs`）或受限轻量结构化元数据传递。
- `Panel` 调度层对 `staged_dag` 统一将 `Aggregate` 视为隐式终结阶段（除整单取消或不可恢复系统故障外始终派发），并仅凭插件返回的 `unit_outcome`（`PASSED | FAILED`）驱动 `Stage.gate_policy` 与 `fail_fast_group` 早停，保持控制面完全题型无关。
- 插件必须按四层语义区分结果与错误（用户作答失败走正常业务 `Case Run` / `Verdict`、题库配置缺陷返回不可重试的 `PROBLEM_CONFIG_INVALID`、基础设施瞬态错走 `Work Unit` 重试预算、取消遵循 gRPC `Context` 与宿主 `cgroup.kill` 兜底），防止单道坏题拖垮健康节点进入熔断隔离。
