# 核心技术栈与 Problem Plugin 运行形态决策

Type: grilling
Status: resolved
Blocked by: 02, 03

## Question

结合 [跨语言插件架构与结构化通信方案调研](./02-research-plugin-ipc-and-runtime-models.md) 与 [主流测评平台协议与分布式架构调研](./03-research-existing-judge-and-assessment-architectures.md) 的事实结论，敲定平台底座选型与插件运行形态：

1. **核心技术栈**：`Panel` 与 `Judge Node` 分别采用什么语言与运行时栈（是否同语言以降低单机部署和公共协议维护成本），以及是否构成需要记录 ADR 的不可逆架构决策。
2. **Problem Plugin 物理运行形态**：插件采用何种执行形态（例如：进程外 RPC 插件、OCI 容器插件、进程内原生 SDK、或“协议层语言无关 + 官方提供主力语言 SDK”的混合模式）？
3. **双端分布与部署模型**：一个 `Problem Plugin` 的元数据/Schema/校验逻辑在 `Panel` 侧如何加载，其评测执行器在 `Judge Node` 侧如何安装、声明能力版本，以及两者版本不匹配时的兼容与降级策略。
4. **崩溃与故障隔离**：插件异常退出、死循环或返回非法结构化消息时，`Panel` 与 `Judge Node` 如何保证主进程稳定并将故障隔离在单次评测任务内。

## Answer

新领域术语已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本架构取舍已记录于 [ADR-0002](../../../docs/adr/0002-tech-stack-and-plugin-execution-model.md)。

### 1. 核心技术栈

- **`Panel` 后端与 `Judge Node` 统一采用 Go**：与已选 Tier 1 沙箱 `criyle/go-judge`、Linux cgroups/UDS/Docker SDK 及 gRPC 生态同栈；双端共享 Protobuf 契约与领域类型，单静态二进制极利好自托管单机轻量化一键部署与低内存占用。
- **Web 前端采用 TypeScript SPA**：与控制面通过结构化 API 及 JSON Schema 驱动解耦，单机部署时可由 `Panel` 二进制直接内嵌静态资源托管。
- **ADR 记录**：技术栈、插件运行形态与控制面零插件代码执行边界属于高转换成本的不可逆决策，已沉淀为 [ADR-0002](../../../docs/adr/0002-tech-stack-and-plugin-execution-model.md)。

### 2. `Problem Plugin` 物理运行形态

- **外置/重型插件（主运行形态）**：采用**进程外常驻 gRPC + Protobuf over Linux Unix Domain Socket（UDS）**，协议层完全语言无关，官方首期优先提供 **Go 与 Python SDK**。
  - **Host Sandbox Broker 分层**：插件专注题型语义、任务拆分（Stage DAG）与评分聚合，需要运行不可信用户代码或 Verilog/Chisel 等重型工具链时，统一回调 `Judge Node` 暴露的宿主沙箱服务，插件自身不嵌套创建沙箱。
  - **OCI 定位**：不将 OCI 容器作为所有 `Problem Plugin` 的强制运行时，仅作为可选的**工具链 Rootfs 镜像**或 **`Plugin Package` 分发载体**。
- **内置极简题型（同契约静态内置）**：静态客观题（单选/多选/填空）与基础主观挂起题在 `Judge Node` 内以 Go 编译期静态实现，严格复用同一套 Protobuf Service 契约与 `Plugin Manifest`（调用层统一包裹 `recover()` 与超时控制，异常仅转为单次 `Evaluation` 的 `SystemError`）；支持管理员按 `plugin_id` 禁用内置实现并替换为外置进程插件。

### 3. 双端分布、安装与版本兼容模型

