# 快速上手指南

本指南带你从零在本机跑起 Simulsys，并亲手完成一次完整的评测闭环：**启动服务 → 登录 → 注册题型插件 → 创建并发布题目 → 提交作答 → 查看成绩报告**。

> 如需用于生产环境或跨主机多节点部署，请在完成本指南后查阅[部署与运维指南](deployment.md)。

---

## 1. 准备环境

在开始之前，请确认本机已安装：

- **Go**（版本要求见根目录 [`go.mod`](../go.mod)，当前为 `go 1.27.3`）
- **PostgreSQL 16+**（本地安装或使用 Docker 启动均可）

如果没有现成的 PostgreSQL，可以用 Docker 快速拉起一个：

```bash
docker run -d \
  --name simulsys-pg16 \
  -e POSTGRES_USER=simulsys \
  -e POSTGRES_PASSWORD=simulsys \
  -e POSTGRES_DB=simulsys \
  -p 127.0.0.1:5432:5432 \
  postgres:16-alpine
```

---

## 2. 编译程序

在仓库根目录编译控制面面板（`simulsys-panel`）与测评节点（`simulsys-node`）：

```bash
go build ./cmd/simulsys-panel
go build ./cmd/simulsys-node
```

编译完成后，当前目录会生成 `simulsys-panel` 与 `simulsys-node`（Windows 下为 `.exe`）。

---

## 3. 初始化管理员并启动服务

### 3.1 创建首个管理员账号

首次启动前，运行 `bootstrap-admin` 子命令创建管理员（密码至少 8 位；该命令会自动初始化数据库表结构，重复执行是幂等的）：

**Linux / macOS（bash）：**

```bash
export DATABASE_URL="postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable"

./simulsys-panel bootstrap-admin \
  --username "admin" \
  --email "admin@example.com" \
  --display-name "Admin" \
  --password "ChangeMe123!"
```

**Windows（PowerShell）：**

```powershell
$env:DATABASE_URL = "postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable"

.\simulsys-panel.exe bootstrap-admin `
  --username "admin" `
  --email "admin@example.com" `
  --display-name "Admin" `
  --password "ChangeMe123!"
```

### 3.2 启动管理面板（`Panel`）

