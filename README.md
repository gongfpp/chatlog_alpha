# chatlog_alpha

`chatlog_alpha` 是一个本地微信聊天数据查询、分析和自动化接口工具。它主要面向 Windows 本地使用：读取和解密微信 4.x 聊天数据，提供浏览器页面、HTTP API、MCP 接口、语义检索、摘要、时间知识图谱、缓存观测和任务中心。

> 只处理你有权处理的数据。不要把微信数据库、解密密钥、媒体文件、API Key、本地缓存或构建产物提交到公开仓库。

## 当前版本

- 对外版本：初始版本
- Release tag：`v0.1.0-alpha.1`
- 推荐下载：[`chatlog-alpha-initial-windows-amd64.exe`](https://github.com/waawei/chatlog_alpha/releases/download/v0.1.0-alpha.1/chatlog-alpha-initial-windows-amd64.exe)
- Release 页面：<https://github.com/waawei/chatlog_alpha/releases/tag/v0.1.0-alpha.1>
- 任务中心审计：[docs/task-center-final-audit.md](docs/task-center-final-audit.md)
- GitHub 发布检查：[docs/GITHUB_PUBLISHING.md](docs/GITHUB_PUBLISHING.md)

Release 中可能同时存在本地验收版和 CI 自动构建版：

| 文件 | 支持级别 | 说明 |
| --- | --- | --- |
| `chatlog-alpha-initial-windows-amd64.exe` | 本地实机验收 | 推荐给普通 Windows 64 位用户下载；这是本轮本地完整验收过的版本。 |
| `chatlog-windows-amd64.exe` | CI 构建 | GitHub Actions 自动构建产物，可用于对比验证。 |
| `chatlog-windows-arm64.exe` | CI 构建，未实机验收 | Windows ARM64 自动构建产物；部分依赖 CGO 的能力可能受限。 |
| `chatlog-darwin-amd64` | CI 构建，未实机验收 | macOS Intel 自动构建产物；未在真实 macOS 环境完成验收。 |
| `chatlog-darwin-arm64` | CI 构建，未实机验收 | macOS Apple Silicon 自动构建产物；未在真实 macOS 环境完成验收。 |
| `chatlog_*.zip` | CI 构建 | 对应平台的压缩包，通常包含二进制、`LICENSE` 和 `README.md`。 |

## 能做什么

- 读取本地微信聊天数据库，查看联系人、群聊、会话和历史消息。
- 在浏览器里使用仪表盘、全局搜索、数据库查看器、朋友圈媒体代理和任务中心。
- 解密图片、视频、文件、语音等媒体资源，并通过本地 HTTP 服务访问。
- 构建语义索引，做语义搜索、RAG 问答、主题摘要和联系人画像。
- 构建时间知识图谱，查看实体、关系、事件、事实、证据链和时间线。
- 统一查看后台任务状态、失败原因、刷新、重试、暂停、恢复和清理入口。
- 通过 HTTP API 或 MCP 给脚本、Agent、Hermes 等工具调用。

## 使用前提

普通用户下载 exe 后不需要安装 Go、Node 或 GCC，但它不是完全无配置的消费级软件。要读取真实数据，通常需要：

- 本机已经安装并登录微信。
- 能访问当前微信账号的数据目录。
- 能获取或配置数据库解密密钥 `data_key`。
- 如需图片/视频解密，还需要图片密钥 `img_key` 或可扫描得到图片 XOR/AES key。
- 如需语义索引、摘要、知识图谱和问答，需要 Ollama 本地模型，或 GLM/DeepSeek/自定义 Chat provider 的 API Key。

没有密钥或数据目录时，程序仍可启动，但数据库、搜索、媒体和 AI 功能不会完整可用。

## 第一次使用

### 1. 下载

从 Release 下载 Windows 本地验收版：

```text
chatlog-alpha-initial-windows-amd64.exe
```

建议放到一个固定目录，例如：

```text
D:\tools\chatlog\chatlog-alpha-initial-windows-amd64.exe
```

### 2. 启动 TUI

用 PowerShell 运行：

```powershell
cd D:\tools\chatlog
.\chatlog-alpha-initial-windows-amd64.exe
```

直接运行 exe 会进入终端 TUI 主界面。这个界面用于选择微信账号、获取密钥、解密数据、启动 HTTP 服务和修改配置。

常见流程：

1. 保持微信客户端已登录。
2. 启动 `chatlog-alpha-initial-windows-amd64.exe`。
3. 在 TUI 中确认当前微信账号和数据目录。
4. 获取或手动设置数据库密钥。
5. 如需查看图片/视频，获取或设置图片密钥。
6. 执行“解密数据”。
7. 执行“启动 HTTP 服务”。
8. 浏览器打开 `http://127.0.0.1:5030/`。

### 3. 配置位置

默认配置目录：

```text
%USERPROFILE%\.chatlog
```

可以通过环境变量改到其他目录：

```powershell
$env:CHATLOG_DIR = "D:\chatlog-config"
.\chatlog-alpha-initial-windows-amd64.exe
```

程序也会在已配置的数据目录中写入 `chatlog.json`，用于保存当前账号相关的部分配置。不要公开这些配置文件。

## TUI 操作

TUI 是启动和配置入口。常用菜单含义如下：

| 操作 | 作用 |
| --- | --- |
| 获取图片密钥 | 扫描当前微信进程，尝试获取图片和媒体解密 key。 |
| 重启并获取密钥 | 重启微信并重新扫描数据库密钥，适合当前 key 失效时使用。 |
| 解密数据 | 把微信数据库解密到工作目录，供本地服务读取。 |
| 启动 HTTP 服务 | 启动 Web 页面、HTTP API 和 MCP 服务。 |
| 设置 | 配置 HTTP 地址、数据库密钥、图片密钥、数据目录和关键词触发器。 |
| 切换账号 | 在当前进程或历史账号之间切换。 |

默认 HTTP 地址：

```text
127.0.0.1:5030
```

服务启动后访问：

```text
http://127.0.0.1:5030/
```

## Web 页面

HTTP 服务启动后，浏览器打开首页。常用区域：

- 仪表盘：查看消息统计、趋势、群聊对比和热点摘要。
- 消息检索：按会话、时间、关键词检索聊天记录。
- 数据库查看器：查看数据库、表、SQL 查询结果。
- 实验性语义能力：配置模型，构建向量索引，进行语义搜索和问答。
- 时间知识图谱：构建和查询实体、关系、事件、事实和证据。
- 任务中心：统一查看语义索引、图谱、摘要、缓存和数据库观测任务。
- 关键词推送：配置关键词命中后的 MCP、POST、微信或 QQ 推送。

任务中心已经完成最终收口审计。desktop/mobile 截图证据：

- [desktop](docs/assets/task-center/task-center-desktop.png)
- [mobile](docs/assets/task-center/task-center-mobile.png)

## HTTP CLI

`http` 子命令用于调用已经启动的 HTTP 服务，不负责启动服务。

列出支持的接口别名：

```powershell
.\chatlog-alpha-initial-windows-amd64.exe http list
```

调用历史消息接口：

```powershell
.\chatlog-alpha-initial-windows-amd64.exe http call --endpoint history --query chat=<会话ID> --query limit=100 --query format=json
```

调用原始路径：

```powershell
.\chatlog-alpha-initial-windows-amd64.exe http call --path /api/v1/tasks --query format=json
```

指定服务地址：

```powershell
.\chatlog-alpha-initial-windows-amd64.exe http --addr 127.0.0.1:5030 call --endpoint cache_status
```

## AI 配置

AI 能力分三类：

- Embedding：构建语义向量索引。
- Rerank：对检索结果做精排。
- Chat：做摘要、问答、图谱抽取和解释。

默认偏向本地 Ollama：

| 类型 | 默认值 |
| --- | --- |
| Ollama 地址 | `http://127.0.0.1:11434` |
| Embedding 模型 | `qwen3-embedding:8b` |
| Chat 模型 | `qwen3:8b` |
| 远程 Chat 可选项 | GLM、DeepSeek、自定义兼容接口 |

使用本地 Ollama 时，先准备模型：

```powershell
ollama pull qwen3-embedding:8b
ollama pull qwen3:8b
```

然后在 Web 页面进入“实验性语义能力”或“配置与索引管理”，确认 provider、模型名、Base URL 和 API Key。未配置 Chat API Key 时，向量索引和部分检索能力仍可用，但摘要、问答和图谱抽取会受限。

## MCP 接入

HTTP 服务启动后，MCP 端点为：

```text
ANY /mcp
ANY /mcp/
ANY /sse
ANY /message
```

Hermes Agent 示例：

```yaml
mcp_servers:
  chatlog:
    url: "http://127.0.0.1:5030/mcp"
    enabled: true
    connect_timeout: 60
    timeout: 120
    tools:
      resources: false
      prompts: false
```

加载后，工具名通常以 `mcp_chatlog_` 前缀出现。

## 常见问题

### 双击 exe 后不知道发生了什么

建议从 PowerShell 启动。这个程序是终端 TUI，不是传统桌面窗口程序。

### 浏览器打不开 `127.0.0.1:5030`

先确认 TUI 里已经执行“启动 HTTP 服务”。`http` 子命令只会调用服务，不会启动服务。

### 能启动但没有聊天数据

检查数据目录和 `data_key`。如果微信进程没有被识别，可以在 TUI 的“设置”里手动填写数据目录和密钥。

### 图片或视频打不开

需要 `img_key` 或可扫描得到的媒体 key。先在 TUI 中执行“获取图片密钥”，并确认微信里曾经打开过对应媒体。

### AI 问答或摘要不可用

检查 Ollama 是否启动、模型是否已 pull，或 GLM/DeepSeek API Key 是否已配置。任务中心会显示失败原因和可用操作。

### Release exe 是否开箱即用

exe 可以直接运行，不需要本机安装 Go。真实数据读取仍依赖本机微信数据、数据目录、密钥和可选 AI 模型配置。

### macOS 是否支持

Release 会提供 macOS CI 构建产物，但目前没有完成真实 macOS 机器验收。macOS 用户可能还需要处理系统隔离属性、签名和数据目录差异；当前推荐 Windows 64 位用户优先使用本地验收版。

## 开发者使用

需要 Go 1.24+、CGO 和可用 C 编译器。Windows 建议使用 `w64devkit` 或等价 GCC 工具链。

本地运行：

```powershell
$env:CGO_ENABLED = "1"
go run .
```

安装前端审计依赖：

```powershell
npm install
```

常用验证：

```powershell
go test ./...
npm run audit:static-js
npm run audit:task-center
```

构建 Windows 本地验收产物：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber <编号>
```

构建产物输出到 `bin/`。`bin/` 已被 `.gitignore` 忽略，exe 应作为 Release asset 上传，不提交到 Git。

## 发布边界

建议提交：

- Go 源码、测试、静态页面和脚本。
- `package.json`、`package-lock.json`、`playwright.config.js`、`tests/`。
- `docs/` 文档和 `docs/assets/` 下的审计截图证据。

不要提交：

- `bin/`、`dist/`、`release/`、本地 exe。
- `data/`、`work/`、`media/`、`downloads/`。
- `*.db`、`*.sqlite`、语义索引库和 WAL/SHM 文件。
- `.env`、本地配置、API Key、token、secret。
- `.cache/`、`.gocache/`、`.gopath/`、`node_modules/`、Playwright 临时报告。

更完整的发布检查见 [docs/GITHUB_PUBLISHING.md](docs/GITHUB_PUBLISHING.md)。

## 免责声明

本项目仅用于本地数据管理、研究和个人自动化。使用者需要自行确认数据来源、账号授权、平台规则和法律合规性。
