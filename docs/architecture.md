# 系统架构概览

本文档面向**技术选型者与开发者**，介绍 Simulsys 的整体架构、组件职责、评测生命周期与代码组织。

> 如需了解各项设计的深度权衡与背景，请直接查阅[架构决策记录（ADR）](adr/)与[领域词汇表](../GLOSSARY.md)。

---

## 1. 设计目标与核心不变量

Simulsys 希望用一套简洁、可自托管的架构，从单机教学部署平滑演进到百节点异构评测集群。系统围绕以下几条硬性架构原则构建：

1. **控制面与执行面彻底解耦**：`Panel`（`simulsys-panel`）负责业务、数据面与调度，**永不执行任何 `Problem Plugin` 后端代码**（该约束由 `internal/archguard` 自动化测试强制守护）。所有题型评测与发布校验统一经结构化契约派发至 `Judge Node`（`simulsys-node`）。
2. **单机与多机严格同契约**：单机部署与多机部署复用完全一致的 `NodeControlService` gRPC 双向流协议与 `Node Credential` 鉴权，不存在“单机直调旁路”。
3. **单一数据库，零 Redis**：状态真源统一收敛在 **PostgreSQL 16+** 与 `BlobStore`（当前为 `LocalFS`，后续可扩展 S3）；调度队列、短时会话缓存、登录限流与 5 秒心跳续约驻留 `Panel` 内存，并通过 PostgreSQL 会话级 Advisory Lock 强保证 `Panel` 单活。
4. **双端显式确认插件**：`Panel` 仅保存声明式 `Plugin Manifest` 并负责 JSON Schema 校验；`Judge Node` 仅运行管理员显式启用的插件。`Panel` 绝不向节点远程推送任意可执行代码。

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
        BUILTIN["内置插件 (builtin.objective / builtin.short_answer)"]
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

- **`Problem` → `Problem Revision`**：发布时固化题目正文、配置与测试数据集摘要，不可变。
- **`Submission` → `Evaluation`（1:N）**：一份不可变提交可通过 `Rejudge` 产生多条独立 `Evaluation`，由 `active_evaluation_id` 指向当前生效的结果。
- **`Grade Report` + `Review Record`**：自动评测产出的 `Grade Report` 落盘后不可原地改写；首次人工评阅与事后改分以追加式 `Review Record` 存储，读取时叠加生成生效视图。

### `Evaluation` 生命周期

```mermaid
stateDiagram-v2
    [*] --> Pending
    Pending --> Running: 派发首个 Work Unit
    Pending --> Canceled: 管理员/管理者取消
    Pending --> Failed: 无匹配节点排队超期
    Running --> Completed: 自动评测出分
    Running --> AwaitingReview: 预检通过，等待人工评阅
    Running --> Failed: 不可恢复故障或重试耗尽
    Running --> Canceled: 管理员/管理者取消
    AwaitingReview --> Completed: 写入首次 Review Record (Graded)
    AwaitingReview --> Canceled: 管理员/管理者取消
    Completed --> Completed: 追加改分 Review Record
```

---

## 4. 仓库目录结构

```text
.
├── cmd/
│   ├── simulsys-panel/            # Panel 控制面入口与 CLI 子命令
│   ├── simulsys-node/             # Judge Node 执行面入口
│   └── simulsys-plugin-oi-coding/ # 外置编程/交互题插件二进制入口（plugin.oi_coding）
├── proto/simulsys/v1/             # 冻结的 v1 Protobuf 契约（NodeControl / ProblemPlugin / HostService）
├── gen/                           # 由 buf generate 生成的 Go Protobuf/gRPC 桩代码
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
│   ├── go-judge/                  # 正式 Tier 1 go-judge 边车镜像（gcc/g++/python3 + -no-fallback）
│   ├── caddy/                     # 可选 --profile tls 自动 HTTPS 反代配置
│   └── go-judge-ci/               # CI 专用确定性 Tier 1 go-judge 边车镜像
├── docker-compose.yml             # 单机一键四服务编排（postgres + panel + judge-node + go-judge + 可选 caddy）
├── internal/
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
│   │   ├── migrations/            # go:embed 前向 SQL 数据库迁移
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
│   │   └── shortanswer/           # 内置主观简答题插件（builtin.short_answer）
│   ├── shared/                    # 共享基础设施（Clock、StagedDAG 契约、UUIDv7、JSON Schema、GradeReport、SemVer、脱敏、日志、运维鉴权）
│   ├── archguard/                 # 自动化架构边界与机械约束守卫测试
│   └── testkit/                   # 集成测试隔离库、Panel/Node 脚手架、假 go-judge 边车与外置测试插件
├── testdata/sdk_conformance/      # Go/Python SDK 跨语言行为一致性测试向量
├── scripts/                       # 本地校验脚本（check.ps1）、Docker Compose 黑盒冒烟（compose-smoke.sh）与 Git pre-commit 钩子安装脚本
└── docs/
    ├── adr/                       # 架构决策记录（ADR-0001 ～ ADR-0010）
    └── agents/                    # 开发环境与自动化代理工作流说明
```

---

## 5. 延伸阅读

- **[领域词汇表](../GLOSSARY.md)**：全部核心领域术语及其标准中英文表述。
- **[架构决策记录（ADR）](adr/)**：
  - `ADR-0001` 核心领域模型与评测生命周期
  - `ADR-0002` 技术栈与插件执行模型
  - `ADR-0003` Panel–Node 协议与 DAG 调度
  - `ADR-0004` 分级沙箱隔离与执行原语
  - `ADR-0005` 插件接口契约与并行模型
  - `ADR-0006` CAS 数据分发与单机零拷贝
  - `ADR-0007` 认证主体隔离与两层 RBAC
  - `ADR-0008` 沙箱化前端插件槽位与桥接协议
  - `ADR-0009` 纯 PostgreSQL（零 Redis）与防写放大设计
  - `ADR-0010` 单机部署形态与轻量化可观测性
- **[Protobuf 契约定义](../proto/simulsys/v1/)**：`NodeControlService`、`ProblemPluginService` 与 `HostService` 完整定义。
