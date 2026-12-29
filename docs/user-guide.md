# 功能与使用指南

本指南面向**教师、助教与系统管理员**，介绍 Simulsys 的核心概念与日常使用方式。

> 若尚未启动服务，请先查阅[快速上手指南](getting-started.md)。

---

## 1. 账号、角色与协作权限

Simulsys 采用**两层权限模型**：先按全局身份划分基础权限，再按单个题目（`Problem`）或单次测评活动（`Assessment`）细粒度授权。这种设计专门贴合高校多门课程共用同一实例的场景。

### 1.1 全局角色

| 全局角色 | API 字段值 | 典型身份 | 主要权限 |
| :--- | :--- | :--- | :--- |
| **管理员** | `admin` | 系统运维、实验室负责人 | 管理用户与全局配置、注册/启停插件、接入或吊销测评节点、导出审计日志，并拥有所有资源的最高管理权 |
| **教师** | `instructor` | 任课教师 | 创建新题目与新测评活动（自动成为对应资源的维护者/管理者），只读查看插件清单（可用 `?enabled=true` 过滤已启用项）与节点能力摘要 |
| **学生** | `student` | 选课学生 | 浏览公开题目进行自由练习、参加有权限的测评活动、提交作答与查看允许公开的成绩报告 |

> **账号管理说明**：系统默认关闭用户自注册（`self_registration_enabled = false`）。管理员可通过 `POST /api/v1/admin/users/import` 以 JSON 或 CSV 批量导入课程名单，也可通过 `PATCH /api/v1/admin/settings` 按需开启自注册（自注册用户固定为 `student` 角色）。

### 1.2 资源级协作角色

当需要多人共同出题、管理课程作业或安排助教批改时，可在具体资源上授予协作角色：

| 协作角色 | 挂载对象 | 典型用途与权限边界 |
| :--- | :--- | :--- |
| **题目维护者**（`Problem Maintainer`） | 单个 `Problem` | 编辑题目草稿、上传/下载原始测试数据包、发布与归档题目版本；也可重测自由练习提交或对计分结果改分，不能给自主对照打分 |
| **测评管理者**（`Assessment Manager`） | 单个 `Assessment` | 创建时配置活动规则、编排题项、管理参与者与协作者名单、查看与重建成绩册、评阅与豁免迟交扣分、发起单条/批量重测 |
| **测评评阅人**（`Assessment Grader`） | 单个 `Assessment` | 查看该活动下的全部提交、隐藏评测反馈与参考答案，并撰写人工评阅记录；该角色本身不授予题目原始数据包下载权（除非另被授予 `Problem Maintainer`），且**无权**修改成员/关闭活动、豁免迟交扣分或发起重测，并**禁止对自己提交的作答自评** |

**典型场景：高年级学生担任助教**
某位同学的全局角色仍是 `student`，但教师可以将其设为课程作业的 `Assessment Grader`。该同学在自己选修的课里只能以学生身份作答，而在担任助教的课里可以正常批改其他同学的提交。

### 1.3 登录会话与个人 API Token（PAT）

- **浏览器/会话登录**：调用 `POST /api/v1/auth/login` 后服务端下发 `HttpOnly` 会话 Cookie（`simulsys_session`）与防跨站 Cookie（`simulsys_csrf`），写操作请求须在请求头附带 `X-CSRF-Token`。修改密码或账号被停用后，该用户所有既有会话会立即失效。
- **个人 API Token（PAT）**：适合编写导题脚本、批量导出成绩等自动化场景。通过会话登录后调用 `POST /api/v1/tokens` 创建，须显式指定过期时间与作用域（可选值：`problems:read`、`problems:write`、`assessments:read`、`assessments:write`、`submissions:read`、`submissions:write`、`reviews:write`、`admin`；其中当前写入评阅记录接口校验 `submissions:write` 或 `admin`，且始终受账号本身的全局与资源角色约束）。使用时在请求头携带 `Authorization: Bearer sim_pat_...` 即可，权限不会超出所属账号本身。

---

## 2. 题库管理与不可变版本

Simulsys 将题目拆分为**可编辑草稿（`Problem`）**与**不可变版本（`Problem Revision`）**：

