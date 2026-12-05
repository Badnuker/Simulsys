# Slice 3 可测实现规格：Tier 1 沙箱、外置插件运行时、`staged_dag` 编排与 OI 编程/交互题落地

Status: ready-for-agent

> **来源基线**：本规格从总架构规格（`.scratch/universal-assessment-platform/spec.md` v1.0）切分并细化 **Slice 3（Tier 1 沙箱与外置插件运行时）**，衔接已完成并合入的 Slice 1 + Slice 2 核心闭环，用于直接拆票编码与自动化验收。  
> **权威词汇表**：`GLOSSARY.md`（全文严格遵循既定术语）  
> **架构决策遵循**：`ADR-0001` ～ `ADR-0010`（无冲突，全部严格遵守）

---

## Problem Statement

完成 Slice 1 + Slice 2 后，平台已具备控制面调度、租约 Fencing、数据面与客观题/主观简答题的 `single_shot` 闭环，但仍局限于编译进 `Judge Node` 二进制、无需沙箱隔离的 Tier 0 静态内置题型。高校算法课、程序设计作业与校内模拟赛最核心的编程类题型——包括编译运行不可信学生代码、自定义 `testlib.h` Special Judge（SPJ）、双进程管道交互题以及含捆绑子任务与依赖早停的多阶段评测——尚无法在平台上运行；同时第三方与校内教研团队也缺少脱离主仓、跨语言编写 `Problem Plugin` 的标准外置进程运行时与离线可测 SDK。

若直接将不可信代码执行或沙箱逻辑耦合进 `Judge Node` 主进程、或允许插件自行开启多线程并发沙箱，将破坏非特权 `Judge Node` 安全边界、击穿 `isolated_single` 独占核精准计时与内存上限、并导致单机多核与多节点分布式出现两套并行语义。平台迫切需要在不破坏既有核心不变量的前提下，将 Tier 1 独立沙箱边车、外置常驻插件进程监督与熔断、`staged_dag` 多阶段控制面编排、双语言官方 SDK 与统一的 OI 编程/交互题外置插件完整打通为可端到端验证的垂直主干。

---

## Solution

在既有 `Panel` 与 `Judge Node` 控制面/数据面底座之上，交付完整的 Tier 1 沙箱执行栈、外置 `Problem Plugin` 运行时、`staged_dag` 编排引擎、Go/Python 官方插件 SDK 以及统一 OI 编程/交互题插件：

1. **重构补齐未落地 Protobuf 契约**：保留 Slice 1 + Slice 2 已稳定使用的字段，将尚未落地的 `staged_dag` 调度与 `HostService` 占位契约重构清晰，补齐跨阶段产物物化路径、任务隔离工作目录、`go-judge` 精细执行/输出/缓存句柄语义与规范化进程结果。
2. **外置 `Plugin Package` 与常驻进程监督熔断**：在 `Judge Node` 落地标准 `Plugin Package` 目录布局（`Plugin Manifest` 与节点侧执行器运行时描述严格分离），按显式启用门禁为每个 `(plugin_id, major)` 拉起单个常驻外置 gRPC/UDS 进程多路复用，配合 `GetManifest()` 握手核验、周期健康探活、指数退避重启、三态熔断自动恢复与日志截断限流脱敏。
3. **`Host Sandbox Broker` 与 `criyle/go-judge` 边车集成**：通过本地 gRPC（优先 UDS，兼容 TCP）对接独立 `criyle/go-judge` 边车，对外置插件暴露受路径白名单、单一并发源、`FileHandle` 托管缓存、可选物理核 `cpuset` 绑定、交互题 `RunProcessGroup` 宽限清理与边车健康联动保护的 `HostService` 回调面。
4. **`staged_dag` 控制面编排、跨阶段 `ArtifactRef` 与实时进度**：激活 `Plan → ExecuteUnit → 隐式 Aggregate` 编排与 `evaluation_plans` 持久化，支持 `gate_policy` 门控级联跳过、`fail_fast_group` 跨节点早停、单机零拷贝与跨节点流式 HTTP 跨阶段 `intermediate` 产物物化、重启半程 DAG 自愈、`Case Run.dispatch_attempt` 精确归属，以及零数据库写盘的内存实时进度快照。
5. **Go / Python 双语言官方 SDK 与统一 `plugin.oi_coding`**：同步交付 Go SDK 与 Python SDK（含脚手架、`BatchCases`、`RunWithChecker`、`RunInteractive` 与离线 `FakeHostService`），以 Go SDK 实现对标 ICPC 精简语言集的统一外置 `plugin.oi_coding`（覆盖 C / C++ / Python 3 全沙箱编译、标准 I/O 与文件 I/O、内置比对器与 `testlib.h` SPJ、双进程交互与 Subtask 捆绑早停），并配套 Python 参考外置插件完成真实跨语言进程外端到端验证。

---

## User Stories

### 一、外置 `Plugin Package` 安装、进程监督与熔断隔离

1. 作为系统管理员（`Admin`），我希望在 `Panel` 注册并启用 `execution_mode = "staged_dag"` 的外置 `Plugin Manifest` 并在目标 `Judge Node` 的插件目录部署对应 `Plugin Package` 后，通过节点配置显式启用该插件，以便延续双端显式确认语义且严禁未授权可执行文件被自动拉起。
2. 作为系统运维者，我希望每个 `Plugin Package` 将供 `Panel` 解析的声明式 `Plugin Manifest` 与仅由 `Judge Node` 读取的执行器运行时定义严格分离，以便 `Panel` 永远不会接触或解析可执行命令与节点侧启动参数。
3. 作为系统运维者，我希望 `Judge Node` 按 `(plugin_id, major)` 启动单个常驻外置进程通过 gRPC over UDS（Linux 强制 `0600` 权限）并发多路复用请求，同 `major` 自动激活最高匹配版本且允许同一插件多个 `major` 主版本并存，以便兼顾冷启动零损耗与多版本题目历史兼容。
4. 作为系统运维者，我希望 `Judge Node` 在拉起外置插件进程后于启动超时内校验其 `GetManifest()` 返回的 `plugin_id`、`version` 与 `plugin_api_version` 与本地清单完全一致，并在不一致时拒绝激活该插件，以便杜绝包篡改或版本漂移。
5. 作为系统运维者，我希望监督器每 5 秒通过标准 `grpc.health.v1.Health` 对外置插件探活，当插件进程崩溃时自动按指数退避（`1s → 2s → 4s → 8s → 16s → 30s`）重启，并立即使该进程上所有在途调用返回可重试的 `TRANSIENT_INFRA_ERROR`，以便故障隔离在单次尝试内并由调度器自动重排。
6. 作为系统运维者，我希望外置插件连续基础设施故障（崩溃、超时、探活失败或 `TRANSIENT_INFRA_ERROR`）达到熔断阈值（默认 3 次）后进入 `open` 熔断态并触发紧急心跳摘除该插件能力上报，而题目配置缺陷（`PROBLEM_CONFIG_INVALID`）绝不计入熔断统计，以便坏题不会拖垮健康节点。
7. 作为系统运维者，我希望处于 `open` 熔断态的外置插件在冷却期（默认 30 秒）届满且进程健康探活恢复 `SERVING` 后自动进入 `half_open` 放行单次试探任务，试探成功后恢复 `closed` 并重新上报能力，以便节点具备免人工介入的自愈能力。
8. 作为系统运维者，我希望监督器接管外置插件进程的 `stdout`/`stderr`，对单行施加 `4KB` 截断、令牌桶限流与凭证脱敏后统一输出结构化日志，并在节点停机或重启插件时向子进程组先发 `SIGTERM`（5 秒宽限）再 `SIGKILL`，以便杜绝日志风暴、凭证泄露与孤儿进程残留。

