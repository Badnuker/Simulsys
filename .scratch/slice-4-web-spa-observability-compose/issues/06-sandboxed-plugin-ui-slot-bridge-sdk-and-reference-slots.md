# 06: 零外联 MessageChannel Bridge SDK、沙箱 Plugin UI Slot 容器与双验证载体落地

**What to build:** 交付零框架依赖 TypeScript Bridge SDK 与宿主受限沙箱 `Plugin UI Slot` 容器，将自定义前端扩展安全挂载至 `problem_editor`、`answer_input` 与 `report_viewer` 全部三类真实宿主界面（强制无 `allow-same-origin`、`connect-src 'none'` 宿主代理通道、`5s` 超时确定性降级与双端 Schema 强校验），并同步构建交付 `plugin.oi_coding@1.0.0` 真实交互回放 `report_viewer` 槽位与覆盖全槽位及 `needs_wasm: true` 的参考测试 `Plugin Package`。

**Blocked by:** 05: 题库三栏编排、Assessment 全生命周期与宿主独占 Review Record 评阅工作台

**Status:** resolved

- [ ] **零框架依赖 TypeScript Bridge SDK**：在 workspace 内交付独立无框架依赖的 Bridge SDK，完整实现 `bridge_protocol_version = "1"` 点对点 `MessageChannel` 握手与双向消息契约（支持 `READY`、`CHANGE` 防抖回传、`RESIZE`、`ERROR`、`INIT`、`UPDATE_CONTEXT`、`readArtifact`、`pickAndUploadFile` 与 `uploadBlob`），确保同页多个插件槽位实例之间绝不广播串音。以下源自交互原型沉淀的核心消息契约作为协议基准：

```ts
// 源自交互原型沉淀的 MessageChannel Bridge 协议核心消息类型（bridge_protocol_version = "1"）
type HandshakeMessage = {
  type: 'BRIDGE_HANDSHAKE';
  bridge_protocol_version: '1';
  instance_id: string;
}; // 伴随 Transferable [MessagePort]

type HostToPluginMessage =
  | {
      type: 'INIT';
      slot: 'problem_editor' | 'answer_input' | 'report_viewer';
      mode: 'edit' | 'readonly' | 'review';
      report_mode?: 'augment' | 'replace';
      theme: 'light' | 'dark';
      tokens: Record<string, string>;
      locale: 'zh-CN' | 'en-US';
      payload: unknown;
    }
  | {
      type: 'UPDATE_CONTEXT';
      theme?: 'light' | 'dark';
      tokens?: Record<string, string>;
      locale?: 'zh-CN' | 'en-US';
      mode?: 'edit' | 'readonly' | 'review';
      payload?: unknown;
    }
  | { type: 'READ_ARTIFACT_RESULT'; request_id: string; ok: true; total_bytes: number; offset: number; buffer: ArrayBuffer }
  | { type: 'READ_ARTIFACT_RESULT'; request_id: string; ok: false; code: string; message: string }
  | { type: 'UPLOAD_RESULT'; request_id: string; ok: true; attachment: { name: string; sha256: string; size_bytes: number; kind: 'blob'; media_type: string } }
  | { type: 'UPLOAD_RESULT'; request_id: string; ok: false; code: string; message: string };

type PluginToHostMessage =
  | { type: 'READY'; bridge_protocol_version: '1'; instance_id: string }
  | { type: 'CHANGE'; value: unknown; client_errors?: Array<{ path: string; message: string }> }
  | { type: 'RESIZE'; height: number }
  | { type: 'ERROR'; code: string; message: string }
  | { type: 'READ_ARTIFACT'; request_id: string; artifact_id: string; offset?: number; length?: number }
  | { type: 'PICK_AND_UPLOAD_FILE'; request_id: string; accept?: string; max_bytes?: number }
  | { type: 'UPLOAD_BLOB'; request_id: string; name: string; media_type?: string; buffer: ArrayBuffer };
```

