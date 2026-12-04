# 跨语言插件架构与结构化通信方案调研

> 对应票据：[02-research-plugin-ipc-and-runtime-models.md](../issues/02-research-plugin-ipc-and-runtime-models.md)
> 适用范围：Universal Assessment Platform 中 `Panel` / `Judge Node` 对管理员审核安装（受信任扩展）的 `Problem Plugin` 的运行形态、进程间通信（IPC）协议、重型工具链编排与单机一键部署权衡。

---

## 调研结论速览（Executive Summary）

结合本平台核心约束——**Linux `Judge Node`**、**管理员审核安装（受信任代码/扩展）**、**全题型统一经结构化协议下发**（涵盖客观题、主观简答挂起、OI 编程/交互题、Verilog/Chisel 重型工具链）、**结构化并行拆分与实时流式回报**，以及**单机一键部署 `Panel` + `Judge Node` 且可横向挂载异构节点**：

1. **首选主架构：进程外 gRPC + Protobuf（Linux 上基于 Unix Domain Socket，跨机/调试兼容 TCP）**。可借鉴 HashiCorp `go-plugin` 的**启动握手 + gRPC Health Checking + 协议版本协商**模式，但建议直接采用标准 Protobuf 双向流与自定义宿主回调服务（避免强绑 Go 宿主及非 Go 语言手工实现 `GRPCBroker` 的高门槛），并用 `buf breaking` 保证跨版本线协议兼容。
2. **重型工具链与沙箱交互的关键架构原则：插件编排与沙箱执行解耦（Host Sandbox Broker 模式）**。`Problem Plugin` 不应自己做容器嵌套（DinD），而应通过 `Judge Node` 提供的结构化能力接口（传递测试数据只读路径/句柄、请求沙箱执行、流式接收子任务状态）驱动本地 Linux 沙箱与 Verilog/Chisel 工具链。
3. **WebAssembly（Component Model / WIT / Extism）当前不适合作为本平台主插件运行时**。WASI 0.2 刻意禁止任意子进程 `exec`/`fork`，且受限于同步 `wasi:io/poll` 的跨组件流式组合瓶颈（“Sandwich Problem”，需等 WASI 0.3 原生 `async`/`stream<T>` 成熟）；Extism 采用同步 bytes-in/bytes-out 模型且缺乏原生流式与完整 Python/JVM PDK 生态。WASM 更适合未来承载“轻量纯逻辑/半受信任评分脚本或前后端同构 Schema 校验”。
4. **OCI 容器化插件适合作为“可选分发/工具链环境封装”，不宜强制作为所有 `Problem Plugin` 的运行时**。强制容器化插件会在单机一键部署（尤其是 `Panel` + `Judge Node` 本身也用容器部署时）引入容器守护进程强依赖，并在 `Problem Plugin` 编排 Linux 沙箱时触发 cgroups v2 单写者委派与 `userns` UID 映射的嵌套复杂度。
5. **进程内原生动态库 SDK（如 Go `plugin`、Rust `cdylib`、JVM `ServiceLoader`）不适合作为外部跨语言插件方案**。其存在单语言锁死、无崩溃隔离（一次 panic/segfault/OOM 即可拖垮整个 `Judge Node`）及 ABI/依赖版本强耦合缺陷（Go `plugin` 甚至无法卸载）。但对于平台**随主程序编译期内置**的极简基础题型，可在同一 Protobuf 契约下提供内置实现以降低默认部署复杂度。

### 四类主流插件架构综合对比矩阵

| 评估维度 | 进程外 RPC：gRPC + Protobuf（UDS / `go-plugin` 模式） | 进程外 RPC：JSON-RPC 2.0（stdio / UDS） | WebAssembly（Component Model / WIT / Extism） | OCI 容器化插件（Docker / Podman / containerd） | 进程内原生 SDK（Go `plugin` / Rust ABI / JVM） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **多语言支持（Go/Rust/Py/TS/JVM）** | **极强**：5 类语言均有官方/主流 gRPC 实现与强类型 `.proto` 代码生成 | **强**：任意语言可读写 JSON，但无原生 IDL，需额外叠加 JSON Schema | **参差不齐**：Rust 一等公民；Go 依赖 TinyGo；Python/JS 体积与冷启动重；JVM 生态薄弱 | **极强**：完全语言无关，自带全部运行时依赖 | **单语言锁死**：仅限宿主同语言（跨语言需退化为 C-ABI/FFI） |
| **系统能力与重型工具链（OI / Verilog / Chisel）** | **极佳**：原生 Linux 进程，可直接访问只读路径或通过双向流调用 `Judge Node` 沙箱与本地工具链 | **良好**：原生 Linux 进程，但大块二进制/日志传输需 Base64 编码，效率低 | **受限**：WASI 0.2 禁止任意 `exec`/`fork`；重型原生工具链必须全部外置并经 Host Function 代理 | **双刃剑**：打包工具链最省心，但插件内再启沙箱面临 DinD + cgroups v2 + `userns` 嵌套难题 | **极佳（但危险）**：零开销直调系统，但无隔离边界，CGO/本地库崩溃直击宿主 |
| **结构化流式、并发、超时取消与崩溃隔离** | **极强**：原生 4 种流式 RPC、HTTP/2 多路复用、内置 Deadline 传播与 Cancellation；OS 进程崩溃隔离 | **中等**：无原生流式与取消（需仿 LSP `$/cancelRequest` + 通知）；`stdout` 极易被日志污染；OS 进程隔离 | **较弱**：WASI 0.2 异步流受限（WASI 0.3 演进中）；Extism 无原生流式且难中断阻塞 WASI 调用；内存级 trap 隔离 | **强（依赖内部 IPC）**：OS/cgroup 强隔离；但通信仍需叠加 gRPC/HTTP，短生命周期容器冷启动开销高 | **极差**：无崩溃隔离、无独立内存边界；Go `plugin` 不可卸载导致内存持续增长 |
| **版本兼容与单机一键部署复杂度** | **优**：Protobuf 字段编号天然支持前后兼容 + `buf breaking`；单机无需容器守护进程 | **良**：JSON 易读易调试，但弱类型演进缺乏强制契约校验；单机部署极简 | **分发极简**：单 `.wasm` 文件跨平台；但需要嵌入 Wasmtime/Extism 运行时，且不含重型工具链 | **单机复杂度高**：强依赖宿主机容器引擎；若平台自身容器化则触发 DinD/socket 挂载复杂度 | **升级最差**：Go 要求工具链与传递依赖完全一致；Rust 默认无稳定 ABI；升级常需重启宿主 |