### 二、`Host Sandbox Broker`、Tier 1 `go-judge` 边车与安全边界

9. 作为安全守护者，我希望 `Judge Node` 主进程始终保持非特权运行，所有不可信代码的编译与运行均经由 `Host Sandbox Broker` 通过本地 gRPC（优先 UDS，兼容 TCP）委托给独立 `criyle/go-judge` 边车执行（生产环境要求启用 `-no-fallback` 杜绝 cgroup v2 静默降级），以便将内核特权边界严格收敛在极简沙箱边车内。
10. 作为安全守护者，我希望每次 `Work Unit` 派发均分配独立的任务隔离工作目录并在租约结束时自动清理，且 `Host Sandbox Broker` 对所有文件路径参数强制执行白名单校验（只读源仅允许 `dataset_dir`、已物化 `resolved_inputs` 与当前任务隔离工作目录，写目标仅允许当前任务隔离工作目录）并硬拒路径穿越与符号链接，以便彻底阻断插件越权读写宿主机或跨提交串访。
11. 作为 `Problem Plugin` 开发者，我希望通过 `HostService.StageFile` 与 `RunProcess` 的缓存拷出能力将编译产物或只读公共文件句柄化为 `go-judge` 托管的 `FileHandle`，在同一 `case_batch` 内多个 `Case Run` 间零拷贝复用并随任务 `Context` 结束自动回收，以便大幅降低多测点高频评测开销且不泄露沙箱内存。
12. 作为系统运维者，我希望 `Host Sandbox Broker` 对同一 `task_token`（单次 `Work Unit`）严格执行单一并发源原则：同时只允许 1 个在途 `RunProcess` 或 `RunProcessGroup` 调用，若插件尝试私自并发发起第二个沙箱执行立即拒绝返回 `FAILED_PRECONDITION`（同时允许并发调用 `ReportProgress`），以便守住 `isolated_single` 独占核与内存预算计量红线。
13. 作为 `Problem Plugin` 开发者，我希望 `HostService.RunProcess` 精确限制 CPU 时间、挂钟时间、cgroup v2 物理内存（默认不施加紧绷 `RLIMIT_AS`、仅按需显式开启）、进程/线程数上限与标准流输出字节上限，并回传规范化执行状态枚举与完整原始计量事实（退出码、信号、`oom_killed`、`ole`、CPU/挂钟耗时与峰值内存），以便插件以统一逻辑做出精准 `Verdict` 裁决。
14. 作为 `Problem Plugin` 开发者，我希望通过 `HostService.RunProcessGroup` 在单次调用中以各自独立的沙箱与 cgroup 启动多进程并通过 `pipe_mappings` 互连标准流或自定义文件描述符，强制设定受节点封顶的 `clock_limit_ms` 与有界宽限期（默认 2 秒），在单边退出时自动关闭写端传递 `EOF`、宽限后原子清空进程树，并回传每个进程的精确 `exit_order` 与资源事实，以便可靠实现双进程交互题而无需触碰底层管道与 cgroup 细节。
15. 作为高性能竞赛运维者，我希望在 `Judge Node` 上通过可选物理核列表配置为每个 `isolated_single` 槽位绑定专属物理 CPU 核（透传至 `go-judge` `cpuSetLimit`）并可为交互题管道代理指定独立核，同时在未配置时自然兼容本地开发与容器默认非绑核运行，以便在裸机生产环境获得毫秒级稳定计时。
16. 作为系统运维者，我希望 `Judge Node` 周期探活 `go-judge` 边车并在 5 秒心跳中上报 `sidecar_healthy`；当边车失活时自动摘除 `sandbox:precision_sandbox` 能力（且启用 Tier 1 时 `/readyz` 同步报告未就绪），待边车恢复健康后自动重新上报能力，以便 `Panel` 调度器自动绕开故障沙箱节点。

### 三、`staged_dag` 编排、跨阶段产物、早停与实时进度

17. 作为出题人或提交者，我希望针对 `execution_mode = "staged_dag"` 的题目发起自由练习、测评活动提交或单条/批量 `Rejudge` 时，`Panel` 自动创建初始 `plan` `Work Unit`（`lightweight` 池），并让后续所有 `execute_unit` 与 `aggregate` 单元全程继承该 `Evaluation` 的调度优先级，以便多阶段题型无缝融入既有公平队列、配额与重测保护体系。
18. 作为系统守护者，我希望 `Panel` 在接受 `Plan` 返回的 `Execution Plan` 前执行严格静态校验（拓扑无环、`stage_id` 与 `(stage_id, unit_id)` 唯一、禁止插件显式声明 `aggregate` 阶段、`gate_policy` 合法、`input_artifacts` 仅引用拓扑祖先阶段、且不超过最大阶段数/单元数与单 `unit_payload ≤ 64KB` 上限），校验通过后一次落库 `evaluation_plans`，不合法则直接以 `INVALID_PLUGIN_OUTPUT` 终结 `Evaluation` 为 `Failed (SystemError)`，以便防止恶意或缺陷插件制造死循环或撑爆调度器。
19. 作为系统用户，我希望当 `Stage Unit` 因用户作答失败（如编译错误或测点未通过）正常返回 `unit_outcome = FAILED` 时，若该单元归属某 `fail_fast_group`，`Panel` 立即将同组尚未派发的 `Queued` 单元标为 `Skipped` 并向同组所有在途 `Dispatched` 单元广播 `CancelWorkUnit`（不受节点 Credit 约束）；若上游 `Stage` 不满足下游 `gate_policy`（`all_units_passed` / `any_unit_passed` / `always`），下游 `Stage` 整阶段级联标为 `Skipped`，以便在捆绑子任务失败或编译失败时毫秒级止损并释放集群算力。
20. 作为 `Problem Plugin` 开发者，我希望只要 `Evaluation` 未被整单取消且未发生不可恢复的系统/题目配置故障，在全部计划阶段结算（每个单元均达 `Succeeded` 或 `Skipped`）后，`Panel` 必定派发隐式终结阶段 `Aggregate`（运行于 `lightweight` 池），且仅向 `Aggregate` 传递全量阶段结果与 `ArtifactRef` 元数据描述符（默认零大文件下载，符合 `FP-2`），以便统一汇总最终 `Grade Report` 与 `Score Item`；反之，若任一单元遭遇不可恢复系统/配置错误（如 `PROBLEM_CONFIG_INVALID`、重试耗尽或无匹配节点超时），`Panel` 应立即取消该单全部在途单元并直接转 `Failed (SystemError)` 且不派发 `Aggregate`。
21. 作为分布式调度用户，我希望上游 `ExecuteUnit` 通过 `HostService.ExportArtifact` 导出的跨阶段 `intermediate` 产物（支持单文件 `blob` 与确定性 `tar.zst` `dir_archive`，受单对象 `512MB` 与单次 `Evaluation` 累计 `1GB` 配额约束）在单机共享卷模式走零拷贝 `staging/commit`、在跨节点模式走 `HEAD` 秒传探测 + `PUT` 流式上传入中央 `BlobStore`，并在终态事务同步登记 `blob_references`（于 `Evaluation` 终态后 24 小时过期由既有 GC 回收）；下游 `ExecuteUnit` 的受限 `sim_data_` 数据面令牌仅精确授权其声明的 `input_artifacts` 摘要，节点优先单机 `:ro` 零拷贝、跨节点按任务流式 HTTP 拉取校验 SHA-256 并安全解包（硬拒路径穿越与符号链接）物化至本地只读路径，以便同一评测的不同阶段可以无缝跨异构 `Judge Node` 并发执行。
22. 作为系统运维者，我希望 `Panel` 重启时自动加载所有未终态 `Evaluation` 对应的 `evaluation_plans` 与全部 `work_units`（包含已完成的全部上游单元与产出的 `unit_result_json` / `named_outputs_json`），在既有 30 秒对账宽限窗内无缝续接剩余 DAG 阶段与最终 `Aggregate`，以便 `Panel` 滚动升级或异常重启绝不丢失半程评测进度。
23. 作为审计与排障用户，我希望在 `staged_dag` 模式下每个 `ExecuteUnit` 提交终态时由 `Panel` 将该单元实际成功执行的 `attempt_no` 精确写入其产出 `Case Run` 的 `dispatch_attempt` 字段，并在 `Aggregate` 生成最终 `Grade Report` 时由 `Panel` 校验保留每条 `Case Run` 真实的 `dispatch_attempt` 且按 `Stage` 汇总 `max(attempt_no)`，而不被 `Aggregate` 自身的尝试号覆写，以便精准追溯多阶段中发生瞬态重试的具体单元。
24. 作为提交者或教师，我希望外置插件在执行测点批次期间调用 `HostService.ReportProgress`，经节点 200ms 短窗合并与单单元 `64KB` 累计日志硬上限汇总推送至 `Panel`，并在 `GET /api/v1/evaluations/{id}` 中以零数据库写盘的方式返回受既有可见性策略裁剪的实时内存进度快照（`live_progress`），以便及时感知耗时评测进展而不制造数据库写放大。

