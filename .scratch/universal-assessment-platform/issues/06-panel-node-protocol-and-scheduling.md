# Panel 与 Judge Node 结构化通信协议及调度架构设计

Type: grilling
Status: resolved
Blocked by: 03, 04, 05

## Question

结合 [主流测评平台协议与分布式架构调研](./03-research-existing-judge-and-assessment-architectures.md)、[核心领域模型与评测生命周期设计](./04-core-domain-model-and-evaluation-lifecycle.md) 与 [核心技术栈与 Problem Plugin 运行形态决策](./05-tech-stack-and-plugin-execution-model.md)，设计 `Panel` 与 `Judge Node` 之间的结构化协议与分布式调度机制：

1. **传输与连接模型**：采用 Pull（任务拉取/队列）、Push（长连接 WebSocket / gRPC 双向流）还是混合模式？单机同机部署与多机远程节点是否严格共用同一协议？
2. **异构节点能力声明与路由**：`Judge Node` 如何上报自身安装的 `Problem Plugin` 版本、工具链标签（如 `gcc-13`、`verilator-5`、`chisel-sbt`）及资源容量（CPU 核数、内存、并发槽位）？调度器如何将任务路由到匹配节点，并区分“轻量共享槽”与“重型/独占核任务（如精确计时 OI 题或大型 Chisel 仿真）”？
3. **多线程与多节点并发粒度**：单次提交是整单派给一个 `Judge Node` 由其内部多线程并发跑测试点，还是允许 `Panel` 按 Stage/Subtask/测试点拆分成多个结构化子任务分发到不同 `Judge Node` 并行执行（例如耗时很长的 Verilog 多个 testbench 或大量 OI 测试点跨机器并行）？两者如何统一抽象？
4. **可靠性与实时反馈**：任务租约（Lease）与心跳机制、节点断连/宕机时的重调度、管理员取消或早停（Fail-fast）信号传递、进度事件流（streaming）以及消息幂等性设计。

## Answer

新增领域术语（`Work Unit`、`Execution Class`）已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本架构决策已记录于 [ADR-0003](../../../docs/adr/0003-panel-node-protocol-and-dag-scheduling.md)。

### 1. 传输协议与单机/分布式同构边界

- **节点主动建连的 gRPC 双向流 + Credit/Pull-over-Stream**：
  - 由 `Judge Node` 主动向 `Panel` 发起长连接 gRPC 双向流（Protobuf over HTTP/2 + TLS/mTLS），天然穿透内网/NAT 并与 `Judge Node ↔ Problem Plugin` 保持同一套 Protobuf 契约生态。
  - 调度流控采用 **Credit / Pull-over-Stream**：`Judge Node` 依据本机各资源池剩余容量主动申报并发额度（Credit），`Panel` 仅在可用额度内低延迟下发任务与即时取消指令，同时在同一条流上接收心跳、能力变更与进度事件，兼具 Pull 的背压保护与 Push 的毫秒级响应。
- **单机与分布式严格同契约**：单机一体化部署时，`Panel` 与本地 `Judge Node` 严格复用同一套 gRPC Protobuf 服务契约与状态机（仅传输端点可选本地 UDS 或 `127.0.0.1`），不另设进程内旁路调度逻辑，杜绝双代码路径漂移。

### 2. `Work Unit` 调度原子与双通道 DAG 编排

- **统一调度原子 `Work Unit`**：`Panel` 与 `Judge Node` 之间以 `Work Unit` 作为派发、租约（Lease）、取消与瞬态故障重试的最小单元，可承载四种负载：`single_shot`、`plan`、`execute_step`（单个 `Stage` 如 `build` 或插件打包的 `1~N` 个 `Case Run` 批次 `case_batch`）、`aggregate`。
- **双通道编排模式（统一单机多核与多机分布式并发）**：
  - **`single_shot` 快速通道**：客观题、主观简答预检、数据包校验等轻量/单步题型在 `Plugin Manifest` 声明为 `single_shot`，`Panel` 仅派发 1 个 `Work Unit` 一步返回完整 `Grade Report`（或进入 `AwaitingReview`），零多余 RTT。
  - **`staged_dag` 控制面编排通道**：OI 编程/交互题、Verilog/Chisel 等多阶段题型先在 `lightweight` 池执行轻量 `plan`（支持依赖提交内容的动态规划，协议预留可选 `plan_cache_key` 扩展位）产出纯声明式 `Stage` DAG；随后由 `Panel` 按依赖与亲和性自动调度就绪 `Work Unit` 并在全部上游完成后派发 `aggregate` 汇总评分。插件自主决定 `case_batch` 打包粒度（轻量测试点可打包降 RPC 开销，重型仿真可单点独立拆分以跨节点并行），且完全不接触线程或节点管理。

### 3. 节点注册、`Node Capability`、三级 `Execution Class` 与路由优先级

