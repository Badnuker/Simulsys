# Problem Plugin 接口契约与多线程/多节点并行抽象

Type: grilling
Status: resolved
Blocked by: 04, 06, 07

## Question

结合 [核心领域模型与评测生命周期设计](./04-core-domain-model-and-evaluation-lifecycle.md)、[Panel 与 Judge Node 结构化通信协议及调度架构设计](./06-panel-node-protocol-and-scheduling.md) 与 [Linux 沙箱隔离分层与执行原语设计](./07-sandbox-isolation-and-toolchain-runtime.md)，设计面向插件开发者的完整接口契约，核心目标是**让插件开发者用清晰的结构化声明就能自然获得多线程与多节点并行能力**：

1. **插件元数据与静态契约**：插件如何声明题型 ID、语义版本、题目配置 Schema、作答内容 Schema、所需 `Judge Node` 能力标签、以及可选前端自定义渲染扩展点？
2. **并行编排抽象（核心痛点）**：插件如何描述一次评测的执行图（例如：声明式 Stage DAG / `plan() → executeUnit() → reduce()` 钩子）？比如“编译一次 → 多个测试点并发运行（节点内多线程或跨节点并行）→ 汇总打分”，或“Chisel 生成 Verilog → Verilator 编译 → 多组 testbench 并发仿真 → 汇总”？
3. **平台兜底 vs 插件控制权边界**：哪些能力完全由平台底座接管（线程池/多节点分发、排队、超时取消、沙箱执行、重试、进度上报），哪些控制点开放给插件（如 Subtask 依赖与早停条件、资源配额声明、自定义 Checker/Interactor 组装、决定结果是直接出分还是挂起待人工评阅）？
4. **中间产物与上下文传递**：同一提交内前后阶段之间（例如阶段 1 编译出的二进制或生成的 Verilog，供阶段 2 多个并行测试任务消费）如何在单机多线程和跨节点场景下统一传递产物引用？

## Answer

新增领域术语（`Execution Plan`、`Stage Unit`）已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)（统一消除先前草拟中 `Step` 与 `Stage` 的词汇冲突，并将 [06 号票](./06-panel-node-protocol-and-scheduling.md) 中的 `execute_step` 负载名统一收敛为 `execute_unit`），高转换成本架构取舍已记录于 [ADR-0005](../../../docs/adr/0005-plugin-interface-contract-and-parallelism-model.md)。前端自定义插件 UI 加载与隔离细节已从地图 Fog 毕业为独立票据 [前端自定义插件 UI 加载与安全隔离方案](./13-frontend-plugin-ui-loading-and-isolation.md)。

### 1. `Plugin Manifest` 静态契约与发布期 `ValidateProblem`

- **不可变声明式 `Plugin Manifest`**：
  - **身份与兼容**：`plugin_id`、`version`（SemVer）、`plugin_api_version`、`execution_mode`（`single_shot` | `staged_dag`）；
  - **三份标准 JSON Schema（Draft 2020-12）**：`problem_config_schema`（题目配置表单与校验）、`answer_payload_schema`（作答输入与校验）、`report_extension_schema`（`Grade Report` 题型扩展指标结构校验与渲染）；
  - **基础路由约束**：`base_capabilities[]`（声明该插件最基本工作负载所需的最低 `Node Capability`，如 `plan`/`single_shot` 仅要求节点激活对应插件而不强绑重型工具链）；
  - **可选前端自定义扩展槽位**：`ui_slots`（可选声明 `problem_editor`、`answer_input`、`report_viewer` 三个标准槽位，指向 `Plugin Package` 内的静态前端入口；缺省时完全由平台通用 Schema 引擎渲染）。
- **发布期动态校验 `ValidateProblem`**：
  - 在 `Panel` 严格保持“零插件后端代码执行”的前提下，提供可选的 `ValidateProblem` RPC（默认路由至 `lightweight` 池运行，未实现则默认通过）；
  - `Problem Revision` 发布时由 `Panel` 下发校验 `problem_config` 与只读测试数据包目录（`dataset_dir`），提前拦截缺失测试点/Subtask 引用冲突等配置错误，并可返回只读推导摘要（如预估测试点数、所需重型 `Node Capability` 提示）供发布页展示告警。

### 2. `Problem Plugin` 最小 gRPC 接口表面与无状态不变量

