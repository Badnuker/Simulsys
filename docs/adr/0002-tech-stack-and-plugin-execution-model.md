# 统一 Go 后端、进程外 gRPC 插件与纯声明式控制面边界

Status: accepted

`Panel` 后端与 `Judge Node` 统一采用 Go，Web 前端采用 TypeScript SPA；外置 `Problem Plugin` 采用**进程外常驻 gRPC + Protobuf over Linux UDS** 并通过 `Judge Node` 暴露的 Host Sandbox Broker 编排底层沙箱（内置极简题型以同契约编译期静态内置）；同时严守 **`Panel` 控制面纯声明式、永不执行插件后端代码** 与 **管理员双端显式安装** 的安全边界。

## Considered Options

- **TypeScript（Node.js / Bun）`Panel` + Go `Judge Node`**：可复用前后端 TypeScript 类型与校验逻辑，但需要维护两套后端运行时与跨语言协议生成，增加单机自托管内存开销与部署复杂度。
- **全 Rust 后端（`Panel` + `Judge Node`）**：性能与内存安全极佳，但开发与社区贡献门槛更高，且与已选 Tier 1 沙箱 `criyle/go-judge` 跨栈。
- **全 OCI 容器化插件或 WASM（Component Model / Extism）作为主插件运行时**：强制容器化插件会在单机 `docker compose` 环境下引发嵌套 Linux 沙箱（cgroups v2 / `userns`）难题并强绑定容器守护进程；WASI 0.2 刻意不支持任意子进程且多语言与异步流尚不成熟。OCI 因此仅定位为可选工具链 Rootfs 镜像或 `Plugin Package` 分发载体。
- **`Panel` 双端运行插件进程 / 自动向 `Judge Node` 远程热推送插件二进制**：虽可让 `Panel` 同步调用动态校验或减少节点运维步骤，但会使控制面被迫维护跨语言进程池并暴露高危远程代码执行（RCE）分发面。
- **全 Go 后端 + TS SPA + 进程外常驻 gRPC over UDS + 纯声明式 `Panel`（采用）**：与 `go-judge`/Linux 系统调用/gRPC 生态天然同栈，单机可编译极简静态二进制并内嵌前端静态资产；通过 Protobuf 契约保留跨语言插件能力与 OS 级崩溃隔离，同时将控制面与执行面的信任边界彻底划清。

## Consequences

- `Panel` 仅解析并持久化 `Plugin Manifest` 与可选前端静态资产，依赖通用 JSON Schema 引擎完成表单渲染与基础结构校验；凡涉及题型动态代码的校验（如数据包完整性校验）必须作为轻量任务路由至 `Judge Node` 执行。
- 管理员需在 `Panel` 注册 `Plugin Manifest` 并在目标 `Judge Node` 显式安装对应插件执行器（单机部署可通过共享插件目录消除重复）；调度器必须将 `(plugin_id, version_range)` 与 `Node Capability` 纳入硬路由约束，并处理无匹配在线节点时的告警、排队等待与超时兜底。
- `Judge Node` 必须内置外置插件进程监督器（按 `(plugin_id, major)` 常驻多路复用、指数退避重启、健康检查与熔断摘除）及双端结构化输出不变量校验，确保单个插件崩溃、死循环或非法响应被严格隔离在单次 `Evaluation` 内，且底层沙箱子进程随任务 Context 由 Host Sandbox Broker 原子回收。
