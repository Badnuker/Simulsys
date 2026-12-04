# Linux 沙箱隔离分层与执行原语设计

Type: grilling
Status: resolved
Blocked by: 01, 05

## Question

基于 [Linux 沙箱隔离与 OI 交互题/重型工具链运行方案调研](./01-research-linux-sandbox-and-interactive-judging.md) 与 [核心技术栈与 Problem Plugin 运行形态决策](./05-tech-stack-and-plugin-execution-model.md) 的结论，确定 `Judge Node` 向插件暴露的沙箱隔离分层与标准执行原语：

1. **隔离分层策略**：针对 4 类负载（轻量客观题、高精度 OI 编程题、OI 交互题、重型 Verilog/Chisel 工具链），分别采用何种隔离级别与底层沙箱引擎，做到轻量题零冗余开销、OI 题毫秒级精确计量、HDL 题可控多核与大内存运行？
2. **标准执行原语集合**：`Judge Node` 底座应当向 `Problem Plugin` 提供哪些声明式执行原语（例如：单进程受限执行 `RunProcess`、双进程双向管道互连 `RunInteractive`、编译/构建步骤 `RunBuild` 等），让插件作者无需直接操作底层 cgroups/namespaces/seccomp？
3. **Verilog/Chisel 特殊需求处理**：如何安全挂载只读工具链与依赖缓存（如 JVM/Coursier/Verilator 预编译库）、限制并发线程数与临时磁盘配额、并正确收集仿真日志/波形摘要？
4. **部署与权限边界**：单机裸机 Linux 与 Docker 容器内运行 `Judge Node` 时，沙箱所需的最小 Linux 权限集是什么，如何避免给整个节点赋予不必要的特权？

## Answer

新增领域术语（`Host Sandbox Broker`、`Sandbox Profile`、`Toolchain Image`）已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本架构决策已记录于 [ADR-0004](../../../docs/adr/0004-tiered-sandbox-isolation-and-execution-primitives.md)。

### 1. 三层隔离策略与插件抽象解耦

`Judge Node` 针对四类典型负载采用 **Tier 0 / Tier 1 / Tier 2 三层隔离模型**，插件调用 `Host Sandbox Broker` 时仅声明抽象 **`Sandbox Profile`**（`precision_sandbox` / `toolchain_container`）及可选 **`Toolchain Image`**，与底层具体沙箱引擎解耦：

- **Tier 0（无代码沙箱 / 纯插件内执行）**：用于轻量客观题（单选/多选/填空）、主观简答预检以及 `plan`/`aggregate` 编排步骤。直接运行在宿主监督器与进程级 cgroup 护栏管控的插件进程内，零沙箱启动开销（硬前提：不执行任何不可信用户代码）。
- **Tier 1（高精度轻量沙箱：`precision_sandbox`，底层绑定 `criyle/go-judge`）**：用于 OI 编程题（普通编译、编译期 `grader` 链接、测试点运行、SPJ）、OI 双进程交互题，以及轻量单线程工具（如小型 Icarus Verilog）。
- **Tier 2（重型工具链容器沙箱：`toolchain_container`，底层绑定 OCI 容器、优先 `crun` 运行时）**：用于 Verilator 多线程编译仿真、Chisel（JVM/Scala/Mill/sbt/`firtool`）及所有需要独立版本化工具链 Rootfs 的重型任务。

### 2. Host Sandbox Broker 标准执行原语集合

`Judge Node` 内部由唯一的 **`Host Sandbox Broker`** 经本地 UDS/gRPC 向 `Problem Plugin` 暴露 **2 个正交核心执行原语 + 1 组本地文件暂存句柄**：

- **`RunProcess`（单进程/单容器受限执行）**：通过 `sandbox_profile`、可选 `toolchain_image`、资源预算、环境变量与文件/产物映射，统一承载编译构建、普通测试点运行、SPJ、编译期 `grader` 链接与重型 HDL 单步构建/仿真。默认采用极简同步返回（保障毫秒级 OI 测点零流式开销），并提供可选的受限流式输出模式（`stream_output=true`，受总字节与速率上限约束）对接长耗时任务的实时 `LogChunk`。
- **`RunProcessGroup`（多进程独立沙箱 + 声明式管道拓扑）**：单次请求声明 `2..N` 个拥有独立沙箱、独立 cgroup 与独立资源限额的进程节点，通过 `pipe_mappings` 连接标准流（fd `0`/`1`）或自定义高编号 fd（兼顾 Codeforces 交互器与 CMS 通信题）。
  - **宿主原语层硬保证**：强制要求必填挂钟上限 `clock_limit`（受节点上限封顶）；任一关键进程提前退出或超限时，立即关闭对应管道写端向对端传递 `EOF`，给予其余进程可配短宽限期（默认 `2s`）输出裁决后，统一以 `cgroup.kill` 原子清空全部节点进程树；原样回传每个进程的 `exit_code`、`signal`、`oom_killed`、`ole`、精确计量指标与严格单调的 **`exit_order`**。
  - **插件层裁决职责**：宿主不越权做业务判题，交互题插件结合 `exit_order` 与双方状态裁决（例如用户程序 `exit_order=1` 崩溃导致交互器 `exit_order=2` 收到 `SIGPIPE` 不应误判 `SystemError`，同时规范交互器忽略 `SIGPIPE`）。
