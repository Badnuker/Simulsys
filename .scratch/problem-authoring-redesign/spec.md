# Spec: 题目编排工作台与 OI 编程题交互体验重构

Status: ready-for-agent

## Problem Statement

出题人与教师在平台编排题目（尤其是 OI / 交互编程题）时，面临严重的交互层级不合理与易用性障碍：
1. 编排工作台入口局促，在顶栏使用窄小的下拉框选择题目，题目较多时难以检索、缺乏整体概览；
2. 新建题目流程臃肿，强制出题人填写标题、手动构思短标识（Slug）及初始配置抽屉表单，且容易发生 Slug 重名冲突；
3. 草稿生命周期缺少物理删除能力，出题人无法丢弃废弃草稿，而系统此前预留的中途切换题型逻辑容易造成配置与用例结构脏污染；
4. 编程题语言选择存在易用性缺陷，取消勾选内置模板中的 Python 后标签会直接蒸发，且底层环境规范与插件声明存在命名歧义；
5. 测试数据与用例编排割裂严重：出题人添加单个文件会覆写整个数据集，无法进行基础的文件管理（新建、重命名、删除、文件夹层级），且在编排测试点时被迫手工输入文件相对路径，无法直接粘贴用例输入输出，亦缺乏规范测试数据包的自动识别机制。

## Solution

重构题目编排工作台的架构与交互流：
1. **分层式题库编排工作台**：默认展示结构化的题目列表总览，支持检索、状态过滤与快速操作；点击后进入专属的编排工作台，并提供清晰的面包屑/返回导航。
2. **极简题型起步**：新建题目改为极简三题型（OI 编程、客观题、简答题）快速单选，系统自动分配自增题号短标识（如 `P1000`）并加载官方模板，瞬时进入工作台。
3. **固化题型生命周期与安全删除**：题目创建后题型全局只读、禁止中途变更；“删除草稿”在未发布时物理销毁题目，在已发布时提供安全的草稿变更回滚。
4. **统一语言标识与常驻标签池**：全栈统一采用规范的 `python3` 标识，前端预设常用语言标签池，取消勾选不消失。
5. **MCSM 风格轻量测试数据文件管理器**：在工作台内提供轻量级文件工作区，支持文件的增删改查、重命名与文件夹树；提供规范数据包（如 `case/01/01.in` + `.out`）一键自动解析生成测试点；并在测试点编排中支持“直接填数据”的可视化编辑模式，系统自动将其落盘为数据包虚拟文件。

## User Stories

1. As a problem maintainer, I want to see a comprehensive list of all problems I have authoring access to upon opening the authoring area, so that I can quickly browse, filter, search, and manage problems without being constrained by a dropdown selector.
2. As a problem maintainer, I want the problem list to clearly display the auto-assigned problem code, title, question type badge, draft/published status, and last modified date, so that I can understand the state of each problem at a glance.
3. As a problem maintainer, I want to create a new problem draft by simply clicking "New Problem" and selecting its question type (OI Coding, Objective, or Short Answer), so that I can immediately start authoring without filling out redundant initial forms.
4. As a problem maintainer, I want new problems to be automatically assigned a unique sequential problem code starting from 1000 (such as `P1000`, `P1001`), so that I don't have to spend cognitive effort inventing unique slugs.
5. As a problem maintainer, I want the ability to optionally customize the problem code/slug in the workbench metadata header, so that I can provide an intuitive alias like `two-sum` if desired.
6. As a problem maintainer, I want the question type to be fixed once the problem draft is created, so that I am protected from configuration corruption and incompatible payload migrations caused by mid-draft plugin switching.
7. As a problem maintainer, I want to delete an unreleased problem draft completely from the system, so that abandoned experiments do not clutter my problem library.
8. As a problem maintainer, I want to discard uncommitted draft modifications on an already-published problem and revert its draft state back to the latest published revision, so that I can safely undo experimental edits without affecting published versions or student submissions.
9. As a problem maintainer, I want the first-publish checklist component to be removed from the authoring workbench, so that the editing workspace is clean and uncluttered.
10. As a problem maintainer, I want problem validation diagnostics and readiness indicators to be unobtrusively presented in the workbench header and directly within the relevant input fields, so that I receive immediate, in-context feedback.
11. As a problem maintainer, I want Python 3 to be consistently supported in the coding problem template without disappearing when deselected, so that I can flexibly toggle allowed submission languages.
12. As a problem maintainer, I want a permanent pool of common programming languages (C++, C, Python 3, Java, etc.) visible in the judge configuration tab, so that unchecking a language does not cause its selection tag to vanish.
13. As a problem maintainer, I want a lightweight file manager panel within the test data tab supporting file creation, renaming, deletion, directory creation, and multi-file uploading, so that managing dataset files feels as natural as an instance file explorer.
14. As a problem maintainer, I want uploading or editing individual dataset files to incrementally update the draft dataset rather than wiping out previously uploaded files, so that I don't lose data when making quick adjustments.
15. As a problem maintainer, I want to organize test data following standard package conventions (such as `case/01/01.in` and `case/01/01.out`), so that test points and subtasks can be automatically detected and mapped.
16. As a problem maintainer, I want a one-click "Auto-Detect Test Points from Dataset" action, so that I don't have to manually create test cases or bind input/output paths when a standardized archive is uploaded.
17. As a problem maintainer, I want to directly paste or type input and output test data inside the test case editor table, so that I can quickly author small test cases without having to manually create files and remember their filesystem paths.
18. As a system consumer, I want directly inputted test case contents to be automatically compiled into standard dataset files on save, so that judge nodes and sandboxes continue to execute evaluation jobs through a uniform, immutable dataset file contract.

