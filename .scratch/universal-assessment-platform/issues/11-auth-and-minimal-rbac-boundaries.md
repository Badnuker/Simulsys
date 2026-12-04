# 基础认证与最小角色权限边界

Type: grilling
Status: resolved
Blocked by: 04

## Question

基于已落定的核心领域模型（[核心领域模型与评测生命周期设计](./04-core-domain-model-and-evaluation-lifecycle.md)），确定面向自托管教学与校内比赛场景的最小认证方式与角色权限矩阵（不扩展重型教务系统或校园 SSO 深度集成）：

1. **最小认证与账号模型**：自托管首版采用何种本地认证与会话机制（如本地账号密码、邀请/批量导入或自注册开关、API Token / 节点凭证如何与用户身份隔离），以及是否预留标准 OIDC/OAuth2 外部登录扩展点？
2. **基础角色与作用域划分**：管理员（Admin）、出题/阅卷教师（Instructor / Grader）、学生（Student）三类基础角色是全局角色、还是区分全局角色与 `Assessment` / `Problem` 级协作权限（例如某位助教仅能评阅指定 `Assessment` 的 `AwaitingReview` 提交而不能改题库）？
3. **关键领域操作授权边界**：明确谁有权发布/归档 `Problem Revision`、安装/启停 `Problem Plugin`、管理 `Judge Node`、查看受可见性策略隐藏的测试点与 `artifacts`、触发单条/批量 `Rejudge`（含强制覆盖已人工评阅提交）、以及写入 `Review Record`（首次评阅与事后改分）？

## Answer

新增领域术语（`Node Credential`、`Problem Maintainer`、`Assessment Manager`、`Assessment Grader`）已同步沉淀至 [GLOSSARY.md](../../../GLOSSARY.md)，高转换成本架构取舍已记录于 [ADR-0007](../../../docs/adr/0007-minimal-auth-principal-isolation-and-two-tier-rbac.md)。

### 1. 最小认证模型、账号供给与三类主体凭证隔离

- **本地账号认证与标准 OIDC 预留**：
  - 首版内置本地用户名/邮箱 + 密码认证（`Argon2id` 密码哈希），首次启动通过环境变量或 CLI 命令引导初始化首个 `Admin` 账号；
  - 账号供给支持**管理员批量导入（CSV/JSON，生成初始密码或激活链接）**与**全站自注册开关**（默认关闭以适配课程教学，社团/开放题库场景可按需开启并可选配邀请码）；
  - 数据模型从首版起将 `User` 主体与外部身份绑定表（`user_identities`）解耦，预留标准 **OIDC / OAuth2** 登录提供方接口（后续接入 GitHub / Keycloak / 校园标准 OIDC 零表结构重构），首版不内建校园 CAS/SAML 或教务花名册同步。
- **三类访问主体凭证彻底隔离**：
  1. **Web 人类会话（`HumanSession`）**：由 `Panel` 签发服务端可撤销的不透明 Session Token，通过 `HttpOnly; Secure; SameSite=Lax` Cookie 传递并配合 CSRF 防护；不强依赖外部缓存组件，停用账号或改密时可即时全量失效。
  2. **`Judge Node` 机器凭证（`Node Credential`）**：与人类 `User` 体系完全分离。管理员在 `Panel` 生成短时（默认 `15 分钟`）、单次有效的 `Enrollment Token`（单机一键部署允许经初始配置自动引导首次注册），节点握手注册后换取持久化高熵 `Node Credential`（库中仅存哈希，明文仅返回一次；多机生产环境可选叠加 mTLS 客户端证书）。该主体仅限接入节点控制面 gRPC 与数据面受限端点，严禁调用任何人类业务 API。
  3. **个人 API Token（PAT）**：已登录用户可签发可吊销、带过期时间与可选粗粒度作用域收窄的 `Authorization: Bearer` 令牌（库中仅存哈希，继承该用户权限上限），用于教师 CLI 推送 `Problem Revision` 数据包或导出成绩，同样严禁充当 `Judge Node` 凭证。
- **凭证生命周期与基础安全基线**：
  - 管理员吊销某个 `Node Credential` 后，`Panel` 立即主动断开该节点现有 gRPC 双向流、拒绝续约与重连，并在途 `Work Unit` 释放重调度；支持先切 `Draining` 或双凭证短窗共存实现零停机轮换；
  - 停用用户或用户改密立即批量吊销其所有活跃 Web Session 与个人 API Token；登录接口内置基础 IP + 账号退避限流。

### 2. 两层最小 RBAC 角色体系与内容准入边界

