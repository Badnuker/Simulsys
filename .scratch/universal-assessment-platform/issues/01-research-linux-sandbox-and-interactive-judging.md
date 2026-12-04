# Linux 沙箱隔离与 OI 交互题/重型工具链运行方案调研

Type: research
Status: resolved

## Question

对比面向 Linux 的主流代码评测沙箱与执行隔离方案——至少涵盖 IOI `isolate`、`nsjail`、`go-judge`（`envexec`）、以及容器/命名空间方案（如 Docker/OCI、`bubblewrap`）——基于官方文档、源码与一手资料核查以下关键事实，为 `Judge Node` 沙箱分层选型提供依据：

1. **资源计量与限制精度**：对 CPU 时间、挂钟时间、内存峰值（含 cgroups v2 支持）、进程/线程数与输出大小的计量精度与开销。
2. **OI 交互题支持**：对双进程双向管道/FIFO 通信、独立沙箱隔离（用户程序与交互器分离）、编译期 grader 链接、以及超时/死锁/SIGPIPE 清理的实际支持方式。
3. **重型 HDL 工具链适配**：运行 Verilog（Icarus Verilog / Verilator）与 Chisel（JVM / sbt / Mill / Coursier 缓存、多线程编译、大虚拟内存与临时文件）时的真实限制与坑点（例如 seccomp 过滤、虚拟内存限制 vs RSS 限制、多线程与只读依赖缓存挂载）。
4. **部署与运维约束**：在裸机 Linux 与 Docker 容器内（例如单机 `docker compose` 一键部署）运行各自所需的内核权限（`CAP_SYS_ADMIN`、cgroups v2 委派、user namespaces 等）与维护活跃度。

## Answer

完整一手调研与对比矩阵见 [linux-sandbox-and-interactive-judging.md](../research/linux-sandbox-and-interactive-judging.md)。

### 核心结论与 `Judge Node` 分层选型建议

1. **采用“双引擎分层沙箱”架构，不强行用单一沙箱通吃**：
   - **Tier 1（高精度轻量沙箱：算法题 / OI 交互题 / 轻量 Icarus Verilog）**首选 **`criyle/go-judge`**：内置 HTTP/gRPC 服务化与 cgroup 缓存，支持 cgroup v2 纳秒级 `cpuLimit`/`clockLimit` 与 Linux ≥5.19 `memory.peak` 精确峰值内存计量；维护最活跃（2026 年已至 v1.14.0）；在单机 `docker compose` 场景下比依赖 systemd `isolate-cg-keeper` 的 IOI `isolate` 更易落地。`nsjail` 缺少原生 OJ 结构化 `--meta` 计量且多进程/CPU 限制精度较粗，`bubblewrap` 不原生提供 cgroup 资源限制与计量，均不建议作为主评测引擎。
   - **Tier 2（重型工具链隔离层：Verilator / Chisel+JVM+Mill/sbt）**采用 **OCI 容器（Docker / Podman，优先 `crun` 运行时）**：`crun` 冷启动仅 ~35–50 ms（相对秒~分钟级硬件编译可忽略），天然实现“镜像即环境”并匹配 `Judge Node` 向 `Panel` 声明工具链能力的设计，彻底避开 OI 极简沙箱的 seccomp、虚拟内存与多线程冲突。
2. **OI 交互题以“双进程独立沙箱 + 双向管道”为默认安全基线，同时兼容编译期 `grader` 链接**：
   - `go-judge` 原生支持单请求多 `cmd[]` + `pipeMapping`（独立容器/独立限额）+ `exitOrder`（标记先后退出顺序），大幅降低交互题编排复杂度。
   - 编排层与交互器规范必须处理三大经典坑点：交互器忽略 `SIGPIPE` 并处理 `EPIPE`、必须配置挂钟 `clockLimit` 防缓冲死锁、退场时通过 cgroup v2 `cgroup.kill` 原子清理孤儿进程树。
3. **重型 HDL（特别是 Chisel / JVM）的四条硬红线**：
   - 严禁对 JVM 施加紧绷的 `RLIMIT_AS`（`--mem` / `rlimit_as`），必须仅用 **cgroup v2 `memory.max`** 限物理内存并显式传 `-Xmx`/`-XX:MaxMetaspaceSize`/`-XX:ActiveProcessorCount`；
   - Verilator 必须拆分 Verilation 与 C++ 编译阶段，按内存预算硬限 `-j`/`--build-jobs` 并放宽 `/tmp` 与 `--shm-size`；
   - Chisel 6+ 断网沙箱必须预装离线 `firtool`（`CHISEL_FIRTOOL_PATH`）、开启 `COURSIER_MODE=offline` / `sbt -offline` / `mill --no-server`，并通过只读镜像层或 OverlayFS 承接预热依赖缓存以防 `.lock` 写入失败。
4. **部署与安全基线**：
   - 推荐宿主机 Linux 内核 **≥ 5.19**（同时具备 cgroup v2 `cgroup.kill` 与 `memory.peak`）。
   - 区分“单机 `docker compose` 体验档”（`go-judge` privileged sidecar + 严禁用户容器挂载 docker.sock / 严禁 `--cgroupns=host` + `CAP_SYS_ADMIN`）与“生产多租户档”（`Judge Node` 运行于独立裸机/VM，开启 `go-judge -no-fallback` 防止 cgroup 静默降级）。
