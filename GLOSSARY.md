# Universal Assessment Platform

一个自托管优先的通用测评平台，将控制面管理（面板）与分布式执行面（测评节点）解耦，并通过结构化协议与插件体系支持多种题型。

## Language

### 系统角色与扩展

**Panel（面板）**:
平台的中心控制面，负责题目、测评活动、提交记录管理，以及评测任务的调度分发与结果汇总。
_Avoid_: Master, Backend, 控制端

**Judge Node（测评节点）**:
负责执行评测任务的工作节点，向面板声明自身具备的运行环境与工具链能力，接收结构化任务并回传评测结果。
_Avoid_: Worker, Runner, Slave, 评测机

**Problem Plugin（题型插件）**:
封装某一类题型的配置定义、作答结构与评测行为的独立扩展单元。
_Avoid_: 题型脚本, Grader, Question Type

**Plugin Manifest（插件清单）**:
单个 `Problem Plugin` 的不可变声明式元数据描述，定义插件标识与语义化版本、题目配置/作答载荷/反馈扩展的结构化 Schema、所需 `Node Capability` 及可选前端静态资源，由 `Panel` 作为控制面真源解析持有。
_Avoid_: Plugin Config, Plugin Metadata, 插件描述文件

**Plugin Package（插件包）**:
承载单个 `Problem Plugin` 分发与安装的标准交付单元，封装声明式 `Plugin Manifest`、前端静态资产及 `Judge Node` 侧执行器定义。
_Avoid_: Plugin Bundle, Plugin Zip, 插件镜像

**Plugin UI Slot（插件前端槽位）**:
`Plugin Manifest` 中可选声明的受控前端自定义扩展点（`problem_editor`、`answer_input`、`report_viewer`），用于在超出平台通用 Schema 渲染能力时承载题型专属交互或只读可视化。
_Avoid_: Custom Component, Plugin Widget, 插件页面

**Node Capability（节点能力）**:
`Judge Node` 向 `Panel` 声明的本机就绪运行条件集合，涵盖已激活的 `Problem Plugin` 版本、底层沙箱引擎与重型工具链环境，用于评测任务路由匹配。
_Avoid_: Node Tag, Worker Label, 环境标签

**Execution Class（执行资源分级）**:
用于区分不同负载资源隔离需求的逻辑执行等级（轻量共享、独占核精准计时、重型多核并行），由 `Judge Node` 划分容量池并由每个 `Work Unit` 按需声明。
_Avoid_: Queue Type, Resource Tier, 槽位类型

**Host Sandbox Broker（宿主沙箱代理）**:
`Judge Node` 内部唯一负责编排底层沙箱引擎、施加强制资源与安全边界并执行原子进程清理的受控代理组件，向 `Problem Plugin` 暴露声明式执行原语。
_Avoid_: Sandbox Runner, Executor Daemon, 沙箱封装层

**Sandbox Profile（沙箱隔离档位）**:
`Problem Plugin` 申请受限执行时声明的逻辑隔离级别（如高精度轻量沙箱或重型工具链容器），用于将插件契约与底层具体沙箱引擎解耦。
_Avoid_: Sandbox Engine, Sandbox Type, 沙箱引擎名

**Toolchain Image（工具链镜像）**:
封装重型编译或仿真工具链及其离线只读依赖的版本化不可变运行环境镜像，由重型 `Judge Node` 预置并作为 `Node Capability` 声明。
_Avoid_: Build Image, Docker Env, 工具链容器

### 题库与测评活动

**Problem（题目）**:
题库中具有稳定身份与元信息的逻辑题目实体，其内容与配置演进通过不可变版本管理。
_Avoid_: Question, Task, 题面

**Problem Revision（题目版本）**:
某道 `Problem` 在特定发布时刻的不可变快照，固化题面、所选 `Problem Plugin` 及配置、测试数据包摘要与默认评分规则。
_Avoid_: Problem Version, Snapshot, 题目副本

**Problem Template（题目模板）**:
新建 **Problem** 时可选用的一份起始内容。创建后可独立修改，不随模板更新，也不代表题目已可发布。
_Avoid_: 可发布样题, 题目副本

**Problem Code（题号/短标识）**:
**Problem** 在控制面中面向出题人与学生的紧凑可读标识（缺省由系统自增生成如 `P1000`），支持出题人自定义别名并在 URL 与题单中稳定引用。
_Avoid_: Slug, 题号别名, Short ID

**Problem Draft（题目草稿）**:
某道 **Problem** 在未发布状态下的可变编辑状态；发布时冻结为不可变 **Problem Revision**，未发布草稿可被物理销毁或重置回最新发布版本。
_Avoid_: 临时题目, 草稿副本, Draft State

**Dataset Workspace（测试数据工作区）**:
出题人在编辑 **Problem Draft** 时操作的轻量级虚拟文件目录，支持增量文件增删改重命名与规范测试包自动识别，发布时物化并哈希冻结为不可变 **Dataset Manifest**。
_Avoid_: 临时文件池, 测试数据目录, Data Workspace

**Dataset Manifest（数据包清单）**:
描述单个 `Problem Revision` 测试数据包内全部文件相对路径、权限模式与内容摘要的不可变规范化清单，其自身摘要唯一标识该版本测试数据包。
_Avoid_: Testcase Index, Data Zip, 数据包目录

**Assessment（测评活动）**:
作业（Homework）与考试（Exam）的统一抽象，两者差异由时间窗口、提交策略、可见性等规则配置决定。
_Avoid_: Contest, 仅考试, 仅作业