首次启动时可以通过 `--bootstrap-enrollment-token` 写入一条由你指定的一次性节点引导令牌（必须以 `sim_enroll_` 开头，有效期 15 分钟，且仅在数据库尚无引导令牌记录与测评节点时生效；过期后请改用管理员接口签发新令牌，见[部署与运维指南](deployment.md#42-后续扩容新节点)）：

**Linux / macOS（bash）：**

```bash
./simulsys-panel \
  --http-addr "127.0.0.1:2077" \
  --control-addr "127.0.0.1:2078" \
  --ops-addr "127.0.0.1:2079" \
  --storage-dir "./storage" \
  --local-insecure-transport \
  --bootstrap-enrollment-token "sim_enroll_replace_with_random_secret"
```

**Windows（PowerShell）：**

```powershell
.\simulsys-panel.exe `
  --http-addr "127.0.0.1:2077" `
  --control-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2079" `
  --storage-dir ".\storage" `
  --local-insecure-transport `
  --bootstrap-enrollment-token "sim_enroll_replace_with_random_secret"
```

> **提示**：`--local-insecure-transport` 仅允许用于本机回环地址（`127.0.0.1` / `localhost`）或 Unix 域套接字（`unix://`）下的本地部署；跨主机部署必须启用 TLS（见[部署与运维指南](deployment.md#3-传输安全与-tls-配置)）。

### 3.3 启动本地测评节点（`Judge Node`）

另开一个终端，启动测评节点并显式启用内置的客观题（`builtin.objective`）和主观简答题（`builtin.short_answer`）插件：

**Linux / macOS（bash）：**

```bash
./simulsys-node \
  --panel-addr "127.0.0.1:2078" \
  --ops-addr "127.0.0.1:2080" \
  --work-dir "./node-work" \
  --data-dir "./storage/datasets" \
  --staging-dir "./storage/staging" \
  --node-name "local-node-1" \
  --enrollment-token "sim_enroll_replace_with_random_secret" \
  --enabled-plugins "builtin.objective,builtin.short_answer" \
  --local-insecure-transport
```

**Windows（PowerShell）：**

```powershell
.\simulsys-node.exe `
  --panel-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2080" `
  --work-dir ".\node-work" `
  --data-dir ".\storage\datasets" `
  --staging-dir ".\storage\staging" `
  --node-name "local-node-1" `
  --enrollment-token "sim_enroll_replace_with_random_secret" `
  --enabled-plugins "builtin.objective,builtin.short_answer" `
  --local-insecure-transport
```

节点注册成功后，会在 `--work-dir` 下自动保存凭证文件 `node_credential.json`，后续重启节点无需再次提供 `--enrollment-token`。

### 3.4 验证服务就绪

```bash
curl http://127.0.0.1:2079/readyz
curl http://127.0.0.1:2080/readyz
```

当两个探针均返回 `HTTP 200` 且内容为 `"status":"ok"` 时，说明面板与测评节点已成功连通。

---

## 4. 跑通第一道客观题

Simulsys 当前通过 HTTP REST API 提供全部功能（监听在 `http://127.0.0.1:2077`）。下面演示如何登录、注册插件、出题、发布并提交作答。

> 下方示例使用 `curl`（bash 语法）。Windows 用户可直接使用 Git Bash、WSL，或通过 `curl.exe` / `Invoke-RestMethod` 执行对应请求。

### 4.1 登录并创建个人 API Token（方便命令行调用）

先使用管理员账号登录，保存 Cookie 并取出响应中的 `csrf_token`：

```bash
curl -s -c cookies.txt -X POST http://127.0.0.1:2077/api/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"ChangeMe123!"}'
```

为了后续请求更简洁（不必每次带 Cookie 和 CSRF 头），建议用该会话创建一个个人 API Token（PAT），将 `<CSRF_TOKEN>` 替换为上一步返回的 `csrf_token`：

```bash
curl -s -b cookies.txt -X POST http://127.0.0.1:2077/api/v1/tokens \
  -H "Content-Type: application/json" \
  -H "X-CSRF-Token: <CSRF_TOKEN>" \
  -d '{
    "name": "quickstart-cli",
    "scopes": ["admin", "problems:read", "problems:write", "submissions:read", "submissions:write"],
    "expires_in_seconds": 86400
  }'
```

记下返回的 `token`（以 `sim_pat_` 开头），并设为环境变量：

```bash
export TOKEN="sim_pat_替换为你拿到的令牌"
```

### 4.2 在面板注册内置客观题插件清单

出于安全边界设计，面板（`Panel`）与测评节点（`Judge Node`）采用**双端显式确认**：节点侧已通过 `--enabled-plugins` 启用了 `builtin.objective`，管理员还需在面板侧注册该插件的声明式清单（`Plugin Manifest`）：

```bash
curl -s -X POST http://127.0.0.1:2077/api/v1/admin/plugins \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "manifest": {
      "plugin_id": "builtin.objective",
      "version": "1.0.0",
      "plugin_api_version": "v1",
      "execution_mode": "single_shot",
      "display_name": "Objective Questions",
      "description": "Built-in single-choice, multi-choice, and fill-in-the-blank objective question plugin",
      "base_capabilities": ["plugin:builtin.objective@^1.0"],
      "problem_config_schema": {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "type": "object",
        "required": ["items"],
        "additionalProperties": false,
        "properties": {
          "items": {
            "type": "array",
            "minItems": 1,
            "x-student-visible": true,
            "items": {
              "type": "object",
              "required": ["item_id", "kind", "prompt", "points", "answer_key"],
              "additionalProperties": false,
              "properties": {
                "item_id": { "type": "string", "minLength": 1, "x-student-visible": true },
                "kind": { "type": "string", "enum": ["single_choice", "multi_choice", "fill_blank"], "x-student-visible": true },
                "prompt": { "type": "string", "x-student-visible": true },
                "options": { "type": "array", "x-student-visible": true, "items": { "type": "string" } },
                "points": { "type": "number", "exclusiveMinimum": 0, "x-student-visible": true },
                "partial_credit": { "type": "boolean", "x-student-visible": true },
                "case_insensitive": { "type": "boolean", "x-student-visible": true },
                "visibility": { "type": "string", "enum": ["public", "hidden", "after_close"] },
                "answer_key": { "oneOf": [{ "type": "string" }, { "type": "array", "items": { "type": "string" } }] }
              }
            }
          }
        }
      },
      "answer_payload_schema": {
        "$schema": "https://json-schema.org/draft/2020-12/schema",
        "type": "object",
        "additionalProperties": { "oneOf": [{ "type": "string" }, { "type": "array", "items": { "type": "string" } }] }
      }
    }
  }'
```

### 4.3 创建并发布一道客观题

创建一道包含单选、多选和填空的公开练习题：

```bash
curl -s -X POST http://127.0.0.1:2077/api/v1/problems \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "计算机基础小测",
    "statement_md": "# 计算机基础小测\n\n请完成以下三道小题。",
    "visibility": "public",
    "plugin_id": "builtin.objective",
    "plugin_version": "1.0.0",
    "draft_config": {
      "items": [
        {
          "item_id": "q1",
          "kind": "single_choice",
          "prompt": "HTTP 状态码 404 表示？",
          "options": ["请求成功", "未找到资源", "服务器内部错误"],
          "points": 10,
          "visibility": "public",
          "answer_key": "未找到资源"
        },
        {
          "item_id": "q2",
          "kind": "multi_choice",
          "prompt": "以下哪些属于素数？",
          "options": ["2", "3", "4", "5"],
          "points": 15,
          "partial_credit": true,
          "visibility": "public",
          "answer_key": ["2", "3", "5"]
        },
        {
          "item_id": "q3",
          "kind": "fill_blank",
          "prompt": "PostgreSQL 的默认端口号是？",
          "points": 5,
          "visibility": "public",
          "answer_key": "5432"
        }
      ]
    }
  }'
```

记下返回 JSON 中的 `problem.id`，然后发布第一个不可变题目版本（`Problem Revision`）。发布时面板会自动将草稿路由到测评节点做语义校验：

```bash
export PROBLEM_ID="替换为上一步返回的 problem.id"

curl -s -X POST "http://127.0.0.1:2077/api/v1/problems/$PROBLEM_ID/publish" \
  -H "Authorization: Bearer $TOKEN"
```

### 4.4 提交作答并查看评测报告

向这道题目发起一次自由练习提交（`q1` 全对、`q2` 选对 2/3 拿部分分、`q3` 全对）：

```bash
curl -s -X POST "http://127.0.0.1:2077/api/v1/problems/$PROBLEM_ID/submissions" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{
    "answer_payload": {
      "schema_version": "v1",
      "content": {
        "q1": "未找到资源",
        "q2": ["2", "3"],
        "q3": "5432"
      },
      "attachments": []
    }
  }'
```

接口会立即返回 `submission.id` 与 `evaluation.id`。稍等片刻查询评测结果：

```bash
export EVALUATION_ID="替换为上一步返回的 evaluation.id"

curl -s "http://127.0.0.1:2077/api/v1/evaluations/$EVALUATION_ID" \
  -H "Authorization: Bearer $TOKEN"
```

你会看到状态变为 `Completed`、判定结论为 `Partial`、总得分 `25 / 30`（归一化得分 `0.8333...`），并附带每一道小题的得分明细。

---

## 下一步

- 想了解如何组织课程作业/考试、配置主观简答题人工评阅、启用编程/交互题插件（`plugin.oi_coding`）或管理助教权限？请继续阅读**[功能与使用指南](user-guide.md)**。
- 准备部署到课程服务器、接入 Tier 1 `go-judge` 沙箱边车或挂载多台测评节点？请查阅**[部署与运维指南](deployment.md)**。