1. **草稿编辑**：创建题目时默认为私有（`private`），仅该题的 `Problem Maintainer` 与 `Admin` 可见；公开（`public`）题目可被其他教师引用到活动中，也允许学生自由练习。保存草稿配置时，面板会依据所选插件的 JSON Schema 立即校验字段结构。
2. **测试数据包**：通过 `POST /api/v1/problems/{problem_id}/dataset` 上传测试数据，系统按文件内容哈希去重存储。出于安全考虑，上传归档严禁包含符号链接、绝对路径或路径穿越（`..`）。
   - **整包导入**：编程题（`plugin.oi_coding`）必须在查询参数 `expected_draft_version` 中传入读取题目时返回的 `draft_version`；其他题型可选传。草稿版本不一致时返回 `409 Conflict`。编程题导入成功时，测试点、子任务及分值与数据包清单一起替换，其他设置不变；响应同时返回新的 `draft_version`、`draft_config` 和 `dataset_digest`。失败不会修改草稿。
   - **读取测试点文件**：从 `GET /api/v1/problems/{problem_id}/dataset/summary` 取得 `dataset_digest`，再通过 `GET /api/v1/problems/{problem_id}/dataset/file?path=…&dataset_digest=…` 读取文件。虽然摘要参数可省略，但分别读取同一测试点的输入和输出时，应为两个请求传入同一个摘要，避免混用不同数据包中的文件。如果已保存的数据包发生变化，摘要不符的请求返回 `409 Conflict`；重新获取清单后再读取整对文件。保存草稿后，如另行读取清单，应核对清单摘要与保存响应中的 `problem.draft_dataset_digest` 一致。
   - **导出编程题草稿数据包**：调用 `GET /api/v1/problems/{problem_id}/dataset?package_version=…&format=zip`，把已保存的 `draft_version` 作为 `package_version` 参数传入，格式可选 `tar` 或 `zip`。服务端从同一草稿版本导出数据文件和生成的 `dataset.json`；版本已变更时返回 `409 Conflict`。
3. **发布校验与固化版本**：调用 `POST /api/v1/problems/{problem_id}/publish` 时，面板会把当前草稿快照发往在线测评节点执行语义校验（`ValidateProblem`，例如检查单选题的 `answer_key` 是否落在 `options` 内）。校验通过后，系统生成版本号递增的不可变 `Problem Revision`。
4. **已使用的版本只能归档**：已经有提交或被测评活动引用的题目版本不能删除。归档后，从「我的提交」仍可查看有权访问的历史评测报告。报告对应提交时的版本，不会换成新版题目。
5. **答案防泄露**：题库和测评题项的作答视图（`?view=solve`）只提供明确公开的配置，不包含标准答案、参考答案或教师给分说明。题目维护者可在编排时读取原题配置，但这不授予他人测评活动中的评阅权。

---

## 3. 题型插件说明

系统内置客观题和主观题插件，另提供编程题插件 `plugin.oi_coding`。使用题型前需要在两端启用插件：

- **面板**：启动时通过 `--bootstrap-plugins-dir` 自动注册内置清单及指定目录中的插件包，或手动调用 `POST /api/v1/admin/plugins` 注册清单。手动注册时默认启用。
- **测评节点**：用 `--enabled-plugins` 启用内置插件；外置插件包按 `<plugins-dir>/<plugin_id>/<version>/` 放置在 `--plugins-dir` 指定的目录中。

### 3.1 客观单题（`builtin.objective`）

每道 `builtin.objective` 题目只有一道题干（`statement_md`），支持 Markdown、LaTeX 数学公式与代码块。草稿可以留空，发布新版本时必须填写非空题干，题组内新建的客观题也一样。标题不能代替题干。没有题干的旧版本仍可按原标题和作答控件练习。

支持的 4 种客观小题类型（`kind`）：
- **`single_choice`（单选题）**：每个选项携带不可变 `option_id` 与支持 Markdown/LaTeX 的 `content_md`，隐藏的 `answer_key` 仅引用稳定 `option_id`（修改选项文字或开启活动打乱均不会破坏判分）。
- **`multi_choice`（多选题）**：`answer_key` 为 `option_id` 数组；只要选入任意错误选项即判定 `WrongAnswer` 得 0 分；漏选时支持三档部分得分策略（`partial_credit_mode`：`none` 严格全对 / `proportional` 按命中比例 / `half_credit` 非空真子集给半分）。
- **`true_false`（判断题）**：布尔型 `answer_key`，界面固定呈现「正确 / 错误」两张卡片，且永不参与选项打乱。
- **`fill_blank`（一题多空填空题）**：在题干中插入规范空位占位符，按 `blanks[]` 定义每个空位的稳定 `blank_id`、可选权重 `weight`、多个等价参考答案 `accepted_answers[]`，以及每空独立的忽略大小写（`case_insensitive`）与去除首尾空白（`trim_whitespace`）开关。

