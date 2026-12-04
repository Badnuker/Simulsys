# Linux 沙箱隔离与 OI 交互题 / 重型 HDL 工具链运行方案调研

> 对应工单：[01-research-linux-sandbox-and-interactive-judging.md](../issues/01-research-linux-sandbox-and-interactive-judging.md)  
> 调研目标：基于一手资料（官方文档、源码、手册与 Linux 内核文档）评估 `Judge Node`（测评节点）的沙箱选型，为平台支持高频算法题、OI 交互题以及重型 HDL 工具链（Verilog / Verilator / Chisel）提供架构决策依据。

---

## 执行摘要（TL;DR）

单一沙箱难以同时优雅覆盖“毫秒级高频精准计量的 OI 交互题”与“高内存、多线程、强依赖缓存的重型 HDL 工具链”。基于一手资料核查，建议 `Judge Node` 采用**分层双引擎沙箱架构**：

1. **Tier 1（高精度轻量沙箱，面向传统算法题、OI 交互题、轻量 Icarus Verilog）**：首选 **`criyle/go-judge`**（服务化 gRPC/HTTP API、原生 `pipeMapping` + `exitOrder` 双进程交互编排、cgroup v2 纳秒级计量、维护活跃且易于 `docker compose` 部署）；备选 **`ioi/isolate`**（IOI/CMS/DOMjudge 事实标准，裸机 + systemd 下稳定性极佳，但无内置多进程管道编排且在 Docker 内嵌套困难）。
2. **Tier 2（OCI 容器隔离层，面向 Verilator / Chisel + JVM + Mill/sbt 等重型工具链）**：采用 **OCI 容器（Docker / Podman，推荐底层 `crun` 运行时）+ cgroup v2 物理内存上限 + `--network=none` + 只读缓存下层/可写上层（overlay/tmpfs）**。几十毫秒的容器启动开销相对于秒~分钟级硬件编译可忽略，同时彻底规避 OI 沙箱对 JVM 虚拟地址空间（`RLIMIT_AS`）、激进 seccomp 与多线程编译的冲突，并天然契合 `Judge Node` 向 `Panel` 声明镜像化工具链能力的设计。

---

## 一、主流 Linux 沙箱与隔离方案横向对比

### 1.1 核心内核基元（cgroup v2 参考基准）

