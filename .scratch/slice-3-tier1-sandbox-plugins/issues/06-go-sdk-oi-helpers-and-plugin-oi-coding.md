# 06: Go SDK OI 辅助库与统一外置 plugin.oi_coding（标准 / SPJ / 双进程交互）

**What to build:** 补齐官方 Go SDK 的高层 OI 评测辅助原语（`BatchCases`、`RunWithChecker`、`RunInteractive`），并基于 Go SDK 落地统一的外置 `Problem Plugin`——`plugin.oi_coding`（`execution_mode = "staged_dag"`），以 ICPC 精简语言集（`c`、`cpp`、`python3` 及可扩展节点语言表）完整覆盖全沙箱编译、标准 I/O 与 NOI 文件 I/O、内置比对器与 `testlib.h` 兼容 SPJ、双进程管道交互题及 Subtask 捆绑早停与 `ValidateProblem` 发布校验，经 `Panel + Judge Node` 跑通全量端到端闭环。

**Blocked by:** 02: staged_dag 阶段门控、fail_fast_group 跨节点早停、重启自愈与内存 live_progress; 04: 外置 Plugin Package 发现、常驻进程监督器、三态熔断与 Go SDK 基础脚手架; 05: Host Sandbox Broker（go-judge gRPC 边车、RunProcess / RunProcessGroup / FileHandle 与安全护栏）

**Status:** resolved

- [x] **Go SDK 高层 OI 辅助库与 `FakeHostService` 表驱动测试**：在 Go SDK 中落地并经 `FakeHostService` 完整单测验证三组核心辅助能力：
  - `BatchCases`：按可配 `batch_size`（默认 4）将 Subtask 测点切分为均衡的 `Stage Unit` 载荷，自动为 `fail_fast = true` 分组绑定一致的 `fail_fast_group` 并保持原测点顺序；
  - `RunWithChecker`：内置三类零编译比对器（`token_ignore_ws` 忽略行末空白与文末空行、`strict_bytes` 逐字节精确比对、`float_tolerance` 绝对/相对误差比对），以及 `testlib.h` 兼容沙箱 SPJ 执行与标准退出码解析（`0`=AC、`1/2`=WA、`7`=Partial 解析 stderr `points <p>` 归一化分值、`3`=FAIL 归因 `PROBLEM_CONFIG_INVALID`）；
  - `RunInteractive`：封装 `RunProcessGroup` 双向管道构造（`user:1 → interactor:0`、`interactor:1 → user:0`）与 `clock_limit` 约束，严格按 `exit_order` 实现规范裁决优先级（用户 OOM → MLE；用户超时或双方死锁触发 `clock_limit` → TLE；用户先于交互器异常退出即便交互器收 `SIGPIPE` → RE 而非 SE；其余以交互器 `testlib` 退出码裁决，交互器非用户早退所致崩溃归因 SE）。
- [x] **ICPC 精简语言集、节点能力探测与全沙箱编译**：`plugin.oi_coding` 默认内置 `c`（`gcc -x c -O2 -std=gnu11 -Wall -DONLINE_JUDGE ... -lm`、`lang:c`）、`cpp`（`g++ -x c++ -O2 -std=gnu++20 -Wall -DONLINE_JUDGE ... -lm`、`lang:cpp`）与 `python3`（支持节点配置指向 `pypy3` 优先或标准 `python3`，`build` 阶段先在沙箱运行 `py_compile` 语法预检且语法错判 `CompileError`、`lang:python3`），统一注入 `ONLINE_JUDGE=1`，默认不强制 `-static`，支持通过 `Judge Node` 本地语言配置扩展新语言（如后续接入 `java`/`kotlin`）；不可信代码编译全程在 `precision_sandbox` 执行（默认 10s / 1024MB / 编译器 stderr 截断 64KB 并剥离宿主机绝对路径），支持 `forbid_pragma_optimize`（拦截 `#pragma GCC optimize` / `__attribute__((optimize(...)))` 判 CE）与 `extra_compile_files`（兼容编译期 grader 源码注入），编译产物导出为 `intermediate` `ArtifactRef` 供下游复用。
- [x] **标准题、SPJ、文件 I/O、交互题与 Subtask 编排**：统一支持 `judge_mode = "standard"` 与 `"interactive"`、`io_mode = "stdio"` 与 `"file"`（`input_filename`/`output_filename` 自动映射）、内置比对器与自定义 `checker.cpp`（数据包未自带 `testlib.h` 时自动注入插件包内置标准 `testlib.h`，亦兼容预编译二进制）、数据包内 `interactor.cpp`（兼容内置 `testlib.h` 与受限交互日志 `report_attachment`）；支持平铺 `cases[]` 与分组 `subtasks[]`（`scoring_mode: "min" | "sum"`、`points`、`depends_on[]` 映射 `Stage.depends_on` + `gate_policy = "all_units_passed"`、`fail_fast` 实现批次内短路 + 跨节点早停、`visibility: "public" | "hidden" | "after_close"`）；在批次内复用 `FileHandle` 并调用 `ReportProgress` 推送测点进度；隐式 `Aggregate` 汇总生成规范 `Score Item`、归一化分值与顶层 `Verdict`。
- [x] **`Plugin Manifest`、`x-student-visible` 安全裁剪与 `ValidateProblem`**：交付完整 `plugin.oi_coding` `Plugin Package`（含分离的 `manifest.json` 与 `runtime.json`）；`problem_config_schema` 仅对考生暴露允许语言、时间/内存/输出上限、I/O 模式、禁 `#pragma` 标志及 Subtask 公开概要，严格剥离测点内部文件路径与自定义比对器/交互器细节；`ValidateProblem` 校验语言白名单、资源上限合法性、Subtask 依赖无环且总分 > 0，并核验全部测试点文件与自定义 `checker`/`interactor` 源文件在 `dataset_dir` 中真实存在，缺漏返回结构化 `ValidationDiagnostic` + `PROBLEM_CONFIG_INVALID` 阻断发布。
- [x] **全量 OI 场景端到端集成验收**：通过真实 `Panel + 1..2 台 Judge Node + 真实外置 plugin.oi_coding 进程 + 假 go-judge gRPC 边车` 端到端跑通：`ValidateProblem` 正常/缺文件拦截、`x-student-visible` 考生视角裁剪、C/C++/Python 3 编译失败短路与 AC/WA/TLE/MLE/OLE/RE、文件 I/O、`testlib.h` SPJ 部分分、双进程交互题（含 `SIGPIPE` 不误判 SE 与死锁 TLE）、Subtask 依赖跳过与跨节点 `fail_fast_group` 早停，以及多角色双阶段可见性裁剪。

## Comments

- 已合入集成分支 `slice-3-tier1-sandbox-plugins`（`a0b6ae6`，原始实现 `028f13f`；审查加固 `9059c96`）。交付 Go SDK `BatchCases`/`RunWithChecker`/`RunInteractive`、统一外置 `plugin.oi_coding`（含 `manifest.json`/`runtime.json`、内置 `testlib.h`、可扩展语言配置与全量 OI E2E）。
- 审查加固（`9059c96`）：交互器非用户早退崩溃改为返回 `StructuredError` 直接以 `Failed (SystemError)` 终结且不派发 `Aggregate`；统一 `fail_fast` 在 `Partial` 下的批内短路与跨节点早停语义；补齐节点 `lang:c`/`lang:cpp`/`lang:python3` 工具链自动探测并提炼 `caseRunContext`。
