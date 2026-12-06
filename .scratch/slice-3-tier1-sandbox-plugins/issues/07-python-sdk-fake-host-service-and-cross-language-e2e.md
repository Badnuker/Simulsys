# 07: Python 官方 SDK（sdk/python）、离线 FakeHostService 与跨语言外置插件端到端闭环

**What to build:** 交付与 Go SDK 能力完全对称的官方 Python 插件 SDK（`sdk/python`）与离线 `FakeHostService`，打通 Go 控制面/`Judge Node` 与 Python 外置常驻 `Problem Plugin` 进程之间的真实跨语言 gRPC 互操作闭环，并将 Python Protobuf/gRPC 生成桩与自动化校验门禁纳入仓库日常开发流程。

**Blocked by:** 04: 外置 Plugin Package 发现、常驻进程监督器、三态熔断与 Go SDK 基础脚手架; 05: Host Sandbox Broker（go-judge gRPC 边车、RunProcess / RunProcessGroup / FileHandle 与安全护栏）

**Status:** resolved

- [x] **Python SDK 工程结构与 Protobuf/gRPC 桩生成**：以标准 `pyproject.toml` 组织 `sdk/python`，配置 `buf` 生成 Python Protobuf 与 gRPC 桩代码并纳入生成漂移校验，保持与 `simulsys/v1` 契约严格同步。
- [x] **与 Go SDK 对称的 Python SDK 核心与高层辅助库**：实现外置插件服务端脚手架（解析约定监听地址与 `HostService` 回调地址、自动注册 `ProblemPluginService` 与 `grpc.health.v1.Health`、响应 `SIGTERM` 优雅停机）、`HostService` 同步客户端包装，以及与 Go SDK 行为一致的 `BatchCases`、`RunWithChecker`（内置 `token_ignore_ws`/`strict_bytes`/`float_tolerance` 与 `testlib.h` 退出码/部分分解析）与 `RunInteractive`（`RunProcessGroup` 双向管道与 `exit_order`/`SIGPIPE` 规范裁决）。
- [x] **离线 Python `FakeHostService` 与 `pytest` 单元测试**：提供脱离 `Panel`、`Judge Node` 与 Linux 沙箱的纯内存 Python `FakeHostService`，支持进程结果/资源/`exit_order` 桩注入、`FileHandle` 跟踪、产物捕获与单并发源违规断言；覆盖 `pytest` 单测验证全部 SDK 辅助函数、错误码分类与边界用例。
- [x] **Python 外置参考插件与跨语言端到端集成验收**：交付一个使用 `sdk/python` 编写的轻量标准 `Plugin Package`（含 `manifest.json` 与 `runtime.json`），经真实 `Panel + Judge Node`（外置监督器拉起真实 Python 进程 + `Host Sandbox Broker` + 假 `go-judge` 边车）跑通跨语言进程外 gRPC 全闭环，覆盖 `GetManifest()` 握手校验、`ValidateProblem`（含 `PROBLEM_CONFIG_INVALID` 不触发熔断）、`Plan → ExecuteUnit → 隐式 Aggregate`、`HostService` 回调（`RunProcess`、`StageFile`、`ReportProgress`、`ExportArtifact`）与子进程崩溃自动重启恢复。
- [x] **本地与 CI 校验门禁集成**：在本地校验脚本中集成 Python SDK `pytest` 与跨语言外置插件集成测试——当本机已安装满足版本的 Python 3 环境时自动运行，未安装时默认给出清晰跳过提示而不阻断日常 Go 迭代，并提供 `-StrictPython` 强校验开关（用于严格本地验证与 CI 强门禁）。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`a782455`，原始实现 `ccc3566`；审查加固 `9059c96`）。交付 `sdk/python`（`pyproject.toml`、`buf.gen.yaml` Python 桩与漂移校验、服务端脚手架、`HostClient`、`FakeHostService` 与高层 OI 辅助库）、`plugins/python_reference` 及真实跨语言 Go↔Python E2E。
- 审查加固（`9059c96`）：对齐 Python `run_interactive` 与 Go SDK 的三项行为（用户早退 `exit 0` 致 `SIGPIPE` 判 `WrongAnswer`、仅交互器报 TLE 的死锁识别、绑定管道 FD 0/1 前清空 `stdin_path`/`stdout_path`），并补齐参考插件 `sandbox_profile="precision_sandbox"`；`pytest` 41/41 通过且 `.\scripts\check.ps1 -StrictPython` 全绿。
