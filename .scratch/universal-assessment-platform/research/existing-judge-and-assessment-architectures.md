# 主流测评平台协议与分布式架构调研

> **调研范围**：PrairieLearn、DMOJ (`judge-server` / `online-judge`)、HydroOJ (`hydro-dev/Hydro` / `@hydrooj/hydrojudge`)、DOMjudge、CMS (Contest Management System)，以及 Gradescope 与开源 EDA（Verilator / Yosys / cocotb）自动评测实践。
>
> **术语约定**：本文在讨论本平台设计结论时严格遵循 [GLOSSARY.md](../../../GLOSSARY.md) 的规范术语——**Panel（面板）**、**Judge Node（测评节点）**、**Assessment（测评活动）**、**Problem Plugin（题型插件）**；在描述外部系统源码与文档时保留其原有专有组件名（如 DOMjudge 的 `judgehost`、CMS 的 `Worker`、PrairieLearn 的 `grader-host` 等）。

---

## 横向架构总览

| 平台 | 控制面 / 执行面通信模式 | 能力声明与路由 | 多阶段与跨节点并行粒度 | 测试数据与工具链分发 | 多题型扩展机制 |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **PrairieLearn** | **Pull（消息队列）**：Web 节点打包入队（SQS / 内部队列），`apps/grader-host` 拉取执行并回传结果队列 | 按题目 `externalGradingOptions.image` 指定容器镜像，无细粒度硬件标签路由 | **单提交单容器黑盒**：容器内自行组织编译/测试；无平台级跨节点测试点拆分 | 提交时将题目测试文件、课程共享文件与学生代码打包为 tar 归档（经 S3/挂载）+ 节点拉取 Docker 镜像 | 极强：声明式 `question.html` 元素组件（`prepare/render/parse/grade`）+ `server.py`（Python zygote 同步评测）+ `External` Docker 异步评测 + `Manual` 人工批改 |
| **DMOJ** | **Push（持久 TCP 双向二进制流）**：`dmoj/packet.py` 经 `bridged` 建立长连接，zlib + JSON 帧传输 | 握手（`handshake`）上报 `id/key`、本地 `executors` 与 `supported-problems` 列表 | **单提交单节点串行/本地批处理**：`dmoj/graders/`（Standard / Interactive / Signature）在单节点内完成全部 batch | **无内置协议分发**：依赖外部文件系统/同步（`problem_storage_globs` 扫描含 `init.yml` 的目录），本地 `ProblemDataManager` 读取 | 面向编程题为主：`graders/` + `init.yml`（`batched`、`checker`、`generator`、`interactive`、`signature`） |
| **HydroOJ** | **Push/双向流（WebSocket）**：`hydrooj` 与 `@hydrooj/hydrojudge` 守护进程通过 WebSocket 收发任务与实时状态 | 节点连接注册、并发度与本地沙箱配置 | **单提交节点内流水线**：按 `config.yaml` 中 `subtasks` 依赖与题型处理器（`default/interactive/submit_answer/objective`）编排 | 对象存储（S3/MinIO/GridFS）拉取测试数据包并缓存于 `--cache` 目录 | 中等偏强：内置 `default`、`interactive`、`submit_answer`、`objective`（客观题）等题型，支持插件扩展 |
| **DOMjudge** | **Pull（HTTP REST 轮询）**：`judgedaemon` 周期调用 `POST /api/v4/judgehosts/fetch-work` 与 `add-judging-run` | 节点注册（hostname）、可用性开关与按需抓取语言/题目 executable | **跨节点测试点级并行（`JudgeTask`）**：将单次提交拆为多个 `JudgeTask` 由多台 `judgehost` 并行跑；支持 `multi-pass` 与 `interactive`；**但编译在各节点重复执行** | 按需通过 API 拉取测试点与 executable ZIP，以 `md5sum` 校验并本地缓存，配 `diskspace_error` 自动清理 | 面向 ICPC 编程题为主：基于 ICPC Problem Package 格式 + executable ZIP（`build`/`run`）+ `special_run` / `multi-pass` |
| **CMS** | **Push（异步 TCP JSON-RPC）**：`EvaluationService` 通过自定义 JSON-RPC（`\r\n` 分隔）向 `Worker` 下发作业 | 静态配置驱动（`cms.conf` 显式列出服务与 `Worker` 拓扑） | **跨节点阶段分离 + 测试点级并行**：将 `compile` 与 `evaluate` 彻底拆为独立作业，编译产物回存后由任意 `Worker` 并行评测；正交拆分 `TaskType` 与 `ScoreType` | 全部存储于 PostgreSQL Large Object，各节点经 `FileCacher` 按内容摘要（digest）按需拉取与本地缓存 | 编程题细分类目：`TaskType`（`Batch` / `Communication` / `OutputOnly` / `Interactive`，弃用 `TwoSteps`）× `ScoreType`（`Sum` / `GroupMin` / `GroupMul` / `GroupThreshold`） |
| **Gradescope + 开源 EDA** | **Pull/容器调度（BYOC）**：每提交启动隔离容器执行 `/autograder/run_autograder` 并产出 `results.json` | 作业级自定义 Docker 镜像（由 `setup.sh` 预先构建） | **单容器内多阶段脚本流水线**：常见 `Verilator --lint-only` → `Yosys` 综合/面积时序提取 → `Verilator` C++ 编联 → `cocotb`/`pytest` 仿真 → 波形与 `results.json` | 工具链预烘焙进巨大 Docker 镜像（Ubuntu + OSS CAD Suite/Verilator/Yosys/cocotb），每提交只挂载学生源码 | 高度自由但强黑盒：通过统一的 `results.json` 协议解耦展示与打分，支持可见性分级与 Leaderboard，但平台无从介入内部并行 |