- **动态注册与结构化 `Node Capability`**：节点凭节点凭证动态注册接入（不静态写死节点清单），在握手及状态变更时上报已激活且健康的 `(plugin_id, plugin_version, plugin_api_version)`、可用沙箱引擎（如 `go-judge`、`oci-crun`）、结构化工具链标签（如 `gcc=13`、`verilator=5.024`、`chisel-sbt`）及硬件画像（架构、核数、内存、磁盘）；不上报本地题库列表。
- **三级 `Execution Class` 资源隔离池**：每个 `Judge Node` 独立划分并申报三类容量配额，任务按需声明所属等级及 `(cpu_cores, memory_mb)` 预算：
  1. **`lightweight`（共享轻量池）**：独立并发槽位，专供客观题、主观预检、`plan`/`aggregate` 与数据包校验，物理上不被重型任务队列阻塞；
  2. **`isolated_single`（独占核精准计时池）**：专供 OI 编程/交互题执行，由节点侧通过 `cpuset` 绑定独占物理 CPU 核并施以显式内存配额，消除计时抖动；
  3. **`heavy_parallel`（重型多核池）**：专供编译与 Verilog/Chisel 多核仿真，按多维资源 `(cpu_cores, memory_mb)` 扣减配额；支持节点管理员按场景配置与 `isolated_single` 共享或硬切分物理核集合。
- **硬过滤 + 软亲和无缝溢出 + `Draining` 优雅摘流**：
  - 路由先按在线、非摘流、对应 `Execution Class` 有可用 Credit、满足 `(plugin_id, ^major.minor)` 及全部 `Node Capability` / 资源预算做硬过滤；
  - 候选中按软亲和优先级择优：① 上游中间产物所在节点（`artifact_locality`） > ② 同 `Problem Revision` 数据包缓存亲和（`dataset_locality`） > ③ 资源池空闲率与负载均衡；亲和节点无空闲 Credit 时立即无缝溢出至其他候选节点跨机并行，永不空等；
  - 维护升级时节点切入 `Draining` 态将对外可用 Credit 置 `0`，停接新单直至在途 `Work Unit` 自然完成。
- **四级业务优先级 + 同级用户公平调度 + 老化防饿死**：
  - 优先级由高到低：`interactive_realtime` > `normal_submission` > `single_rejudge` > `batch_rejudge`；
  - 同优先级内按用户公平轮转（Per-User Fair Queuing）防止单人连续提交重型任务霸占集群；低优先级任务（如批量 `Rejudge`）随等待时长老化提权或预留保底吞吐，杜绝永久饿死。

### 4. 可靠性、双层取消/早停与实时进度流边界

- **单活动 `Panel` + 持久化自愈**：首期 `Panel` 为单活动调度实例，将 `Evaluation` 与 `Work Unit`（含 `lease_id`、`attempt_no`、`lease_expires_at`）持久化至数据库，不引入复杂多主分布式锁。
- **Fencing Token、批量心跳与握手对账**：
  - 每次派发生成单调递增 `attempt_no` 与唯一 `lease_id`；所有进度与终态回报按 `(lease_id, seq_no)` 幂等去重，过期 `lease_id` 一律返回 `STALE_LEASE` 拒收并下推取消，彻底杜绝脑裂脏写；
  - 双向流每 `5s` 心跳并批量续约该节点名下全部在途 `Work Unit`（Lease TTL 默认 `30s`）；流中断时进入断连宽限期，节点退避重连并在握手消息中上报本地仍在执行的 `lease_id` 列表进行对账——未过期且未取消的无缝续跑，已过期或改派的立即取消（`Panel` 重启恢复完全复用同一对账路径）；
  - 基础设施瞬态故障触发的单 `Work Unit` 内部自动重调度默认上限为 2 次（共 3 次尝试，内聚于同一 `Evaluation` 内），耗尽则该 `Evaluation` 终态为 `Failed (SystemError)`。
- **双层取消（Cancel）与早停（Fail-Fast）**：
  - `Panel` 作为全局仲裁者：命中 `fail_fast_group` 早停条件、阶段门控失败或收到整单取消/`Rejudge` 抢占时，立即将未派发受影响 `Work Unit` 标记为 `Skipped` / `Canceled`，并向各节点在途 `lease_id` 下推 `CancelWorkUnit` 触发插件 Context 取消与 Host Sandbox Broker `cgroup.kill` 原子清理；
  - `case_batch` 内节点可就地短路跳过批次剩余 `Case Run` 并回报 `Skipped`；跨节点取消为尽力快速止损（Best-Effort），抢先回报的结果仍交由 `Aggregate` 按确定性顺序汇总，保证最终分值与 `Verdict` 一致。
- **实时进度流与大体积产物解耦**：
  - 控制面双向流仅承载轻量 `ProgressEvent`（高频微任务节点侧短窗合并如 `200ms`，`Panel` 仅内存态广播给前端 SSE/WebSocket 不逐条写库，仅在 `Work Unit` 终态结构化落库）与受速率及总字节上限约束的滚动 `LogChunk`（如单 `Work Unit` 上限 `64KB`）；
  - 严禁通过控制面 gRPC 流传输大体积日志、测试点 diff 或 VCD 波形，完整产物统一写入内容寻址存储，协议中仅回传不可变 `ArtifactRef`。