- [ ] **宿主 `sandbox="allow-scripts"` 槽位封装与零重载上下文同步**：所有自定义 `Plugin UI Slot` 一律渲染在禁用 `allow-same-origin` 的 `iframe`（`sandbox="allow-scripts"`，Opaque Origin）中，通过 `/plugin-assets/{plugin_id}/{resolved_version}/{entry}` 加载；宿主在主题（Light/Dark + Design Tokens）、语言（`zh-CN`/`en-US`）、考试截止 `readonly` 或 `Grade Report` 刷新时通过 `UPDATE_CONTEXT` 实时推送而不重载 `iframe`；`RESIZE` 高度严格钳制于 `[80px, 4000px]`。
- [ ] **宿主代理三类零外联数据通道与配额护栏**：
  - `readArtifact(artifactId, { offset?, length? })`：宿主仅从当前已裁剪的 `GradeReport.artifacts[]` 按 `artifact_id`/`name`/`sha256` 映射目标 `sha256`，凭当前会话经 `/data/v1/submissions/{submission_id}/artifacts/{sha256}` 发 HTTP `Range` 请求，并以 `Transferable ArrayBuffer` 零拷贝转移回 `iframe`；强制实施**单块上限 `4 MiB`**（超过 `4 MiB` 的产物若省略 `length` 直接拒绝并返回明确错误码）、**每槽位实例并发上限 `4`** 与**每槽位会话累计配额 `64 MiB`**；
  - `pickAndUploadFile` / `uploadBlob`：宿主校验文件后缀与大小（不超过平台 `50 MiB` 上限），自由练习路由至 `/data/v1/uploads/attachments`，活动内作答路由至 `/data/v1/assessments/{assessment_id}/items/{item_id}/uploads/attachments`，成功后回传规范化 `AttachmentRef`；
  - `problem_editor`：宿主注入来自 `dataset/summary` 的只读 `dataset_files_summary`，同时所有 `CHANGE` 值在保存或提交前均经宿主独立 JSON Schema 二次校验。
- [ ] **`5s` 超时熔断与按槽位确定性降级**：静态资源加载失败、超过 `5s` 未收到 `READY`、插件上报不可恢复 `ERROR` 或用户点击槽位右上角“切换基础视图”时，宿主立即卸载故障 `iframe`、展示清晰错误与“重试加载”入口，并确定性降级（`problem_editor` 回退通用 Schema 表单/JSON 源码编辑器，`answer_input` 回退通用 `answer_payload_schema` 渲染器，`report_viewer` 折叠扩展区并完整保留宿主标准报告与原始 `ArtifactRef` 下载列表）；支持 `report_viewer` 的 `mode: "augment"`（默认，保留宿主标准报告与 `Review Record` 区域）与 `mode: "replace"`（替换报告主体但保留宿主外框与 `Review Record` 区域）。
- [ ] **双验证载体离线构建交付**：
  - **`plugin.oi_coding@1.0.0` 真实 `report_viewer` 槽位（`mode: "augment"`）**：随 `plugin.oi_coding` `Plugin Package` 预构建离线前端静态文件，基于 Bridge SDK 展示交互题各 `Case Run` 的 `exit_order`/信号/耗时，并经 `readArtifact` Range 分块读取 `interactive-*.log` 呈现交互对局时间线（标准编程题无交互日志时保持紧凑折叠）；
  - **全槽位参考测试 `Plugin Package`**：离线构建覆盖 `problem_editor`（展示 `dataset_files_summary` + 回传 `CHANGE`）、`answer_input`（调用 `uploadBlob` 回传 `AttachmentRef`）与 `report_viewer`（`needs_wasm: true` 执行离线最小 WASM 模块、触发 `readArtifact` 分块、以及可控开关触发 `5s` 超时与 `ERROR` 降级）的测试夹具包。
- [ ] **Vitest 协议与护栏验收**：编写完整 Vitest 单元测试覆盖 Bridge SDK 握手/多实例隔离/消息编解码、`readArtifact` 三重配额拦截与越权 `artifact_id` 拒收、`RESIZE` 钳制、`5s` 假定时器超时降级与双端 Schema 二次校验。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `489ce91`, review polish `c97f8e5`). Verified with `pnpm -r build`/`typecheck`/`test` (64/64 Vitest) and Playwright real Chromium sandbox/bridge E2E.