- **极简 6 方法 Unary 契约 + 标准健康探活**（外置进程插件与编译期静态内置题型严格共用）：
  1. `GetManifest()`：启动握手核验 `plugin_api_version` 及与 `Plugin Package` 内静态清单的一致性；
  2. `ValidateProblem(req)`：发布期题目配置与数据包完整性深度校验（可选）；
  3. `EvaluateSingleShot(req)`：供 `execution_mode = single_shot` 的轻量/单步题型一步返回完整 `Grade Report` 与 `completion_mode`；
  4. `Plan(req)` / `ExecuteUnit(req)` / `Aggregate(req)`：供 `execution_mode = staged_dag` 的多阶段题型实现三段式并行编排；
  5. 标准 `grpc.health.v1.Health`：供节点监督器周期探活与熔断恢复检测。
- **无状态与幂等硬不变量**：`Plan`、`ExecuteUnit` 与 `Aggregate` 可能被 `Panel` 调度至不同 `Judge Node` 或在瞬态故障后重试，因此契约强制要求所有 RPC **无状态且幂等**，严禁在插件进程内存或本地临时目录中缓存跨阶段状态。

### 3. `Execution Plan` 声明式 DAG、并行编排与单一并发源

- **单次静态展开的两级 `Stage → Stage Unit` 模型**：
  - `Plan` 在 `lightweight` 池执行时可读取 `problem_config`、只读 `dataset_dir` 与 `Answer Payload`（支持按提交语言选编译器、按配置展开测试集），一次性静态输出完整的 `Execution Plan`（首期不做运行期二次动态 `re-plan`，保证控制面状态机与进度分母确定）；
  - **`Stage`（阶段级拓扑与门控）**：声明 `stage_id`、`kind`（`precheck | build | run`）、`depends_on[]`（阶段间 DAG 依赖边，覆盖 `chisel_gen → verilator_build → sim_run` 及 OI Subtask 跨组依赖）、`gate_policy`（`all_units_passed` | `any_unit_passed` | `always`，门控未通过则下游整阶段标为 `Skipped`），以及该阶段的默认 `Execution Class`、所需 `Node Capability`、`Toolchain Image` 与资源预算；
  - **`Stage Unit`（阶段内并发单元，1:1 映射 `Work Unit`）**：由插件在 `Plan` 中显式拆分（1 个 `Stage Unit` 可承载单步构建、单组重型仿真或打包的 `1..N` 个轻量 `Case Run` 形成 `case_batch`；平台对单批次规模与总单元数设上限护栏）。支持按单元覆写资源预算，并声明所属 `fail_fast_group` 由 `Panel` 在命中早停条件时跨节点广播取消；
  - **隐式终结阶段 `Aggregate`**：插件无需在 `Execution Plan` 中手工连边声明收尾阶段；除整单被 `Canceled` 或遭遇不可恢复系统故障外，当全部前置 `Stage` 进入终态（含编译失败导致 `run` 全部 `Skipped`）后，`Panel` 始终自动派发 `Aggregate`，由插件将全量阶段结果、元数据与 `ArtifactRef` 汇总为规范 `Grade Report`。
- **单一并发源原则（防资源超卖）**：
  - 跨用例并发（无论单机多核还是多节点分布式）**统一且仅通过 `Plan` 拆分多个 `Stage Unit`** 交由 `Panel` 与 `Judge Node` 的 `Execution Class` Credit 池并发调度；
  - **禁止插件在单次 `ExecuteUnit` 内自建多线程并发调用多个独立 `RunProcess`**（防止绕过 `isolated_single` 独占核或超卖内存池）；单个 `case_batch` 内部顺序执行以复用独占核与 `FileHandle`；
  - 合法的单 `Stage Unit` 内部并行仅限：① `heavy_parallel` 下单步重型工具自身多线程（受 cgroup 与 `SIMULSYS_CPU_CORES` 预算封顶）；② `RunProcessGroup` 声明的多进程交互组（如 OI 交互题）。

### 4. 统一 `HostService` 回调面与跨阶段数据透明传递