**Assessment Item（测评题项）**:
某次 `Assessment` 中的单个题目槽位，定义该题在本次活动中的分值权重、排序与 `Problem Revision` 绑定策略。
_Avoid_: Contest Problem, 考题, 作业题

**Assessment Attempt（测评作答场次）**:
参与者在某次 `Assessment` 中的单次作答会话，承载个人有效时间窗口与交卷状态。
_Avoid_: Session, Sitting, 考试记录

### 提交、评测与评分

**Submission（提交）**:
参与者针对某道题目的特定 `Problem Revision` 递交的一份不可变 `Answer Payload` 与提交上下文。
_Avoid_: Answer, Solution, 作答记录

**Answer Payload（作答载荷）**:
一份 `Submission` 承载的不可变用户作答内容，由带版本标识的结构化内容与零或多个附件引用组成。
_Avoid_: Submission Body, Raw Code, 答案内容

**Evaluation（评测运行）**:
针对某份 `Submission` 的一次独立评测过程及其结果记录；一份提交可通过 `Rejudge` 产生多次评测运行。
_Avoid_: Judge Run, Grading, 判题记录

**Rejudge（重测）**:
由管理员或出题人触发的业务级重新评测操作，为既有 `Submission` 新建一条独立的 `Evaluation`，而非覆写历史记录。
_Avoid_: Retry（仅指单次评测内的瞬态故障重试）, Rerun

**Execution Plan（执行计划）**:
`Problem Plugin` 的 `Plan` 阶段产出的声明式 `Stage` 有向无环图（DAG），定义多阶段依赖与门控、所需 `Node Capability`、`Execution Class`、`fail_fast_group` 与可并发调度的 `Stage Unit` 列表。
_Avoid_: DAG Config, Job Graph, 执行图谱

**Stage（评测阶段）**:
一次 `Evaluation` 执行有向无环图（DAG）中的逻辑步骤，例如编译、综合、测试点执行或结果汇总。
_Avoid_: Step, Phase, Job

**Stage Unit（阶段单元）**:
单个 `Stage` 内由 `Execution Plan` 声明、可独立并发调度的原子执行项（承载单步构建、单组仿真或一组打包的 `Case Run`），在调度层 1:1 映射为 `Panel` 的 `Work Unit`。
_Avoid_: Step, Subtask（勿作执行切分单位）, Chunk

**Case Run（用例运行）**:
单个 `Stage` 内的原子执行单元（如单个测试点、交互对局或单组仿真），承载该单元的运行判定、资源指标与输出产物。
_Avoid_: TestCase Result, Subjob, 测试点记录

**Work Unit（工作单元）**:
`Panel` 与 `Judge Node` 之间进行任务调度、租约管理与故障重试的原子派发单元，可承载单步完整评测、阶段规划、单个 `Stage`、一组打包的 `Case Run` 或最终结果汇总。
_Avoid_: Task（勿与题目或笼统任务混用）, Job, Dispatch Item

**Score Item（评分项）**:
面向得分解释与汇总的逻辑分项，可承载编程题 Subtask、客观题逐空明细或主观题评分细则（Rubric）。
_Avoid_: Subtask（勿作全题型统称）, Score Line

**Verdict（判定结论）**:
与具体分值及生命周期状态正交的规范化评测定性结果，表达提交或用例的通过、部分通过、失败、资源超限、系统故障、跳过或人工已评性质。
_Avoid_: Status（勿与生命周期状态混用）, Judge Result

**Grade Report（评测报告）**:
单次 `Evaluation` 产出的统一结构化评测结果，汇总顶层 `Verdict` 与归一化得分、各 `Stage` / `Case Run` 明细、`Score Item` 拆分及扩展指标与产物引用。
_Avoid_: Result JSON, Judge Output, 评分结果

**ArtifactRef（产物引用）**:
指向内容寻址存储中某份不可变单文件或规范化目录归档（如跨阶段构建产物、仿真日志或波形）的轻量只读引用，在控制面协议与 `Grade Report` 中替代大体积二进制载荷传递。
_Avoid_: File URL, Blob Path, 中间文件

**Review Record（评阅记录）**:
附着于 `Evaluation` 的追加式不可变人工评分记录，统一表达主观题首次人工评阅与针对任意题型的事后人工改分。
_Avoid_: Manual Grade, Score Override（仅为其子类型）, 改分日志

### 认证与权限

**Node Credential（节点凭证）**:
`Judge Node` 经注册引导后获得的独立机器身份凭证，与人类用户账号彻底隔离，仅用于接入 `Panel` 控制面与受限数据面。
_Avoid_: Node User, Worker API Key, 节点账号

**Problem Maintainer（题目维护者）**:
挂接在单个 `Problem` 上的资源级协作角色，拥有该题草稿编辑、测试数据包管理及 `Problem Revision` 发布与归档权限。
_Avoid_: Problem Admin, 题目管理员

**Assessment Manager（测评管理者）**:
挂接在单个 `Assessment` 上的资源级协作角色，拥有活动配置、题项与参与者名单管理、`Rejudge`、迟交豁免及全量评阅管理权限。
_Avoid_: Contest Admin, Course Owner, 课程负责人

**Assessment Grader（测评评阅人）**:
挂接在单个 `Assessment` 上的资源级协作角色，可查看该活动提交及隐藏评测反馈并写入 `Review Record`，但无权修改活动配置、题库或触发 `Rejudge`。
_Avoid_: TA（仅指现实身份而非权限角色）, Reviewer, 阅卷员
