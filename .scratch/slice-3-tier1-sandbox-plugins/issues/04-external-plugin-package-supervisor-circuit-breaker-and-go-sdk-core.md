# 04: 外置 Plugin Package 发现、常驻进程监督器、三态熔断与 Go SDK 基础脚手架

**What to build:** 落地外置 `Problem Plugin` 的进程外常驻 gRPC 运行时与 Go SDK 基础脚手架：管理员在 `Judge Node` 插件目录放置标准 `Plugin Package`（`manifest.json` 与 `runtime.json` 严格分离）并经节点配置显式启用后，节点监督器按 `(plugin_id, major)` 拉起常驻外置进程并发多路复用，执行 `GetManifest()` 启动一致性校验、`5s` 健康探活、指数退避重启、三态熔断与自动恢复，并对子进程输出实施截断限流脱敏；同时交付 Go SDK 核心服务端脚手架、回调客户端与离线 `FakeHostService`，用真实外置 Go 测试插件跑通全链路闭环。

**Blocked by:** 01: staged_dag 与 HostService Protobuf 契约重构及最小 staged_dag 探针闭环

**Status:** resolved

- [x] **标准 `Plugin Package` 目录布局与双端显式门禁**：`Judge Node` 支持配置外置插件根目录，扫描 `<plugins_dir>/<plugin_id>/<version>/` 下的 `manifest.json`（纯声明式 `Plugin Manifest`，与 `Panel` 侧同源）与 `runtime.json`（仅节点侧解析的 `command`、`args`、`env_allowlist` 与 `startup_timeout_ms`）；未显式匹配 `EnabledPlugins` 选择器的外置包绝不启动进程、绝不上报能力；同一 `(plugin_id, major)` 仅激活最高匹配 `minor.patch` 版本，不同 `major` 主版本可独立并存且正确路由。
- [x] **常驻外置进程监督、UDS 安全与 `GetManifest()` 握手核验**：监督器在独立进程组拉起常驻外置子进程，通过约定环境变量/参数注入监听地址（Linux 强制 UDS 且 socket 权限 `0600`，Windows 开发环境兼容 UDS 或本地回环）与 `HostService` 回调地址，在启动超时（默认 `10s`）内建连并调用 `GetManifest()` 强校验 `plugin_id`、`version` 与 `plugin_api_version` 与磁盘 `manifest.json` 完全一致（不一致立即终止子进程并拒绝暴露能力），就绪后统一接入 `Judge Node` 的 `ValidateProblem` 与 `Work Unit` 调度路由。
- [x] **周期探活、指数退避重启与三态熔断自动恢复**：监督器每 `5s` 调用标准 `grpc.health.v1.Health` 探活；子进程意外崩溃时立即使所有在途调用返回 `TRANSIENT_INFRA_ERROR`（由 `Panel` 走 `Work Unit` 内部重试），并按 `1s → 2s → 4s → 8s → 16s → 30s` 指数退避重启；连续基础设施故障（崩溃、超时、探活失败或 `TRANSIENT_INFRA_ERROR`）达到默认阈值 `3` 次转 `open` 并立即触发紧急心跳摘除该插件能力上报；**题目配置缺陷 `PROBLEM_CONFIG_INVALID` 多次触发绝不计入熔断统计**；冷却期（默认 `30s`）届满且探活恢复 `SERVING` 后切至 `half_open` 放行单次试探调用，成功即回归 `closed` 并重新上报能力。
- [x] **输出日志截断限流脱敏与优雅进程树清理**：监督器接管外置插件子进程 `stdout`/`stderr`，每行截断至 `4KB`、施加令牌桶限流并经凭证脱敏过滤器后统一输出结构化 `slog` JSON；节点优雅停机或重启插件时向子进程组先发送 `SIGTERM`（默认 `5s` 宽限）再发送 `SIGKILL`，杜绝残留孤儿进程。
- [x] **Go SDK 基础脚手架与离线 `FakeHostService`**：在仓库交付官方 Go SDK 核心包，封装外置插件进程启动脚手架（解析监听与回调地址、自动注册 `ProblemPluginService` 与 `grpc.health.v1.Health`、响应 `SIGTERM` 优雅退出）、`HostService` 类型化客户端包装，以及脱离 `Panel`/`Judge Node` 与 Linux 沙箱的内存态 `FakeHostService`（支持桩函数定制进程结果、资源与 `exit_order` 注入、`FileHandle` 跟踪、产物捕获及单并发源违规断言）。
- [x] **真实外置 Go 插件进程端到端验收**：基于 Go SDK 编写测试用外置插件二进制，通过真实 `Panel + Judge Node` 端到端验证：显式启用前后路由对比、`GetManifest()` 篡改拦截、多 `major` 并存、真实子进程被强杀后在途 `Evaluation` 自动重试恢复、连续崩溃触发 `open` 能力摘除与冷却 `30s` 后 `half_open → closed` 自愈、`PROBLEM_CONFIG_INVALID` 不触发熔断、日志脱敏截断及节点退出后零残留子进程。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`ea09861`，原始实现 `c78b93d`/`b6540ec`）。完成标准 `Plugin Package`（`manifest.json`/`runtime.json`）发现与显式启用门禁、常驻外置进程监督、三态熔断与紧急心跳、`LogPump` 日志治理、零孤儿进程树清理及 `sdk/go/pluginsdk` 核心脚手架与 `FakeHostService`。