### 四、官方 Go / Python 插件 SDK 与离线 `FakeHostService`

25. 作为 `Problem Plugin` 开发者，我希望仓库同时提供结构一致的官方 **Go SDK** 与 **Python SDK**，均封装 UDS/gRPC 服务端脚手架、`grpc.health.v1.Health` 注册、`HostService` 客户端回调包装、`BatchCases` 测点分批器、`RunWithChecker`（内置比对器 + `testlib.h` 协议解析）与 `RunInteractive`（`RunProcessGroup` 管道连接与 `exit_order` 裁决），以便用极少样板代码编写高质量 Go 或 Python 题型插件。
26. 作为 `Problem Plugin` 开发者，我希望 Go SDK 与 Python SDK 均提供脱离 `Panel`、`Judge Node` 与 Linux 沙箱的离线 **`FakeHostService`** 测试替身，支持桩函数定制进程输出、资源计量、`exit_order`、产物导出与单并发源违规断言，以便在任意开发机上毫秒级执行插件单元测试。
27. 作为平台维护者，我希望仓库附带一个使用 Python SDK 编写的轻量参考外置插件并纳入自动化集成测试，以便确保持续验证 Go 控制面/节点与 Python 外置插件在真实跨语言进程外 gRPC 链路上的端到端互操作性。

### 五、统一 OI 编程与交互题插件（`plugin.oi_coding`）

28. 作为 `Problem Maintainer`，我希望使用统一的 `plugin.oi_coding` 插件创建标准 OI 编程题（内置比对器或自定义 `testlib.h` SPJ）与 OI 双进程交互题，在 `problem_config` 中声明允许的 ICPC 精简语言白名单（`c`、`cpp`、`python3`，并支持节点配置扩展如 `java`/`kotlin`）、时间/内存/输出上限、I/O 模式（`stdio` 或 NOI 传统 `file` 读写）、可选编译期附加源码文件（兼容编译期 grader 题）、可选禁止 `#pragma` 优化开关，以及平铺测点或带权重/依赖/早停/可见性标签的 Subtask 分组，以便一套配置覆盖课程程序设计作业与 OI/ICPC 风格竞赛题。
29. 作为 `Problem Maintainer`，我希望在发布 `plugin.oi_coding` 的 `Problem Revision` 时由 `ValidateProblem` 校验语言白名单、资源上限合法性、Subtask 依赖无环且总分大于零，并核验全部测试点输入/标准答案文件及自定义 `checker`/`interactor` 源码在测试数据包中真实存在，任一缺失即刻返回结构化 `ValidationDiagnostic` 与 `PROBLEM_CONFIG_INVALID` 阻断发布，以便在开考前消除坏数据。
30. 作为 `Student`，我希望拉取 `plugin.oi_coding` 题目详情时，`Panel` 服务端严格依据 `x-student-visible: true` 仅投影允许语言、时间/内存/输出上限、I/O 模式与 Subtask 公开概要，绝不泄露测试点内部文件路径、隐藏测点配置或参考信息，以便守住题目保密边界。
31. 作为 `Student`，我希望提交 `c`、`cpp` 或 `python3` 代码后，系统在 `precision_sandbox` 沙箱内按 ICPC 规范完成受限编译或 `py_compile` 语法预检（统一注入 `ONLINE_JUDGE=1` 与 C/C++ `-DONLINE_JUDGE`，默认开启 `-O2`，编译期资源与报错输出严格受限并剥离宿主机路径）；若编译失败或触发禁 `#pragma` 规则，立即短路跳过后续全部测试点并返回带编译器诊断摘要的 `CompileError`，以便快速定位语法与编译问题且不浪费运行算力。
32. 作为 `Student` 或 `Assessment Manager`，我希望编译产物作为 `intermediate` `ArtifactRef` 入库后，各 Subtask 经 `BatchCases` 切分为多个 `isolated_single` `Stage Unit` 在单机多核或多台 `Judge Node` 上并发执行：单批次内复用 `FileHandle` 并在 `fail_fast = true` 时同时支持批次内就地短路与同 `fail_fast_group` 跨节点早停；带 `depends_on` 的子任务在上游未全通过时自动整组标 `Skipped`；最终由 `Aggregate` 按各 Subtask 的 `min`（捆绑）或 `sum`（累计）规则汇总为规范 `Score Item`、归一化得分与顶层 `Verdict`（`Accepted` / `Partial` / `WrongAnswer` / `CompileError` / `TimeLimitExceeded` / `MemoryLimitExceeded` / `OutputLimitExceeded` / `RuntimeError`）。
33. 作为 `Problem Maintainer`，我希望标准题既可直接选用零编译内置比对器（`token_ignore_ws` 忽略行末空白与文末空行、`strict_bytes` 逐字节精确比对、`float_tolerance` 绝对/相对误差比对），也可在数据包提供 `checker.cpp`（数据包未自带 `testlib.h` 时自动注入插件包内置标准 `testlib.h`，亦兼容预编译二进制）在独立 Tier 1 沙箱内按 `testlib.h` CLI 与退出码（`0`=AC、`1/2`=WA、`7`=Partial 解析 `points <p>`、`3`=FAIL 归因配置错）裁决部分分，以便无缝复用既有 Polygon/CF/UOJ 题面与 SPJ。
34. 作为 `Problem Maintainer`，我希望交互题通过数据包内的 `interactor.cpp`（或预编译二进制）借助 `HostService.RunProcessGroup` 与用户程序在双独立沙箱内经双向管道交互，并在 `RunInteractive` 中依据精确 `exit_order` 正确区分用户 `OOM`（MLE）、超时或双方死锁触发 `clock_limit`（TLE）、用户先于交互器崩溃导致交互器收到 `SIGPIPE`（RE 而非 SE）以及交互器正常判定的 AC/WA/Partial，且允许将受限交互日志导出为带可见性标签的 `report_attachment`，以便获得生产级稳健交互题评测体验。

