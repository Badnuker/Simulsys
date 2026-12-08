# 03: Plugin Package 前端资产托管、/plugin-assets/ 零外联 CSP/CORS、ui_schema 与 UI 描述符解析

**What to build:** 打通 `Plugin Package` 前端静态资产从管理员上传或首启目录幂等导入、经 `BlobStore` 持久化与引用登记、到 `/plugin-assets/{plugin_id}/{version}/{path...}` 严格 Opaque Origin CORS 与 `connect-src 'none'` CSP 托管的完整后端链路；同步扩展 `Plugin Manifest` 支持声明式 `ui_schema`、就地补齐 3 个现役题型 `1.0.0` 清单，并开放面向全认证用户的版本解析 UI 描述符端点，为宿主 6 类内置 Widget 与沙箱 `Plugin UI Slot` 提供权威元数据真源。

**Blocked by:** None (can start immediately)

**Status:** resolved

- [ ] **`plugin_assets` 前向迁移与 `BlobStore` 托管**：新增前向 SQL 迁移建立 `plugin_assets` 表，以 `(plugin_id, version, asset_path)` 映射至 `(blob_sha256, content_type, size_bytes)`；所有前端静态文件写入 `BlobStore` 并同事务登记 `blob_references(owner_type = 'plugin_asset', owner_id = '<plugin_id>@<version>')`；卸载未被引用插件版本时同事务清理 `plugin_assets` 与对应 `blob_references`，使其在宽限期后可被既有 Mark-and-Sweep GC 物理回收。
- [ ] **`Plugin Package` 上传接口与严格安全校验**：新增 `POST /api/v1/admin/plugins/packages`（仅 `Admin`，保留既有纯 JSON 注册接口兼容），支持 `multipart/form-data` 上传 `.tar.gz` 或 `.zip` 归档；严格拒绝路径穿越、绝对路径、符号链接与特殊文件，强制总解压体积 `≤ 32 MiB`、文件数 `≤ 500`；要求根目录存在合法 `manifest.json`，仅提取 `web/` 下静态文件并**硬性忽略 `runtime.json`**（严守 `ADR-0002`）；若 `manifest.json` 声明 `ui_slots`，必须校验各槽位 `entry` 为合法相对路径且在 `web/` 中真实存在，校验 `mode`（`augment` | `replace`）与 `needs_wasm` 字段合法性，导入写入 `Audit Log`。
- [ ] **首启目录幂等引导**：支持可选配置 `SIMULSYS_BOOTSTRAP_PLUGINS_DIR`；`Panel` 在独占获取单活锁并完成迁移后，幂等注册内置 `builtin.objective` 与 `builtin.short_answer` 清单，并扫描该目录下 `<plugin_id>/<version>/{manifest.json, web/}`（同样硬忽略 `runtime.json`）导入尚未注册的插件及前端静态资产；重复启动遇到已注册版本静默跳过零报错。
- [ ] **`Plugin Manifest` `ui_schema` 扩展与现役 3 题型清单补齐**：在 `Plugin Manifest` 结构与校验中新增可选 `ui_schema` 字段，并按交互原型确认的布局契约在 `1.0.0` 就地补齐 `builtin.objective`、`builtin.short_answer`、`plugin.oi_coding` 的 `ui_schema`（并在 `plugin.oi_coding` 声明 `ui_slots.report_viewer` 指向其交互回放槽位入口，保留非包导入场景对无资产旧注册的兼容策略或同步在引导流程携带资产）。以下原型裁切结构作为 `ui_schema` 契约参考：

```json
// 源自交互原型沉淀的 ui_schema 核心形态
{
  "plugin.oi_coding@1.0.0": {
    "answer_input": { "widget": "code_editor", "workspace_layout": "split", "language_field": "language", "code_field": "source_code", "allowed_languages_from": "public_problem_config.allowed_languages" },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  },
  "builtin.objective@1.0.0": {
    "answer_input": { "widget": "form", "workspace_layout": "inline_sheet", "layout": "item_cards" },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  },
  "builtin.short_answer@1.0.0": {
    "answer_input": { "widget": "markdown_editor", "workspace_layout": "split", "attachments_widget": "attachment_uploader" },
    "problem_editor": { "widget": "form" },
    "report_viewer": { "widget": "grade_report" }
  }
}
```

- [ ] **面向全认证用户的 UI 描述符版本解析端点**：新增 `GET /api/v1/plugins/{plugin_id}/ui-descriptor?version=<semver>`（任意已认证人类用户含 `Student` 均可读取），按 `^major.minor.0` 解析至当前已启用的最高同主版本，仅返回 `plugin_id`、`requested_version`、`resolved_version`、`display_name`、`execution_mode`、`answer_payload_schema`、`ui_schema`、`ui_slots` 与 `assets_base_url`，严禁泄露后台管理元信息；无匹配已启用版本返 `404`。
- [ ] **不可变 `/plugin-assets/{plugin_id}/{version}/{path...}` 托管与 CSP/CORS 契约**：严格防路径穿越并从 `BlobStore` 流式输出已登记资产，返回准确 `Content-Type`（含 `.js`/`.mjs` → `text/javascript; charset=utf-8`、`.wasm` → `application/wasm`）、`Cache-Control: public, max-age=31536000, immutable`、`X-Content-Type-Options: nosniff`、`Access-Control-Allow-Origin: *`（严禁返回 `Access-Control-Allow-Credentials`）；对 HTML 入口下发锁定至精确版本前缀的 CSP（`default-src 'none'`、`script-src <origin>/plugin-assets/<id>/<ver>/`、`style-src <origin>/plugin-assets/<id>/<ver>/ 'unsafe-inline'`、`img-src <origin>/plugin-assets/<id>/<ver>/ data: blob:`、`font-src <origin>/plugin-assets/<id>/<ver>/`、`connect-src 'none'`、`form-action 'none'`、`base-uri 'none'`、`frame-ancestors 'self'`；Origin 优先取 `PUBLIC_BASE_URL` 否则经受 `TRUSTED_PROXIES` 校验的请求推导；仅当声明 `needs_wasm: true` 时追加 `'wasm-unsafe-eval'`）。
- [ ] **Go 集成测试验收**：通过 `PanelHarness` 全量验证归档安全拦截（穿越/符号链接/超配额/缺入口/忽略 `runtime.json`）、首启目录重复幂等、`^1.0.0` → `1.2.0` 描述符解析与 `Student` 可读性、`/plugin-assets/` 响应头与 `needs_wasm` 差异化 CSP，以及卸载后 GC 物理清理。

## Comments

- **2026-12-08**: Resolved on `slice-4-web-spa-observability-compose` (merge `3811100`, review polish `c97f8e5`). Verified with `.\scripts\check.ps1 -ProtoCheck` and Playwright real Chromium CSP/CORS E2E.