---

## 一、多语言生态与开发者体验

本节围绕插件开发者使用 **Go、Rust、Python、TypeScript 及 JVM（Java/Kotlin/Scala）** 编写 `Problem Plugin` 时的上手成本、类型安全与调试体验进行核查。

### 1. 进程外 RPC 插件

#### 1.1 gRPC + Protocol Buffers（原生模式 & `go-plugin` 模式）
* **官方多语言生态**：gRPC 官方直接维护或主推覆盖 **Go、Rust（生态主流为 `tonic`，亦列入 gRPC 官方语言生态）、Python（`grpcio`）、Node.js/TypeScript（`@grpc/grpc-js`）、Java/Kotlin** 等十余种语言的契约优先（contract-first）工具链（来源：[gRPC Supported Languages](https://grpc.io/docs/languages/)、[gRPC Core Concepts](https://grpc.io/docs/what-is-grpc/core-concepts/)）。
* **类型安全与上手成本**：所有接口、请求/响应消息、错误细节均在 `.proto` 文件中声明，通过 `protoc` 或 `buf generate` 自动生成各语言的强类型 Stub 与数据模型。对不熟悉 Protobuf 的开发者有一定初始学习成本，但平台可以通过**发布预生成的各语言 SDK 包**（例如 `@uap/plugin-sdk`、`uap-plugin-py`、`uap-plugin-go`）将开发者成本降至“实现几个接口函数”。
* **HashiCorp `go-plugin` 的非 Go 体验边界**：`hashicorp/go-plugin` 在 Terraform、Vault、Packer、Nomad 中经受了大规模生产验证，支持通过 gRPC 编写非 Go 插件（官方提供 Python 示例，见 [hashicorp/go-plugin: Writing Non-Go Plugins](https://github.com/hashicorp/go-plugin/blob/main/docs/guide-plugin-write-non-go.md)）。但其设计以 Go 为一等公民：非 Go 插件无法直接使用 `go-plugin` 的自动化框架，必须**手动**完成四件事：（1）校验 Magic Cookie 环境变量；（2）启动本地 gRPC Server；（3）注册标准 `grpc.health.v1.Health` 服务并将 `"plugin"` 状态设为 `SERVING`；（4）向 `stdout` 打印并 flush 固定握手行 `CORE-PROTOCOL-VERSION|APP-PROTOCOL-VERSION|NETWORK-TYPE|NETWORK-ADDR|PROTOCOL`（例如 `1|1|unix|/tmp/plugin.sock|grpc`）。若涉及宿主回调，非 Go 插件还需手动实现 `GRPCBroker`（`grpc_broker.proto` 的 `StartStream`）多路复用协议（来源：[hashicorp/go-plugin Internals](https://github.com/hashicorp/go-plugin/blob/main/docs/internals.md)、[hashicorp/go-plugin Non-Go Guide](https://github.com/hashicorp/go-plugin/blob/main/docs/guide-plugin-write-non-go.md)）。
* **调试体验**：独立进程可直接挂载各语言原生调试器（Delve、LLDB/GDB、debugpy、Node Inspector、JDWP）；若配合 `Connect`（[connectrpc.com](https://connectrpc.com/)）或 gRPC reflection / `grpcurl`，还可用常规命令行/HTTP 工具直接测试插件接口。

#### 1.2 JSON-RPC 2.0（over stdio / Unix Domain Socket）
* **多语言上手成本极低**：JSON-RPC 2.0 规范非常精简，仅定义 Request、Response、Notification（省略 `id`）与 Error 对象（标准错误码 `-32700` 至 `-32603`）（来源：[JSON-RPC 2.0 Specification](https://www.jsonrpc.org/specification)）。Go、Rust、Python、TypeScript、JVM 几乎无需重型依赖即可解析 JSON。
* **类型安全短板**：JSON-RPC 2.0 本身**不包含 IDL 或 Schema 机制**。像 LSP（Language Server Protocol）与 MCP（Model Context Protocol）都必须在外层额外维护 TypeScript/JSON Schema 规范来约束字段类型（来源：[LSP 3.17 Specification](https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/)、[MCP Transports Specification](https://modelcontextprotocol.io/specification/2025-03-26/basic/transports)）。跨 5 种语言维护强类型 SDK 时，最终仍需引入代码生成工具，抵消了“免 IDL”的初期优势。
* **stdio 调试陷阱（Stdout 污染）**：MCP 官方 `stdio` 传输规范明确规定，消息以换行符 `\n` 分隔且不得包含内嵌换行，**插件进程（含其依赖的任何第三方库）向 `stdout` 打印的任何调试日志或意外输出都会立即破坏 JSON-RPC 帧流**，所有日志必须严格重定向至 `stderr`（来源：[MCP Transports Specification](https://modelcontextprotocol.io/specification/2025-03-26/basic/transports)）。在 Python/JVM 生态（尤其是调用第三方测试框架或 Chisel/SBT 工具库时），隐式 `stdout` 输出是极常见故障源。

### 2. WebAssembly 插件（Component Model / WIT 与 Extism）

#### 2.1 WebAssembly Component Model + WIT + WASI 0.2
* **WIT 强类型契约**：WIT（WebAssembly Interface Types）提供语言无关的高层类型（`record`、`variant`、`list`、`string`、`result`、`resource`）与 `interface`/`world` 组合模型，避免手写底层线性内存胶水代码（来源：[Bytecode Alliance: The WebAssembly Component Model - WIT](https://component-model.bytecodealliance.org/design/wit.html)、[WASI.dev](https://wasi.dev/)）。
* **多语言成熟度高度不均**：
  * **Rust**：一等公民，原生 `wasm32-wasip2` 目标与 `wit-bindgen` / `cargo-component` 体验最成熟（来源：[Component Model Language Support](https://component-model.bytecodealliance.org/language-support.html)）。
  * **Go**：依赖 **TinyGo**（v0.34+ 配合 `wit-bindgen-go` 与 `go.bytecodealliance.org`）或社区适配工具；TinyGo 对 Go 标准库（反射、部分网络/并发特性）存在子集限制，将 goroutine/channel 映射到 WASI 0.2 组件边界时需遵循 reactor 模型限制（来源：[TinyGo WASI Documentation](https://tinygo.org/docs/guides/webassembly/wasi/)、[Bytecode Alliance Go WIT Packages](https://pkg.go.dev/go.bytecodealliance.org/wit)）。
  * **Python**：通过 `componentize-py` 将 CPython 解释器整体打包进 `.wasm` 组件，带来显著的产物体积膨胀与冷启动初始化开销，且不支持依赖本地 C 扩展的常规 Python 包（如 `numpy`、`scipy` 或原生 C 绑定），异步模型与 `asyncio` 需额外适配（来源：[Component Model Language Support](https://component-model.bytecodealliance.org/language-support.html)）。
  * **JavaScript / TypeScript**：通过 Bytecode Alliance `jco` 工具链构建与转译，内嵌 JS 引擎（如 SpiderMonkey/StarlingMonkey），但 Node.js 原生模块生态不可直接使用。
  * **JVM（Java / Kotlin / Scala）**：Component Model 生态最为薄弱；JVM 庞大的运行时、GC 及多线程阻塞模型与单线程轻量化 Wasm 组件模型存在根本冲突，缺乏像 Rust 那样开箱即用的标准工业级 WASI 0.2 工具链（常需实验性 TeaVM 或有限子集 AOT 转换）。

#### 2.2 Extism
* **架构特点**：核心运行时以 Rust 编写（底层封装 Wasmtime 等引擎），通过稳定 C API（`extism.h`）向 Go、Rust、Python、Node.js、Java、.NET 等提供 Host SDK；插件侧提供 PDK（Plug-in Development Kit），涵盖 Rust、Go（TinyGo）、JS/TS（QuickJS-ng）、C、Zig、.NET、Haskell 等（来源：[Extism Concepts](https://extism.org/docs/concepts/pdk/)、[Extism Runtime Architecture](https://extism.org/docs/overview/)）。
* **类型安全与语言短板**：Extism 本质采用极简的 **Bytes-In / Bytes-Out** 模型，不含类似 Protobuf 或 WIT 的原生 RPC/IDL（复杂结构需插件与宿主自行约定 JSON/Protobuf/MessagePack 编解码）（来源：[Extism PDK Documentation](https://extism.org/docs/concepts/pdk/)）。同时，Python PDK 需打包解释器导致体积庞大，**Java/JVM 侧缺少成熟的一等公民 PDK**（Java 主要作为 Host SDK 使用而非 Guest 插件语言）。
* **调试体验（WASM 共性痛点）**：跨语言 Wasm 源码级断点调试、性能剖析与堆栈还原仍远不如原生进程成熟，对普通高校助教或课程插件开发者存在明显门槛。

### 3. OCI 容器化插件
* **多语言体验**：完全语言无关，开发者可以使用任意版本的 Go、Rust、Python（含全部 C 扩展）、Node.js、JDK/Scala/SBT，以及任何原生 Linux 命令行工具。
* **开发与调试成本**：类型安全取决于容器内部采用的通信协议（如 gRPC/HTTP）；本地迭代需要编写 `Dockerfile`、重建镜像或配置 bind mount，开发回环（edit-run-debug）较直接运行本地进程更重。

### 4. 进程内原生 SDK
* **单语言锁死**：直接限定所有 `Problem Plugin` 必须使用宿主同一种语言编写（如 Go 宿主只能用 Go、JVM 宿主只能用 JVM 语言）。
* **严苛的 ABI 与工具链约束**：
  * **Go `plugin` 包**：官方明确声明仅支持 Linux、FreeBSD、macOS（不支持 Windows），且要求宿主与插件使用**完全一致的 Go 工具链版本、构建标签（build tags）以及精确一致的传递依赖版本**，否则在 `plugin.Open` 时直接报错或崩溃；同时 race detector 对插件支持很差（来源：[Go Standard Library `package plugin`](https://pkg.go.dev/plugin)）。
  * **Rust 动态库**：《The Rust Reference》明确规定默认 `#[repr(Rust)]` 布局未指定且每次编译都可能变化，Rust **没有稳定的语言级 ABI**；跨动态库边界必须退化为 `#[repr(C)]` + `extern "C"` 或引入 `abi_stable` 等复杂封装（来源：[The Rust Reference: Type Layout](https://doc.rust-lang.org/reference/type-layout.html)）。
  * **JVM `ServiceLoader`**：依赖 `META-INF/services/` 与自定义 `URLClassLoader` 实现依赖隔离；若 API 接口未严格由父 ClassLoader 加载，极易触发 `ClassCastException`（来源：[Oracle Java `ServiceLoader` Documentation](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/util/ServiceLoader.html)）。

---

## 二、系统能力与重型工具链交互

本平台明确需要支持四类差异极大的代表性题型：轻量客观题、主观简答题、**OI 编程与 OI 交互题**（需在本地 Linux 沙箱内编译运行用户代码及交互器/链接库），以及 **Verilog / Chisel**（需调用 Verilator、Icarus Verilog、Yosys、SBT/Mill + JVM 编译器，并可能生成大体积波形文件）。

这里存在一个决定成败的架构分界：**`Problem Plugin` 是“自己直接拉起子进程/沙箱”，还是“通过宿主（`Judge Node`）暴露的沙箱原语编排执行”？**

### 1. 进程外 RPC 插件（gRPC / JSON-RPC）
* **原生系统能力与零嵌套摩擦**：插件作为普通 Linux 进程运行在 `Judge Node` 同机（同命名空间或受控目录权限下），可直接读取 `Judge Node` 同步缓存后的只读测试数据路径（传递文件路径而非拷贝 GB 级二进制数据），也可通过结构化 RPC 回调 `Judge Node` 的**本地沙箱执行服务**（Sandbox Broker）。
* **重型工具链编排**：
  * 对 **OI 编程/交互题**：`Problem Plugin` 决定编译参数、是否启用交互器管道、按测试点/Subtask 生成执行计划，再经由 gRPC 流式调用 `Judge Node` 的 Linux 沙箱执行器（由沙箱隔离不受信任的学生代码），插件只读取受限大小的输出/退出码/资源统计并计算得分。
  * 对 **Verilog / Chisel**：`Problem Plugin` 声明所需节点能力标签（如 `toolchain:verilator-5`、`toolchain:chisel-sbt`），`Panel` 将任务路由至具备对应工具链的异构 `Judge Node`；插件既可在沙箱内驱动 Verilator 仿真，也可安全调用受信任的宿主机/只读挂载工具链目录，无须引入容器嵌套。
* **gRPC vs JSON-RPC 在数据传递上的差异**：两者均可传递本地文件路径（Zero-copy）；但当需要传递二进制中间产物、压缩日志或结构化采样波形片段时，Protobuf 原生支持 `bytes` 字段，无需像 JSON-RPC 那样进行 Base64 膨胀与编解码开销。

### 2. WebAssembly 插件（Component Model / WIT / Extism）
* **根本能力限制——无原生 `exec`/`fork`**：WASI 采用基于能力（capability-based）的强安全模型。在 WASI 0.2（Preview 2）标准 `world`（如 `wasi:cli/command`）中，**不支持在沙箱内直接派生任意宿主机原生子进程（`exec`/`fork`）**（来源：[WASI.dev](https://wasi.dev/)）。Wasm 插件无法直接运行 `g++`、`verilator`、`iverilog`、`sbt` 或直接调用 Linux `clone`/`seccomp`/`cgroups` 系统调用。
* **文件系统与主机代理**：
  * WASI 支持预打开目录（preopened directories）授予只读文件访问，可让插件读取测试数据文件；
  * 但**一切沙箱调用与重型工具链执行必须完全抽离为自定义 Host WIT Interface（Component Model）或 Host Functions（Extism）**（来源：[Extism Host Functions](https://extism.org/docs/concepts/host-functions/)）。
* **对本平台的实际约束**：如果一个 Chisel/Python 数据分析类 `Problem Plugin` 希望在插件自身逻辑里使用原生库（如 `numpy`、特定解析器或 JVM 生态库）来做测试点校验（Special Judge / 输出解析），WASM 会成为硬性障碍；而且所有宿主机能力边界都必须提前固化进 WIT/Host Function，插件灵活性明显弱于管理员审核后的受信任原生进程。

### 3. OCI 容器化插件
* **重型工具链打包优势**：OCI 镜像（[OCI Image Spec](https://github.com/opencontainers/image-spec)）天然适合把 Verilator、Icarus Verilog、JDK、SBT/Mill、Python 科学计算依赖全部固化进不可变文件系统层，彻底消除“节点环境缺依赖”问题。
* **嵌套沙箱的内核级痛点（关键风险）**：当 `Problem Plugin` 自身运行在一个 OCI 容器内，而又需要为**不受信任的学生代码**拉起 Linux 沙箱（namespace / seccomp / cgroups v2 资源限额）时，会触发严重的嵌套隔离问题（来源：[OCI Runtime Specification](https://github.com/opencontainers/runtime-spec)）：
  1. **cgroups v2 单写者委派约束**：cgroups v2 要求每个子树仅有一个写者，内层沙箱若要配置 `cpu`/`memory` 限额，外层容器必须获得宿主委派的 cgroup 子树所有权（`cgroup.subtree_control`）。
  2. **User Namespace（`userns`）UID 映射冲突**：在非特权 `userns` 容器中，容器内 UID 0 映射到宿主非特权 UID（如 100000），而宿主机 `/sys/fs/cgroup` 由真实 root 拥有，导致内层无法写入 `cgroup.procs`，除非依赖 Linux 5.12+ ID-mapped mounts（`MOUNT_ATTR_IDMAP`）、自定义 OCI pre-start hook 或 Rootless Podman/`crun` 特殊配置；若退而使用 `--privileged` 则直接击穿隔离边界。
  3. **Bind Mount 路径与权限对齐**：将测试数据卷挂入插件容器、再由插件容器挂入内层学生沙箱时，极易产生宿主机路径与容器内路径不一致及文件属主错配。
* **结论**：OCI 容器更适合作为**`Judge Node` 底层沙箱的 Rootfs / 工具链环境镜像**（由 `Judge Node` 统一直接调用底层沙箱运行），而不是让“容器化的插件自己再去嵌套启动沙箱”。

### 4. 进程内原生 SDK
* 拥有与 `Judge Node` 完全等同的操作系统权限，可直接调用本地沙箱接口与共享内存数据结构，开销最低；但一旦插件调用第三方 C/C++ 工具库（CGO/JNI）出现内存越界或句柄泄漏，会直接污染并破坏整个 `Judge Node` 进程。

---

## 三、结构化流式通信与并发能力

本平台要求支持：**结构化任务拆分（如按测试点/Subtask 拆分）、多线程或多节点并行子任务回报、实时进度流（评测状态逐点推送）、超时取消（Cancellation）以及插件进程崩溃隔离**。

### 1. gRPC（HTTP/2 over Unix Domain Socket / TCP）
* **原生四种 RPC 与多路复用**：基于 HTTP/2，单条连接即可并发多路复用大量 RPC，原生支持 **Unary、Server Streaming、Client Streaming、Bidirectional Streaming**（来源：[gRPC Core Concepts](https://grpc.io/docs/what-is-grpc/core-concepts/)）。
  * **适配任务拆分与实时流**：`Judge Node` 与 `Problem Plugin` 之间可通过 **Bidirectional Streaming**（或 Server Streaming 返回结构化 `ProgressEvent` / `SubtaskResult`）实时回报每个测试点的编译状态、并行执行进度与最终判分；同一插件常驻进程可同时处理多个提交并发（无需每次提交冷启动进程）。
* **原生 Deadlines 与 Cancellation**：
  * gRPC 内置 **Deadlines**（超期返回 `DEADLINE_EXCEEDED`），且在跨服务调用链中会自动将绝对截止时间转换为相对剩余时间向下游传播，避免时钟偏移问题（来源：[gRPC Deadlines](https://grpc.io/docs/guides/deadlines/)）。
  * 客户端发起 **Cancellation** 时，服务端上下文会立即收到取消信号；各语言服务端处理函数通过监听 context/cancel 事件及时终止子任务并回收沙箱进程（来源：[gRPC Cancellation](https://grpc.io/docs/guides/cancellation/)）。
* **Linux 本地高性能传输（UDS）**：gRPC 各主流实现（`grpc-go`、`grpcio`、`@grpc/grpc-js`、`tonic`+`tokio::net::UnixListener`）在 Linux 上均支持 **Unix Domain Socket（`unix:///path/to/plugin.sock`）**，绕过 TCP/IP 协议栈且可通过文件权限（`0600`）天然控制本机访问权限（来源：[gRPC Naming / `unix:` Scheme](https://github.com/grpc/grpc/blob/master/doc/naming.md)）。（注：本平台 `Judge Node` 目标运行环境已确定为 Linux，天然避开了 Windows 缺乏标准 `unix:` 支持需回退 Named Pipes/TCP 的分歧。）
* **崩溃隔离与恢复**：插件作为独立 OS 进程运行，其未捕获异常、段错误或 OOM 仅导致该插件进程退出，宿主侧活跃 RPC 立即收到断连/EOF 错误，**不会影响 `Panel` 或 `Judge Node` 主进程**。需注意：如 `hashicorp/go-plugin` 架构所示，底层库本身通常**不自动重启崩溃插件**，需要 `Judge Node` 的插件管理器（Supervisor）统一负责健康检查、清理残留 `.sock` 文件、标记失败任务并按策略拉起新进程（来源：[hashicorp/go-plugin Internals](https://github.com/hashicorp/go-plugin/blob/main/docs/internals.md)）。

### 2. JSON-RPC 2.0（over stdio / UDS）
* **流式与并发**：JSON-RPC 2.0 支持在单条连接上通过 `id` 交错发送多个并发请求，并通过无 `id` 的 Notification 模拟服务端进度推送（如 LSP/MCP 的进度通知模式）（来源：[JSON-RPC 2.0 Specification](https://www.jsonrpc.org/specification)、[MCP Transports Specification](https://modelcontextprotocol.io/specification/2025-03-26/basic/transports)）。但规范本身**不提供原生流式背压（Flow Control）**，大流量日志推送容易阻塞管道。
* **超时取消**：JSON-RPC 2.0 **无内置取消原语**，必须像 LSP 一样在应用层自行约定异步取消通知（如 `$/cancelRequest` 携带目标 `id`），并要求每个语言的插件 SDK 手动实现请求表追踪与取消传播（来源：[LSP 3.17 Specification](https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/)）。
* **崩溃隔离**：同样具备独立 OS 进程隔离；但基于 `stdio` 时单进程往往只服务单一管道，并发扩展性与多连接管理不如 UDS 上的 HTTP/2 多路复用清晰。

### 3. WebAssembly（Component Model & Extism）
* **WASI 0.2 异步流局限（Sandwich Problem）**：WASI 0.2 通过 `wasi:io` 的 `input-stream` / `output-stream` / `pollable` 提供底层非阻塞轮询，但存在著名的 **“Sandwich Problem”**——当多层组件组合（`Host → Component A → Component B → Host`）时，中间组件无法无阻塞地透明转发底层异步流唤醒信号。原生 `async func`、`stream<T>`、`future<T>` 与宿主统一事件循环调度属于 **WASI 0.3** 的核心演进特性（来源：[WASI.dev](https://wasi.dev/)、[WASI Roadmap](https://wasi.dev/roadmap)、[Bytecode Alliance Component Model](https://component-model.bytecodealliance.org/)）。
* **Extism 流式与取消局限**：
  * Extism 基于同步 **Bytes-In / Bytes-Out** 内存拷贝模型，**没有原生双向流式 API**；实时进度流必须通过反复调用自定义 Host Function 手动分片回调实现（来源：[Extism Documentation](https://extism.org/docs/concepts/pdk/)）。
  * WASI Preview 1 为单线程同步模型，不支持 Wasm 线程；当 Guest 插件阻塞在同步 WASI/原生调用（如 Python `time.sleep` 或同步阻塞计算未让出至引擎检查点）时，宿主超时或 `CancelHandle` 无法立即抢占式中断（来源：[Extism Issue & Runtime Behavior](https://github.com/extism/extism)）。
* **隔离性**：WebAssembly 线性内存提供了很强的内存安全隔离（Guest trap 不会直接破坏宿主内存），但实例与宿主位于同一 OS 进程内，仍需防范 Guest 触发宿主侧资源耗尽或 FFI 层缺陷。

### 4. OCI 容器化插件
* **隔离性最强**：拥有独立的 Linux namespaces、cgroups CPU/内存硬限额与独立进程树，崩溃或内存泄漏可被内核精确收割。
* **通信与并发模式分两种**：
  * *短生命周期（每提交起一个容器）*：并发与清理简单，但每次评测（尤其是轻量客观题）都要承担容器创建、rootfs 挂载与进程初始化的冷启动延迟，难以支撑百到千级并发下的毫秒级客观题评测。
  * *常驻服务容器（插件容器长期运行，通过挂载 UDS 或本地网络提供 gRPC/HTTP 服务）*：流式与并发能力等同于进程外 gRPC，但增加了容器生命周期编排与健康探针维护成本。

### 5. 进程内原生 SDK
* **并发与性能**：直接共享宿主线程/协程与内存对象，流式回调（如 Go channel、Rust `Stream`）延迟最低、吞吐最高。
* **崩溃隔离归零**：任何未恢复的 panic、空指针/内存越界（CGO/JNI/unsafe）、或 `OutOfMemoryError` 会**直接导致整个 `Panel` 或 `Judge Node` 崩溃退出**；Go `plugin` 更是设计上**无法关闭或卸载（无 `Close` 方法）**，重复加载新版本会造成永久性内存增长（来源：[Go Standard Library `package plugin`](https://pkg.go.dev/plugin)、[Oracle Java `ServiceLoader` Documentation](https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/util/ServiceLoader.html)）。

---

## 四、分发、版本兼容与单机一键部署复杂度

本平台定位**自托管优先**，必须让课程教师或社团管理员能够**单机一键部署 `Panel` + 本地 `Judge Node`**，并在需要时平滑升级 `Problem Plugin` 与横向挂载异构 `Judge Node`。

### 1. 协议向后兼容演进能力
* **Protobuf + gRPC（最成熟）**：
  * Protobuf 二进制线格式以**数字字段标签（field number）+ wire type** 编码而不传输字段名（来源：[Protocol Buffers Encoding](https://protobuf.dev/programming-guides/encoding/)）。
  * 遵循官方演进规则（新增字段使用新编号、删除字段用 `reserved` 保留编号与名称、不修改既有字段编号与不兼容类型），可天然同时保证**前向兼容**（旧代码忽略未知编号）与**后向兼容**（新代码为缺失字段赋默认值）（来源：[Protocol Buffers Updating a Message Type](https://protobuf.dev/programming-guides/proto3/#updating)）。
  * 可在 CI 中直接集成 **`buf breaking`**（支持 `WIRE`、`WIRE_JSON`、`FILE`/`PACKAGE` 多级破坏性变更检测），自动化守卫插件协议契约不被意外破坏（来源：[Buf Breaking Change Detection](https://buf.build/docs/breaking/overview/)）。
  * 对于大版本不兼容升级，可借鉴 `go-plugin` 的 **`VersionedPlugins`** 握手协商机制：宿主同时声明支持协议版本 `v1`、`v2`，插件启动时回报自身支持的协议版本（来源：[hashicorp/go-plugin ClientConfig](https://pkg.go.dev/github.com/hashicorp/go-plugin)）。
* **JSON-RPC 2.0**：字段增删宽松，易于向前向后容错，但缺少编译器级和线协议级强制校验，容易出现隐性字段类型漂移（如 `int` 与 `string` 混用）。
* **WASM WIT**：支持带版本号的 package（如 `uap:plugin/evaluator@0.2.0`），但组件模型接口演进工具链生态仍不如 Protobuf/Buf 成熟；Extism 则需完全自行管理 payload 版本。
* **进程内原生 SDK**：兼容演进成本最高——Go `plugin` 几乎要求插件与主程序同步重编；Rust 默认无稳定 ABI；JVM 虽支持二进制兼容但受限于共享依赖版本与 Windows JAR 文件锁问题（来源：[Go Standard Library `package plugin`](https://pkg.go.dev/plugin)、[The Rust Reference: Type Layout](https://doc.rust-lang.org/reference/type-layout.html)）。

### 2. 分发、安装/升级流程与单机一键部署复杂度

| 方案 | 典型产物与分发形态 | 安装 / 热升级体验 | 对“单机一键部署 `Panel` + `Judge Node`”的影响 |
| :--- | :--- | :--- | :--- |
| **进程外 gRPC（本地二进制/脚本包）** | `plugin.yaml` 清单 + 可执行文件（Go/Rust 单二进制，或 Python/Node 独立运行目录/tarball）；亦可用 **OCI Artifact（ORAS）** 分发校验包而不强制以容器运行（来源：[ORAS](https://oras.land/)、[OCI Image Spec](https://github.com/opencontainers/image-spec)） | **平滑**：管理员审核后放入插件目录 → `Judge Node` 启动新版本子进程验证健康检查 → 切换新任务路由 → 等待旧任务排空后关闭旧进程 | **最低复杂度**：零外部容器守护进程依赖；支持裸机 Linux 一键运行（如单机 systemd / 单进程引导），也可无痛放入单个 Docker Compose 服务中 |
| **JSON-RPC（stdio / UDS）** | 同上（可执行文件/脚本 + 清单） | 同上，平滑热切换 | **最低复杂度**，但缺少 gRPC 强契约与二进制流式能力 |
| **WASM（Component Model / Extism）** | 单一 `.wasm` 文件 + 清单 | **极简热加载**：单文件跨 CPU 架构，加载/卸载由 Wasm 引擎控制，几乎秒级切换 | **低部署复杂度**（无需额外守护进程），但重型工具链仍需单独装在宿主机/`Judge Node` 环境中，无法由 `.wasm` 打包带走 |
| **OCI 容器化插件** | OCI 镜像（推送至私有/公有 Registry 或离线 `oci-archive` tarball），类似 Docker Engine Managed Plugin（来源：[Docker Engine Managed Plugin System](https://docs.docker.com/engine/extend/)） | 依赖 `docker`/`podman`/`containerd` 拉取镜像与重建容器；离线内网环境需处理镜像导入 | **显著推高单机复杂度**：强要求宿主机安装配置容器引擎；若用户本身通过 Docker Compose 一键部署 `Panel` + `Judge Node`，则必须挂载 `/var/run/docker.sock`（带来极高权限暴露风险）或启用 DinD（引发 cgroups v2 / storage driver 运维难题） |
| **进程内原生 SDK** | `.so` / `.jar` | Go 无法热卸载，升级必须重启整个 `Judge Node`；JVM 易因 ClassLoader 引用残留泄漏 | **单机部署看似简单，但插件生命周期管理极脆弱**：任一插件升级或缺陷均影响节点可用性 |

---

## 五、面向 Universal Assessment Platform 的架构建议

结合以上基于官方文档与规范的事实核查，针对本平台提出如下可落地的架构设计方向，供后续协议设计与 ADR 拍板参考：

### 1. 主运行形态：进程外常驻 gRPC 插件（Protobuf over Linux Unix Domain Socket）
* **统一契约**：以 `.proto` 文件作为 `Problem Plugin` 的唯一权威契约（Source of Truth），并用 `buf breaking`（`WIRE` + `FILE` 规则）纳入 CI 防止破坏性演进。
* **轻量握手协议（汲取 `go-plugin` 精华，去 Go 强绑定）**：
  * `Judge Node` 启动插件子进程时通过环境变量传入临时 UDS 路径（如 `UAP_PLUGIN_SOCKET=/run/uap/plugins/<id>.sock`）、一次性会话 Token 与宿主回调 UDS 路径（`UAP_HOST_SOCKET`），并设置 socket 文件权限 `0600`。
  * 插件启动 gRPC Server（注册标准 `grpc.health.v1.Health` 与 `uap.plugin.v1.ProblemPluginService`），就绪后向 `stdout` 输出单行结构化握手信息（或直接由宿主探测 socket + Health Check），并将所有运行日志严格输出到 `stderr`。
  * **优势**：任何支持标准 gRPC 的语言（Go、Rust `tonic`、Python `grpcio`、TypeScript `@grpc/grpc-js`、Java/Kotlin `grpc-java`）仅需标准库 + 官方 gRPC SDK 即可接入，无需复刻 `go-plugin` 的 `GRPCBroker` 内部协议。
* **流式与并发语义**：
  * 评测调用采用 **Server Streaming / Bidirectional Streaming RPC**，实时回传结构化阶段事件（`COMPILING`、`RUNNING_SUBTASK`、`WAITING_MANUAL_REVIEW`、`FINISHED`）及并行测试点结果。
  * 直接利用 gRPC **Deadlines & Cancellation** 实现单题/总任务超时控制与用户重测/管理员取消时的链路中止。
  * 由 `Judge Node` 内置的 Plugin Supervisor 监控子进程退出状态，确保单个 `Problem Plugin` 崩溃仅令当前受影响任务失败并自动按退避策略重启插件进程，绝不拖垮 `Judge Node`。

### 2. 重型工具链与沙箱交互：Host Sandbox Broker 分层
* **`Problem Plugin` 负责“题型语义与编排”，`Judge Node` 负责“沙箱隔离与底层执行”**：
  * `Judge Node` 通过 `UAP_HOST_SOCKET` 向同机受信任插件暴露 `HostSandboxService`（执行受限命令/OI 交互器管道、声明资源限额、指定只读测试数据挂载路径）与 `HostArtifactService`（读写测试产物/波形文件句柄）。
  * `Problem Plugin` 不直接操作 Linux namespaces/cgroups，也不嵌套容器；所有学生代码（含 OI 用户程序、Verilog testbench/待测模块）均经由 `HostSandboxService` 在 `Judge Node` 管理的标准 Linux 沙箱中执行。
* **异构工具链路由**：
  * 每个 `Problem Plugin` 在其静态元数据（Manifest / `DescribePlugin` RPC）中声明所需的 `Judge Node` 能力标签（如 `sandbox:linux`、`toolchain:gcc-13`、`toolchain:verilator-5`、`toolchain:chisel-sbt`）。
  * `Panel` 仅向具备对应能力的 `Judge Node` 派发任务；节点本地既可直接安装原生工具链，也可在 `Judge Node` 沙箱层挂载预构建的工具链 Rootfs 镜像（从而在不强迫“插件容器化”的前提下复用 OCI 镜像的工具链封装优势）。

### 3. 兼顾单机一键部署的渐进演进策略
* **内置基础插件 + 外部进程插件双模式（同协议契约）**：对于平台自带的极简核心题型（如静态客观题、基础主观挂起题），可在 `Judge Node` 内部直接实现同一套 Protobuf Service 接口（编译期静态链接，非动态 `.so` 加载），保证单机一键启动零额外进程；所有管理员后续安装的第三方或重型题型（OI、交互题、Verilog/Chisel 等）统一走进程外 gRPC over UDS。
* **OCI 作为可选打包格式，而非强制运行时**：管理员分发插件包时，可同时支持本地归档包（`.tar.gz`）与 OCI Artifact（ORAS 拉取解压）；对极其重型的异构环境节点，未来也可在同一 gRPC 协议之上选择“常驻 Sidecar 容器暴露 UDS”的部署方式，协议层完全透明无需改动。
* **WASM 留作远期演进位**：待 WASI 0.3 原生异步流成熟后，若平台未来开放“非管理员编写的轻量自定义评分器”或“前后端同构表单校验器”，可在不改动核心 Protobuf 协议的前提下引入 WASM Component Model 作为轻量沙箱补充运行时。

---

## 参考资料（Primary Sources）

1. **HashiCorp `go-plugin`**
   * GitHub Repository & README: https://github.com/hashicorp/go-plugin
   * Internals Architecture (`docs/internals.md`): https://github.com/hashicorp/go-plugin/blob/main/docs/internals.md
   * Writing Non-Go Plugins (`docs/guide-plugin-write-non-go.md`): https://github.com/hashicorp/go-plugin/blob/main/docs/guide-plugin-write-non-go.md
   * Go Package Reference (`ClientConfig` / `VersionedPlugins` / `AutoMTLS`): https://pkg.go.dev/github.com/hashicorp/go-plugin
2. **gRPC & Protocol Buffers & Buf / Connect**
   * gRPC Core Concepts (Unary & Streaming RPCs): https://grpc.io/docs/what-is-grpc/core-concepts/
   * gRPC Deadlines Guide: https://grpc.io/docs/guides/deadlines/
   * gRPC Cancellation Guide: https://grpc.io/docs/guides/cancellation/
   * gRPC Supported Languages: https://grpc.io/docs/languages/
   * gRPC Naming Specification (`unix:` URI scheme): https://github.com/grpc/grpc/blob/master/doc/naming.md
   * Protocol Buffers Wire Format Encoding: https://protobuf.dev/programming-guides/encoding/
   * Protocol Buffers Schema Evolution (Updating a Message Type): https://protobuf.dev/programming-guides/proto3/#updating
   * Buf Breaking Change Detection: https://buf.build/docs/breaking/overview/
   * ConnectRPC Official Documentation: https://connectrpc.com/
3. **JSON-RPC 2.0 / LSP / MCP**
   * JSON-RPC 2.0 Specification: https://www.jsonrpc.org/specification
   * Language Server Protocol 3.17 Specification (`$/cancelRequest` & Framing): https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/
   * Model Context Protocol Transports Specification (`stdio` framing & `stdout` rules): https://modelcontextprotocol.io/specification/2025-03-26/basic/transports
4. **WebAssembly Component Model / WASI / Extism**
   * Bytecode Alliance WebAssembly Component Model — WIT Design: https://component-model.bytecodealliance.org/design/wit.html
   * Component Model Language Support: https://component-model.bytecodealliance.org/language-support.html
   * WASI Official Site & Roadmap (WASI 0.2 / 0.3): https://wasi.dev/ & https://wasi.dev/roadmap
   * TinyGo WASI Guide: https://tinygo.org/docs/guides/webassembly/wasi/
   * Bytecode Alliance Go WIT Packages: https://pkg.go.dev/go.bytecodealliance.org/wit
   * Extism Overview, PDKs & Host Functions: https://extism.org/docs/overview/, https://extism.org/docs/concepts/pdk/, https://extism.org/docs/concepts/host-functions/
5. **OCI Container & Artifact Specifications**
   * OCI Runtime Specification (`config.json`, namespaces, cgroups, mounts): https://github.com/opencontainers/runtime-spec
   * OCI Image Specification: https://github.com/opencontainers/image-spec
   * ORAS (OCI Registry As Storage): https://oras.land/
   * Docker Engine Managed Plugin System: https://docs.docker.com/engine/extend/
6. **In-Process Native Plugin Limitations**
   * Go Standard Library `package plugin`: https://pkg.go.dev/plugin
   * The Rust Reference — Type Layout (`#[repr(Rust)]` vs `#[repr(C)]`): https://doc.rust-lang.org/reference/type-layout.html
   * Oracle Java SE `java.util.ServiceLoader` API Documentation: https://docs.oracle.com/en/java/javase/21/docs/api/java.base/java/util/ServiceLoader.html