---

## Implementation Decisions

### 1. Protobuf 契约重构与补齐（保留 Slice 1+2 已用字段）
- 保留 Slice 1 + Slice 2 现役调用路径所依赖的字段与语义不变，避免控制面基础流、内置插件与既有测试大面积返工；对尚未落地的 `staged_dag` 与 `HostService` 占位结构直接重构为清晰强类型契约，并通过 `buf lint` 与生成桩漂移检查：
  - **控制面协议（`NodeControlService`）**：在 `DispatchWorkUnit` 中增加面向 `staged_dag` 的结构化字段（`stage_id`、`unit_id`、`resolved_inputs` 列表/映射、`stage_results_json`、`artifact_refs`）；在 `WorkUnitCompleted` 中增加 `execution_plan_json`、`named_outputs` 与 `unit_metadata_json`，消除将结构化字段隐式塞入弱类型 JSON 载荷的歧义。
  - **插件契约（`ProblemPluginService`）**：在 `ExecuteUnitRequest`（以及需要访问隔离暂存区的请求）中增加 `task_work_dir` 与物化后的本地只读输入路径映射（`resolved_input_paths`）及其元数据，严格落实总架构规格 `FP-2`（上游产物在 `ExecuteUnit` 前物化为只读本地路径，而 `Aggregate` 默认仅收 `ArtifactRef` 元数据描述符零下载）。
  - **宿主回调面（`HostService`）**：重构 `RunProcessRequest` 直接复用统一的 `ProcessSpec` 消除重复字段；在 `ProcessSpec` 中补齐 `max_output_bytes`（标准流字节上限，超限标 `ole`）、`pids_limit`、`copy_in`（沙箱内相对路径 → 宿主机白名单路径或 `file_handle`）、`copy_out`（沙箱内相对路径 → 回写 `task_work_dir` 目标路径，受 `copy_out_max_bytes` 限制）与 `copy_out_cached`（沙箱内输出直接注册进 `go-judge` 缓存并返回 `file_handle`）；统一 `ProcessResult` 供 `RunProcess` 与 `RunProcessGroup` 共用，包含规范化执行状态枚举（`OK`、`TIME_LIMIT_EXCEEDED`、`MEMORY_LIMIT_EXCEEDED`、`OUTPUT_LIMIT_EXCEEDED`、`RUNTIME_ERROR`、`NONZERO_EXIT`、`SIGNALED`、`DANGEROUS_SYSCALL`、`INTERNAL_ERROR`）、`exit_code`、`signal`、`oom_killed`、`ole`、`cpu_time_ms`、`clock_time_ms`、`memory_peak_kb`、`exit_order` 与 `cached_file_handles`。

### 2. 外置 `Plugin Package`、监督器与三态熔断器
- **标准 `Plugin Package` 目录布局**：`Judge Node` 新增插件根目录配置，标准目录层级为 `<plugins_dir>/<plugin_id>/<version>/`，内含两份职责彻底隔离的文件：
  - 不可变 `manifest.json`（与 `Panel` 注册的 `Plugin Manifest` 逐字段同源，永不夹带可执行命令）；
  - 节点侧 `runtime.json`（仅 `Judge Node` 解析，声明执行器 `command`、`args`、允许继承的 `env_allowlist`、工作目录策略与 `startup_timeout_ms`）。
- **显式启用与 `(plugin_id, major)` 常驻多路复用**：发现的 `Plugin Package` 默认不激活，仅当显式匹配节点 `EnabledPlugins` 选择器时才交由外置插件监督器管理；监督器按 `(plugin_id, major)` 选定最高匹配 `minor.patch` 版本并拉起单个常驻子进程（多 `major` 可并存独立进程），通过约定参数/环境变量注入监听地址（Linux 强制 UDS 且 socket 文件权限 `0600`，Windows 开发环境兼容 UDS 或 `127.0.0.1` 回环）与 `HostService` 回调地址。
- **握手校验、周期探活与退避重启**：启动后于超时（默认 `10s`）内建连并调用 `GetManifest()`，强制比对 `plugin_id`、`version`、`plugin_api_version` 与磁盘 `manifest.json` 完全一致（不一致则终止进程并拒绝暴露能力）；就绪后每 `5s` 调用标准 `grpc.health.v1.Health` 探活。进程异常退出时立即以 `TRANSIENT_INFRA_ERROR` 失败所有在途 RPC，并按指数退避（`1s → 2s → 4s → 8s → 16s → 30s` 封顶）拉起新进程。
- **三态熔断与能力动态摘除**：延续 Slice 2 熔断语义，连续基础设施失败（进程崩溃、RPC 超时、健康探活失败、插件返回 `TRANSIENT_INFRA_ERROR`）达阈值（默认 `3` 次）即转 `open`，**严禁将 `PROBLEM_CONFIG_INVALID` 计入失败计数**；进入 `open` 后立即触发紧急心跳摘除该插件能力与可用状态；经冷却期（默认 `30s`）且 `Health` 探活恢复 `SERVING` 后切至 `half_open`，放行单次试探调用，成功即重置回 `closed` 并恢复能力上报，失败则重新回 `open`。
- **日志治理与进程树清理**：监督器接管子进程 `stdout`/`stderr`，按行截断至 `4KB`、令牌桶限流并经脱敏过滤器处理后写入 `slog` JSON；优雅停机或重启时向子进程独立进程组先发送 `SIGTERM`（默认 `5s` 宽限），超时后发送 `SIGKILL`。