- **`StageFile` / `FileHandle`（任务级本地文件句柄）**：允许插件将编译产物或只读数据文件句柄化，在同批次（`case_batch`）几十个测试点间零拷贝复用（底层映射至 `go-judge` `fileId` 或容器只读挂载），随任务 Context 结束自动回收。

### 3. 资源计量红线与 Verilog/Chisel 特殊需求处理

- **Linux 内核与 cgroup v2 计量基线**：
  - 推荐宿主机 Linux 内核 **≥ 5.19**（同时具备 `cgroup.kill` 与 `memory.peak`）；生产模式强制开启 `go-judge -no-fallback` 禁止静默降级至粗糙 `rlimit`/`rusage`（仅开发/CI 显式开关允许降级并告警）。
  - 统一以 **cgroup v2 `memory.max` + `memory.peak`**（禁用 swap：`memory.swap.max=0`）为物理内存限额与峰值计量真源；**默认禁止施加紧绷 `RLIMIT_AS`**（防止误杀 JVM/Chisel 与现代编译器），仅在插件显式声明 `strict_address_space_limit=true` 时启用。
- **`Execution Class` 硬件绑定与预算注入**：
  - `isolated_single`：由 `Judge Node` 分配独占物理核心透传至 `go-judge` `cpuSetLimit`（交互题 pipe proxy 绑在独立管理核，不污染计量核），同时考核 `cpu_time_ns`（`cpu.stat`）与 `wall_time_ns`。
  - `heavy_parallel`：按获批 `(cpu_cores, memory_mb)` 施加 cgroup `cpu.max`/`cpuset` + `memory.max` + `pids.max`（默认放宽至 ≥256–512）硬上限，并**自动注入标准预算环境变量**（`SIMULSYS_CPU_CORES`、`SIMULSYS_MEMORY_MB`）供插件换算 Verilator `--build-jobs` 与 JVM `-Xmx`/`-XX:ActiveProcessorCount`，杜绝盲目 `-j$(nproc)` 引发 OOM。
- **重型 HDL 镜像供给、防锁缓存与大产物回收**：
  - **工具链镜像化（`Toolchain Image`）**：由管理员在重型节点预先拉取/构建不可变离线工具链镜像（含版本化 Verilator/JDK/Mill/sbt、预装 `firtool` 与 `CHISEL_FIRTOOL_PATH`、预热的基础 Coursier 依赖层），作为 `Node Capability`（`toolchain:<name>@<version>`）上报；运行期一律强制 `--network=none` + `COURSIER_MODE=offline` + `mill --no-server`。
  - **只读依赖缓存防锁冲突**：基础依赖固化在只读镜像层，借由任务临时可写层隔离 `.lock` 写入并随容器销毁；宿主机共享只读预热缓存/预编译库统一由 `Host Sandbox Broker` 通过 **OverlayFS（只读 `lowerdir` + 任务级临时 `upperdir`）** 挂载，既零污染又避免 `:ro` 锁文件失败。
  - **磁盘配额与 `ArtifactRef` 产物回收**：强制约束标准流字节上限（超限明确标为 `output_limit_exceeded`）、工作区/tmpfs 容量配额与 `--shm-size`（防无限 VCD 写爆磁盘）及单文件导出上限；完整仿真日志与波形（优先 FST 或截断周期 VCD）在任务退出后校验大小并写入内容寻址存储，仅向插件返回 `ArtifactRef` 与截断摘要。

### 4. 零信任沙箱基线与最小权限部署边界

- **沙箱进程解耦与特权收口**：
  - `go-judge` 始终作为**独立极简边车进程**运行（仅监听本地 UDS/回环），不以 Go 库内嵌进 `Judge Node` 主进程；`Judge Node` 主进程保持无内核沙箱特权运行。
  - Tier 2 容器运行时仅在启用重型能力的节点按需集成，纯轻量/OI 节点零容器运行时依赖。
- **沙箱内部统一零信任基线（Tier 1 & Tier 2 共同强制）**：一律断网（`--network=none` / 空 netns）、非 root 低权 UID/GID、`--cap-drop=ALL`、`no-new-privileges`；Seccomp 按层分级（Tier 1 严格 OJ 策略上报 `DangerousSyscall`，Tier 2 兼容 JVM/编译器的 OCI 默认策略）；严禁挂载宿主机敏感路径、容器 socket、插件 UDS 或其他任务目录。
- **两档部署权限边界与硬红线**：
  - **生产隔离档（裸机 / 独立 VM，推荐）**：`Judge Node` 以普通非特权系统用户运行；`go-judge` 为独立 systemd 服务并通过 systemd 委派 cgroup v2 子树（开启 `-no-fallback`）；重型节点优先 **Rootless Podman (`crun`)** 或在独立 VM 内将容器引擎 socket 仅授权给受控 `Judge Node` 用户组。
  - **单机 `docker compose` 体验档**：`go-judge` 以独立 sidecar 容器运行（允许标准特权或最小能力集 + `--cgroupns=private`，**硬红线：绝对禁止 `--cgroupns=host` 与 `CAP_SYS_ADMIN` 组合**）；`Panel` 与 `Judge Node` 容器保持非特权运行；如需单机支持 Tier 2，仅由受信任 `Judge Node` 经受控容器 socket 创建带上述零信任基线的同级任务容器，绝不向任何任务容器暴露 socket。
