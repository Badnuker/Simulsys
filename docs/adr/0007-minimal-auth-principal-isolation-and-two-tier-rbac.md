# 三类主体凭证隔离与两层最小 RBAC 授权模型

Status: accepted

面向自托管教学与校内比赛场景，平台在认证层将人类 Web 会话（服务端可撤销不透明 Cookie Session）、`Judge Node` 机器凭证（经短时注册令牌签发的持久化 `Node Credential`，可选叠加 mTLS）与个人 API Token 彻底隔离，并在数据模型上解耦 `User` 与外部身份绑定（预留标准 OIDC/OAuth2 扩展点）；在授权层采用“全局 3 角色（`Admin` / `Instructor` / `Student`）+ 资源级 3 协作角色（`Problem Maintainer` / `Assessment Manager` / `Assessment Grader`）”的两层最小 RBAC，显式放弃重型“院系/课程/班级”教务组织树。

## Considered Options

- **纯全局角色模型（`Admin` / `Instructor` / `Grader` / `Student`）**：实现最简单，但无法隔离同一自托管实例上的多门课程与社团比赛——任意被授为 `Grader` 的助教都能访问与评阅全站所有 `Assessment` 提交，且无法表达“某位学生同时担任另一门课程助教”的常见校园场景。
- **重型教务/多租户组织树（`Organization → Course → Section → Role`）**：可完整建模高校教务层级，但显著膨胀所有实体查询过滤、角色继承与管理后台复杂度，直接违背本平台自托管轻量定位与排除重型教务系统的范围边界。
- **统一 JWT 无状态会话兼作人类与 `Judge Node` 认证**：可省去独立凭证表，但无状态 JWT 难以在停用账号、改密或吊销异常节点时实现即时断流与全量失效，且将机器凭证与人类用户身份混在同一鉴权体系会扩大越权与凭证泄露爆炸半径。
- **三类主体凭证隔离 + 全局/资源级两层最小 RBAC（采用）**：既以极简数据模型支持“学生兼任他课助教”与跨作者安全引用 `public` 题目，又保证管理员停用用户或吊销 `Judge Node` 凭证时即时生效、不引入额外外部中间件依赖。

## Consequences

- `Panel` 必须在认证中间件层严格区分 `HumanSession`、`PersonalAPIToken` 与 `NodePrincipal`：人类凭证永不可接入节点控制面协议，`Node Credential` 永不可访问人类 Web/管理 API。
- 所有 `Problem` 默认为 `private`，且跨作者向 `Assessment` 添加 `Assessment Item` 时仅允许引用自维护的 `private` 题目或任意 `public` 题目；引用他人 `public` 题目仅获得活动内评测反馈查看权，绝不隐式继承 `Problem Maintainer` 或原始测试数据包下载权。
- 隐藏测试点、`Grade Report` 明细、`Review Record` 内部备注与 `ArtifactRef` 的访问裁切必须在 `Panel` 服务端与数据面鉴权网关强制执行，并对高危控制面操作与原始测试数据包导出写入不可变 `Audit Log`。
