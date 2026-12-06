# 08: Linux Tier 1 真实 criyle/go-judge 边车 E2E 验证集与 GitHub Actions CI 门禁

**What to build:** 交付可由环境变量触发、并在 GitHub Actions `ubuntu-latest` CI 中拉起真实 `criyle/go-judge` 边车容器强制必跑的 Linux Tier 1 真实沙箱端到端验收套件，同时将 Python SDK 与真实 Python 外置插件测试纳入 CI 强门禁，确保整个 Slice 3 执行栈在真实 Linux cgroup v2 内核隔离环境下经过完整端到端实测。

**Blocked by:** 06: Go SDK OI 辅助库与统一外置 plugin.oi_coding（标准 / SPJ / 双进程交互）; 07: Python 官方 SDK（sdk/python）、离线 FakeHostService 与跨语言外置插件端到端闭环

**Status:** resolved

- [x] **Linux Tier 1 真实 `go-judge` E2E 测试套件**：复用既有 `Panel` HTTP API + 真实 `Judge Node` + 真实外置 `plugin.oi_coding` 进程主测试接缝，在提供 `SIMULSYS_GO_JUDGE_ADDR` 环境变量时零代码修改直连真实 `criyle/go-judge` 边车（生产参数启用 `-no-fallback` 杜绝静默降级），验证完整真实编译与沙箱运行闭环（未设置该环境变量时在日常全平台测试中清晰跳过）。
- [x] **真实 C / C++ / Python 3 判定与资源计量实测**：在真实 Linux cgroup v2 沙箱下编译并运行真实提交代码，端到端验证 `c`、`cpp`、`python3`（含 `py_compile` 语法错判 `CompileError`）的 `Accepted`、`WrongAnswer`、`CompileError`、`TimeLimitExceeded`（覆盖 CPU 死循环与 `sleep` 挂钟超时）、`MemoryLimitExceeded`（真实物理内存超限触发 cgroup OOM）、`OutputLimitExceeded`（标准流写爆超限）、`RuntimeError`（段错误/除零）以及 NOI 传统 `file` 模式文件读写。
- [x] **真实 `testlib.h` SPJ 与双进程交互题实测**：在真实 `go-judge` 边车下编译数据包内 `checker.cpp`（实测插件包内置 `testlib.h` 自动注入）并验证 AC / WA / Partial 部分分；编译数据包内 `interactor.cpp` 并经 `RunProcessGroup` 真实双进程独立沙箱与双向管道验证：① 正常多轮交互 `Accepted`；② 用户程序提前崩溃导致交互器收到 `SIGPIPE` 时依据真实 `exit_order` 正确判 `RuntimeError`（绝不误判 `SystemError`）；③ 用户未刷新缓冲区造成双方死锁触发 `clock_limit` 判 `TimeLimitExceeded`；④ 管理员中途取消在途交互 `Evaluation` 时立即触发 `cgroup.kill` 原子清空双进程树且无残留子进程。
- [x] **GitHub Actions `ubuntu-latest` CI 全链路强门禁**：更新 CI 工作流，保留既有 `buf lint`、生成代码漂移校验、`go vet`、架构守卫与全量 `-race` 集成测试，同时新增：① 安装 Python 依赖并强制必跑 `sdk/python` `pytest` 与真实 Python 外置插件端到端集成测试；② 启动真实 `criyle/go-judge` 边车容器（配齐 C/C++/Python 3 工具链与受控 `--cgroupns=private` 隔离参数，遵循 `ADR-0010` 禁止 `--cgroupns=host`）并强制必跑 Linux Tier 1 真实沙箱 E2E 套件；③ 补充本地通过 Docker 触发真实 `go-judge` E2E 的简要开发说明。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`de56f5c`，原始实现 `fc64b5c`）。交付 `internal/panel/app/panel_go_judge_e2e_test.go`、`docker/go-judge-ci/Dockerfile`、`.github/workflows/ci.yml` 全链路强门禁（含 `--cgroupns=private` + `-no-fallback`、`SIMULSYS_STRICT_PYTHON=1` 与 `SIMULSYS_STRICT_GO_JUDGE=1`）以及 `docs/agents/dev-env.md` 本地 Docker 实测指引。
- 已在本机真实 `criyle/go-judge:v1.14.2`（`--cgroupns=private` + `-no-fallback`）Docker 容器下实测跑通全部 21/21 项真实 Linux cgroup v2 E2E 子测试（31.768s）。
