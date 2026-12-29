# 从源码运行 Simulsys

本指南在本机启动面板和一个测评节点，用内置客观题插件发布一道单选题并取得评测结果。要运行 C、C++ 或 Python 编程题，请使用[包含沙箱的 Compose 部署](../README.md#使用-docker-compose-启动)。

## 1. 准备数据库和前端

准备 [Go](../go.mod)、Node.js 24 或更高版本、[pnpm](../package.json) 和 PostgreSQL 16 或更高版本。下面的命令都在仓库根目录执行。Windows PowerShell 下使用 `./simulsys-panel.exe` 和 `./simulsys-node.exe`。

如果没有现成的空数据库，可以启动一个只监听本机的 PostgreSQL 容器：

```sh
docker run -d --name simulsys-demo-db -e POSTGRES_USER=simulsys -e POSTGRES_PASSWORD=simulsys -e POSTGRES_DB=simulsys -p 127.0.0.1:5432:5432 postgres:16-alpine
docker exec simulsys-demo-db pg_isready -U simulsys -d simulsys
```

等数据库显示 `accepting connections`。如果使用已有数据库，请确认它是空库或已按[当前开发基线](deployment.md#开发数据库基线)初始化，再替换下文两处 `--database-url`。示例账号、密码和注册令牌只用于本机临时环境。

```sh
pnpm install --frozen-lockfile
pnpm -r build
go build ./cmd/simulsys-panel
go build ./cmd/simulsys-node
```

面板在编译时嵌入 Web 文件。若首页提示缺少静态资源，请先构建前端，再重新编译并重启面板。

## 2. 创建管理员并启动面板

在第一个终端执行：

```sh
mkdir storage
mkdir storage/bootstrap
./simulsys-panel bootstrap-admin --database-url 'postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable' --username admin --email admin@example.com --display-name Admin --password 'DemoOnly-8492'
./simulsys-panel --database-url 'postgres://simulsys:simulsys@127.0.0.1:5432/simulsys?sslmode=disable' --http-addr 127.0.0.1:2077 --control-addr 127.0.0.1:2078 --local-insecure-transport --bootstrap-plugins-dir ./storage/bootstrap --bootstrap-enrollment-token sim_enroll_local_demo_6c6a918fe2aa4729
```

`--bootstrap-plugins-dir` 指向一个已有的空目录时，面板会注册内置客观题和主观题清单，不会导入外置插件。保持面板运行。明文连接仅用于本机调试，跨主机请[配置 TLS](deployment.md#3-传输安全与-tls-配置)。

## 3. 接入测评节点

在第二个终端执行：

```sh
./simulsys-node --panel-addr 127.0.0.1:2078 --work-dir ./node-work --data-dir ./storage/datasets --staging-dir ./storage/staging --node-name local-node --enrollment-token sim_enroll_local_demo_6c6a918fe2aa4729 --enabled-plugins builtin.objective,builtin.subjective --local-insecure-transport
```

首次启动请在 15 分钟内接入节点。注册成功后，节点凭证保存在 `node-work/node_credential.json`，重启时可省略 `--enrollment-token`。如令牌失效，请[签发新令牌](deployment.md#42-后续扩容新节点)。

打开 [面板](http://127.0.0.1:2077)，使用 `admin` 和 `DemoOnly-8492` 登录。面板和节点的就绪检查分别位于 [2079/readyz](http://127.0.0.1:2079/readyz) 和 [2080/readyz](http://127.0.0.1:2080/readyz)。

## 4. 发布并提交一道单选题

可以在浏览器的出题工作台新建客观单题，也可以通过 HTTP API 完成下面的示例。将代码保存到任意临时目录的 `demo.py`，在第三个终端用 `python demo.py` 运行。它只使用 Python 3 标准库，登录 Cookie 保存在内存中。

```python
import json
import time
from http.cookiejar import CookieJar
from urllib.request import HTTPCookieProcessor, Request, build_opener

cookies = CookieJar()
client = build_opener(HTTPCookieProcessor(cookies))


def api(path, body=None):
    headers = {"Content-Type": "application/json"}
    for cookie in cookies:
        if cookie.name == "simulsys_csrf":
            headers["X-CSRF-Token"] = cookie.value
    data = None if body is None else json.dumps(body).encode()
    request = Request("http://127.0.0.1:2077/api/v1" + path, data, headers)
    with client.open(request, timeout=30) as response:
        return json.loads(response.read() or b"null")


api("/auth/login", {"username": "admin", "password": "DemoOnly-8492"})
problem = api("/problems", {
    "title": "Addition",
    "statement_md": "2 + 2 = ?",
    "visibility": "public",
    "plugin_id": "builtin.objective",
    "plugin_version": "1.0.0",
    "draft_config": {
        "kind": "single_choice",
        "points": 10,
        "options": [
            {"option_id": "a", "content_md": "3"},
            {"option_id": "b", "content_md": "4"},
        ],
        "answer_key": "b",
    },
})["problem"]
path = "/problems/" + problem["id"]
api(path + "/publish", {})
result = api(path + "/submissions", {
    "answer_payload": {
        "schema_version": "v1",
        "content": {"selected_option_id": "b"},
        "attachments": [],
    },
})
for _ in range(60):
    evaluation = api("/evaluations/" + result["evaluation"]["id"])["evaluation"]
    if evaluation["status"] in ("Completed", "Failed", "Canceled"):
        print(evaluation["status"], evaluation.get("verdict"))
        break
    time.sleep(1)
else:
    raise TimeoutError("Check the Judge Node connection and enabled plugins")
```

正常输出为 `Completed Accepted`。选项显示的是 `4`，提交时使用它的稳定标识 `b`。要组合多道题，请创建[题组](user-guide.md)，不要把多个题干放入一个客观题配置。

还可以用同一个节点试用主观题。在浏览器中新建「实验报告题」，填写题干，修改作答模板并试答。点击「模拟评阅」核对分项给分；要让学生正式作答，请发布版本并加入测评活动。参见[同一份实验报告用于练习和测评](user-guide.md#示例同一份实验报告用于练习和测评)。

## 5. 停止服务

先在节点终端按 Ctrl+C，再停止面板。如果使用示例数据库，运行 `docker stop simulsys-demo-db`。下次用 `docker start simulsys-demo-db` 启动数据库，保留 `storage/` 和 `node-work/`，无需重新创建管理员。