在 Linux cgroup v2 统一层级下，现代评测沙箱的高精度计量与安全清理依赖以下内核接口（参见 [Linux Kernel Control Group v2 文档](https://docs.kernel.org/admin-guide/cgroup-v2.html)）：

- **`cpu.stat`**：以微秒（`usage_usec`、`user_usec`、`system_usec`）统计整个 cgroup 及其所有子孙任务的累计 CPU 耗时，以及 CFS 限流统计（`nr_periods`、`nr_throttled`）。
- **`memory.max` 与 `memory.peak`**：`memory.max` 对物理内存与页缓存施加硬上限，超限触发内核 OOM Killer；`memory.peak`（Linux **5.19+** 引入）记录 cgroup 生命周期内的峰值物理内存字节数，写入非空字符串可重置。低于 5.19 的内核缺少 `memory.peak`，沙箱往往需回退至 `wait4` 的 `ru_maxrss`。
- **`pids.max`**：对 cgroup 子树内进程与线程总数施加上限，超限时 `fork`/`clone` 返回 `EAGAIN`，有效拦截 fork bomb。
- **`cgroup.kill`**：写入 `1` 即可原子性地向整个 cgroup 及子孙进程树发送 `SIGKILL`（并发 fork 安全），避免传统 `kill(-pid)` 遗漏逃逸子进程。
- **Delegation（委派）**：cgroup v2 原生支持将子树目录（及 `cgroup.procs`、`cgroup.threads`、`cgroup.subtree_control`）安全委派给非特权用户或容器管理器，同时禁止被委派方修改父级配额。

### 1.2 资源计量、限制精度与开销对比表

| 维度 | `criyle/go-judge`（`envexec`） | IOI `isolate` | Google `nsjail` | `containers/bubblewrap` (`bwrap`) | OCI / Docker（`runc` / `crun`） |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **定位** | 面向 OJ 的独立评测沙箱服务（REST/gRPC + `envexec` 引擎） | 面向 IOI/CMS 的单次 CLI 沙箱工具 | 通用轻量进程/网络服务隔离工具（CTF/服务加固） | 无特权底层命名空间封装原语（Flatpak 基石） | 通用应用与构建任务容器运行时 |
| **CPU 时间限制与精度** | `cpuLimit`（**纳秒级**配置），cgroup v2 `cpu.stat` 统计；另支持 `cpuRateLimit`（CFS 带宽配额，1000≈1 核）与 `cpuSetLimit` 绑核 | `-t/--time` 支持**小数秒**；开启 `--cg` 时自动使用 cgroup 计时（旧 `--cg-timing` 已移除）；支持 `-x/--extra-time` 宽限期以测得真实超时耗时 | `--rlimit_cpu`（`RLIMIT_CPU`，**整秒级**，触发 `SIGXCPU`）；多线程/fork 易绕过单进程限制，需配合 `max_cpus` 或 cgroup CPU 控制器 | **不原生支持**（需外层 `systemd-run` / `setrlimit`） | cgroup v2 `cpu.max` 限流 + `cpu.stat` 统计（微秒级），无内置 OJ 风格 CPU 累计时间超限即杀逻辑（需外层轮询） |
| **挂钟时间（Wall-clock）** | `clockLimit`（**纳秒级**，防睡眠/I/O 死锁） | `-w/--wall-time`（小数秒） | `--time_limit`（**整秒级**，默认 600s） | **不原生支持**（需外层超时器） | 需外层调用方定时 `stop`/`kill` |
| **内存峰值与 cgroup v2** | 原生 cgroup v2：`memoryLimit`（字节）+ Linux ≥5.19 读取 `memory.peak`（旧内核回退 `wait4` `maxrss`）；可选 `dataSegmentLimit`/`strictMemoryLimit`（旧字段）；支持 swap 限制 | 原生 cgroup v2（`--cg`）：`--cg-mem`（KiB，物理内存）区别于 `--mem`（虚拟地址空间）；`--meta` 输出 `cg-mem`、`max-rss`、`cg-oom-killed` 标记 | 支持 `--use_cgroupv2` 与 `--cgroup_mem_max`（写 `memory.max`），以及 `--rlimit_as`（MiB，虚拟内存）。**关键短板**：`subproc.cc` 部分回收路径 `wait4(pid, &status, __WALL, NULL)` 不采集 `rusage`，且**无结构化 OJ `--meta` 指标文件**，需外层自行读取 `memory.peak` / `cpu.stat` | 仅支持 `--unshare-cgroup` 隔离视图，**不原生配置或计量** `memory.max` / `memory.peak`（需外包 `systemd-run --scope` 或手工写 cgroup 文件） | 原生 cgroup v2 `memory.max` + `memory.peak`，可精确限制物理内存并区分 OOM（exit 137），但短命任务采集需在删除容器前读 cgroup 文件 |
| **进程/线程数限制** | `procLimit`（cgroup `pids.max` + `RLIMIT_NPROC`） | `-p/--processes[=max]`（cgroup `pids` 控制器，涵盖线程） | cgroup `pids` 控制器 + `rlimit_nproc` | 不原生支持（外层 cgroup `pids.max`） | `--pids-limit`（cgroup `pids.max`） |
| **输出与磁盘限制** | `files` 内存/文件收集器自带 `max`（字节上限，超限触发 OLE）；`copyOutMax` 限制拷出文件大小 | `-f/--fsize`（`RLIMIT_FSIZE`，KiB，单文件上限，触发 `SIGXFSZ`）；`--quota=blocks[,inodes]` 限制整盒磁盘配额（手册推荐优先用 quota） | `--rlimit_fsize`（单文件字节上限） | 仅靠 `--tmpfs` 挂载大小间接约束 | tmpfs `--size` + 存储驱动配额，无原生单流 OLE 字节截断 |
| **Seccomp 过滤** | 默认启用安全 seccomp-BPF 策略，违规立即返回 `Dangerous Syscall` | 已集成 `libseccomp`（构建依赖 `libseccomp-dev`，由 `default.cf.in` 配置规则）；需注意 32 位兼容架构曾有 `SIGSYS` 问题（Issue #190） | 内置 **Kafel** DSL 编写细粒度 seccomp-BPF 策略，灵活性极强 | 支持 `--seccomp <fd>` 注入编译好的 BPF，但上游明确不内置默认策略（见 `SECURITY.md`）；0.8+ 提供 `--disable-userns` | 默认启用 Docker/OCI seccomp 策略（拦截约 40+ 高危 syscall，对正常编译器与 JVM 友好） |
| **冷启动与高频开销** | **极低（毫秒级）**：常驻服务，支持 cgroup 创建缓存与预置容器池，专为高频多测点设计 | **低（数毫秒~十余毫秒）**：纯 C 二进制，每次评测执行 `--init` / `--run` / `--cleanup` | **低**：纯 C++ 单进程拉起，无守护进程开销 | **极低**：纯 C 轻量封装，但缺少资源计量框架 | **偏高**：`runc`（Go）冷启动约 **80–100 ms+**（~10–15 MB RSS）；`crun`（C）约 **35–50 ms**（~1 MB RSS）。不适合单题几十个测点逐一新建容器，但对重型编译完全可接受 |

**主要一手来源**：
- `criyle/go-judge` 文档与仓库：[goj.ac](https://goj.ac)、[github.com/criyle/go-judge](https://github.com/criyle/go-judge)
- IOI `isolate` 手册与仓库：[github.com/ioi/isolate](https://github.com/ioi/isolate)、[isolate.1.txt](https://github.com/ioi/isolate/blob/master/isolate.1.txt)、[UCW Moe Isolate 文档](http://www.ucw.cz/moe/)
- Google `nsjail` 文档与源码：[nsjail.dev](https://nsjail.dev/)、[github.com/google/nsjail](https://github.com/google/nsjail)、[config.proto](https://github.com/google/nsjail/blob/master/config.proto)、[subproc.cc](https://github.com/google/nsjail/blob/master/subproc.cc)
- `containers/bubblewrap` 仓库与安全模型：[github.com/containers/bubblewrap](https://github.com/containers/bubblewrap)、[SECURITY.md](https://github.com/containers/bubblewrap/blob/main/SECURITY.md)
- Linux 内核 cgroup v2 官方文档：[docs.kernel.org/admin-guide/cgroup-v2.html](https://docs.kernel.org/admin-guide/cgroup-v2.html)
- `runc` 与 `crun` 仓库：[github.com/opencontainers/runc](https://github.com/opencontainers/runc)、[github.com/containers/crun](https://github.com/containers/crun)

---

## 二、OI 交互题（Interactive / Communication）支持分析

### 2.1 两种工程范式的本质差异

| 交互模式 | 典型代表 | 隔离边界 | 优点 | 风险与限制 |
| :--- | :--- | :--- | :--- | :--- |
| **双进程 + 双向管道/FIFO** | Codeforces / Polygon（`testlib.h` interactor）、DOMjudge interactive、CMS `Communication`（manager + stub + FIFO） | **强隔离**：用户程序与交互器分别运行在独立沙箱（不同 UID / PID / mount / cgroup），互不可见内存与测试输入文件 | 彻底杜绝用户代码窃取答案、篡改交互器状态或伪造退出码；天然支持跨语言（C++/Python/Rust/Java 等通用 `stdin`/`stdout`） | 存在 IPC 上下文切换开销、缓冲死锁与 `SIGPIPE` 竞争条件，需要编排层正确管理双进程生命周期 |
| **编译期 `grader` 链接** | IOI / CMS `Batch` with grader（用户实现头文件声明的函数，与官方 `grader.cpp` 编译链接成单一可执行文件） | **弱隔离（单进程共享地址空间）** | 零管道开销，可承受百万次级函数调用交互；无需维护双进程同步 | 恶意提交可通过指针越界读取 `grader` 全局变量、覆盖 `stdout` 输出伪造得分、调用 `_exit(0)` 绕过收尾校验。实际赛场往往需配合隐藏文件描述符、随机密钥 token 校验，或在安全敏感场景升级为 CMS `Communication`（用户链接轻量 `stub` 经 FIFO 与独立沙箱内的 `manager` 通信） |

**结论**：平台的 `Problem Plugin`（题型插件）协议应**同时支持两种模式**——对高频函数调用型 IOI 题提供“编译期 grader 注入”能力，而将**“双进程独立沙箱 + 双向管道”作为交互题默认安全基线**。

### 2.2 各沙箱对双进程交互题的实际支持

1. **`criyle/go-judge`（原生一等公民支持）**：
   - 在单次 `/run` 或 gRPC 请求中可传入多个 `cmd[]`（如 `cmd[0]` 为用户程序、`cmd[1]` 为交互器），**每个 `cmd` 运行在各自独立的容器与 cgroup 中**，各自拥有独立的 `cpuLimit`、`clockLimit`、`memoryLimit` 与只读文件视图。
   - 通过请求级 **`pipeMapping`** 字段连接任意两个命令的指定文件描述符（对应 `cmd.files` 槽位设为 `null`）：
     - `in: { index, fd }` 表示管道写端（数据流入管道，如用户 `stdout` fd=1），`out: { index, fd }` 表示管道读端（数据流出管道，如交互器 `stdin` fd=0），可成对建立全双工双向通道，也支持自定义高编号 fd（如 CMS 风格的非标准 fd）。
     - 支持 `proxy` 代理管道与收集器 `max` 上限，且新版支持将 pipe proxy 绑定独立 `cpuset`，防止高频数据搬运干扰被测程序的 CPU 计时。
     - **v1.14+ 新增 `exitOrder`**：精确记录多进程组中各进程的退出先后顺序（1、2……），极大简化了“究竟是用户先 RE 还是交互器先判定 WA 退出”的裁决逻辑。
2. **IOI `isolate`（成熟但依赖外层编排）**：
   - `isolate` 本身面向单盒（`--box-id`）执行，不内置多进程管道编排。
   - CMS 与 DOMjudge 的标准做法是：启动两个独立沙箱（或受控交互器 + 独立 box），在编排层使用匿名 `pipe()` 或在挂载目录内 `mkfifo()` 创建两条 FIFO，分别重定向双方的标准流或传入自定义 fd。
3. **`nsjail` / `bubblewrap` / OCI**：
   - 均无内置多进程交互编排。若用 `nsjail` 或 `bwrap`，需 `Judge Node` 自己调用 `pipe()` / `mkfifo()` 并拉起两个实例；若用两个独立 Docker 容器，则无法直接共享匿名内核 pipe，只能通过挂载同一宿主机目录的 FIFO 或 Unix Domain Socket 桥接，运维与清理复杂度显著高于 `go-judge`。

### 2.3 交互题工程深坑：超时、死锁与 `SIGPIPE` 清理

基于 CMS、DOMjudge 与 `go-judge` 的一线实践，交互题编排器必须处理以下四个经典边界故障：

1. **`SIGPIPE` 误杀交互器导致系统错误（SE）**：
   - **成因**：用户程序因数组越界、断言失败、MLE 等原因提前崩溃并关闭管道读端；交互器随后向该管道写入下一轮数据时，POSIX 内核会向交互器发送 `SIGPIPE`，默认行为直接杀死交互器。若编排层看到交互器非正常退出，极易误判为评测系统内部故障（CMS 历史经典问题）。
   - **对策**：
     - 交互器模板与 `testlib.h` 规范必须显式忽略 `SIGPIPE`（`signal(SIGPIPE, SIG_IGN)`），并在 `write`/`fprintf` 返回 `EPIPE` 时转为正常读取结束或交由编排层判定。
     - 编排层不能简单把交互器因 `SIGPIPE` 退出判成 System Error，而应结合 `exitOrder`（优先检查先退出的用户程序是否 RE/MLE/TLE）与交互器最终 verdict 综合裁决。
2. **双向缓冲死锁与 FIFO `open()` 阻塞死锁**：
   - 用户未 `fflush(stdout)` 或交互器未刷新输出会导致双方同时阻塞在 `read()`，CPU 时间几乎不增长。因此**必须配置合理的挂钟时间上限 `clockLimit` / `--wall-time`**（通常为 `cpuLimit` 的 2~3 倍或按轮次设定），不能只靠 `cpuLimit`。
   - 若使用命名管道 `mkfifo()`，单独以 `O_RDONLY` 或 `O_WRONLY` 打开会阻塞直到对端打开，双 FIFO 顺序不当极易在启动阶段就死锁；优先使用父进程预创建的匿名 `pipe()` 继承 FD，或在必须用 FIFO 时使用 `O_RDWR` / 非阻塞握手。
3. **单边退出后的挂起与原子清理**：
   - 当用户程序先退出（或被判 TLE/MLE），编排层必须确保写端 FD 立即关闭（向交互器传递 `EOF`），给交互器短暂宽限期输出最终 verdict，超时后强杀。
   - 清理阶段依赖 cgroup v2 `cgroup.kill` 原子终止双方各自 cgroup 内的全部子进程，杜绝后台孤儿进程残留占用管道写端导致另一方永远收不到 `EOF`。

**主要一手来源**：
- `criyle/go-judge` `pipeMapping`、`exitOrder` 与 pipe proxy cpuset：[github.com/criyle/go-judge](https://github.com/criyle/go-judge)、[github.com/criyle/go-judge/releases](https://github.com/criyle/go-judge/releases)、[goj.ac](https://goj.ac)
- CMS Task types（`Batch` / `Communication` / `Interactive`）与 FIFO/SIGPIPE 讨论：[cms.readthedocs.io](https://cms.readthedocs.io)、[github.com/cms-dev/cms](https://github.com/cms-dev/cms)
- DOMjudge 交互题机制：[domjudge.org](https://www.domjudge.org/)

---

## 三、重型 HDL 工具链适配（Verilog / Verilator / Chisel）

将面向 C++/Python 短命进程的 OI 沙箱直接套用到硬件描述语言（HDL）评测中，通常会连续踩中虚拟内存、多线程、seccomp、只读缓存与磁盘配额五个大坑。以下按具体工具链逐一核查事实与对策：

### 3.1 Icarus Verilog（`iverilog` + `vvp`）

- **资源与并发特征**：根据 `steveicarus/iverilog` 官方架构与维护者说明（Issues #495、#970），`iverilog` 编译器与 `vvp` 事件驱动仿真引擎核心**基本为单线程**（仅在开启 VCD 波形转储时可能使用一个独立后台线程处理 I/O 写入）。
- **内存特征**：`vvp` 是解释型虚拟机架构，对于课程教学级中小规模 Verilog 题开销极低（数十 MB~数百 MB），可直接运行在 Tier 1 沙箱（`go-judge` / `isolate`）中；但若测试平台包含超大存储数组、宽向量或长周期波形转储，内存和 VCD 文件体积会迅速膨胀至 GB 级，需通过 cgroup `memory.max` 与磁盘/文件大小上限防护，并禁止学生随意开启无限体积的 `$dumpvars`。

### 3.2 Verilator（`verilator` + C++ 编译器 `g++`/`clang++`）

- **两阶段重型资源特征**：Verilator 评测包含两个截然不同的高消耗阶段：
  1. **Verilation 阶段（RTL 解析与 C++ 生成）**：单进程构建庞大符号表并生成 C++ 源码，中小课程设计需数百 MB~数 GB，大型 SoC 设计峰值可达数十 GB。
  2. **C++ 编译与链接阶段（`make -j` / `--build-jobs`）**：拉起多进程工具链（`make` → `g++`/`clang++` → `cc1plus` → `as` → `ld`）。每个并行 C++ 编译任务通常消耗 **1–4 GB RAM**。若容器内盲目使用 `-j$(nproc)`，并发编译进程乘数效应会瞬间击穿 cgroup `memory.max`，被内核 OOM Killer 直接杀掉（exit code 137）或引发严重 swap 抖动。
- **沙箱与容器适配要点**：
  - **严格限制并行度**：拆分 Verilation 与 C++ 编译阶段，依据容器内存预算显式设置 `--build-jobs` / `-j`（例如 8 GB 内存上限下限制 `-j2`~`-j3`），避免依赖宿主核数自动扩展。
  - **控制单编译单元体积与编译器选型**：利用 `--output-groups` / `--output-groups-size`（如 512 MB）防止生成单个巨型 `.cpp` 撑爆编译器内存；在内存受限环境中优先选用 `clang++`（相较 `g++` 编译 Verilator 生成代码常有更低内存占用与更快编译速度），并可在受控缓存卷上启用 `ccache` 加速增量/公共 testbench 编译；超大型设计可考虑 `--hierarchical`。
  - **临时空间与共享内存**：C++ 编译器和汇编器频繁使用 `/tmp` 和共享内存，容器需显式放宽 `/tmp` 可写配额与 `--shm-size`（例如 1–2 GB），并放宽 `pids.max`（至少 ≥ 64–128）以容纳 `make` + 多路编译子进程树。

### 3.3 Chisel（Chisel 6+ / Scala / JVM / Mill / sbt / Coursier / `firtool`）

Chisel 是重型 HDL 评测中对沙箱约束最敏感的技术栈，存在四类典型“一运行就炸”的工程陷阱：

1. **虚拟地址空间限制（`RLIMIT_AS`）与 cgroup 物理内存（`memory.max`）的致命冲突**：
   - HotSpot JVM 启动时会一次性向内核 `mmap` 预留远超实际物理使用量的连续虚拟地址空间（包含最大堆、CompressedOops 区域、Metaspace、JIT CodeCache、各线程栈）。
   - 如果使用 `isolate --mem`、`nsjail --rlimit_as` 或 `go-judge` 严格地址空间限制，JVM 即使物理内存仅用 300 MB 也会在启动瞬间报错 `Could not reserve enough space for object heap` 崩溃。
   - **正确做法**：**绝不对 JVM 施加紧绷的 `RLIMIT_AS`**，一律改用 **cgroup v2 `memory.max`** 限制物理内存，同时显式传递 JVM 参数（`-Xms`、`-Xmx`、`-XX:MaxMetaspaceSize`、`-XX:ActiveProcessorCount=N`），既控制物理 RSS 与默认 GC/JIT 线程数，又避免某些内核版本与旧 JDK 组合下 `-XX:+UseContainerSupport` 误读宿主机总内存导致过量预留。
2. **激进 Seccomp 策略与进程/线程上限（`pids.max`）**：
   - JVM 运行时高度依赖 `mmap`/`mprotect`（JIT 代码生成）、`clone`/`futex`（GC 与编译线程池）及信号处理。OI 极简白名单型 seccomp 极易误杀 JVM（触发 `SIGSYS`），需使用兼容容器默认集的宽松 seccomp 策略。
   - JVM + Scala 编译器 + 后台线程极易超过低 `pids.max`（如 16/32），建议 `pids.max` 至少设为 **256–512** 并通过 `-XX:ActiveProcessorCount` 限制并发线程规模。
3. **断网沙箱下的离线依赖缓存（Coursier / Ivy）与只读挂载锁冲突**：
   - 评测容器必须断网（`--network=none`），因此依赖必须提前预热到缓存目录并通过 `COURSIER_CACHE`（以及遗留插件所需的 `SBT_IVY_HOME` / `-Dsbt.ivy.home`）注入，并强制开启离线模式：`COURSIER_MODE=offline`（或 `-Dcoursier.mode=offline`）以及 `sbt -offline` / `offline := true`。
   - **只读挂载坑点**：直接将宿主机缓存以 `:ro` 挂载进容器时，Coursier / sbt 往往仍会尝试在缓存目录内创建 `.lock` 锁文件或元数据而报 `Read-only file system` 错误。**最佳实践**是利用 **OverlayFS**（将预热缓存作为只读 `lowerdir`，每任务分配独立临时 `upperdir`/`workdir`）或在容器镜像层中内置只读基准缓存并在任务结束时直接销毁容器可写层，既零污染又避免写锁报错。
4. **构建工具守护进程与 Chisel 6+ `firtool`（CIRCT）离线二进制**：
   - **禁用后台常驻守护进程**：Mill 默认会启动后台 server 进程并持有目录锁，在一次性评测沙箱中必须加 **`mill --no-server`**（前台执行、用完即退）；sbt 需使用 `sbt --batch` 并隔离每个任务的 `~/.sbt` / 项目 `target/` 目录。
   - **Chisel 6+ `firtool` 离线供给**：从 Chisel 6.0 起，Chisel 依赖 LLVM/CIRCT 的原生 `firtool` 二进制将 FIRRTL 降级为 SystemVerilog，默认会在首次运行时自动联网下载并校验。在断网沙箱中必须预装匹配版本的 `firtool`，并通过环境变量 **`CHISEL_FIRTOOL_PATH`**（或 JVM 属性 `-Dchisel.firtool.path`）显式指向二进制目录，或在构建缓存中预置 `org.chipsalliance::llvm-firtool` 依赖。

**主要一手来源**：
- Icarus Verilog 架构与多线程讨论：[github.com/steveicarus/iverilog](https://github.com/steveicarus/iverilog)
- Verilator 官方指南与内存/并发编译选项：[verilator.org/guide/latest/](https://verilator.org/guide/latest/)、[github.com/verilator/verilator](https://github.com/verilator/verilator)
- Chisel 6+ `firtool` 离线配置文档：[chisel-lang.org](https://www.chisel-lang.org/)
- Mill `--no-server` 官方文档：[mill-build.org](https://mill-build.org/)
- Coursier 缓存与离线环境变量文档：[get-coursier.io/docs/cache](https://get-coursier.io/docs/cache)

---

## 四、部署与运维约束（裸机 Linux vs Docker Compose）

### 4.1 嵌套沙箱的内核权限本质

`go-judge`、`isolate`、`nsjail` 都在内部创建 Linux namespaces、挂载 `/proc` 或 bind-mount、操作 cgroup v2 子树。当 `Judge Node` 本身运行在 Docker 容器中（如用户期望的“单机 `docker compose` 一键部署”）时，就构成了**嵌套沙箱**。Docker 默认安全配置会移除 `CAP_SYS_ADMIN`、挂载只读 `/sys/fs/cgroup`、并用默认 seccomp 拦截 `unshare`/`clone(CLONE_NEW*)`/`mount`，从而导致内层沙箱直接 `EPERM` 失败。

### 4.2 各方案的裸机与 Docker 部署权限矩阵

| 方案 | 裸机 Linux 部署要求 | Docker / `docker compose` 内部运行要求 | 安全性与运维评价 | 维护活跃度（截至 2026） |
| :--- | :--- | :--- | :--- | :--- |
| **`criyle/go-judge`** | root 运行，或通过 systemd D-Bus 委派 cgroup v2 瞬态 scope；若权限不足会回退 `rlimit`/`rusage`（建议生产开启 `-no-fallback` 禁止静默降级） | 官方标准方式：`--privileged --shm-size=256m`；降权替代方案需 `--cap-add=SYS_ADMIN` + `SETUID`/`SETGID` + `--security-opt seccomp=unconfined` + cgroup v2 委派 | **一键部署最友好**：官方维护多架构 Docker 镜像与二进制；但生产高安全场景仍推荐 `Judge Node` 跑在独立裸机/VM 上，降低 `--privileged`/`CAP_SYS_ADMIN` 逃逸面 | **高**：持续活跃发布，已迭代至 **v1.14.0**（2026），提供 `linux_amd64`/`arm64` 预编译产物 |
| **IOI `isolate`** | 推荐 root/setuid + `isolate.service` + **`isolate-cg-keeper`** 守护进程，由 systemd 委派 `isolate.slice` / `isolate.scope`，并通过 `/run/isolate/cgroup` 动态传递 cgroup 根路径 | **坑点较多**：标准 Docker 容器无 systemd 作为 PID 1，`isolate-cg-keeper` 容易因找不到 systemd 托管切片报错；虽新版改为动态发现当前 cgroup 路径，仍需 `--privileged` 或特殊 cgroup 委派配置，社区与官方文档均**不建议**在 Docker 内嵌套运行 | 裸机 + systemd 下是 IOI 级黄金标准，但在 `docker compose` 一键部署场景中运维阻力最大 | **中-高**：以 `master` 滚动提交稳定维护，持续跟进 cgroup v2、`libseccomp` 与 Debian/Ubuntu 打包 |
| **Google `nsjail`** | root 或非特权 user namespaces（需宿主内核允许 `unprivileged_userns_clone` 且未被 Ubuntu 24.04+ AppArmor 拦截）；cgroup v2 需 `--use_cgroupv2` + 可写委派路径 | 需 `--cap-add=SYS_ADMIN` + `--security-opt seccomp=unconfined`（或定制放行 `clone`/`unshare` 的 seccomp）+ cgroup v2 委派 | 适合作为 CTF/单次隔离工具，但用于 OJ 仍需自研外层资源计量、交互管道与清理框架，投入产出比低于 `go-judge` | **低-中**：主分支零星维护，正式 GitHub Release 稀少（`v3.6` 等），主要靠发行版下游打包 |
| **`containers/bubblewrap`** | 主打无特权 user namespaces（0.11–0.13 线逐步弃用 setuid），但在 **Ubuntu 24.04+** 默认开启 AppArmor userns 限制时会直接 `Permission denied` | 容器内默认 seccomp 拦截 `unshare(CLONE_NEWUSER)`，需放开 seccomp/AppArmor，且依然缺少 cgroup 资源限制与计量 | 仅适合作为底层文件系统/命名空间隔离原语，不适合作为独立评测沙箱 | **高**：0.11.x–0.13.x 活跃迭代，Flatpak 生态核心组件 |
| **OCI / Docker（`crun`/`runc`）** | `Judge Node` 直接调用本地 Docker / containerd / Rootless Podman 创建同级（sibling）容器，每个重型任务独立容器 + `--network=none` + cgroup v2 限额 | 若 `Judge Node` 在 `docker compose` 中，常见做法为挂载宿主 `/var/run/docker.sock`（DooD，可创建宿主机同级容器、避免 DinD 嵌套性能损耗）或部署独立 DinD/Podman sidecar。**安全注意**：DooD 使 `Judge Node` 控制面等同宿主 Docker root，因此仅应由受信任的 `Judge Node` 守护进程访问 socket，绝不可挂载进用户代码容器 | **重型工具链最优解**：天然实现“镜像即环境”（Verilator/Chisel/JDK/Mill/firtool 全部封装在版本化镜像内），免去宿主机工具链污染 | **极高**：云原生与容器标准基础设施 |

### 4.3 关键运维警示

1. **禁止 `--cgroupns=host` 与 `CAP_SYS_ADMIN` 组合**：在 cgroup 命名空间共享宿主视图时赋予 `CAP_SYS_ADMIN` 会暴露整个宿主机 cgroup 树，存在经典容器逃逸风险；必须坚持 `--cgroupns=private`（Docker 现代默认）与 cgroup v2 委派。
2. **Linux 内核版本基线建议 ≥ 5.19**：确保同时具备 cgroup v2 `cgroup.kill`（5.14+）与 `memory.peak`（5.19+），从而获得无需轮询的精确峰值内存统计与无泄漏进程树清理。
3. **Ubuntu 24.04+ 非特权 userns 限制**：若未来任何组件尝试采用非特权 user namespaces（如 `bwrap` 或 rootless 模式），需预先考虑 Ubuntu 24.04+ 默认 AppArmor 策略（`kernel.apparmor_restrict_unprivileged_userns=1`）带来的部署失败问题。

---

## 五、面向本平台 `Judge Node` 的架构建议

结合 `GLOSSARY.md` 中“**Panel（面板）**与**Judge Node（测评节点）**解耦、**Judge Node** 声明自身工具链能力、**Problem Plugin（题型插件）**封装评测行为”的设计，建议采用**两级沙箱抽象接口（Sandbox Tier）**：

1. **统一抽象，双引擎落地**：
   - **Tier 1：`go-judge` 执行引擎（默认内置于标准 `Judge Node`）**
     - 覆盖：传统算法题、SPJ、OI 交互题（通过 `pipeMapping` + `exitOrder` 原生支持双进程独立沙箱交互）、编译期 `grader` 链接题、轻量 Icarus Verilog 题。
     - 部署模式：单机 `docker compose` 模式下可作为独立 sidecar 容器（`criyle/go-judge`）一键拉起；生产裸机/VM 模式下直接以 systemd 服务运行并开启 `-no-fallback` 确保 cgroup v2 硬约束生效。
   - **Tier 2：OCI 容器执行引擎（按需由重型 `Judge Node` 启用并向 `Panel` 声明）**
     - 覆盖：Verilator 仿真编译、Chisel（JVM + Mill/sbt + `firtool`）、大型多文件工程/系统编程题。
     - 约束规范：强制 `--network=none`、`--pids-limit`、cgroup v2 `--memory`（禁用 `RLIMIT_AS` 误杀 JVM）、显式 `-j`/`--build-jobs` 与 `-Xmx`/`-XX:ActiveProcessorCount` 注入、离线预热镜像（内置 `CHISEL_FIRTOOL_PATH` 与 `COURSIER_CACHE` + `COURSIER_MODE=offline` + `mill --no-server`），并使用只读基础镜像层 + 任务级临时可写层避免锁冲突与跨提交污染。
     - 性能优化：在 `Judge Node` 宿主上优先配置 **`crun`** 替代 `runc` 降低容器冷启动开销。
2. **明确可留待后续 ADR 拍板的边界**：
   - `docker compose` 一键体验部署与高安全多租户生产部署采用分级安全档位文档（体验档：`go-judge` privileged sidecar / DooD；生产档：独立 VM 隔离的裸机 `Judge Node` + 独立网络隔离）。
   - `Problem Plugin` 的执行计划（Execution Plan）协议需显式携带两类提示字段：所需沙箱层级/能力标签（如 `sandbox: precision-oj` vs `sandbox: oci-toolchain` + 镜像标识）、以及交互拓扑描述（多进程 `pipeMapping` 或编译期 `grader` 注入）。