### 3. `Host Sandbox Broker` 与 `go-judge` Tier 1 边车集成
- **传输与接口抽象**：`Host Sandbox Broker` 通过 gRPC 客户端对接独立 `criyle/go-judge` 边车（生产默认 `unix://` UDS，同时兼容 `tcp://` 地址供容器网络与本地联调），将底层边车客户端隔离在清晰接口后以便跨平台测试替换。节点心跳与 `/readyz` 周期探活 `go-judge` 边车，失活时将 `sidecar_healthy` 置 `false`、动态摘除 `sandbox:precision_sandbox` 能力（启用 Tier 1 时 `/readyz` 同步标未就绪），恢复后自动重新上报。
- **任务隔离工作目录与白名单路径守卫**：每次 `Work Unit` 派发由 `Judge Node` 创建独立 `task_work_dir` 并绑定唯一不透明 `task_token`（租约结束或取消时自动清理目录及关联 `FileHandle`）。Broker 对 `copy_in`、`copy_out`、`stdin_path`、`stdout_path`、`stderr_path`、`StageFile` 与 `ExportArtifact` 的所有路径执行规范化校验：只读源严格限定于 `{dataset_dir, resolved_inputs_dir, task_work_dir}`，可写目标严格限定于 `task_work_dir`，硬性拒绝路径穿越（`..`）、绝对路径越界与符号链接逃逸。
- **`FileHandle` 托管与自动回收**：`StageFile` 将白名单只读文件上传至 `go-judge` 内存文件存储返回绑定到当前 `task_token` 的不透明 `file_handle`；`RunProcess` 的 `copy_out_cached` 将编译产物直接滞留 `go-judge` 内存文件存储并返回 `cached_file_handles` 供同批次后续测点零拷贝复用；当 `Work Unit` 结束或取消时，Broker 必然逐一调用 `go-judge` `DeleteFile` 释放句柄，严禁跨任务复用或泄露。
- **单一并发源硬强制**：Broker 为每个活跃 `task_token` 维护互斥执行令牌，同一 `task_token` 同一时刻最多允许 1 个在途 `RunProcess` 或 `RunProcessGroup` 调用，并发重入立即返回 `FAILED_PRECONDITION`（`ReportProgress`、`StageFile` 与 `ExportArtifact` 仍按受控规则放行）。
- **精准资源计量与交互编排保护**：
  - 遵循 `ADR-0004`，默认使用 cgroup v2 物理内存（`memoryLimit`）且禁用紧绷 `RLIMIT_AS`（仅当请求显式置 `strict_address_space_limit = true` 时开启）；强制映射 `cpuLimit`、`clockLimit`、`procLimit`（`pids_limit`）与流收集器 `max` 上限（超限判 `ole`）。
  - 新增节点可选物理核池配置（`SIMULSYS_ISOLATED_CPUS` 与 `SIMULSYS_PIPE_PROXY_CPU`）：未配置时省略 `cpuSetLimit` 以适配开发机与默认容器；非空时为每个 `isolated_single` 槽位确定性分配并独占 1 个物理核透传至 `go-judge`。
  - `RunProcessGroup` 强制校验进程数 `≥ 2`、管道拓扑无自环与越界、且 `clock_limit_ms > 0`（受节点硬上限封顶）；默认宽限期 `2000ms`（上限钳制 `5000ms`），完整透传 `go-judge` `pipeMapping` 与 `exitOrder`，并在 `Context` 取消时立即触发边车取消与 cgroup 进程树清空。

### 4. `staged_dag` 调度编排、跨阶段产物与内存进度
- **激活与初始建单**：在提交与单条/批量 `Rejudge` 服务中激活 `execution_mode = "staged_dag"`，入库同事务创建初始 `kind = "plan"`、`execution_class = "lightweight"` 的 `Work Unit`（继承 `Evaluation` 优先级）。
- **`Execution Plan` 静态校验与持久化**：`plan` 单元完成后，调度器在单事务内解析并严格校验 `Execution Plan` JSON：
  - `stages[]` 非空且 ≤ `64`，总 `Stage Unit` ≤ `2048`，单 `unit_payload_json` ≤ `64KB`；
  - `stage_id` 与 `(stage_id, unit_id)` 唯一，禁止声明 `stage.kind = "aggregate"`（保留给隐式终结阶段）；
  - `depends_on[]` 引用合法且构成无环 DAG，`gate_policy` 必为 `all_units_passed` / `any_unit_passed` / `always`；
  - 每个 `Stage Unit` 的 `execution_class`、`resource_budget` 合法，且所有 `input_artifacts` 均指向拓扑严格祖先 `Stage` 产出的命名槽位。
  - 校验通过则一次写入 `evaluation_plans`，并仅对无前置依赖的初始就绪 `Stage` 写入 `status = 'Queued'` 的 `work_units` 行（未就绪下游 `Stage` 保留在 `evaluation_plans` 拓扑中，待上游门控满足后再按 `(evaluation_id, stage_id, unit_id)` 幂等展开为 `Queued`，避免提前误调度且无需变更现有 `work_units.status` 枚举）；调度派发各 `execute_unit` 时，从所属 `evaluation_plans` 读取该单元声明的 `resource_budget` 与附加 `required_capabilities` 参与既有两步硬过滤路由；校验失败则以 `INVALID_PLUGIN_OUTPUT` 终结 `Evaluation` 为 `Failed (SystemError)` 且不重试。
- **阶段门控、双层早停与隐式 `Aggregate`**：
  - 单个 `ExecuteUnit` 正常完成并回报 `unit_outcome = PASSED | FAILED` 时，同事务写入 `work_units` 的 `unit_outcome`、`named_outputs_json` 与 `unit_result_json`（由 `Panel` 立即将当前 `wu.AttemptNo` 盖章至该单元所有 `Case Run.dispatch_attempt`）。
  - 若 `unit_outcome = FAILED` 且所属单元声明了非空 `fail_fast_group`：同事务将同组其余 `Queued` 单元置为 `Skipped`，将同组 `Dispatched` 单元标记取消并提交后即时广播 `CancelWorkUnit`（忽略后续迟到回报，已取消单元归为 `Skipped`）。
  - 当某 `Stage` 全部单元进入终态（`Succeeded` / `Skipped`）时评估其门控结果：`all_units_passed` 要求全为 `Succeeded` 且 `PASSED`；`any_unit_passed` 要求至少一个 `PASSED`；`always` 恒通过。依赖不满足的下游 `Stage` 级联记为 `Skipped`（直接落 `Skipped` 态或跳过展开并传入 `Aggregate`），满足的下游 `Stage` 按 `(evaluation_id, stage_id, unit_id)` 幂等创建 `Queued` `work_units` 释放调度。
  - 全部计划阶段结算后，调度器按 `(evaluation_id, stage_id, unit_id)` 幂等创建并派发唯一隐式 `kind = "aggregate"`、`execution_class = "lightweight"` 的 `Work Unit`，注入全量阶段结果摘要与全部上游导出的 `ArtifactRef` 描述符（按 `FP-2` 零大文件下载）。
  - `Aggregate` 终态回报仍走既有双端 `Grade Report` 不变量校验、4MB 内部溢出保护与 Commit-Before-ACK 事务边界，同时 `Panel` 校验并保留各上游单元盖章的真实 `Case Run.dispatch_attempt`，在 `StageReport` 记录各 `Stage` 实际 `max(attempt_no)`。
  - 若任意 `Work Unit` 遭遇不可恢复系统/题目配置错误（`PROBLEM_CONFIG_INVALID`、重试耗尽、无匹配节点超期或输出不变量违规），同事务取消该 `Evaluation` 全部剩余开放单元并直接转 `Failed (SystemError)`，不派发 `Aggregate`。
