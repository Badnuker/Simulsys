# 主流测评平台协议与分布式架构调研

Type: research
Status: resolved

## Question

调研代表性开源测评平台的一手架构文档与源码——涵盖通用课程/多题型平台（如 PrairieLearn）、分布式 OI/ACM 测评系统（如 HydroOJ、DMOJ、DOMjudge、CMS）以及常见硬件/EDA 自动评测实践（如基于 Verilator/容器的评测流水线）——提炼可供本平台借鉴的架构事实与反模式：

1. **Panel 与 Judge Node 通信协议**：Pull（长轮询/队列消费）vs Push（WebSocket/gRPC 双向流）的实际取舍、节点心跳与能力标签（Capability）上报方式、断连恢复与幂等处理。
2. **多阶段与并行评测抽象**：这些系统如何抽象“编译/综合 → 测试点/仿真并行执行 → Special Judge / 交互器 / 汇总评分”的多阶段流水线，以及如何避免插件作者自己处理线程和节点调度。
3. **测试数据分发与缓存**：多台异构 `Judge Node` 如何获取、校验（如内容哈希/版本）和缓存大体积测试数据包与工具链依赖。
4. **题型扩展机制**：现有平台支持多题型（客观题 + 主观题 + 编程题 + 硬件题）时的成功设计与已知痛点（如前后端耦合、Schema 表达力不足等）。

## Answer

已完成对 PrairieLearn、DMOJ (`judge-server`/`online-judge`)、HydroOJ (`hydro-dev/Hydro`)、DOMjudge、CMS 以及 Gradescope + 开源 EDA（Verilator/Yosys/cocotb）一手文档与源码的架构调研，完整报告见 [existing-judge-and-assessment-architectures.md](../research/existing-judge-and-assessment-architectures.md)。

### 可执行的架构借鉴与反模式结论

1. **Panel 与 Judge Node 通信协议（流上按需拉取 + 能力标签 + Lease 幂等）**：
   - 采用 `Judge Node` 主动发起的 **WebSocket / gRPC 双向长连接**（友好穿越反代且支持即时 `cancel` 与长耗时仿真日志流），任务派发走 **Credit / Pull-over-Stream** 以兼具 Pull 的背压与 Push 的低延迟；每个任务绑定单调 `attempt_id` 与心跳 Lease 续约以保证断连恢复幂等。
   - **规避反模式**：节点只上报**环境与工具链能力标签（Capability）**，禁止像 DMOJ `handshake` 那样全量上报本地题单（数千题规模下导致握手包膨胀），也禁止像 CMS `cms.conf` 那样静态硬编码节点清单。
2. **多阶段与并行评测抽象（声明式 Stage DAG + 不可变构件解耦）**：
   - 借鉴 CMS 的 `compile`/`evaluate` 作业解耦与 `TaskType × ScoreType` 正交拆分，以及 HydroOJ/DMOJ 声明式 `subtasks` 与 DOMjudge `multi-pass` 文件约定：`Problem Plugin` 不碰线程或节点调度，仅产出声明式阶段 Plan（`build` → 不可变 `Artifact` → `fanout_cases` 跨节点并行 → `aggregate` 评分与指标汇总）。
   - **规避反模式**：严禁像 DOMjudge 那样让多台节点对同一提交各自重复编译（已导致 DOMjudge #3143 编译不一致死循环），严禁像 CMS 已弃用的 `TwoSteps` 那样同进程链接选手代码与评委逻辑，也避免 Gradescope/PrairieLearn 单容器黑盒导致硬件题 Verilator 编联产物无法跨节点并行跑 cocotb 仿真。
3. **测试数据分发与缓存（独立对象存储 + 内容寻址 CAS + 亲和调度）**：
   - 测试数据包与构建产物存独立对象存储，以覆盖配置与全部文件的整体 `manifest_digest`（SHA-256）标识，`Judge Node` 按需拉取并维护本地内容寻址缓存（CAS）与磁盘水位淘汰策略（借鉴 DOMjudge `diskspace_error`），同时通过能力标签与缓存亲和性避免大体积 EDA 镜像/数据集冷拉取惊群。
   - **规避反模式**：不依赖 DMOJ 式外部 NFS 同步，不把大二进制塞进 CMS 式关系型 DB Large Object，也不在每次提交时像 PrairieLearn 那样重新打包传输大型测试集，且缓存键必须包含题型配置哈希以杜绝 HydroOJ 式陈旧配置错配。
4. **题型扩展机制（Schema 驱动解耦 + 统一 `GradeReport` + 分级执行通道）**：
   - 融合 PrairieLearn 的结构化生命周期与 Gradescope `results.json`（含可见性控制与自定义指标）的极简结果契约：`Problem Plugin` 通过版本化 JSON Schema（题目配置、作答载荷、反馈扩展）解耦前后端（避免 PrairieLearn 服务端拼接 HTML 强耦合），统一输出 `GradeReport`，按题型路由至同步轻量评测（客观题）、人工/混合批改（主观题/Rubric）或异步多阶段沙箱 DAG（编程/交互/硬件 EDA 题）。