- **无重型“院系/课程/班级”教务层级**，采用“全局 3 角色 + 资源级 3 协作角色”：
  - **全局系统角色（每用户 1 个）**：
    - **`Admin`**：平台运维、用户与全局角色管理、`Problem Plugin` 与 `Judge Node` 管理及全站资源的最高权限；
    - **`Instructor`**：可创建并管理自己名下的 `Problem` 与 `Assessment`，并向他人委派所管理资源的协作角色；
    - **`Student`**：默认无后台管理权，可参与开放题库与有权限的 `Assessment`；若被委派为某次活动的 `Assessment Grader`，仅在该活动内行使助教评阅权（天然支持“某门课的学生兼任另一门课助教”）。
  - **资源级协作角色（显式挂接至具体实体）**：
    - **`Problem Maintainer`**（`Problem` 级）：协同编辑题目草稿、管理测试数据包、发布与归档 `Problem Revision`；
    - **`Assessment Manager`**（`Assessment` 级）：协同管理活动策略、题项、参与名单、`Rejudge`、迟交豁免及全量提交评阅；
    - **`Assessment Grader`**（`Assessment` 级）：查看该活动全部提交与隐藏评测反馈并写入 `Review Record`，无权修改活动设置、题库或触发 `Rejudge`。
- **内容可见性与准入控制（首版默认关闭匿名未登录浏览与提交）**：
  - **`Problem` 可见性（2 档）**：`private`（默认：仅 `Admin`/创建者/`Problem Maintainer` 在题库可见，学生仅在被有权限的 `Assessment` 引用时于活动窗口内作答，永不出现在开放题库）| `public`（开放题库全站已登录用户可自由练习，仍严守测试点/产物可见性隔离）；
  - **`Assessment` 准入模式（3 种）**：`public`（全站已登录可参加）| `invite_code`（凭口令/邀请链接自助加入成为参与者）| `roster_only`（仅由管理者手动/批量导入的名单成员可见并作答）。

### 3. 关键领域操作授权矩阵与安全防线

| 领域操作 | `Admin` | `Instructor`（非协作者） | `Problem Maintainer` | `Assessment Manager` | `Assessment Grader` | `Student` / 参与者 |
| :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| 安装/启停 `Problem Plugin`、管理 `Judge Node`（注册/`Draining`/吊销/`PrefetchDataset`）、全局用户与角色管理 | ✅ | ❌（仅只读已启用插件与能力摘要） | ❌ | ❌ | ❌ | ❌ |
| 创建新 `Problem` / 新 `Assessment` | ✅ | ✅ | — | — | — | ❌ |
| 编辑题目草稿、上传/下载原始测试数据包、发布/归档 `Problem Revision` | ✅ | ❌ | ✅（该题） | ❌ | ❌ | ❌ |
| 在自己管理的 `Assessment` 中添加 `Assessment Item` 引用某 `Problem` | ✅ | — | ✅（可引用自维护 `private` 题） | ✅（仅限自维护 `private` 题或任意 `public` 题；引用他人 `public` 题不获题库维护权） | ❌ | ❌ |
| 查看 `Assessment` 内所有提交、隐藏测试点明细与 `hidden` 产物 | ✅ | ❌ | ❌（除非同时为该活动协作者） | ✅（该活动） | ✅（该活动） | ❌（仅本人且受双阶段策略裁剪） |
| 写入 `Review Record`（`initial_review` 与 `score_override`） | ✅（自测留痕） | ❌ | ✅（仅自由练习 `Assessment=null`） | ✅（该活动；自测留痕） | ✅（该活动；**硬禁止自评**） | ❌ |
| `Review Record` 勾选豁免迟交（`waive_late_penalty`） | ✅ | ❌ | ❌ | ✅（该活动） | ❌ | ❌ |
| 触发单条/批量 `Rejudge` 与取消在途 `Evaluation` | ✅ | ❌ | ✅（仅自由练习 `Assessment=null`） | ✅（该活动） | ❌ | ❌ |
| 强制 `Rejudge` 覆盖已有 `Review Record` 的提交（须显式 `force_override_reviewed=true` + 非空 `reason`） | ✅ | ❌ | ✅（仅自由练习 `Assessment=null`） | ✅（该活动） | ❌ | ❌ |

- **服务端可见性与 `ArtifactRef` 强裁切**：普通参与者严格实行本人隔离，所有 `Grade Report` 字段与 `ArtifactRef` 下载均在 `Panel` 服务端及数据面鉴权网关按“`Assessment` 当前阶段策略（`during_assessment`/`after_assessment`）∩ 测试点/产物标签（`public`/`hidden`/`after_close`）”的更严格交集执行剥离与鉴权；自由练习永远隐藏 `hidden` 测试点与产物；`Review Record` 可选的内部评阅备注（`internal_note`）永不下发给提交者。
- **防自评护栏**：`Assessment Grader` 对本人提交写入 `Review Record` 由 API 层硬拒绝；`Assessment Manager` 与 `Admin` 允许出题测试性自评，并在 `Review Record` 审计元数据中显式标注 `self_review=true`。
- **极简不可变安全审计日志（`Audit Log`）**：除 `Review Record` 独立审计链外，`Panel` 以追加式 `Audit Log` 记录高危控制面事件——账号停用与全局/资源级角色变更、`Problem Plugin` 注册/启停、`Judge Node` 注册/摘流/凭证吊销、`Problem Revision` 发布/归档、批量/强制 `Rejudge`，以及**原始测试数据包下载/导出**（防内部泄题溯源）。