所有客观单题均支持可选的 `explanation_md`（题目解析，支持 Markdown/LaTeX）与自由练习解析开关 `show_explanation_in_practice`。标准答案与解析均不标注 `x-student-visible`，作答期绝不下发；在测评活动（`Assessment`）中是否展示参考答案与解析，统一由活动的 `during_assessment` / `after_assessment` 策略决定。

### 3.2 主观题（`builtin.subjective`）

在题库新建「主观题」，填写题干，点击「发布」并确认即可。默认在线作答、整体评分，满分 10 分。每道主观题只收取一份作答；需要分开收答时，在题组中添加多个成员。

- **暂存与恢复**：即使标题、题干或满分还没填完，也可以点「保存草稿」或按 Ctrl+S（macOS：⌘S）。输入时只在当前浏览器备份，离开未保存的编辑器会收到提醒。刷新后，同一账号会恢复同一版本的备份。若服务器草稿已更新，页面先显示服务器内容；可下载旧修改、丢弃备份或将备份恢复到编辑器。恢复本身不覆盖服务器内容，核对后再保存。浏览器无法备份时，请在离开前保存到服务器。
- **发布检查**：点击问题列表中的条目可切到相应页签并定位字段。标题、题干和有效满分不可缺；公开练习缺少参考答案只会提醒。发布前核对作答方式、满分和反馈披露范围。「保存并发布」只发布本次保存的版本；若保存期间又做了修改，需重新核对。保存失败或出现版本冲突不会产生新版本。

- **题目内容**：标题取题干首段有效文字。手动修改后，继续编辑题干不会改写标题；点击「恢复自动标题」重新生成。纯公式或图片题干需手动命名。展开「题目属性」可调整可见性与短标识。
- **作答设置**：考生可在线使用 Markdown 编写答案。题干、参考答案和给分说明支持公式、表格、代码、预览与全屏编辑。右侧「考生预览」只展示考生可见内容，拖动中线或用左右方向键调整宽度；窄屏可在编辑和预览之间切换。
- **答案与评分**：整体满分必须为正数，最多两位小数。参考答案和整体给分说明都可留空。评阅人按活动固定的题目版本查看两者；只有开放完整反馈的测评报告才向考生展示参考答案和公开评语。给分说明只供教师使用。
- **自主对照**：在「答案与评分」中可勾选「自由练习提交后公开参考答案」，默认不公开。未填写参考答案也能发布。此开关仅用于练习，不改变测评活动的反馈策略。
- **再次练习**：在题库单独练习主观题，提交后进入「自主对照」，不等待评阅、不计分，也不计入正确率。可展开原题、查看本次作答及附件，并与已开放的参考答案并排对照（窄屏上下阅读）。「未设置」表示该版本没有参考答案，「暂未开放」表示该版本不公开答案。点「再次练习」重新作答；每次提交分别保留，可在「提交历史」中回看。题目更新或归档后，仍按当时的版本对照。
- **换算示例**：按 5 分制给 4 分，若测评题项实际满分为 25 分，考生得 20 分（不计迟交扣分）。评阅时直接填写 4，无需输入得分率。尚未评分与明确给 0 分不同。
- **恢复作答**：同一浏览器中，未提交的文字和已上传附件的引用会随草稿恢复。移除附件不会删除文字；独立主观题点「清空作答」会同时清除文字和附件引用。两种操作在刷新后仍然生效，不影响历史提交。
- **提交校验与自动预检行为**：
  - 提交前，面板会先校验作答 Schema 与附件归属/合法性，不符合时直接拒绝请求（不创建提交）；
  - 提交入库后由测评节点执行字数、文本格式与附件规则预检：若预检未通过，评测**直接结束**（状态为 `Completed`，判定为 `WrongAnswer`、0 分），尽早提醒学生修正；
  - 预检通过后，独立主观题的自由练习直接完成（`Completed`，判定为 `SelfCheck`）；测评活动中的主观题进入 **`AwaitingReview`（待人工评阅）**，等待教师或助教评阅，不占用测评节点计算资源。