- **重启 DAG 自愈**：`Panel` 重启恢复阶段加载全部未终态 `Evaluation` 关联的 `evaluation_plans` 与全量 `work_units`（含已终态上游单元），重建完整 DAG 就绪态并沿用 `30s` 启动对账宽限窗，确保重启发生在 `plan` 后、中间 `execute_unit` 期间或 `aggregate` 前均可无损幂等续跑（不重复创建已存在的 `execute_unit` 或 `aggregate`）。
- **跨阶段 `intermediate` 产物与双模式传输**：
  - `HostService.ExportArtifact` 支持 `blob` 与确定性 `tar.zst` `dir_archive`（按路径字典序规范化打包，严拒符号链接与特殊文件），强制校验配额（单 `intermediate ≤ 512MB`、单次 `Evaluation` 累计 `≤ 1GB`、单 `report_attachment ≤ 64MB`）；
  - 单机共享卷开启时走同卷 `staging/commit` 零拷贝提交，否则走受鉴权 HTTP `HEAD` 秒传探测 + `PUT` 流式上传至 `Panel` 数据面；
  - `Panel` 扩展数据面节点上传上限判定（按作用域令牌 `MaxUploadBytes` 放行至单 `intermediate` `512MB` 上限，不再硬钳制在 `64MB`），同时在终态校验阶段按产物 `purpose` 分别强校验 `report_attachment ≤ 64MB`、`intermediate ≤ 512MB` 与单次 `Evaluation` 中间产物累计 `≤ 1GB`；终态落库时登记 `blob_references`（`owner_type = intermediate_artifact`），并在 `Evaluation` 进入终态时统一置 `expires_at = finished_at + 24h` 交既有 GC 回收；
  - 调度下游 `ExecuteUnit` 时，仅将其声明的 `input_artifacts` SHA-256（与提交附件）签入 `sim_data_` 作用域令牌；下游 `Judge Node` 优先从单机 `:ro` 卷零拷贝消费，未命中则凭令牌从 `Panel` 数据面流式拉取校验 SHA-256，对 `dir_archive` 安全解包（硬拒路径穿越、硬链接、设备文件与符号链接，校验文件数与总字节上限）至当前任务只读输入子目录。
- **零写盘内存进度快照**：`HostService.ReportProgress` 接入节点既有 `200ms` 合并 + 单单元累计 `64KB` 硬上限进度聚合器，推送 `WorkUnitProgress` 至 `Panel`；`Panel` 仅在内存维护活跃 `Evaluation` 的实时进度快照并在 `GET /api/v1/evaluations/{id}` 按角色与可见性策略裁剪返回可选 `live_progress`（终态后回收，零 PostgreSQL 写盘）。

### 5. 官方 Go / Python SDK 与离线 `FakeHostService`
- **双语言对称抽象**：仓库交付 Go SDK（Go 模块内独立包）与 Python SDK（标准 `pyproject.toml` + `buf` 生成 Python Protobuf/gRPC 桩），均提供：
  1. **外置进程服务端脚手架**：解析约定监听地址与 `HostService` 地址、注册 `ProblemPluginService` 与 `grpc.health.v1.Health`、处理 `SIGTERM` 优雅停机；
  2. **`BatchCases` 分批器**：按可配 `batch_size` 与测点元数据将 Subtask 切分为均衡的 `Stage Unit` 载荷并生成一致的 `fail_fast_group` 标识；
  3. **`RunWithChecker`**：封装标准内置比对器（`token_ignore_ws`、`strict_bytes`、`float_tolerance`）及 `testlib.h` 沙箱 SPJ 调用与退出码/部分分解析；
  4. **`RunInteractive`**：封装 `HostService.RunProcessGroup` 双向管道构造、`clock_limit` 约束及基于 `exit_order` 的统一裁决优先级；
  5. **离线 `FakeHostService`**：完全内存态实现 `HostService` 全接口，支持进程执行桩、资源与 `exit_order` 注入、`FileHandle` 生命周期校验、产物导出捕获及单一并发源违规检查。
- **跨语言端到端验证载体**：正式 `plugin.oi_coding` 采用 Go + Go SDK 实现（单一静态二进制、节点零额外解释器依赖）；同步提供一个轻量 Python 参考外置插件（使用 Python SDK）纳入自动化集成测试。

### 6. 统一 OI 编程与交互题插件（`plugin.oi_coding`）
- **ICPC 精简语言集与节点能力探测**：
  - 首期内置 3 档标准语言（均默认开启优化、统一注入环境变量 `ONLINE_JUDGE=1` 与 C/C++ `-DONLINE_JUDGE` 宏，不拆分冗余 C++ 标准版本或考生 O2 开关）：
    - `c`：`gcc -x c -O2 -std=gnu11 -Wall -DONLINE_JUDGE ... -lm`（要求 `Node Capability` `lang:c`）；
    - `cpp`：`g++ -x c++ -O2 -std=gnu++20 -Wall -DONLINE_JUDGE ... -lm`（要求 `Node Capability` `lang:cpp`）；
    - `python3`：支持节点配置指向 `pypy3`（优先）或标准 `python3`，`build` 阶段在沙箱执行 `py_compile` 语法预检（语法错判 `CompileError`），运行期隔离执行（要求 `Node Capability` `lang:python3`）；
  - 默认不强制 `-static` 编译参数以兼容精简 Linux 镜像；语言配置表支持由 `Judge Node` 本地配置扩展（如后续零改代码接入 `java` OpenJDK 21 / `kotlin` 并上报 `lang:java` / `lang:kotlin`）。
- **全沙箱编译与安全选项**：
  - `build` 阶段运行于 `precision_sandbox`（默认 10 秒、`1024MB`、受限 `pids_limit` 与编译器错误输出截断 `64KB` 且剥离宿主机绝对路径）；编译产出经 `ExportArtifact(intermediate)` 入 CAS；
  - 可选开启 `forbid_pragma_optimize`（默认 `false`），开启时在编译前拦截 `#pragma GCC optimize` / `__attribute__((optimize(...)))` 并返回明确 `CompileError`；
  - 支持 `io_mode: "stdio" | "file"`（文件模式声明 `input_filename` / `output_filename` 由 Broker 自动 `copy_in`/`copy_out`）及 `extra_compile_files`（从测试数据包注入附加源码/头文件以兼容编译期 grader 题）。
- **Checker、Interactor 与 Subtask 编排**：
  - `judge_mode = "standard"`：支持内置比对器（`token_ignore_ws` / `strict_bytes` / `float_tolerance`）或 `custom_testlib`（按 `FP-4` 在 `build` 阶段编译数据包内 `checker.cpp`——若数据包未含 `testlib.h` 则由插件包内置标准 `testlib.h` 自动注入，亦支持预编译二进制；在独立沙箱运行 `checker <in> <out> <ans>`，解析 `0`=AC、`1/2`=WA、`7`=Partial `points <p>`、`3`=FAIL 归因 `PROBLEM_CONFIG_INVALID`）；
  - `judge_mode = "interactive"`：按 `FP-4` 编译/使用数据包内 `interactor.cpp`（同样支持内置 `testlib.h`），经 `RunInteractive` 调用 `RunProcessGroup` 双向管道交互，按 `exit_order` 规范裁决：用户 OOM → `MemoryLimitExceeded`；用户超时或双方死锁触发 `clock_limit` → `TimeLimitExceeded`；用户先于交互器异常退出（即便交互器随后收 `SIGPIPE`）→ `RuntimeError`；其余以交互器 `testlib` 退出码裁决（意外崩溃非用户早退所致归因 `SystemError`）；支持将受限交互摘要导出为 `report_attachment`；
  - Subtask 与 `Score Item`：支持平铺 `cases[]` 与分组 `subtasks[]`（`scoring_mode: "min" | "sum"`、`points`、`depends_on[]`、`fail_fast`、`visibility`），经 `BatchCases`（默认 `batch_size = 4` 可配）展开为多个 `isolated_single` `Stage Unit`，为 `fail_fast = true` 分组绑定同组 `fail_fast_group`，将 `subtask.depends_on` 映射为 `Stage.depends_on` + `gate_policy: "all_units_passed"`；
  - 以下 `plugin.oi_coding` 核心配置裁剪边界源自端到端走查原型（经 ICPC 精简语言收敛，保留决策字段）：