## Implementation Decisions

- **Authoring Navigation Split**: The authoring root route (`/authoring/problems`) transitions into a master list view component displaying all maintainable problems in a responsive data table with search and filtering. Clicking an item navigates to `/authoring/problems/:problemId`, which renders the full-featured multi-tab authoring workbench with a header navigation bar to return to the list.
- **Problem Code Sequence**: The database introduces a dedicated sequence starting at 1000 for problem codes. When a draft is created without a slug, the system automatically assigns `P` followed by the next sequence value (e.g., `P1000`). Authors can edit this slug in the workbench metadata header subject to uniqueness validation.
- **Immutable Plugin Contract**: Problem plugins are bound at draft creation. The update draft API rejects any mutation of the problem plugin identifier or version with a client validation error. The workbench header renders the plugin name as a static read-only badge.
- **Two-Tier Draft Deletion Semantics**: The draft deletion endpoint inspects the problem's publication state. If the problem has never been published (`latest_revision_id` is null), the problem record and its orphaned draft datasets are purged from the system. If the problem has published revisions, the operation resets the mutable draft fields (title, statement markdown, draft configuration, dataset digest, visibility) back to the snapshot stored in the latest revision and increments `draft_version`.
- **Persistent Language Selection Pool**: The coding judge tab defines a fixed catalog of standard language chips. Toggling a chip modifies the `allowed_languages` array within the problem configuration without altering the visible catalog of options. Adding custom language tags appends to this catalog.
- **Incremental Dataset Workspace**: The panel service provides incremental mutations for draft datasets (add/update files, delete file paths, rename file paths) by fetching existing content blobs from content-addressable storage and composing an updated dataset manifest, eliminating destructive single-file overwrites.
- **Direct Input Test Case Virtualization**: The test case authoring component provides a visual toggle between "Dataset File Path" and "Direct Data Text". When text is directly provided in the UI, the system synthesizes virtual dataset file entries (e.g. `case/<id>.in` and `case/<id>.out`) into the draft dataset workspace and binds the test case paths to them upon saving.
- **Standardized Test Package Layout Detection**: The automatic test case generator recognizes both flat layout (`<name>.in` / `<name>.out`) and hierarchical subtask layout (`case/<subtask>/<case_id>.in` / `.out` or `<subtask>/<case_id>.in`). It infers subtask groupings, point allocations, and dependencies automatically.

## Testing Decisions

- **Testing Principles**: Tests must exercise user-observable behavior and external API contracts rather than implementation details. Form interactions, routing transitions, file management actions, and draft lifecycle outcomes should be verified end-to-end.
- **High-Level UI Component & Page Tests**:
  - Problem list rendering, filtering, search, and navigation to workbench.
  - 3-type quick draft creation popup verifying immediate transition and default configuration initialization.
  - Draft deletion for unpublished problems (redirecting to list) vs discard changes for published problems (reverting form state).
  - Language selection pool persistence when toggling checkboxes.
  - Lightweight file manager actions (add file, rename file, delete file, folder tree rendering).
  - Direct input test case editing and automatic synchronization with dataset file paths.
- **Backend Service & API Tests**:
  - Auto-generated sequence slugs starting at `P1000` on problem creation.
  - Rejection of plugin modifications on draft updates.
  - Hard deletion of unreleased problems vs rollback of published problem drafts.
  - Incremental draft dataset mutations preserving unedited files in the manifest.
- **Prior Art**:
  - `web/spa/src/components/authoring/CodingProblemWorkbench.test.tsx`
  - `web/spa/src/pages/AuthoringAssessmentReview.test.tsx`
  - `internal/panel/app/panel_problems_test.go`
  - `internal/panel/app/panel_oi_coding_test.go`

## Out of Scope

- Bulk batch import of problems from legacy external OJ formats (e.g. HUSTOJ XML, QDUOJ).
- Direct in-browser compilation or live sample test runner inside the authoring tab (evaluation remains on Judge Nodes).
- Multi-user real-time collaborative concurrent draft editing (optimistic concurrency with `draft_version` remains the guard).

## Further Notes

All UI strings and labels added for the problem list view, file manager, and direct input editor must maintain 100% key parity between `zh-CN.ts` and `en-US.ts`.