### 3.3 编程题与交互题（`plugin.oi_coding`，外置插件）

`plugin.oi_coding` 是以独立进程运行的官方外置 `Problem Plugin`，采用 `staged_dag` 多阶段并行评测模型，需配合测评节点的 Tier 1 `criyle/go-judge` 沙箱边车（`SIMULSYS_GO_JUDGE_ADDR`）使用。部署时需编译 `cmd/simulsys-plugin-oi-coding`，并在节点 `--plugins-dir` 下按 `<plugins-dir>/plugin.oi_coding/1.0.0/` 放置 `manifest.json`、`runtime.json` 及 `runtime.json` 指向的可执行文件（插件清单与运行配置模板位于 `plugins/oi_coding/`）：

- **评测模式与 I/O**：
  - `judge_mode`：支持标准批处理评测（`standard`）与双进程实时交互题（`interactive`）；
  - `io_mode`：支持标准输入输出（`stdio`）与文件读写（`file`，要求 `input_filename`、`output_filename` 均合法且互不相同）；交互模式仅允许 `stdio`；
  - `forbid_pragma_optimize`：可选禁止 C/C++ 源码中使用 `#pragma GCC optimize` 等编译器优化指令。
- **默认语言与节点扩展**：
  - 默认提供三种语言档案：`c`（默认 `gcc`，`gnu11` / `-O2`）、`cpp`（默认 `g++`，`gnu++20` / `-O2`）与 `python3`（`python3 -m py_compile` 预检 + `python3` 运行），并支持通过 `extra_compile_files` 在编译阶段注入测试包中的辅助源文件/头文件；
  - 节点运维人员可通过 `SIMULSYS_OI_GCC_BIN` / `SIMULSYS_OI_GPP_BIN` / `SIMULSYS_OI_PYTHON3_BIN` 替换默认编译器/解释器可执行名，或通过 `SIMULSYS_OI_LANGUAGES_CONFIG`（文件）/ `SIMULSYS_OI_LANGUAGES_JSON`（内联 JSON，后应用）覆盖或扩展语言档案（详见[部署与运维指南](deployment.md#53-simulsys-node-启动参数与环境变量)）。
- **比较器（Checker）与交互器（Interactor）**：
  - 标准评测支持内置比较器 `token_ignore_ws`（忽略空白按词比对）、`strict_bytes`（逐字节精确比对）、`float_tolerance`（绝对/相对浮点误差 `abs_tol` / `rel_tol`），以及自定义 Special Judge（`custom_testlib`，插件内置标准 `testlib.h` 头文件，支持源码自动编译或预编译二进制）；
  - 交互题通过 `interactor` 指定交互器程序与墙钟上限 `clock_limit_ms`，并可选开启 `export_log` / `log_visibility` / `max_log_bytes` 导出受控交互日志。
- **子任务、早停与隐私保护**：
  - 支持扁平测试点列表（`cases`）或带依赖关系的子任务（`subtasks`：支持 `scoring_mode: "min" | "sum"`、`depends_on`、`fail_fast`），并可通过顶层 `batch_size` 控制测试点打包调度粒度；评测期间通过 `live_progress` 实时上报已完成用例数；
  - 测试点路径（`cases`、`subtasks[].cases`）、`checker`、`interactor`、`extra_compile_files` 与 `batch_size` 均默认为服务端隐藏字段，绝不会下发给普通学生。
- **自定义题型扩展**：如需开发新题型插件，可使用仓库内置的 Go SDK（`sdk/go/pluginsdk`）或 Python SDK（`sdk/python`，附带参考插件 `plugins/python_reference` 与离线 `FakeHostService` 单测替身）。

### 3.4 平台级题组（`Problem Group`）

`Problem Group` 是 `Panel` 原生提供的跨题型容器型 `Problem`（首次发布分配独立 `G1000+` `Problem Code`，原子题保持 `P1000+`；严格禁止题组嵌套题组），可将任意已安装 `Problem Plugin`（包括客观单题、主观题、OI 编程/交互题及第三方自定义槽位插件）按自定义分值权重组合为一个可复用的整体：

- **多种高效组题路径**：支持从题库按题型/关键词/题号多选已发布原子题、对声明式轻量题型（如客观题、主观题）在题组内直接**行内新建**（底层为 `group_private` 私有子题，不污染公共题库，可随时一键「沉淀到题库」转为独立原子题）、对重型插件快捷新建并回挂，以及通过**智能批量粘贴导入**将纯文本/Markdown 题库一键解析纠错并批量建题。
- **不可变版本冻结与源题同步**：发布题组版本时，系统原子校验并发布所有变更过的 `group_private` 行内成员，冻结锁定每个成员的不可变 `child_problem_revision_id`、顺序与分值权重（零拷贝复用大型测试数据包并受引用保护）。草稿期自动检测引用库题的上游新版本（如 `v1 -> v2`），支持单题或一键全部同步。
- **上下文权限继承与防越权隔离**：教师可将 `private` 考题直接编入题组并挂载进测评活动；学生在授权的题组或活动上下文内自动继承读取冻结成员的公开视图，但直接通过题号 URL 脱离上下文访问 `private` 源题或 `group_private` 子题会被严格拒绝。
- **插件无关扇出评测、渐进出分与单成员治理**：学生整组提交单份 `Submission` 后，`Panel` 插件无关地为各成员扇出标准子评测并通过 SSE 实时汇聚进度与加权归一化总分（客观题等快任务秒级出分，重型/主观成员异步推进）；支持针对单个成员独立发起 `Rejudge` 或追加人工 `Review Record`，避免重复消耗同组其他成员算力。

#### 试做和发布题组

1. 在题组工作台中添加题目、安排顺序并设定分值。公共材料可留空。引用的题库题按所选版本展示，只有主动同步才会换到新版。
2. 点「整组试做」，查看当前编辑内容，包括尚未保存的修改。可以模拟打乱题目和选项、填写答案、切换到批改预览。试做不会保存草稿、上传附件、运行代码或生成正式提交。
3. 批改预览只模拟有权查看标准答案的客观题，按题组中设置的分值计分。例如，满分 100 分的题组只有 60 分可以模拟批改，答对其中 50 分时显示 50/60，其余 40 分不算错。
4. 返回编辑后，调整顺序、分值或标答不必重新试做。换题目版本、改题干、选项内容、空位或题型时，只清除受影响题目的试做答案。退出工作台会清除试做记录。
5. 保存并发布后，从题库进入「题目与作答」。即使是出题人，打开的也是已发布版本；此时递交作答会产生真实提交。

#### 作答和提交题组

纯客观题组按试卷顺序展示题干和作答控件；点击答题卡上的题号即可定位。混合题组可从题目导航进入编程题等需要展开的作答区。标记不确定不会改变作答进度。

- 多空填空题只填了一部分时，答题卡显示已填空数。提交前会提示未完成的题目，确认后仍会提交已填的答案并逐空计分。
- 允许再次提交时，未改动的题目沿用上次答案。点「清空作答」只撤销本题的答案，保留标记和整组共享的附件。刷新后不会恢复已清空的答案。
- 题目加载失败时，先在该题重试。其他题的作答会保留；加载失败不等于未作答，不能直接跳过并提交。

---

## 4. 组织作业与考试（`Assessment`）

Simulsys 不区分“作业系统”和“考试系统”，而是用统一的 **`Assessment`（测评活动）** 配合策略参数覆盖两类场景：

### 4.1 准入方式（`access_mode`）

- `public`：任意已登录用户均可查看活动详情，具有 `student` 角色的用户可直接加入并开启作答场次；
- `invite_code`：具有 `student` 角色的用户凭邀请码调用 `POST /api/v1/assessments/{assessment_id}/join` 加入；
- `roster_only`：仅活动成员名单内的参与者可进入。

> 无论活动是否设置了个人限时，在活动中提交作答前均需先调用 `POST /api/v1/assessments/{assessment_id}/attempts` 开启作答场次（`Assessment Attempt`）。

如果活动允许提前查看题目，在同一浏览器中点击「开启个人作答计时」时，当前账号已填写的答案和标记会带入本场次。其他账号、题目版本或场次不会沿用这些草稿。

### 4.2 时间窗口与迟交策略

- **活动时间窗**：`starts_at` ～ `ends_at`。
- **个人限时（`duration_seconds`）**：可选。开启后，学生开启作答场次时的常规截止时间为 `min(started_at + duration, ends_at)`——既适合限时考试，也保证常规时间不会越过统一截止时间。
- **迟交策略（`late_policy`）**：
  - `reject`：超过常规截止时间（或活动被手动关闭 `POST .../close`）后拒收提交；
  - `accept_no_penalty`：超过常规截止时间后，在 `late_deadline` 前且活动未手动关闭时仍允许迟交，不扣分；
  - `accept_with_penalty`：在 `late_deadline` 前且活动未手动关闭时允许迟交，按固定比例（`kind: "fixed"`）或阶梯步长（`kind: "step"` + `step_seconds`）计算扣分比例 `ratio`，最终得分为 `max(0, 归一化得分 - ratio) × max_points`。

### 4.3 提交配额、取分规则与反馈可见性

- **提交限制**：可设单题最大提交次数 `max_submissions` 与两次提交的冷却间隔 `cooldown_seconds`。**因平台系统故障（`SystemError`）导致的失败不消耗学生提交配额**。
- **多提交取分（`scoring_aggregation`）**：支持 `best_score`（取最高分）或 `latest_submission`（按提交顺序取最新一次非 `SystemError` 提交；若该最新提交仍处于待评阅状态，则暂记无有效分）。
- **分阶段可见性（`during_assessment` / `after_assessment`）**：分别控制活动进行中与活动结束后学生能看到的反馈深度，共四档：
  1. `none`：隐藏成绩与一切反馈；
  2. `score_and_verdict_only`：仅展示总分与判定结论；
  3. `case_summary`：额外展示各小题/用例的摘要；
  4. `full_feedback`：展示完整允许公开的明细与产物。
  > 活动可见性设置会与题目内各测试点/小题自身的 `public` / `hidden` / `after_close` 标签**取更严格的交集**生效。
- **题项级覆盖**：向活动添加题目（`Assessment Item`）时，可设定本题在本次活动中的满分权重 `max_points`（将题目的 `0` ～ `1` 归一化得分按权重折算），也可通过 `policy_overrides` 为单道题单独覆写策略。
- **活动级防抄袭确定性打乱（`shuffle_items` / `shuffle_options`）**：可在 `Assessment` 级配置活动默认开关，并在 `Assessment Item` 级通过 `policy_overrides` 单项覆盖（支持创建时配置与管理页随时编辑；纯题库自由练习永不打乱）。开启后，学生进入作答场次拉取题项以及交卷后回看 `Grade Report` 时，服务端均按 `(assessment_attempt_id, revision_id, member_id)` 确定性派生展示顺序——不同学生看到不同题序与选项序，同一学生刷新页面、断网重连及回看报告时顺序始终一致；题组公共 `statement_md` 固定置顶，判断题始终保持「正确 / 错误」顺序；提交载荷仅记录稳定 `member_id`、`option_id` 与 `blank_id`，判分结果与不打乱时完全一致。
- **成绩册**：`Admin` 与 `Assessment Manager` 可通过 `GET /api/v1/assessments/{assessment_id}/gradebook` 查询活动成绩册，也可调用 `POST /api/v1/assessments/{assessment_id}/gradebook/rebuild` 基于不可变历史记录全量重建成绩册投影。

---

## 5. 人工评阅与事后改分（`Review Record`）

无论主观题首次批改还是客观题事后调分，均通过 `POST /api/v1/evaluations/{evaluation_id}/reviews` 追加不可变的 **`Review Record`**。仅对当前生效的 `Evaluation` 评阅才会同步刷新成绩册。

- **首次人工评阅（`kind: "initial_review"`）**：适用于处于 `AwaitingReview` 状态的主观题。提交后评测变为 `Completed`（判定结论为 `Graded`）。整体评分使用 `score`，范围为 0 到冻结版本中的 `manual_grading.max_points`，最多两位小数。其他评分方式使用 `normalized_score`；提交 `score_item_scores` 时，条目及满分须符合 `manual_grading.rubric`，系统校验分项合计与得分率一致。
- **事后人工改分（`kind: "score_override"`）**：适用于已 `Completed` 的计分结果，不适用于自主对照。原始自动评测报告不会被原地篡改，读取端会自动叠加最新评阅记录生成生效视图，并保留完整历史。
- **评语与内部备注**：整体评语和分项评语随完整反馈展示。仅开放总分时，报告不包含评语、参考答案或分项明细。`internal_note` 仅供评阅人员内部留档，永不下发给考生。
- **迟交扣分豁免**：`Assessment Manager` 或 `Admin` 可在评阅记录中传入 `waive_late_penalty: true` 豁免该次提交的迟交扣分（`Assessment Grader` 无此权限）。

---

## 6. 重测（`Rejudge`）与安全审计

### 6.1 单条与批量重测

当需要重新验证既有提交（例如故障恢复或排查异常）时，可发起单条重测（`POST /api/v1/submissions/{submission_id}/rejudge`）或批量重测（`POST /api/v1/rejudge-batches`）。**注意**：重测始终基于提交原本绑定的 `Problem Revision` 执行，不会将后续新发布的题目版本套用到历史提交上。

- **未切换前保留旧成绩**：重测会新建一条独立的评测运行（`Evaluation`）。新评测执行期间，学生看到的仍是原有生效结果；仅当新评测进入 `Completed` 或 `AwaitingReview`、序号更新且满足评阅保护条件时才会原子切换（若新评测失败或被取消，原有生效结果不受影响；若新评测切入 `AwaitingReview`，切换后暂记无有效分且会清除旧评阅的迟交豁免标记）。
- **保护人工评阅成果**：为避免误操作冲掉助教辛苦批改的分数，单条重测对已评阅提交默认返回冲突，批量重测默认跳过已有 `Review Record` 的提交。确需强制重测时，须显式传入 `"force_override_reviewed": true` 及非空的 `"reason"` 说明原因，且历史评阅记录仍会永久保留以供审计。

页面长时间停留在加载状态时，刷新前可按[定位页面加载延迟](deployment.md#定位页面加载延迟)保留本次诊断记录。反馈问题时无需发送完整网络请求、作答内容或登录信息。

### 6.2 审计日志

系统会自动记录账号停用、角色变更、插件注册与启停、测评节点接入与吊销、题目版本发布与归档、人工评阅、重测以及原始测试数据包下载等高危操作。管理员（使用 PAT 时须包含 `admin` 作用域）可通过 `GET /api/v1/admin/audit-logs` 按 RFC3339 时间范围（`from` / `to`）查询或以 CSV/NDJSON 导出（单次受 `limit` 限制，默认 200 条、上限 10,000 条）。

---

## 7. 浏览器 Web 界面、插件可视化槽位与内置运维台

`simulsys-panel` 业务端口（默认 `:2077`）直接托管离线内嵌 Web SPA（无需外部 CDN），支持简体中文（`zh-CN`）与英文（`en-US`）纯单语切换以及 Light / Dark 双主题：

- **认证与个人中心**：支持登录、受站点开关控制的自注册、修改密码以及个人 API Token（PAT）的创建、一次性明文展示与吊销；所有写操作自动携带 `HttpOnly` 会话 Cookie 与 `X-CSRF-Token`。
- **学生统一三子页与实时评测**：所有题目与活动题项统一提供 **题目与作答**、**评测报告**、**提交历史** 三子页——客观题采用 `inline_sheet` 单据式布局与答题卡，编程/主观题采用等高视口锁定 `split` 双栏布局；提交前执行客户端 JSON Schema 二次校验，提交后自动跳转全宽评测报告页并通过受鉴权 SSE 实时追踪进度（断流自动降级短轮询）；活动作答期间顶栏显示个人有效截止倒计时，归零后自动切为只读。
- **出题与人工评阅工作台**：
  - 新建草稿可留空短标识，首次发布时自动分配；删除从未发布的草稿不会消耗编号。已手动填写或已分配的短标识不变。
  - 同一账号在同一浏览器重新打开题目时，可恢复尚未提交的草稿修改。服务器草稿已被更新时，可下载本地恢复备份，不会自动覆盖服务器。浏览器备份不等同于「保存草稿」，不会发布题目，也不会同步到其他设备。
  - **编程题（`plugin.oi_coding`）四标签出题工作台**：包含 **题面与样例**、**评测配置与子任务**、**测试数据与文件**（压缩包导入和文件只读预览）、**考生可见性与源码**。清单摘要不触发下载审计；读取文件内容需要权限并记录审计。发布时由 `Judge Node` 的 `ValidateProblem` 输出权威诊断。
    - 导入支持 `.tar`、`.tar.gz`、`.tgz` 和 `.zip`。把 `dataset.json`（UTF-8，不超过 1 MiB）放在压缩包根目录。每个测试点必须有 `cases/N.in` 和 `cases/N.out`，从 `1` 连续编号，跨子任务不重新计数。辅助源码、二进制文件放在 `cases/` 之外，不使用 `.in`、`.out` 或 `.ans` 扩展名。
    - `dataset.json` 只能选择一种结构：平铺例 `{"cases":[{"points":40},{"points":60}]}`；子任务例 `{"subtasks":[{"id":"basic","points":40,"count":1},{"id":"extra","points":60,"count":1,"depends_on":["basic"]}]}`。两个示例都对应 `cases/1.*`、`cases/2.*`。分值必须为正数；各子任务的 `count` 合计必须与文件对数相等。可选字段及默认值见「测试数据与文件」中的「数据包格式说明」。
    - 确认导入后，按[测试数据包规则](#2-题库管理与不可变版本)更新草稿。「测试数据与文件」可实时预览由当前编辑内容生成的 `dataset.json`，但不会将它存为评测文件。「导出数据包」可选 `.tar` 或 `.zip`，导出的压缩包可重新导入。
    - 点击「添加测试点」后默认直接填写数据。可见性右侧的「保存」只提交本行配置和文件，刷新清单并切换为「关联数据文件路径」。其他修改留在编辑器中。要修改已保存的数据，切回「直接填写用例数据」即可读入原文。
    - 移除测试点或子任务后，文件列表立即以新路径预览保留的文件。点击「撤销结构调整」可恢复原顺序和被移除的测试点，不影响其他题目设置；点击「保存草稿」才会提交重排。文件内容统一在「评测配置与子任务」中编辑。
  - **客观单题原生工作台（`builtin.objective`）**：隐藏无关的 `Dataset Workspace`，采用左编右览双屏（窄屏自动切 Tab），支持 4 种题型胶囊无损切换、题干缺省标题自动推导、点击勾选标答、拖拽排序与回车增项、多空填空标签芯片录入、三档多选部分分、折叠解析区以及「作答态 / 批改态」实时学生预览；提交后以可视化逐题批改卡片呈现作答、得分、按策略高亮的标准答案与渲染后的 Markdown/LaTeX 解析。
  - **题组工作台**：在主区编辑公共材料、调整顺序和分值，在右侧查看大纲、分值分布和快速预览。完整流程见[试做和发布题组](#试做和发布题组)。
  - **主观题双栏工作台**：切换「题目内容」「作答设置」「答案与评分」编辑题目，在旁边查看考生预览；
  - **第三方题型等高三栏工作台**：并行展示只读数据包清单摘要、题目编辑界面与发布诊断，以及剥离敏感字段后的实时考生预览；
  - **人工评阅工作台**：按活动筛选 `AwaitingReview` 与全部提交（支持跨题型 `Problem Group` 按成员标签页逐项评阅），由宿主 SPA 原生独占掌控 `Review Record` Rubric 表单（实时校验分项之和与归一化总分一致、禁止自评、仅 `Assessment Manager`/`Admin` 可见迟交豁免、`internal_note` 永不下发考生）。
- **Plugin Package 上传与沙箱 `Plugin UI Slot`**：管理员可在插件管理页上传 `.tar.gz`/`.zip` `Plugin Package`（含 `manifest.json` 与 `web/` 静态资产，忽略 `runtime.json`），宿主通过 `/plugin-assets/{plugin_id}/{version}/...`（`connect-src 'none'` CSP + `Access-Control-Allow-Origin: *`）在禁用 `allow-same-origin` 的 `sandbox="allow-scripts"` `iframe` 中安全挂载自定义槽位（如 `plugin.oi_coding` 交互对局回放器），遇 `5s` 超时或异常自动确定性降级为宿主基础视图。
- **内置运维台与 `SystemError` 排障**：管理员运维页每 5 秒自动轮询 `/api/v1/admin/ops/status` 与 `/api/v1/admin/nodes`，醒目展示全部 5 类高危红灯、三类 `Execution Class` 队列深度/等待时长及节点 Credit 与熔断状态，并提供节点注册令牌/排空/吊销、用户批量导入、不可变审计日志导出，以及按 `Work Unit` 尝试时间线与 14 天 TTL 溢出诊断附件排查 `SystemError` 的在线排障工作台。
