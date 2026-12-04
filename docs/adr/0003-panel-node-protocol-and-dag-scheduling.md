# Panel 与 Judge Node 双向流按需拉取、双通道 DAG 编排与三级资源隔离池

Status: accepted

`Panel` 与 `Judge Node` 统一采用由节点主动发起的 **gRPC 双向流（HTTP/2 + TLS/mTLS）** 并运行 **Credit / Pull-over-Stream** 背压模型，单机一体化部署严格复用同一 Protobuf 契约；评测调度以 `Work Unit` 为原子单元，同时提供轻量题型 `single_shot` 单次往返通道与多阶段题型 `staged_dag` 控制面编排通道（软亲和优先、可无缝跨节点并行）；每个 `Judge Node` 按 `Execution Class` 显式划分 `lightweight`、`isolated_single` 与 `heavy_parallel` 三级资源池以隔离迥异负载。

## Considered Options

- **WebSocket 或纯 HTTP 长轮询作为节点通信传输层**：虽对老旧 HTTP/1.1 反向代理更宽容，但会破坏全 Go 后端与插件层的统一 Protobuf/gRPC 工具链，或使 `Cancel` 早停信号与长耗时仿真进度流退化为高延迟轮询。
- **单机部署绕过协议直接进程内函数调用**：虽可省去本地回环/UDS 序列化开销，但会分裂出“单机直调”与“分布式远程”两套调度与状态机代码路径，导致 Lease、取消与异常行为在两套部署形态间出现隐性漂移。
- **永远以整条 `Evaluation` 派发给单个 `Judge Node` 内部多线程执行**：实现最简单且无跨节点中间产物传输，但无法让耗时长的多组 Verilog 仿真或大量 OI 测试点跨多台节点并行加速，也无法将 Chisel（大内存 JVM 节点）与 Verilator 仿真（多核 C++ 节点）路由到不同异构节点。
- **单一标量并发槽（`max_concurrency = N`）不做资源池分级**：无法防止重型编译/多核仿真饿死轻量客观题，也无法为 OI 精准计时提供物理核独占隔离。
- **gRPC 双向流 Pull-over-Stream + 双通道 `Work Unit` 编排 + 三级 `Execution Class` 隔离池（采用）**：兼顾轻量题型零多余 RTT 与重型题型跨节点并行加速，通过节点主动申报 Credit 防止推爆过载，并以三级资源池守住秒级客观题反馈、精确计时与防 OOM 底线。

## Consequences

- `Panel` 控制面需持久化 `Evaluation` 与 `Work Unit` 状态（含单调 `attempt_no` 与 `lease_id` Fencing Token），首期以单活动调度实例运行，并通过节点重连握手携带在途 `lease_id` 列表实现网络闪断与 `Panel` 重启后的统一自愈对账。
- 下游 `Problem Plugin` 契约必须支持 `single_shot` 与 `staged_dag`（`plan` → 可调粒度的 `execute_step`/`case_batch` → `aggregate`）两类声明模式，并由插件在 `Plan` 中声明 `Execution Class`、所需 `Node Capability` 与 `fail_fast_group`。
- 控制面 gRPC 双向流严格限于轻量 `ProgressEvent` 与受字节上限约束的滚动 `LogChunk`；所有大体积构建产物、完整仿真日志与波形必须经独立内容寻址存储传输，在协议中仅传递不可变 `ArtifactRef`。
