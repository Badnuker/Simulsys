# 系统架构概览

面板（Panel）管理题库、测评活动和提交。测评节点（Judge Node）主动连接面板，接收评测任务并回传结果。单机和多机使用相同的 gRPC 协议及节点凭证。

## 1. 数据与安全边界

- **持久化**：PostgreSQL 保存业务记录，文件内容按摘要存入本地 `BlobStore`。同一个数据库只允许一个面板持有会话级排他锁。队列、短期会话缓存、登录限流和心跳续约保存在内存中。
- **插件**：面板读取声明式清单、校验 JSON Schema、提供静态资源，不加载插件后端或向节点分发程序。节点只运行管理员在本机启用的插件，负责发布前的语义校验及评测。第三方前端扩展运行在 `sandbox="allow-scripts"` 的 iframe 中。
- **授权**：服务端根据登录身份或有效租约确定上传归属及文件可见性，不能接受客户端声明的所有者。活动中的提交权限由活动角色决定，维护题目本身不授予查看活动提交的权限。
- **审计**：高风险管理操作和原始数据包导出必须写入审计日志。无法写入时，中止操作或回滚事务。
- **[请求耗时](deployment.md#定位页面加载延迟)**：面板按请求汇总数据库操作与连接获取耗时，路由模板和有限的 HTTP 方法用于直方图分组。请求 ID 只用于关联访问日志和浏览器诊断，不作为指标标签。诊断不写业务数据库。
- **快照**：发布时冻结题目版本与数据集摘要。维护者可暂存不完整的主观题；保存和发布时指定预期草稿版本，版本冲突时不覆盖其他修改。首次发布分配题号后，发布结果中的 `slug` 和 `draft_version` 可用于继续编辑。分次读取文件和清单时须使用同一摘要，防止混用不同版本。
- **题目图片**：上传归属题目草稿，发布时随版本冻结生效的图片引用。文件摘要只标识内容，不授予读取权限。数据面按题目版本、题组成员、测评题项或评测报告复核访问范围，草稿移除引用不影响旧版本。题组试做取考生可见图片；模拟评阅另按锁定的源题版本请求编排视图（`view=author`），只有源题维护者或管理员能读取该版本的私有图片。题组维护权不能替代源题权限。正式评阅按活动角色授权，考生报告只开放该次反馈允许的参考答案图片，不含给分说明。

---

## 2. 总体拓扑

```mermaid
flowchart LR
    Client["用户 / 浏览器 / CLI 客户端"]

    subgraph Panel["Panel (simulsys-panel，单活)"]
        HTTP["业务 API & 数据面 (:2077)"]
        GRPC["节点控制面 gRPC (:2078)"]
        SCHED["内存公平调度器、staged_dag 引擎与租约监控"]
        OPS_P["运维探针 (127.0.0.1:2079)"]
    end

    PG[("PostgreSQL 16+")]
    FS[("LocalFS BlobStore")]

    subgraph Node["Judge Node (simulsys-node，可横向扩展)"]
        AGENT["控制流客户端、Artifact 管理器与三级容量池"]
        BUILTIN["内置插件 (builtin.objective / builtin.subjective)"]
        EXT["ExternalSupervisor & 外置插件 (plugin.oi_coding / Python 等)"]
        BROKER["Host Sandbox Broker (HostService gRPC)"]
        OPS_N["运维探针 (127.0.0.1:2080)"]
    end

    GOJUDGE["Tier 1 沙箱边车 (criyle/go-judge，cgroup v2)"]

    Client -->|"HTTP / HTTPS (Cookie+CSRF 或 PAT)"| HTTP
    HTTP <--> PG
    HTTP <--> FS
    SCHED <--> PG
    GRPC <--> SCHED
    AGENT <-->|"gRPC 双向流 (默认 TLS + Node Credential)"| GRPC
    AGENT -.->|"鉴权 /data/v1/ (Panel 数据面)"| HTTP
    AGENT -.->|"可选同机只读目录 (DataDir / BlobsDir)"| FS
    AGENT <-->|"进程内接口"| BUILTIN
    AGENT <-->|"ProblemPluginService (本地 UDS/TCP)"| EXT
    EXT <-->|"HostService (RunProcess / RunProcessGroup)"| BROKER
    BROKER <-->|"gRPC (precision_sandbox)"| GOJUDGE
```

### 控制面与执行面交互机制

- **Credit 驱动的流控调度**：`Judge Node` 根据本机三类 `Execution Class` 资源池（`lightweight`、`isolated_single`、`heavy_parallel`）的剩余容量上报可用 Credit；`Panel` 仅在可用 Credit 内下发任务，按四级优先级队列配合同级 Per-User 轮转与老化机制调度。取消指令（`CancelWorkUnit`）不受 Credit 限制，确保随时可终止失控任务。
- **多阶段 DAG 编排与中间产物（`staged_dag`）**：支持 `Plan → Stage 1..N → Aggregate` 有向无环图评测。各阶段通过依赖门控自动推进，支持 `fail_fast_group` 早停自动取消同组在途任务、实时进度上报（`live_progress`）与编译/运行跨阶段中间产物双模式传输（大产物走受控数据面与 24h TTL GC，同机节点可直读本地只读 Blob 目录）。
- **外置插件监督与宿主沙箱代理**：外置 `Problem Plugin` 以独立进程运行在 `--plugins-dir` 下（按 `<plugins-dir>/<plugin_id>/<version>/` 发现），由 `ExternalSupervisor` 负责握手校验、健康探活、三态熔断（`Closed / Open / HalfOpen`）与限流日志采集；所有学生代码的受限编译与沙箱执行统一经本机 `Host Sandbox Broker`（绑定 `task_token` 与 `fsguard` 路径约束）转发至 Tier 1 `criyle/go-judge` 边车，插件本身无需直接对接底层沙箱引擎。
- **低写放大租约与故障恢复**：派发 `Work Unit` 前 Write-Ahead 持久化 `(node_id, attempt_no, lease_id)`；运行期间每 5 秒通过内存心跳批量续约，心跳续约零数据库写盘；过期租约的迟到回报回复 `STALE_LEASE` 拒绝覆写（已成功落库的幂等终态重放仍返回 `ACCEPTED`）。`Panel` 重启后开启 30 秒对账宽限窗，与重连节点核对在途任务。
- **传输与凭证硬隔离**：控制面默认强制 TLS（仅同机回环/UDS 等受限场景允许显式开启明文传输）。`HumanSession`（Cookie + CSRF）、`PersonalAPIToken`（`sim_pat_`）与 `Node Credential`（`sim_node_`）在认证层彻底隔离，机器凭证永不可调用人类 API，人类凭证永不可接入节点控制面。

---

## 3. 核心领域关系与评测状态机

### 不可变性与读取叠加

- **`Problem` → `Problem Revision`**：发布时固化题目正文、配置与测试数据集摘要，不可变；原子题首次发布分配 `P1000+`，平台级容器 **`Problem Group`** 首次发布分配 `G1000+`（禁止嵌套）并在单事务内冻结各成员的不可变 `child_problem_revision_id`、顺序与分值权重（行内 `group_private` 子题随题组原子校验发布）。
- **编排与作答**：题库作答读取已发布版本的考生可见内容，不因当前账号具有维护权限而切换到草稿。题组在授权范围内提供各成员冻结版本的题干、选项和空位，不要求考生能独立访问题库源题。工作台的[考生预览](user-guide.md#试做和发布题组)与正式作答共用题目展示，但不会创建提交或评测运行。模拟评阅使用当前草稿的评分规则，题组引用的题库题则使用有权查看的锁定版本。试答文件、分数和评语按成员隔离，仅在本页保留，不写入题目草稿或评阅记录。模拟得分只汇总已评部分。
- **`Submission` → `Evaluation`（1:N）与题组插件无关扇出**：一份不可变提交可通过 `Rejudge` 产生多条独立 `Evaluation`，由 `active_evaluation_id` 指向当前生效的结果。对 `Problem Group` 提交，`Panel` 创建顶层 `Evaluation` 并插件无关地按冻结成员扇出子 `Evaluation` 与标准 `Work Unit`，通过 SSE 按反馈策略推送成员进度。已评部分包含实际零分，不含待评或自主对照成员。仅当全部成员都已计分时才写入整组归一化成绩；含自主对照的练习仅在报告中汇总自动部分，支持单成员独立 `Rejudge` 与 `Review Record`。
- **正文图片与作答附件**：上传时根据当前用户、题目版本及测评题项和场次绑定文件。题组另按冻结的成员身份分别校验和分发，一次提交共用平台配额；重测仍使用各成员自己的文件。只有通过图片格式检查且在正文引用的本人上传才算正文图片；它与独立附件分开计量，共享平台总大小上限。提交时复核实际文件、用途和当前上限，再将文件固定在不可变提交上。相同内容可共用存储，但不共用访问权限。预览、单件下载与 ZIP 下载都要通过提交及反馈权限检查；打包前须核对所选引用全部属于该提交和同一题组成员。预览只展示图片或 PDF 页面的像素，不运行文件中的脚本。
- **活动级确定性打乱**：在 `Assessment` / `Assessment Item` 级配置 `shuffle_items` 与 `shuffle_options`，拉取题项与回看报告时按 `(assessment_attempt_id, revision_id, member_id)` 确定性派生展示顺序，评测侧完全不感知显示顺序。
- **`Grade Report` + `Review Record`**：自动评测产出的 `Grade Report` 落盘后不可原地改写；首次人工评阅与事后改分以追加式 `Review Record` 存储，读取时叠加生成生效视图。
- **评分档位**：`manual_grading.rubric[]` 中的 `levels_enabled` 控制是否使用 `levels[]`（`id`、`label`、`score`、可选 `criteria_md`）。这些设置随题目版本冻结，不下发给考生。档位仅辅助输入，选择只属于未提交的评分草稿：在评分项身份下以档位 ID 区分同分档位，只有该档位仍生效且分值与当前给分一致时才可恢复选中状态。`Review Record` 保存实际分数，不保存档位选择，也不根据分数反推档位。

### `Evaluation` 生命周期

```mermaid
stateDiagram-v2
    [*] --> Pending
    Pending --> Running: 派发首个 Work Unit
    Pending --> Canceled: 管理员/管理者取消
    Pending --> Failed: 无匹配节点排队超期
    Running --> Completed: 自动评测出分或自主对照 (SelfCheck，不计分)
    Running --> AwaitingReview: 测评活动有实际作答，完整或缺项均等待人工评阅
    Running --> Failed: 不可恢复故障或重试耗尽
    Running --> Canceled: 管理员/管理者取消
    AwaitingReview --> Completed: 写入首次 Review Record (Graded)
    AwaitingReview --> Canceled: 管理员/管理者取消
    Completed --> Completed: 仅计分结果可追加改分 Review Record
```

---

## 4. 仓库目录结构

```text
.
├── cmd/
│   ├── simulsys-panel/            # Panel 控制面入口与 CLI 子命令
│   ├── simulsys-node/             # Judge Node 执行面入口
│   ├── simulsys-deploy/           # 部署包的配置与证书管理命令
│   └── simulsys-plugin-oi-coding/ # 外置编程/交互题插件二进制入口（plugin.oi_coding）
├── proto/simulsys/v1/             # 冻结的 v1 Protobuf 契约（NodeControl / ProblemPlugin / HostService）
├── gen/                           # 由 buf generate 生成的 Go Protobuf/gRPC 桩代码
├── oicases/                       # 面板与编程题插件共享的测试数据格式
├── answertext/                    # 面板与测评节点共享的作答文字计数与完整性规则
├── manualgrading/                 # 面板与题型插件共享的人工评阅规则
├── sdk/
│   ├── go/pluginsdk/              # 官方 Go 插件 SDK（服务端、HostClient、Checker/Batch/Interactive 助手与 FakeHostService）
│   └── python/                    # 官方 Python 插件 SDK（simulsys_sdk + 生成桩代码 + pytest 一致性测试）
├── plugins/
│   ├── oi_coding/                 # 统一 OI/ICPC 编程、SPJ（内置 testlib.h）与双进程交互题插件包
│   └── python_reference/          # 基于官方 Python SDK 的轻量参考外置插件包
├── web/
│   ├── spa/                       # 离线内嵌 Web SPA（React 19 + TypeScript + Vite + Tailwind + Vitest）
│   ├── plugin-bridge-sdk/         # 零框架依赖 TypeScript MessageChannel Bridge SDK（bridge_protocol_version = "1"）
│   ├── plugin-slots/              # 离线构建的插件 UI 槽位（oi-coding-report-viewer 与全槽位参考测试包）
│   └── e2e/                       # 真实 Chromium Playwright E2E 套件与全栈 Go 引导夹具
├── docker/
│   ├── panel/                     # 多阶段非 root Panel 镜像（离线构建 SPA + Go 静态二进制）
│   ├── judge-node/                # 多阶段非 root Judge Node 镜像（含 simulsys-plugin-oi-coding）
│   ├── go-judge/                  # 正式 Tier 1 go-judge 边车镜像（gcc/g++/python3 + -no-fallback，复用于 Compose 与 CI）
│   └── caddy/                     # 可选 --profile tls 自动 HTTPS 反代配置
├── docker-compose.yml             # 单机一键四服务编排（postgres + panel + judge-node + go-judge + 可选 caddy）
├── internal/
│   ├── deploy/                    # 部署身份、初始凭据和节点接入配置
│   ├── panel/
│   │   ├── app/                   # Panel 组装、生命周期与端到端集成测试（含真实 go-judge E2E）
│   │   ├── auth/                  # 会话、PAT、密码哈希与审计服务
│   │   ├── blobstore/             # LocalFS 内容寻址存储、CAS 数据集装配、中间产物存储与 GC
│   │   ├── config/                # 环境变量、TLS 与传输安全校验
│   │   ├── controlplane/          # gRPC 节点控制面服务、节点能力路由匹配与注册引导
│   │   ├── dataplane/             # /data/v1/ 鉴权数据面网关与短时数据令牌
│   │   ├── evaluation/            # Evaluation 终态判定、结果汇总与评阅保护切换逻辑
│   │   ├── httpapi/               # REST HTTP 路由、统一错误映射、中间件与运维探针
│   │   ├── metrics/               # Panel 独立 Prometheus Registry 与低基数可观测性采集器
│   │   ├── migrations/            # go:embed 单一可变数据库基线与执行器
│   │   ├── rbac/                  # 全局角色、资源协作策略、PAT 作用域矩阵与可见性裁剪
│   │   ├── scheduler/             # 公平优先级队列、staged_dag 引擎、租约账本、诊断与重启对账
│   │   ├── service/               # 领域业务服务（插件、题库、活动、提交、评阅、重测）
│   │   ├── store/                 # 基于 pgx/v5 的强类型 SQL-first 持久化层
│   │   └── webui/                 # go:embed 静态内嵌 Web SPA 资产、占位回退与路由/404 边界处理
│   ├── node/
│   │   ├── agent/                 # 控制流客户端、心跳与幂等终态缓存
│   │   ├── app/                   # Judge Node 组装、生命周期与 lang:* 工具链探测
│   │   ├── artifact/              # 跨阶段中间产物双模式传输、归档校验与本地缓存
│   │   ├── broker/                # Host Sandbox Broker（HostService、task_token 鉴权与 go-judge 边车客户端）
│   │   ├── config/                # 节点配置与 TLS 校验
│   │   ├── fsguard/               # 节点路径安全隔离（防路径穿越、符号链接逃逸与归档炸弹）
│   │   ├── metrics/               # Judge Node 独立 Prometheus Registry 与沙箱/缓存/熔断指标采集器
│   │   ├── ops/                   # 节点 /healthz、/readyz、/metrics 鉴权、边车健康与磁盘检查
│   │   ├── pluginhost/            # 插件注册表、ExternalSupervisor 进程监督器与三态熔断器
│   │   ├── pool/                  # 三级 Execution Class 资源容量池与独占物理核（cpuset）分配
│   │   └── runner/                # 任务执行器、生命周期治理、实时进度上报与输出不变量校验
│   ├── plugins/
│   │   ├── objective/             # 内置客观题插件（builtin.objective）
│   │   └── subjective/            # 内置主观题插件（builtin.subjective）
│   ├── shared/                    # 共享基础设施（Clock、StagedDAG 契约、UUIDv7、JSON Schema、GradeReport、SemVer、脱敏、日志、运维鉴权）
│   ├── archguard/                 # 自动化架构边界与机械约束守卫测试
│   └── testkit/                   # 集成测试隔离库、Panel/Node 脚手架、假 go-judge 边车与外置测试插件
├── testdata/sdk_conformance/      # Go/Python SDK 跨语言行为一致性测试向量
├── scripts/                       # 本地校验脚本（check.ps1）、Docker Compose 黑盒冒烟（compose-smoke.sh）与 Git pre-commit 钩子安装脚本
└── docs/                          # 快速上手、功能使用、部署运维与架构说明文档
```

---

## 5. 延伸阅读

- **[领域术语表](glossary.md)**：题目、评测、权限及插件术语。
- **[贡献指南](../CONTRIBUTING.md)**：本地开发环境搭建、测试校验命令与代码规范。
- **[部署与运维指南](deployment.md)**：单机与多节点部署、TLS 配置、监控指标与灾备恢复。
- **[Protobuf 契约定义](../proto/simulsys/v1/)**：`NodeControlService`、`ProblemPluginService` 与 `HostService` 完整定义。