- **控制面纯声明式真源（`Panel` 永不执行插件后端代码）**：
  - 每个 `Problem Plugin` 以统一的 **`Plugin Package`**（标准归档/目录结构，兼容 OCI Artifact 分发）交付，包含声明式 **`Plugin Manifest`**（插件 ID、SemVer 版本、题目配置/作答载荷/反馈扩展 JSON Schema、所需 `Node Capability`、可选前端静态资产）与执行器定义。
  - 管理员在 `Panel` 注册导入包时，`Panel` 仅解析持久化静态 `Plugin Manifest` 与前端静态资产（及包摘要），利用通用 JSON Schema 引擎完成出题表单渲染、基础配置校验与提交结构校验；需要执行题型代码的深度校验（如数据包完整性校验）统一作为轻量任务下发至 `Judge Node` 执行。
- **双端显式审核安装与能力上报**：
  - 管理员在目标 `Judge Node` 的插件目录（如 `plugins.d/`）显式安装并启用执行器（重启或显式管理命令重载；单机部署时 `Panel` 与本地 `Judge Node` 可直接共享同一插件目录）。
  - **不做 `Panel` 自动向 `Judge Node` 远程热推送任意可执行二进制**，消除控制面受陷导致的集群 RCE 分发面，并兼容异构依赖运行时（Python venv / JVM 等）。
  - `Judge Node` 建连与心跳时上报本机已激活的 `(plugin_id, plugin_version, plugin_api_version)` 及工具链 **`Node Capability`** 清单。
- **版本绑定、兼容与降级策略**：
  - **`Problem Revision` 绑定与 SemVer 匹配**：每条 `Problem Revision` 固化发布时的 `(plugin_id, plugin_version)`，默认调度兼容规则为 SemVer `^major.minor.0`（同 `major` 且节点插件版本 `≥` 发布 `minor`）；`Judge Node` 支持按 `(plugin_id, major_version)` 并存多个主版本实例以平滑过渡破坏性升级。
  - **无匹配在线节点时的降级**：出题/发布期允许保存发布并显示明确告警；提交期允许交卷并使 `Evaluation` 保持 `Pending`（附带等待匹配节点原因），避免节点短暂维护造成误拒，同时配合可配置的无节点排队超时阈值，超期按策略转 `Failed (SystemError)` 并触发运维告警。
  - **宿主-插件协议协商**：插件启动握手时校验 `plugin_api_version`（主版本精确匹配、Proto 字段仅增量向后兼容），不匹配则标为 `Incompatible` 拒绝激活，不影响同节点其他插件运行。

### 4. 崩溃与故障隔离机制

- **常驻多路复用与资源护栏**：`Judge Node` 为每个启用的外置 `(plugin_id, major_version)` 维护 1 个受监管常驻子进程（独立 UDS、gRPC HTTP/2 原生多路复用并发请求、可配置最大并发上限及独立进程组/可选 cgroup 内存 CPU 护栏）。
- **超时取消与沙箱孤儿回收**：宿主对所有插件 RPC 强制加 Deadline（短周期 `Plan`/`Validate`/`Aggregate` 与长周期编排分别限时）；超时触发 gRPC Cancellation，插件无响应则在宽限期后由监督器强杀重启；该任务经 Host Sandbox Broker 派发的所有底层沙箱进程均绑定单次任务 Context，由宿主独立执行 `cgroup.kill` 原子清理，杜绝孤儿进程泄露。
- **崩溃隔离与熔断保护**：插件进程崩溃绝不波及 `Judge Node` 主进程或其他插件，仅影响该插件当前在途请求（走单次 `Evaluation` 内部重试预算或归因 `SystemError`）；监督器按指数退避重启并通过 `grpc.health.v1.Health` 探活，短时间连续崩溃超阈值时自动置为**熔断隔离态（`Unhealthy`）**并立即向 `Panel` 摘除能力上报，防止雪崩吃单。
- **双端输出不变量强校验**：`Judge Node` 回传前与 `Panel` 落库前均对插件返回的结构化结果做强契约校验（`normalized_score ∈ [0, 1]`、合法 `Verdict` 枚举、引用的 `Stage`/`Case Run` ID 有效、禁止越界文件路径）；任何非法响应直接拒绝并归因为该次 `Evaluation` 的 `SystemError`（留存完整诊断日志供排查）。
