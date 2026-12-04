# 跨语言插件架构与结构化通信方案调研

Type: research
Status: resolved

## Question

调研适合“管理员审核安装（受信任扩展）+ 跨语言可扩展 + 结构化消息驱动”的主流插件运行与 IPC 架构——至少涵盖：进程外 RPC 插件（如 HashiCorp `go-plugin` / gRPC / JSON-RPC over stdio 或 Unix socket）、WebAssembly 插件（WASM Component Model / WIT / Extism）、OCI 容器化插件、以及进程内原生 SDK——基于官方文档与规范核查以下事实：

1. **多语言生态与开发者体验**：插件开发者使用 Go、Rust、Python、TypeScript 或 JVM 语言编写插件的上手成本、类型安全与调试体验。
2. **系统能力与重型工具链交互**：插件是否需要（以及能否方便安全地）编排本地沙箱调用、传递测试数据文件路径、驱动 Verilog/Chisel 等外部工具链。
3. **结构化流式通信与并发能力**：对结构化任务拆分、并行子任务回报、实时进度流、超时取消（Cancellation）以及插件进程崩溃隔离的支持程度。
4. **分发、版本兼容与单机部署复杂度**：插件安装/升级流程、协议向后兼容演进方式，以及对“单机一键部署 `Panel` + `Judge Node`”带来的额外复杂度。

## Answer

详细的一手官方文档调研与横向对比已整理至：[plugin-ipc-and-runtime-models.md](../research/plugin-ipc-and-runtime-models.md)。

### 核心可落地结论

1. **推荐主插件运行时与 IPC：进程外常驻 gRPC + Protobuf（Linux 上基于 Unix Domain Socket）**
   - 官方/主流生态同时覆盖 Go、Rust（`tonic`）、Python（`grpcio`）、TypeScript（`@grpc/grpc-js`）与 JVM（`grpc-java`），提供强类型代码生成、原生四种流式 RPC、HTTP/2 多路复用、内置 Deadline 传播与 Cancellation，以及 OS 级进程崩溃隔离。
   - 建议吸收 HashiCorp `go-plugin` 的**启动握手 + `grpc.health.v1.Health` 健康检查 + 协议版本协商**模式，但避免强绑定 Go 宿主与非 Go 手工实现 `GRPCBroker` 的门槛，改由 `Judge Node` 通过独立宿主 UDS 暴露回调服务；线协议演进依托 Protobuf 字段编号规则与 `buf breaking`（`WIRE`/`FILE`）CI 守卫。
   - 相比之下，JSON-RPC 2.0 over `stdio` 缺乏原生 IDL、流式背压与内置取消原语，且极易因第三方库意外输出发生 `stdout` 帧流污染。
2. **重型工具链与本地沙箱编排采用 Host Sandbox Broker 分层（而非容器嵌套）**
   - `Problem Plugin` 负责题型语义、任务拆分与计分，通过 `Judge Node` 暴露的 `HostSandboxService` 传递只读测试数据路径并编排本地 Linux 沙箱（OI 编译/交互器、Verilator/Chisel 仿真），不自行创建嵌套沙箱。
   - **不建议将 OCI 容器化作为所有 `Problem Plugin` 的强制运行时**：虽然 OCI 擅长打包重型工具链，但插件容器内再起 Linux 沙箱会触发 cgroups v2 单写者委派与 `userns` UID 映射的嵌套难题，且会在单机一键部署（尤其是平台自身采用 Docker Compose 部署时）引入容器守护进程强依赖或 `docker.sock`/DinD 风险。OCI 更适合作为**可选插件包分发格式（ORAS）或 `Judge Node` 底层沙箱的工具链 Rootfs 镜像**。
3. **WASM（Component Model / Extism）当前不适合作为本平台主运行时**
   - WASI 0.2 刻意不支持任意子进程 `exec`/`fork`，无法在插件内直接调用原生工具链或 Python C 扩展；多语言成熟度不均（Rust 一等公民，Go 依赖 TinyGo 子集，Python 打包解释器冷启动与体积重，JVM 薄弱）；WASI 0.2 存在跨组件异步流“Sandwich Problem”（需待 WASI 0.3 成熟），Extism 为同步 bytes-in/bytes-out 且缺乏原生流式与对阻塞 WASI 调用的即时取消。可留作未来“非管理员编写轻量评分脚本/前后端同构校验”的演进选项。
4. **进程内原生动态库 SDK 不可用于外部跨语言扩展，仅可作内置极简题型的同契约静态实现**
   - Go `plugin` 不支持 Windows、无法卸载、要求宿主与插件工具链及传递依赖版本完全一致；Rust 默认 `#[repr(Rust)]` 无稳定 ABI；JVM `ServiceLoader` 仅提供命名空间隔离。所有进程内动态加载均无崩溃隔离。
   - 为优化单机一键部署体验，平台内置的极简题型（如静态客观题、基础主观挂起题）可在 `Judge Node` 中以编译期静态实现复用同一套 Protobuf Service 契约，外部/重型 `Problem Plugin` 统一走进程外 gRPC over UDS。
