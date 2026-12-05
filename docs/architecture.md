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
        SCHED["内存公平调度器 & 租约引擎"]
        OPS_P["运维探针 (127.0.0.1:2079)"]
    end

    PG[("PostgreSQL 16+")]
    FS[("LocalFS BlobStore")]

    subgraph Node["Judge Node (simulsys-node，可横向扩展)"]
        AGENT["控制流客户端 & 三级容量池"]
        PLUGINS["Problem Plugin (builtin.objective / builtin.short_answer / 未来外置插件)"]
        OPS_N["运维探针 (127.0.0.1:2080)"]
    end

    Client -->|"HTTP / HTTPS (Cookie+CSRF 或 PAT)"| HTTP
    HTTP <--> PG
    HTTP <--> FS
    SCHED <--> PG
    GRPC <--> SCHED
    AGENT <-->|"gRPC 双向流 (默认 TLS + Node Credential)"| GRPC
    AGENT -.->|"鉴权 /data/v1/ (Panel 数据面)"| HTTP
    AGENT -.->|"可选同机只读目录 (DataDir)"| FS
    AGENT <-->|"ProblemPluginService 契约"| PLUGINS
```

### 控制面与执行面交互机制

- **Credit 驱动的流控调度**：`Judge Node` 根据本机三类 `Execution Class` 资源池（`lightweight`、`isolated_single`、`heavy_parallel`）的剩余容量上报可用 Credit；`Panel` 仅在可用 Credit 内下发任务，按四级优先级队列配合同级 Per-User 轮转与老化机制调度。取消指令（`CancelWorkUnit`）不受 Credit 限制，确保随时可终止失控任务。
- **低写放大租约与故障恢复**：派发 `Work Unit` 前 Write-Ahead 持久化 `(node_id, attempt_no, lease_id)`；运行期间每 5 秒通过内存心跳批量续约，心跳续约零数据库写盘；过期租约的迟到回报回复 `STALE_LEASE` 拒绝覆写（已成功落库的幂等终态重放仍返回 `ACCEPTED`）。`Panel` 重启后开启 30 秒对账宽限窗，与重连节点核对在途任务。
- **传输与凭证硬隔离**：控制面默认强制 TLS（仅同机回环/UDS 等受限场景允许显式开启明文传输）。`HumanSession`（Cookie + CSRF）、`PersonalAPIToken`（`sim_pat_`）与 `Node Credential`（`sim_node_`）在认证层彻底隔离，机器凭证永不可调用人类 API，人类凭证永不可接入节点控制面。

---

## 3. 核心领域关系与评测状态机

### 不可变性与读取叠加

- **`Problem` → `Problem Revision`**：发布时固化题面、配置与测试数据集摘要，不可变。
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
│   ├── simulsys-panel/     # Panel 控制面入口与 CLI 子命令
│   └── simulsys-node/      # Judge Node 执行面入口
├── proto/simulsys/v1/      # 冻结的 v1 Protobuf 契约（NodeControl / ProblemPlugin / HostService）
├── gen/                    # 由 buf generate 生成的 Go Protobuf/gRPC 桩代码
├── internal/
│   ├── panel/
│   │   ├── app/            # Panel 组装、生命周期与端到端集成测试
│   │   ├── auth/           # 会话、PAT、密码哈希与审计服务
│   │   ├── blobstore/      # LocalFS 内容寻址存储、CAS 数据集装配与 GC
│   │   ├── config/         # 环境变量、TLS 与传输安全校验
│   │   ├── controlplane/   # gRPC 节点控制面服务与注册引导
│   │   ├── dataplane/      # /data/v1/ 鉴权数据面网关与短时数据令牌
│   │   ├── httpapi/        # REST HTTP 路由、中间件与运维探针
│   │   ├── migrations/     # go:embed 前向 SQL 数据库迁移
│   │   ├── rbac/           # 全局角色与 PAT 作用域判定
│   │   ├── scheduler/      # 公平优先级队列、租约监控与重启对账
│   │   ├── service/        # 领域业务服务（插件、题库、活动、提交、评阅、重测）
│   │   └── store/          # 基于 pgx/v5 的强类型 SQL-first 持久化层
│   ├── node/
│   │   ├── agent/          # 控制流客户端、心跳、幂等终态缓存与进度上报
│   │   ├── app/            # Judge Node 组装与生命周期管理
│   │   ├── config/         # 节点配置与 TLS 校验
│   │   ├── ops/            # 节点 /healthz、/readyz 与磁盘检查
│   │   ├── pluginhost/     # 插件注册表与路由
│   │   ├── pool/           # 三级 Execution Class 资源容量池
│   │   └── runner/         # 任务执行器、超时取消与输出不变量校验
│   ├── plugins/
│   │   ├── objective/      # 内置客观题插件（builtin.objective）
│   │   └── shortanswer/    # 内置主观简答题插件（builtin.short_answer）
│   ├── shared/             # 共享基础设施（UUIDv7、JSON Schema、GradeReport、SemVer、脱敏）
│   ├── archguard/          # 架构边界守护测试（如 Panel 禁止导入 plugins）
│   └── testkit/            # 集成测试隔离库与 Panel/Node 测试脚手架
├── scripts/                # 本地检查脚本与 Git pre-commit 钩子安装脚本
└── docs/
    ├── adr/                # 架构决策记录（ADR-0001 ～ ADR-0010）
    └── agents/             # 开发环境与自动化代理工作流说明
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