- **三类数据彻底解耦、插件零分布式网络感知**：
  1. **只读测试数据包**：`Judge Node` 在调用 `ValidateProblem` / `Plan` / `ExecuteUnit` 前确保本地已就绪，仅向插件传入只读路径 `dataset_dir` 与数据包摘要；
  2. **跨阶段中间产物（声明式命名插槽 + 宿主托管物化）**：下游 `Stage Unit` 在 `Execution Plan` 中仅声明逻辑依赖 `input_artifacts: { alias: { from_stage, from_unit, output_name } }`；上游 `ExecuteUnit` 通过宿主 `ExportArtifact` 导出命名输出；`Panel` 自动解析不可变 `ArtifactRef` 并注入下游任务，目标 `Judge Node` 自动将其物化为本地只读路径 `resolved_inputs[alias]`（或 `Host Sandbox Broker` 可消费引用）交给插件；
  3. **轻量结构化上下文**：`Plan → ExecuteUnit` 的 `unit_payload` 与 `ExecuteUnit → Aggregate` 的 `unit_metadata` 以受大小上限约束（默认 ≤ 64KB）的结构化 JSON/Protobuf `Struct` 随控制面直传。
- **统一 `HostService` 本地回调 Seam**：
  - `Judge Node` 经本地 UDS 向插件暴露唯一 `HostService`（每次调用携带单次任务签发的 `task_token`，自动绑定当前 `Work Unit` 的资源配额、Context 与权限边界），集成：
    - 沙箱执行原语：`RunProcess`、`RunProcessGroup`、`StageFile`（[ADR-0004](../../../docs/adr/0004-tiered-sandbox-isolation-and-execution-primitives.md)）；
    - 实时进度上报：`ReportProgress`（上报已完成 `Case Run` 进度或受限 `LogChunk`，节点侧做短窗合并与总字节封顶）；当 `RunProcess(stream_output=true)` 开启时，宿主可直接自动桥接滚动 `LogChunk` 至控制面；
    - 托管产物导出：`ExportArtifact(name, source_path | file_handle, purpose: intermediate | report_attachment, visibility: public | hidden | after_close)`，由宿主统一执行路径防穿越校验、大小限额检查与写入 CAS。

### 5. 人工评阅挂起、四层失败语义与官方 SDK 杠杆

- **自动出分 vs 挂起待人工评阅（`AwaitingReview`）**：
  - `EvaluateSingleShot` 与 `Aggregate` 返回结构包含 `completion_mode: COMPLETED | AWAITING_REVIEW`；
  - 当返回 `AWAITING_REVIEW` 时，插件可一并返回**预填的 `Grade Report` 草案**（含预检结果、自动评分 `Score Item` 与待人工补全的 Rubric `Score Item` 占位），`Judge Node` 立即释放槽位，`Panel` 置为 `AwaitingReview` 并以此草案驱动前端人工评阅表单，直至提交首条 `Review Record` 完成定分。
- **四层失败语义与门控信号**：
  1. **用户作答失败（正常业务返回）**：CE/WA/TLE/MLE/RE 等均作为正常 `Case Run` 与 `Verdict` 返回，绝不抛 RPC 错误；每个 `UnitResult` 显式给出 `unit_outcome: PASSED | FAILED`，由 `Panel` 据此驱动 `Stage.gate_policy` 与 `fail_fast_group` 早停，保持控制面完全题型无关；
  2. **题目配置/数据包缺陷（确定性不可重试）**：返回结构化错误码 `PROBLEM_CONFIG_INVALID`（附诊断详情），`Panel` 不重试、不触发节点/插件熔断，直接转 `Failed (SystemError)` 并标记为题目配置异常；
  3. **基础设施瞬态错误（可重试）**：返回 `TRANSIENT_INFRA_ERROR` 或进程崩溃/超时，走 `Work Unit` 内部重调度预算（默认最多重试 2 次）并计入插件监督器熔断统计；
  4. **任务取消**：插件响应 gRPC `Context` 取消尽早退出，宿主 `Host Sandbox Broker` 按 `task_token` 执行 `cgroup.kill` 原子兜底清理。
- **协议极简 + 官方 Go/Python SDK 高杠杆封装**：
  - 不将 SPJ、编译期 Grader、交互题裁决逻辑特化进核心 Protobuf 协议，统一在官方 Go/Python SDK 中提供：插件运行时脚手架（UDS/并发/健康检查/`task_token` 注入）、编排工具（`BatchCases` 分批器、常用 `Build → FanOutRun` 构造器与资源预算解析）、题型模式 Helper（`RunWithChecker` 含内置文本比对/兼容 `testlib.h` SPJ、`RunInteractive` 封装 `exit_order`/`SIGPIPE` 规范），以及用于脱离 `Panel` 与 Linux 沙箱进行确定性单元测试的 **`FakeHostService` 离线测试替身**。