```json
// plugin.oi_coding (v1.0.0) problem_config_schema 核心决策骨架（源自走查原型并按 ICPC 语言集收口）
{
  "type": "object",
  "required": ["judge_mode", "allowed_languages", "time_limit_ms", "memory_limit_mb"],
  "properties": {
    "judge_mode": { "enum": ["standard", "interactive"], "x-student-visible": true },
    "allowed_languages": { "type": "array", "items": { "type": "string" }, "x-student-visible": true },
    "time_limit_ms": { "type": "integer", "minimum": 100, "x-student-visible": true },
    "memory_limit_mb": { "type": "integer", "minimum": 16, "x-student-visible": true },
    "output_limit_kb": { "type": "integer", "minimum": 64, "x-student-visible": true },
    "io_mode": { "enum": ["stdio", "file"], "x-student-visible": true },
    "input_filename": { "type": "string", "x-student-visible": true },
    "output_filename": { "type": "string", "x-student-visible": true },
    "forbid_pragma_optimize": { "type": "boolean", "x-student-visible": true },
    "batch_size": { "type": "integer", "minimum": 1, "description": "默认拒绝，不暴露考生" },
    "extra_compile_files": { "type": "array", "description": "默认拒绝，数据包内附加编译文件" },
    "checker": { "type": "object", "description": "默认拒绝，标准题比对器或 testlib.h SPJ 配置" },
    "interactor": { "type": "object", "description": "默认拒绝，交互题交互器与 clock_limit 配置" },
    "subtasks": {
      "type": "array",
      "x-student-visible": true,
      "items": {
        "type": "object",
        "properties": {
          "id": { "type": "string", "x-student-visible": true },
          "points": { "type": "number", "x-student-visible": true },
          "scoring_mode": { "enum": ["min", "sum"], "x-student-visible": true },
          "depends_on": { "type": "array", "items": { "type": "string" }, "x-student-visible": true },
          "fail_fast": { "type": "boolean", "x-student-visible": true },
          "cases": { "type": "array", "description": "默认拒绝，不标注 x-student-visible，保护测点文件路径" }
        }
      }
    }
  }
}
```

---

## Testing Decisions

### 1. 好测试的原则
- **只测外部行为，不测内部实现细节**：断言聚焦外部 HTTP API 响应、可见性裁剪后的 `Grade Report` / `live_progress`、数据库持久化状态、真实 gRPC/UDS 进程交互、沙箱执行 `Verdict` 与资源计量结果；严禁断言内部私有结构体、内存队列结构或具体 SQL 字符串。
- **不 mock 核心持久化与跨进程协议**：所有集成测试运行在真实 PostgreSQL 16+ 测试库、真实 `LocalFS` 数据面、真实 `Panel ↔ Judge Node` gRPC 双向流以及**真实外置 Go/Python 插件子进程**之上，避免进程内直调掩盖 UDS 协议、进程崩溃回收与信号清理问题。
- **跨平台确定性与双层 CI 门禁**：利用虚拟 `Clock` 确定性推进监督退避、熔断冷却、`200ms` 进度合并、`30s` 对账窗与 `24h` 中间产物过期；将默认快速集测（Windows + Linux 全跑）与真实 Linux `go-judge` 边车 E2E（Linux CI 必跑、本地 Docker 可选）清晰分层；本地 Windows 若缺 Python 环境允许默认优雅跳过并清晰提示（支持严格开关与 CI 强制必跑）。

### 2. 测试接缝（已确认）
1. **主测试接缝（复用现有最高层接缝）：`Panel` 外部 HTTP API 驱动的 `Panel + 1..N 台真实 Judge Node + 真实外置插件进程` 全链路闭环**
   - 直接复用 Slice 1 + Slice 2 的 `PanelHarness` 与 `NodeHarness`，由 `Judge Node` 真实发现并拉起外置 Go 插件（`plugin.oi_coding`）与外置 Python 参考插件进程，从 `Panel` HTTP API、`/data/v1/` 与 `/healthz`/`/readyz` 驱动并校验行为。
   - **唯一新增的可替换外部边界（`go-judge` 边车 gRPC 地址）**：
     - **全平台默认测试（Windows + Linux）**：指向讲真实 `go-judge` gRPC 协议的进程内假边车服务端，确定性模拟 AC/WA/TLE/MLE/OLE/RE/CE、`exit_order`/`SIGPIPE`、单并发源冲突、`FileHandle` 清理、边车宕机恢复，并可启 2 台 `Judge Node` 实测跨节点 `build → run` 产物传递与 `fail_fast_group` 跨节点早停；
     - **Linux Tier 1 真实 E2E（GitHub Actions `ubuntu-latest` CI 必跑 / 本地 Docker 可选）**：同一套测试通过配置将地址指向真实 `criyle/go-judge` 边车容器，零代码修改跑穿真实 Linux cgroup v2 沙箱、C/C++/Python 3 编译运行、`testlib.h` SPJ 与双进程交互题。
2. **协议容错测试接缝（复用现有 `NodeControlService` gRPC 故障注入客户端）**
   - 直接复用既有的故障注入 `Judge Node`，针对 `staged_dag` 确定性注入非法 `Execution Plan`、`ExecuteUnit` 断连重试与 `dispatch_attempt` 归属、`Panel` 重启恢复半程 DAG、`fail_fast_group` 取消竞态与 `STALE_LEASE`。
3. **SDK 离线契约测试接缝（直接复用对外交付的 Go / Python `FakeHostService`）**
   - 不新增内部私有替身，直接通过官方 Go `FakeHostService`（`go test`）与 Python `FakeHostService`（`pytest`）对 `BatchCases`、`RunWithChecker`、`RunInteractive` 及 `plugin.oi_coding` 的 `ValidateProblem` / `Plan` / `ExecuteUnit` / `Aggregate` 做高密度表驱动测试。

### 3. 核心可测验收矩阵（按模块/行为）
- **外置插件监督与三态熔断**：
  - 未列入 `EnabledPlugins` 的 `Plugin Package` 绝不启动、不上报能力；
  - `GetManifest()` 与磁盘 `manifest.json` 不匹配被拒绝启动；
  - 同 `plugin_id` 不同 `major` 并存独立进程、同 `major` 选最高 `minor.patch`；
  - 模拟外置插件进程异常退出：在途调用立即得 `TRANSIENT_INFRA_ERROR` 并触发 `Work Unit` 内部重试、子进程按指数退避自动拉起；
  - 连续 3 次基础设施故障进入 `open` 并立即摘除能力上报；`PROBLEM_CONFIG_INVALID` 触发多次绝不导致熔断；冷却 30 秒且探活恢复后经 `half_open` 单次试探成功回归 `closed`；
  - 插件 `stdout`/`stderr` 超 `4KB` 单行截断、限流且凭证被脱敏；停机后无残留孤儿插件进程。
