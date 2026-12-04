# 三层沙箱隔离、独立边车权限收口与正交执行原语

Status: accepted

`Judge Node` 面向不同负载采用 **Tier 0 / Tier 1 / Tier 2 三层隔离模型**（纯插件内执行、`criyle/go-judge` 独立隔离边车、按需启用的 OCI/`crun` 容器），通过 **Host Sandbox Broker** 向 `Problem Plugin` 仅暴露 `RunProcess` 与 `RunProcessGroup` 两个正交声明式执行原语（辅以本地 `FileHandle` 复用），并以 **cgroup v2 物理内存（`memory.max` / `memory.peak`）** 作为统一真源、默认禁用紧绷 `RLIMIT_AS`，从而在毫秒级 OI 精准计量、重型 HDL 工具链兼容与最小 Linux 权限边界之间取得平衡。

## Considered Options

- **全题型统一使用 OCI 容器沙箱**：可简化引擎数量，但容器冷启动开销（即便 `crun` 仍为数十毫秒）与缺乏原生双进程 `pipeMapping`/`exitOrder` 编排，会显著拖累高频多测试点 OI 题与交互题的性能及工程复杂度。
- **将 `go-judge/envexec` 直接以 Go 库内嵌进 `Judge Node` 主进程**：可省去一个本地边车进程，但会迫使负责联网通信与插件调度的 `Judge Node` 主进程整体持有 root / `CAP_SYS_ADMIN` 权限，同时在多线程 Go 进程内执行 `fork`/`unshare` 存在稳定性隐患。
- **按业务意图拆分 `RunBuild`/`RunTestCase`/`RunInteractive`/`RunContainer` 多个沙箱 RPC**：接口表面直观，但底层参数高度重复，且面对 Verilator/Chisel 等“构建即执行仿真”的混合流程容易造成语义分裂与双套维护成本。
- **对所有沙箱默认施加紧绷 `RLIMIT_AS` 虚拟地址空间限制，或以 `:ro` 直接挂载宿主机依赖缓存**：会直接导致 HotSpot JVM（Chisel）在启动预留地址空间时崩溃，并使 Coursier/sbt 因无法在只读目录写入 `.lock` 锁文件而失败。
- **Tier 0/1/2 分层 + 独立沙箱边车/按需 OCI + 正交执行原语 + cgroup v2 物理内存真源 + 镜像化/OverlayFS 缓存（采用）**：将内核特权严格收敛到极简沙箱边车与受控容器运行时，插件契约通过 `Sandbox Profile` 解耦底层引擎，同时完整兼顾 OI 精准计时、双进程交互与重型 Verilog/Chisel 离线构建。

## Consequences

- `Judge Node` 主进程在生产与单机部署中均保持非特权运行，通过本地 UDS/gRPC 调用独立 `go-judge` 边车；仅启用重型能力的节点才集成容器运行时（优先 Rootless Podman/`crun` 或受控 VM 宿主机容器引擎），纯轻量/OI 节点零容器引擎依赖。
- 宿主机 Linux 内核推荐基线锁定为 **≥ 5.19**（具备 `cgroup.kill` 与 `memory.peak`），生产环境强制启用 `go-judge -no-fallback` 杜绝 cgroup 静默降级；单机 `docker compose` 体验档允许 `go-judge` 边车以受控特权方式运行，但硬性禁止 `--cgroupns=host` 与 `CAP_SYS_ADMIN` 组合，且绝不向任何任务容器暴露容器 socket。
- 所有 `Problem Plugin` 不得直接操作 cgroup/namespace/seccomp 或硬编码引擎私有参数，必须声明 `Sandbox Profile` 与 `Toolchain Image`（如有）；Host Sandbox Broker 负责对 `isolated_single` 绑定独占物理核、对 `heavy_parallel` 注入标准资源预算环境变量（`SIMULSYS_CPU_CORES`、`SIMULSYS_MEMORY_MB`）、强制断网/非 root/`--cap-drop=ALL`、并在任务取消或宽限期届满后用 `cgroup.kill` 原子清空进程树。