---

## 一、Panel 与 Judge Node 通信协议

### 1.1 Pull 模式（REST 轮询 / 队列消费）的工程事实

1. **DOMjudge（HTTP REST Pull + 细粒度任务表）**
   - `judgedaemon`（位于 `judge/judgedaemon.main.php`）在主循环中向 `domserver` 的 Symfony API 控制器（`webapp/src/Controller/API/JudgehostController.php`）发送 `POST /api/v4/judgehosts/fetch-work` 拉取待执行的 `JudgeTask`，每跑完一个测试点通过 `POST /api/v4/judgehosts/add-judging-run/{hostname}/{judgeTaskId}` 回传结果，实现心跳与拉取合二为一（[DOMjudge 仓库](https://github.com/DOMjudge/domjudge)、[DOMjudge Judgehost 手册](https://www.domjudge.org/docs/manual/main/install-judgehost.html)、[DOMjudge Judging 手册](https://www.domjudge.org/docs/manual/main/judging.html)）。
   - **优势**：无状态 HTTP 天然穿越反向代理/负载均衡，节点横向扩容无需维护控制面长连接表，天然具备背压（节点忙就不拉任务）。
   - **取舍**：实时中断（如取消正在跑的评测）只能等下一次轮询或通过 `valid=0` 在结果回传/拉取下一任务时感知；同时状态机依赖数据库事务严格维护任务有效性标志。

2. **PrairieLearn（SQS 队列消费 + S3 载荷解耦）**
   - 外部评测子系统将 Web 控制面（`apps/prairielearn`）与执行节点（`apps/grader-host`）通过消息队列（生产环境为 Amazon SQS `jobsQueue` / `resultsQueue`）和对象存储（Amazon S3）解耦：控制面将提交与题目文件打包为 tar 归档上传后入队，`grader-host` 拉取消息、执行 Docker 容器并将结果回传（[PrairieLearn 仓库](https://github.com/PrairieLearn/PrairieLearn)、[PrairieLearn External Grading 文档](https://docs.prairielearn.com/externalGrading/)）。
   - **断连与超时恢复**：依赖队列的 Visibility Timeout 与题目配置的 `externalGradingOptions.timeout`（默认 30 秒，上限 600 秒）进行超时强杀与任务重投，避免了节点宕机导致任务永久丢失（[PrairieLearn External Grading 文档](https://docs.prairielearn.com/externalGrading/)）。

### 1.2 Push / 双向流模式（持久 TCP / WebSocket / RPC）的工程事实

1. **DMOJ（自定义持久 TCP 二进制帧 + `bridged` 代理）**
   - `DMOJ/judge-server` 中的 `dmoj/packet.py` 主动向站点侧守护进程 `bridged`（`python manage.py runbridged`）发起 TCP 连接，使用 zlib 压缩的 JSON 数据包通信（[DMOJ/judge-server 仓库](https://github.com/DMOJ/judge-server)、[DMOJ 节点搭建文档](https://docs.dmoj.ca/#/judge/setting_up_a_judge)）。
   - **握手与能力上报**：连接建立时发起 `handshake`，携带 `id`、`key`、可用语言 `executors` 映射以及本地扫描到的 `supported-problems` 清单；运行期通过 `ping` / `ping-response` 监测延迟与节点负载，并通过 `submission-request`、`grading-begin`、`test-case-status`、`abort-grading` 实现全双工流式状态推送与即时中止（[DMOJ/judge-server](https://github.com/DMOJ/judge-server)、[DMOJ/online-judge](https://github.com/DMOJ/online-judge)）。
   - **暴露的痛点（反模式）**：因为 `handshake` 一次性上报节点本地全部 `supported-problems`，在题库规模达到约 9,000+ 题时曾触发握手解包与缓冲区边界问题，迫使 `packet.py` 专门修复大数据包处理（[DMOJ/judge-server](https://github.com/DMOJ/judge-server)）。这说明**节点不应向控制面枚举全量“本地缓存了哪些题”，而应只上报“环境与工具链能力标签（Capability）”**。

2. **HydroOJ（WebSocket 双向长连接）**
   - `packages/hydrojudge`（`@hydrooj/hydrojudge`）作为独立评测守护进程，通过 WebSocket 与 `packages/hydrooj` 建立长连接，用于接收分发任务并实时流式回传每个测试点的判题进度与日志（[hydro-dev/Hydro 仓库](https://github.com/hydro-dev/Hydro)）。
   - **取舍**：WebSocket 对防火墙/TLS 代理（Nginx/Caddy）比自定义裸 TCP 友好得多，同时保留了服务端主动推送、取消任务与实时进度流能力；但必须做好版本协议兼容校验，Hydro v4/v5 主版本升级时任务载荷格式变化容易造成控制面与守护进程不兼容。

3. **CMS（异步 TCP JSON-RPC + 静态节点配置）**
   - CMS 的 `EvaluationService` 与 `Worker` 等分布式服务之间采用自定义 TCP JSON-RPC 协议（每个请求为含方法名、`__data`、`__id` 的 JSON 对象，以 `\r\n` 结尾），由 `EvaluationService` 维护队列并将编译/评测作业分发给空闲 `Worker`（[CMS Running CMS 文档](https://cms.readthedocs.io/en/latest/Running%20CMS.html)、[cms-dev/cms 仓库](https://github.com/cms-dev/cms)）。
   - **局限性**：节点清单与服务地址写在各机器共享的静态 `cms.conf` 文件中，缺乏云原生/动态自托管场景下的弹性节点自动注册与动态能力发现。

### 1.3 通信协议对比与对本平台的启示

- **为什么“纯 Pull”不够、“纯裸 TCP Push”过重？**
  - 纯 HTTP 短轮询难以实现即时任务取消（`abort`）和长耗时仿真/编译（如 Verilator 综合仿真耗时数十秒）的实时日志流；
  - DMOJ 式自定义裸 TCP + 专用 `bridged` 进程增加运维复杂度与反代穿越成本，CMS 式静态 `cms.conf` 无法适应异构 `Judge Node` 动态上下线。
- **推荐方向（混合模型：WebSocket/gRPC 双向控制流 + 显式 Lease 幂等）**：
  - `Judge Node` 主动向 `Panel` 发起长连接（WebSocket 或 gRPC Bidirectional Stream，友好穿越 HTTPS/反代），注册**声明式能力标签（Capability Tags）**（如 `os/arch`、`sandbox:nsjail`、`toolchain:gcc-13`、`toolchain:verilator-5.028`、`gpu:none`、`max_concurrency`），**严禁上报全量题目清单**。
  - 任务派发采用 **Credit / Pull-over-Stream（节点按空闲槽位主动请求拉取，控制面经流下发）**，兼具 Pull 的天然背压与 Push 的零延迟派发/即时 `cancel` / 实时阶段日志回传。
  - **幂等与断连恢复**：每个派发任务绑定单调递增的 `attempt_id`（或 `lease_token`）与心跳续约（Lease TTL）；`Panel` 仅接受当前活跃 `attempt_id` 的结果上报，节点失联或 Lease 过期后自动作废旧任务（避免 DOMjudge #3143 式残留脏任务）并安全重派。

---

## 二、多阶段与并行评测抽象

### 2.1 四种代表性抽象范式对比

1. **CMS：阶段彻底解耦（Compile Job → Artifact → 并行 Evaluate Jobs）× 评分正交拆分**
   - **两阶段解耦**：`EvaluationService` 将一次提交显式拆为两类作业——**Compile Job**（将选手源码与出题人 grader 编译为可执行产物）与 **Evaluate Job**（将编译产物与单个测试点投入 `isolate` 沙箱运行）。编译产物写回共享存储（PostgreSQL + `FileCacher` 摘要索引）后，同一提交的数十个测试点可由集群内**任意空闲 `Worker` 并行执行，无需重复编译**（[cms-dev/cms 仓库](https://github.com/cms-dev/cms)、[CMS Task types 文档](https://cms.readthedocs.io/en/latest/Task%20types.html)）。
   - **执行模型与汇总评分正交分离**：CMS 将“怎么跑”抽象为 **`TaskType`**（`Batch`、`Communication`、`OutputOnly`、`Interactive`），将“怎么算分”抽象为独立的 **`ScoreType`**（`Sum`、`GroupMin`、`GroupMul`、`GroupThreshold`）（[CMS Task types](https://cms.readthedocs.io/en/latest/Task%20types.html)、[CMS Score types](https://cms.readthedocs.io/en/latest/Score%20types.html)）。
   - **安全警示（反模式）**：CMS 官方文档明确指出旧的 `TwoSteps` 题型存在安全缺陷（选手源码可劫持 `main` 函数等执行流绕过监控），要求新题目一律改用隔离进程通信的 `Communication`（[CMS Task types](https://cms.readthedocs.io/en/latest/Task%20types.html)）。

2. **DOMjudge：`JudgeTask` 细粒度并行 + `multi-pass` / `interactive` 协议，但存在“多节点重复编译”隐患**
   - DOMjudge 将单次评测拆为多个 `JudgeTask` 以支持多台 `judgehost` 并行评测，并结合 `results_prio` 实现 Lazy Judging（遇到致命错误如 WA/RE/TLE 时提前将剩余 `JudgeTask` 置 `valid=0` 短路）（[DOMjudge Judging 手册](https://www.domjudge.org/docs/manual/main/judging.html)）。
   - 对于交互题与多轮题，DOMjudge 遵循 ICPC Problem Package 规范：交互题通过 `special_run` 包装器建立评委程序与选手程序的双向 stdin/stdout 管道；**`multi-pass` 题型**通过约定文件协议解耦——验证器在 feedback 目录写入 `nextpass.in` 即触发下一轮执行，且 feedback 目录跨轮次持久化状态，无需插件作者自写调度循环（[DOMjudge Problem Format 手册](https://www.domjudge.org/docs/manual/main/problem-format.html)、[DOMjudge Advanced Configuration 手册](https://www.domjudge.org/docs/manual/main/config-advanced.html)）。
   - **反模式实证（DOMjudge Issue #3143）**：由于 DOMjudge 的编译未产出跨节点共享的不可变构件，当多个 `judgehost` 并发拉取同一提交的 `JudgeTask` 并各自在本地编译时，若节点间编译器/库存在细微差异导致编译结果不一致，服务端触发不一致检测却未将关联 `JudgeTask` 全部置为 `valid=0` 并终止 `Judging`，直接引发了**无限重试死循环**（[DOMjudge Issue #3143](https://github.com/DOMjudge/domjudge/issues/3143)）。

3. **DMOJ & HydroOJ：声明式 `Subtask` / `Batched` 拓扑 + 节点内流水线**
   - DMOJ 在 `init.yml` 中声明 `batched` 子任务、checker、generator 与 grader 类型（`standard.py` / `interactive.py` / `signature.py`），由单台 judge 顺序或批内短路执行（[DMOJ Problem Format](https://docs.dmoj.ca/#/problem_format/problem_format)、[DMOJ/judge-server](https://github.com/DMOJ/judge-server)）。
   - HydroOJ 在 `config.yaml` 中声明 `subtasks`（含子任务间依赖关系、分数权重与汇总策略），由 `hydrojudge` 根据 `type` 路由到对应执行流，避免了出题人手写脚本控制依赖短路（[HydroOJ 测试数据文档](https://hydro.js.org/docs/user/testdata)）。

4. **PrairieLearn / Gradescope + 开源 EDA（Verilator / Yosys / cocotb）：单容器黑盒流水线的瓶颈**
   - 在学术界主流的开源 HDL 自动评测实践（如 UC Santa Cruz / UC Berkeley 基于 Gradescope + Docker 的 Verilog/SystemVerilog 评测体系）中，典型硬件评测包含明显的**多阶段有向无环图（DAG）**：
     1. **静态检查（Lint）**：`Verilator --lint-only` 拦截语法、隐式 wire 与不可综合结构；
     2. **综合与指标提取（Synthesis / Area / Timing）**：`Yosys`（及可选 `nextpnr`）生成门级网表，提取单元数、面积与最大频率 $F_{max}$ 等指标回传排行榜；
     3. **仿真编译（Elaboration & C++ Compile）**：`Verilator` 将 RTL 转为 C++ 仿真模型并编译为可执行二进制；
     4. **功能验证（Simulation）**：`cocotb`（Python 协程经 VPI 驱动）+ `pytest` 运行多个测试向量并可选产出 VCD/FST 波形用于失败诊断；
     5. **结果聚合**：汇总为标准 `results.json`（[eScholarship 论文 *Advancing Synthesizable Verilog/SystemVerilog Education with Open-Source Tools and Autograders*](https://escholarship.org/uc/item/09g2p8x0)、[Gradescope Autograder 规范](https://gradescope-autograders.readthedocs.io/en/latest/specs/)、[Verilator 文档](https://verilator.org/guide/latest)、[cocotb 文档](https://docs.cocotb.org/en/stable)）。
   - **现有平台的痛点**：在 Gradescope 和 PrairieLearn 中，上述 5 个阶段全部被塞进**同一个单次提交的 Docker 容器**内，由课程助教在 `run_autograder` / `Makefile` 中自行管理并发与超时（[Gradescope 规范](https://gradescope-autograders.readthedocs.io/en/latest/specs/)、[PrairieLearn External Grading](https://docs.prairielearn.com/externalGrading/)）。其直接后果是：
     - **平台无法跨节点扇出（Fan-out）**：Verilator C++ 编译本身耗时较重，编译出的仿真器二进制不能被平台缓存/分发给多个 `Judge Node` 并行跑 20 个 cocotb 测试集；
     - **插件作者被迫重复造轮子**：每个课程都要自己写 `Makefile` + `pytest` 并发控制 + 超时处理 + JSON 聚合脚本。

### 2.2 对本平台多阶段流水线抽象的启示

借鉴 **CMS 的阶段构件解耦 + ScoreType 正交分离**、**HydroOJ/DMOJ 的声明式 Subtask 依赖**、**DOMjudge 的 `multi-pass` / 交互协议与短路失效机制**，本平台应向 `Problem Plugin` 提供**声明式阶段 DAG（Execution Plan）**：
- `Problem Plugin` **不直接操作线程、进程池或网络节点**，而是根据题目配置与提交内容生成一个结构化的 **Plan（阶段图）**：
  - **Stage 类型**：如 `build`（编译/Verilator 编联/Yosys 综合，产出不可变 `Artifact`）、`fanout_cases`（引用上游 `Artifact`，将多个测试点/仿真向量作为独立 `Task` 扇出到任意匹配能力的 `Judge Node` 并行执行）、`interactive`（受控双进程管道，禁止 CMS `TwoSteps` 式同进程链接）、`aggregate`（纯函数式评分汇总，支持 `Sum` / `SubtaskMin` / `Custom` 与自定义指标如面积/时序）。
- **核心不变量**：同一提交的 `build` 阶段只执行一次，产出的不可变 `Artifact` 附带内容哈希与构建环境指纹，下游所有 `fanout_cases` 节点直接复用该 `Artifact`——从根源消灭 DOMjudge #3143 式多节点编译不一致问题，同时也让硬件题的“一次 Verilator 编译 + 多节点并行 cocotb 仿真”成为一等公民。

---

## 三、测试数据分发与缓存

### 3.1 各平台分发与缓存策略的实证对比

| 平台 | 分发机制 | 校验与缓存策略 | 实证痛点与边界条件 |
| :--- | :--- | :--- | :--- |
| **DMOJ** | **无协议分发**：依赖运维在所有节点通过 NFS/rsync/git 挂载同步目录，`problem_storage_globs` 扫描 `init.yml` | 本地文件系统直接读取，`ProblemDataManager` 内存/磁盘规范化（[DMOJ 节点文档](https://docs.dmoj.ca/#/judge/setting_up_a_judge)、[DMOJ/judge-server](https://github.com/DMOJ/judge-server)） | 异构/跨机房部署极其痛苦；文件系统不同步会导致部分节点缺失题目，且全量扫描上报拖慢握手 |
| **DOMjudge** | **按需 HTTP API 拉取**：首次评测某题/某测试点时拉取输入输出与 executable ZIP | 按 `md5sum` 校验测试点与可执行包是否变更，本地落盘缓存；基于 `diskspace_error` 阈值自动清理旧缓存（[DOMjudge Judging](https://www.domjudge.org/docs/manual/main/judging.html)、[DOMjudge Judgehost](https://www.domjudge.org/docs/manual/main/install-judgehost.html)） | 测试点单文件粒度按需拉取体验极佳，但 executable ZIP 含 `build` 脚本需在节点首次部署时构建，异构节点构建一致性需强约束 |
| **CMS** | **中心 DB 拉取**：全部测试数据与编译产物作为 PostgreSQL Large Object 存储 | `FileCacher` 以内容摘要（SHA digest）作为键在本地磁盘缓存，命中即跳过传输（[CMS Running CMS](https://cms.readthedocs.io/en/latest/Running%20CMS.html)、[cms-dev/cms](https://github.com/cms-dev/cms)） | 内容寻址（CAS）天然无缓存失效 Bug；但将大体积二进制塞进 PostgreSQL Large Object 在超大数据集/多节点并发拉取时容易成为 DB I/O 瓶颈 |
| **HydroOJ** | **对象存储（S3/MinIO/GridFS）拉取** | `hydrojudge` 使用 `--cache` 本地目录缓存解压后的测试数据包（[hydro-dev/Hydro](https://github.com/hydro-dev/Hydro)） | 若缓存失效/校验键未严格覆盖 `config.yaml` 与文件清单哈希，修改题型配置后可能命中陈旧缓存导致按旧题型判题 |
| **PrairieLearn / Gradescope** | **数据打包 + 容器镜像双层分发**：代码/测试脚本每提交打成 tar 归档（S3/挂载）；工具链打进 Docker 镜像 | Docker 宿主机本地层缓存镜像；提交级测试归档一般按次拉取解压（[PrairieLearn External Grading](https://docs.prairielearn.com/externalGrading/)、[Gradescope 规范](https://gradescope-autograders.readthedocs.io/en/latest/specs/)） | 适合中小体积脚本测试，但若某题有数百 MB 测试数据（如大型电路向量/数据集），每次提交重新打 tar 上传 S3 再下载解压会造成严重带宽浪费；且多 GB EDA 镜像冷拉取会显著放大首评延迟 |

### 3.2 对本平台分发与缓存设计的启示

综合 CMS 的内容寻址优势、DOMjudge 的按需拉取与磁盘配额回收、以及 HydroOJ/PrairieLearn 的反面教训，本平台应将**大体积静态测试数据**与**重型工具链环境**分层处理：
1. **数据层（内容寻址对象存储 + Manifest 校验）**：
   - 切忌像 CMS 那样把大文件存进关系型数据库，也切忌像 DMOJ 那样要求外部 NFS 同步或像 PrairieLearn 那样每次提交把大测试数据重新打 tar。
   - `Panel` 侧将测试数据与构建产物存于独立对象存储（本地静态文件服务 / S3 兼容存储），每个数据包由**不可变 `manifest_digest`（SHA-256）** 标识，清单内包含各文件相对路径与分文件哈希（覆盖 `config` 与所有数据文件，彻底杜绝 HydroOJ 式陈旧配置缓存错配）。
   - `Judge Node` 按 `sha256` 在本地构建 **Content-Addressed Cache（CAS）**，采用原子落盘（写临时文件 + rename）+ LRU / 磁盘水位淘汰策略（借鉴 DOMjudge `diskspace_error` 防满盘），任务载荷中只传 `manifest_digest` 与预签名/认证拉取 URL。
2. **工具链/镜像层（能力标签亲和调度 + 预热）**：
   - 硬件 EDA 工具链（Verilator/Yosys/cocotb 或商业仿真器）镜像往往高达数 GB，且部分工具可能只能装在特定授权节点上。
   - `Panel` 应通过**能力标签（Capability）与缓存亲和性（Cache Affinity）**优先将任务路由到已具备目标工具链或已缓存该镜像/大数据集的 `Judge Node`，避免冷节点反复拉取数 GB 镜像造成“惊群效应”。

---

## 四、题型扩展机制：多题型支持的成功设计与已知痛点

### 4.1 现有平台的实践与痛点拆解

1. **PrairieLearn：迄今最成熟的通用课程多题型架构，但存在耦合与双轨复杂度**
   - **成功设计**：
     - **统一生命周期协议**：无论是题目级 `server.py` 还是可复用的自定义元素（`elements/`，详见 [PrairieLearn `devElements.md`](https://github.com/PrairieLearn/PrairieLearn/blob/master/docs/devElements.md)），都遵循统一的 **`generate` → `prepare` → `render` → `parse` → `grade`** 管道，操作结构化的 `data` 字典（`params`、`correct_answers`、`raw_submitted_answers`、`submitted_answers`、`partial_scores`、`feedback`、`format_errors`）。
     - **三种评测路径共存**：在 `info.json` 中按题选择 `Internal`（轻快客观题/数值题，跑在 Web 层预热的 **Python Zygote** 进程池中避免冷启动）、`External`（重型编程/硬件题，异步入队跑 Docker 并通过 `/grade/results/results.json` 与 `<pl-external-grader-results>` 回显）、`Manual`（主观题人工按 Rubric 批改）（[PrairieLearn External Grading](https://docs.prairielearn.com/externalGrading/)、[PrairieLearn Question Server](https://docs.prairielearn.com/question-server/)）。
   - **已知痛点**：
     - **前后端强耦合**：每个自定义 Element 需用 Python 在服务端直接拼接返回 HTML 字符串（`render(element_html, data)`），难以与现代前后端分离 SPA 框架干净解耦，也限制了富交互前端组件（如波形查看器、多文件 IDE、电路图绘制）的独立演进。
     - **同步/异步双轨割裂**：`Internal` 与 `External` 使用完全不同的编写与数据契约（Python 内存字典 `data` vs 容器文件 `/grade/results/results.json`），且外部容器一旦启用，就丧失了细粒度步骤编排能力。

2. **HydroOJ：在 OI 平台上向客观题扩展的务实路径与边界**
   - **成功设计**：在传统编程题（`default`、`interactive`、`submit_answer`）之外，原生增加了 `objective` 题型（[HydroOJ 测试数据文档](https://hydro.js.org/docs/user/testdata)），通过极简的 `config.yaml` 声明单选、多选（支持子集部分分）与选项分数映射，由 `packages/hydrojudge/src/judge/objective.ts` 统一判分。
   - **已知痛点**：
     - 仍把客观题答案塞在“测试数据包 `config.yaml`”的 OI 隐喻里，表达力受限于静态键值对，难以表达动态参数化题目、多模态附件、人工复核 Rubric 或多阶段硬件综合指标；
     - 客观题本来毫秒级可完成，若无轻量快路径而走完整 `hydrojudge` 异步链路会增加无谓延迟，反之若硬编码进 Web 层又会破坏插件抽象统一性。

3. **Gradescope：极简契约解耦的典范与表达上限**
   - **成功设计**：通过极度克制的 **`results.json` 协议**（总分 `score`、逐条 `tests[]`、字段级 `visibility`: `visible` / `after_due_date` / `after_published` / `hidden`、`stdout_visibility`、Leaderboard 指标），实现了“任意语言/任意工具链（含 Verilator/Yosys）”与“平台展示、分数汇总、可见性控制”的彻底解耦（[Gradescope Autograder 规范](https://gradescope-autograders.readthedocs.io/en/latest/specs/)）。
   - **已知痛点**：只解耦了“结果回传”，未定义统一的“题目配置 Schema”与“作答 UI Schema”（学生侧基本只能文件上传或简单代码框），无法覆盖客观题、填空题、交互式题面与多步骤工作流。

### 4.2 对本平台 `Problem Plugin` 架构的启示

要同时优雅承载**客观题 + 主观题 + 编程题 + 硬件/EDA 题**，本平台的 `Problem Plugin` 应融合 PrairieLearn 的生命周期抽象与 Gradescope 的结构化结果契约，并规避二者的已知痛点：
1. **Schema 驱动的声明式边界（解决前后端耦合）**：
   - 每个 `Problem Plugin` 声明三份版本化 JSON Schema：**题目配置 Schema（`ProblemSpec`）**、**作答载荷 Schema（`SubmissionPayload`）**、**评测反馈扩展 Schema（`FeedbackArtifact`）**。
   - `Panel` 前端基于 Schema + 标准扩展位渲染通用表单/编辑器/预览器（仅在确实需要专用渲染器如波形图/电路图时按组件 ID 挂载前端扩展），避免 PrairieLearn 式后端直接吐 HTML。
2. **统一评测契约 + 分级执行通道（解决轻重题型割裂）**：
   - 所有题型统一输出标准化的 **`GradeReport`（借鉴 Gradescope `results.json`）**：包含总分、状态、分阶段/分测试点明细、结构化指标（如耗时、内存、综合面积/$F_{max}$）、附件引用（如 VCD 波形）、以及匹配 `Assessment` 规则的可见性级别（即时可见 / 截止后可见 / 仅教师可见）。
   - 执行通道按耗时与隔离需求分级，但共享同一插件接口：
     - **In-Process / 轻量确定性评测**（如客观题判分）：直接在 `Panel` 或轻量沙箱毫秒级同步完成；
     - **人工批改工作流（Manual / Hybrid）**（如主观题或代码/报告 Rubric 批改）：进入人工批改队列，允许与自动评测阶段组合（例如先跑 Verilator 自动验证，再由助教对 RTL 代码风格人工打分）；
     - **分布式多阶段沙箱评测（Async DAG）**（编程题、交互题、硬件 EDA 题）：生成阶段 Plan 交由 `Panel` 调度至匹配 Capability 的 `Judge Node` 并行执行。

---

## 五、已验证反模式（Anti-Patterns）汇总

| 反模式 | 真实出处 | 根因与后果 | 本平台规避策略 |
| :--- | :--- | :--- | :--- |
| **多节点重复编译 + 缺失任务级作废清理** | [DOMjudge Issue #3143](https://github.com/DOMjudge/domjudge/issues/3143) | 多台 `judgehost` 各自编译同一提交，环境微小差异引发编译结果冲突，且未及时将剩余 `JudgeTask` 置 `valid=0`，导致无限死循环 | 强制 **Build Stage 单次执行 → 不可变 Artifact 内容寻址存储 → 下游并行复用**；任何致命异常原子取消同提交剩余子任务 |
| **同进程链接选手代码与评委逻辑** | [CMS `TwoSteps` 弃用说明](https://cms.readthedocs.io/en/latest/Task%20types.html) | 选手代码可覆盖符号或劫持 `main` 绕过监控 | 交互题/多阶段题必须进程级隔离（受控管道 / 独立沙箱），禁止同进程信任边界混合 |
| **依赖外部共享存储 + 握手全量上报题目列表** | [DMOJ `problem_storage_globs` & `packet.py`](https://github.com/DMOJ/judge-server) | 跨机房难运维；数千题规模下握手包膨胀引发解包/缓冲区故障 | 对象存储 + 内容寻址按需拉取；节点仅上报 **Capability 标签**，不上报全量题单 |
| **大体积二进制直接存关系型数据库** | [CMS PostgreSQL Large Object](https://cms.readthedocs.io/en/latest/Running%20CMS.html) | 并发拉取大测试包/编译产物时拖垮主库 I/O 与连接池 | 数据库只存元数据与 SHA-256 Digest，大文件一律走独立对象存储 / 静态文件服务 |
| **缓存键未覆盖题型配置导致陈旧缓存错配** | [HydroOJ `--cache` 运维实践](https://github.com/hydro-dev/Hydro) | 题目 `config.yaml` 变更后节点命中旧目录缓存，按旧题型判题 | 以包含配置与所有数据文件的整体 `manifest_digest`（CAS）作为不可变缓存键 |
| **单容器黑盒承载重型多阶段流水线** | [Gradescope 规范](https://gradescope-autograders.readthedocs.io/en/latest/specs/)、[PrairieLearn External Grading](https://docs.prairielearn.com/externalGrading/) | 无法将 Verilator 编译产物跨节点扇出并行跑仿真；插件作者被迫手写并发/超时/聚合 | `Panel` 原生提供声明式 Stage DAG 调度，插件只声明阶段与依赖，不碰线程与节点调度 |
| **节点清单硬编码在静态配置文件** | [CMS `cms.conf`](https://cms.readthedocs.io/en/latest/Running%20CMS.html) | 无法适应自托管环境下异构 `Judge Node` 的弹性增减 | 节点启动后凭令牌动态注册与心跳续约，实时更新可用槽位与能力标签 |

---

## 六、主要参考来源（Primary Sources）

1. **PrairieLearn**：
   - 官方仓库：[https://github.com/PrairieLearn/PrairieLearn](https://github.com/PrairieLearn/PrairieLearn)
   - External Grading 官方文档：[https://docs.prairielearn.com/externalGrading/](https://docs.prairielearn.com/externalGrading/)
   - 自定义元素开发文档（`devElements.md`）：[https://github.com/PrairieLearn/PrairieLearn/blob/master/docs/devElements.md](https://github.com/PrairieLearn/PrairieLearn/blob/master/docs/devElements.md)
   - Question Server 文档：[https://docs.prairielearn.com/question-server/](https://docs.prairielearn.com/question-server/)
2. **DMOJ**：
   - `judge-server` 官方仓库：[https://github.com/DMOJ/judge-server](https://github.com/DMOJ/judge-server)
   - `online-judge` 官方仓库：[https://github.com/DMOJ/online-judge](https://github.com/DMOJ/online-judge)
   - Judge 配置官方文档：[https://docs.dmoj.ca/#/judge/setting_up_a_judge](https://docs.dmoj.ca/#/judge/setting_up_a_judge)
   - Problem Format 官方文档：[https://docs.dmoj.ca/#/problem_format/problem_format](https://docs.dmoj.ca/#/problem_format/problem_format)
3. **HydroOJ**：
   - 官方 Monorepo 仓库（含 `packages/hydrooj` 与 `packages/hydrojudge`）：[https://github.com/hydro-dev/Hydro](https://github.com/hydro-dev/Hydro)
   - 测试数据与题型配置官方文档：[https://hydro.js.org/docs/user/testdata](https://hydro.js.org/docs/user/testdata)
4. **DOMjudge**：
   - 官方仓库：[https://github.com/DOMjudge/domjudge](https://github.com/DOMjudge/domjudge)
   - Judgehost 安装与配置手册：[https://www.domjudge.org/docs/manual/main/install-judgehost.html](https://www.domjudge.org/docs/manual/main/install-judgehost.html)
   - Judging 机制手册：[https://www.domjudge.org/docs/manual/main/judging.html](https://www.domjudge.org/docs/manual/main/judging.html)
   - 高级配置（Executables / Interactive / Multi-pass）：[https://www.domjudge.org/docs/manual/main/config-advanced.html](https://www.domjudge.org/docs/manual/main/config-advanced.html)
   - Problem Format 规范手册：[https://www.domjudge.org/docs/manual/main/problem-format.html](https://www.domjudge.org/docs/manual/main/problem-format.html)
   - Issue #3143（多 Judgehost 编译不一致死循环）：[https://github.com/DOMjudge/domjudge/issues/3143](https://github.com/DOMjudge/domjudge/issues/3143)
5. **CMS (Contest Management System)**：
   - 官方仓库：[https://github.com/cms-dev/cms](https://github.com/cms-dev/cms)
   - 运行与架构文档：[https://cms.readthedocs.io/en/latest/Running%20CMS.html](https://cms.readthedocs.io/en/latest/Running%20CMS.html)
   - Task types 官方文档：[https://cms.readthedocs.io/en/latest/Task%20types.html](https://cms.readthedocs.io/en/latest/Task%20types.html)
   - Score types 官方文档：[https://cms.readthedocs.io/en/latest/Score%20types.html](https://cms.readthedocs.io/en/latest/Score%20types.html)
6. **Gradescope 与开源 EDA 自动评测实践**：
   - Gradescope Autograder 官方规范：[https://gradescope-autograders.readthedocs.io/en/latest/specs/](https://gradescope-autograders.readthedocs.io/en/latest/specs/)
   - Gradescope 官方文档入口：[https://gradescope-autograders.readthedocs.io/en/latest/](https://gradescope-autograders.readthedocs.io/en/latest/)
   - Verilator 官方指南：[https://verilator.org/guide/latest](https://verilator.org/guide/latest)
   - cocotb 官方文档：[https://docs.cocotb.org/en/stable](https://docs.cocotb.org/en/stable)
   - Ethan Joseph Sifferman (Advisor: Jonathan Balkind), *Advancing Synthesizable Verilog/SystemVerilog Education with Open-Source Tools and Autograders*：[https://escholarship.org/uc/item/09g2p8x0](https://escholarship.org/uc/item/09g2p8x0)