- **`Host Sandbox Broker` 与 `go-judge` 边车**：
  - 路径穿越（`..`）、越权绝对路径、符号链接指向外部文件在 `copy_in`/`copy_out`/`StageFile`/`ExportArtifact` 一律被拒；
  - 同一 `task_token` 并发发起两次 `RunProcess` 或 `RunProcessGroup` 立即返回 `FAILED_PRECONDITION`，同时并发 `ReportProgress` 正常放行；
  - `StageFile` 与 `copy_out_cached` 返回 `FileHandle` 在同批次复用且任务结束/取消后全部调用 `DeleteFile` 清理；
  - `SIMULSYS_ISOLATED_CPUS` 配置下两个并发 `isolated_single` 任务分别获得互不重叠的 `cpuSetLimit` 物理核；
  - `go-judge` 边车失活时节点心跳 `sidecar_healthy = false`、摘除 `sandbox:precision_sandbox` 能力且 `/readyz` 降级，恢复后自动重新上报；
  - Linux CI 真实 `go-judge` E2E：真实 C/C++/Python 3 代码实测 AC、WA、CE、TLE（含死循环与 `sleep` 挂钟超时）、MLE（cgroup 物理内存超限）、OLE（标准流超限）、RE（除零/段错误）、`testlib.h` SPJ（AC/WA/Partial）与双进程交互题（正常交互 AC、用户先崩溃致交互器 `SIGPIPE` 判 RE 而非 SE、双边未刷新死锁触发 `clock_limit` 判 TLE、取消即时 `cgroup.kill` 清空）。
- **`staged_dag` 编排、跨阶段产物与重启自愈**：
  - 环路 DAG、重复 ID、显式 `aggregate` 阶段、跨非祖先引用 `input_artifacts` 或超上限的 `Execution Plan` 被拒收并直接转 `Failed (SystemError)`；
  - 编译失败返回 `unit_outcome = FAILED` 触发下游 `run` 阶段级联 `Skipped`，仍派发隐式 `Aggregate` 产出 `CompileError` 报告；
  - 双节点联调：Node A 执行 `build` 导出 `intermediate` `ArtifactRef`（`blob` 与 `dir_archive`），Node B 凭受限 `sim_data_` 令牌拉取物化并执行 `run`（越权请求未声明的其他 Blob 返回 403），`Evaluation` 终态后 `intermediate` 在 `blob_references` 获 `24h` 过期时间并可被既有 GC 清理；
  - `fail_fast_group` 跨节点早停：同组某单元 `FAILED` 时，其余 `Queued` 单元即时标 `Skipped`，已在另一节点执行的同组在途单元立即收到 `CancelWorkUnit`；
  - `ExecuteUnit` 发生断连重试后，最终 `Grade Report` 保留该单元真实 `dispatch_attempt = 2`（而非 `Aggregate` 的 `1`）与正确 `Stage` 级 `max(attempt_no)`；
  - `Panel` 在 `plan` 已完成或部分 `execute_unit` 已完成时重启，30 秒对账窗后无损续跑剩余单元并完成 `Aggregate`；
  - `ReportProgress` 经 `200ms` 合并与 `64KB` 硬上限送达 `Panel`，`GET /api/v1/evaluations/{id}` 返回按角色与可见性裁剪的 `live_progress` 且不产生额外数据库写盘；
  - 含 `staged_dag` 的单条/批量 `Rejudge` 与既有已评阅保护、`active_evaluation_id` 切换规则完全一致。
- **Go / Python 双 SDK 与 `plugin.oi_coding`**：
  - Go SDK 与 Python SDK 各自通过 `FakeHostService` 完整单测；
  - 真实 Python 参考外置插件接入 `Panel + Judge Node` 完成 `ValidateProblem`、`Plan → ExecuteUnit → Aggregate` 全链路测试；
  - `plugin.oi_coding` 覆盖 `c` / `cpp` / `python3`（含 `py_compile` 语法错判 CE）、`stdio` 与 `file` I/O、`extra_compile_files`、`forbid_pragma_optimize`、内置三类比对器、`testlib.h` SPJ（内置 `testlib.h` 自动注入 + 部分分）、双进程交互题、Subtask `min`/`sum`/依赖/早停、`x-student-visible` 隐藏测点路径裁剪及 `ValidateProblem` 缺文件拦截。

### 4. 先例（Prior Art）
- 本仓库 Slice 1 + Slice 2 已建立完整的测试基础设施与集成测试模式：`PanelHarness`（真实 PostgreSQL 16+ 隔离库 + 虚拟 `Clock` + 3 端口真实 `Panel`）、`NodeHarness`（真实 `Enroll` + `Connect` 双向流 `Judge Node`）、`FaultNode`（`NodeControlService` gRPC 故障注入客户端）以及架构守卫测试（`internal/archguard`）。
- 端到端走查原型（`.scratch/universal-assessment-platform/prototype-end-to-end-walkthrough.html`）中的场景 3（OI 编程题 `staged_dag` + Subtask + `fail_fast_group` 与 OI 交互题 `RunProcessGroup` + `exit_order`/`SIGPIPE`）直接作为本规格端到端验收的行为先例。

---

## Out of Scope

以下内容明确排除在本次 Slice 3 实现规格之外，留待后续切片：

- **Slice 4（Web SPA、沙箱 `Plugin UI Slot` 与可观测性产品化）**：TypeScript Web 前端 SPA 与 6 类原生内置 Widget、`/plugin-assets/` 静态托管与沙箱 `iframe` `MessageChannel` Bridge SDK（含交互回放器与波形查看器槽位及 5 秒超时降级）、SSE 实时进度推送端点、内置可视化运维页（5 类红灯面板）、完整低基数 Prometheus `/metrics` 指标体系、`Docker Compose` 一键交付包与可选 Caddy TLS 配置。
- **Slice 5（Tier 2 重型工具链与多机集群扩展）**：`S3` 兼容 `BlobStore` 与 Pre-signed URL 直传、远端 `Judge Node` 持久化多 GB CAS 磁盘缓存与双水位异步 LRU 淘汰、`PrefetchDataset` 预热执行、磁盘红线自动采集、裸机 `systemd` + Rootless Podman/`crun` + OverlayFS 防锁缓存、Verilog/Chisel 仿真题插件与 FST 波形查看器。
- **扩展语言运行时预装**：虽然 `plugin.oi_coding` 保留节点语言配置扩展点以支持后续零改代码接入 `java`（OpenJDK 21）、`kotlin` 等 ICPC 语言，但 Slice 3 不在默认测试镜像与 CI 中强制捆绑 JVM/Kotlin 运行时。
- **平台长期排除项**：多租户公有云 SaaS、重型教务集成、在线监考防作弊/代码查重、双评仲裁流水线、AI 主观题自动批改、ACM/IOI 竞赛实时榜单引擎、`Dataset` 级跨提交公共编译缓存（依 `FP-4` 留作 v2 优化）。

---

## Further Notes

- **Protobuf 演进与校验纪律**：虽然 Slice 3 对尚未落地的 `staged_dag` / `HostService` 占位字段执行了干净重构，但所有变更仍须通过 `buf lint` 与生成桩漂移检查（包含新增的 Python Protobuf/gRPC 桩生成），且不得破坏 Slice 1 + Slice 2 既有集成测试。
- **跨平台本地开发体验**：`Judge Node` 在生产与 Linux CI 上强制采用 Linux UDS 与真实 `criyle/go-judge` 边车；本地 Windows 开发环境通过进程内假 `go-judge` gRPC 服务端与兼容 UDS/本地回环的外置插件监督器保持 `.\scripts\check.ps1` 全绿，同时提供严格 Python 开关确保 CI 零遗漏。
- **无新增词汇表条目与 ADR**：Slice 3 全部领域概念均严格落在既有 `GLOSSARY.md` 词汇集合与 `ADR-0001` ～ `ADR-0010` 决策边界内，未引入需新立 ADR 的跨上下文不可逆架构变动。
