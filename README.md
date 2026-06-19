# chatlog_alpha

`chatlog_alpha` 是一个面向本地微信聊天数据的查询、分析和自动化接口工具。项目重点放在本地数据读取、HTTP API、MCP 接入、语义检索、时间知识图谱、任务中心观测和 Windows fixed 构建交付。

> 仅在你有权处理的数据上使用本项目。仓库不应提交微信数据库、媒体文件、解密密钥、API Key、本地缓存或构建产物。

## 当前交付状态

- 本地验收版本：`bin/chatlog-fixed58.exe`（Release 附件候选，不提交到 Git）。
- 任务中心最终审计：通过，详见 [docs/task-center-final-audit.md](docs/task-center-final-audit.md)。
- GitHub 发布检查：详见 [docs/GITHUB_PUBLISHING.md](docs/GITHUB_PUBLISHING.md)。
- Playwright 截图证据：
  - [desktop](docs/assets/task-center/task-center-desktop.png)
  - [mobile](docs/assets/task-center/task-center-mobile.png)

fixed58 主要完成任务中心收口：语义索引、时间知识图谱、摘要生成、缓存治理、统计/对比缓存、数据库观测均可在任务中心看到状态、失败原因、刷新入口、重试或清理入口，并通过后端审计测试和 desktop/mobile Playwright 页面审计验证。

## 功能概览

- 本地聊天记录查询：提供历史记录、全局搜索、媒体代理等 HTTP 能力。
- 语义能力：支持向量索引、语义搜索、RAG 问答、会话片段索引、实体索引和模型 preset。
- 时间知识图谱：支持聊天消息、业务数据、外部事件的实体、关系、事件、事实和证据抽取。
- 任务中心：通过 `/api/v1/tasks?format=json` 汇总后台任务状态、失败原因、建议操作和操作历史。
- 缓存治理：支持统计缓存、摘要缓存、对比任务记录和持久缓存的状态查看与清理。
- 数据库观测：记录慢查询、错误、扫描消息数和耗时，并提供观测记录清理接口。
- MCP 接入：可作为 HTTP MCP Server 接入支持 MCP 的 Agent。
- Windows fixed 构建：`scripts/build-fixed.ps1` 统一本地测试和 exe 打包流程。

## 快速开始

### 环境要求

- Go，且启用 CGO。
- 可用 C 编译器。Windows 下建议使用 `gcc` 或 `w64devkit`。
- Node.js 仅用于静态 JS 检查和 Playwright 审计。
- 如使用本地 AI 能力，可准备 Ollama 或兼容的 Chat/Embedding/Rerank provider。

### 本地运行

macOS / Linux:

```bash
CGO_ENABLED=1 go run .
```

Windows PowerShell:

```powershell
$env:CGO_ENABLED = "1"
go run .
```

默认 HTTP 地址为：

```text
http://127.0.0.1:5030/
```

### Windows fixed 构建

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber 58
```

脚本会先运行 `go test ./...`，再输出 `bin\chatlog-fixed58.exe`。`bin/` 已在 `.gitignore` 中忽略，exe 适合作为 GitHub Release 附件单独上传。

常用参数：

```powershell
# 只检查将使用的工具链和输出路径
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -DryRun

# 指定 fixed 编号
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber 58

# 跳过测试，仅构建
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber 58 -SkipTests
```

## HTTP 与任务中心

列出 HTTP 接口：

```bash
chatlog http list
```

调用接口示例：

```bash
chatlog http call --endpoint history --query chat=<会话ID> --query limit=100 --query format=json
```

任务中心接口：

```text
GET /api/v1/tasks?format=json
```

任务中心覆盖的验收域包括：

- `semantic_index`：语义索引状态、重建、暂停、恢复、清理。
- `temporal_graph`：时间知识图谱状态、重建、暂停、恢复、重置。
- `dashboard_summary`：摘要任务状态、重试和任务记录清理。
- `cache_governance`：内存缓存、摘要缓存、持久缓存状态和清理。
- `analytics_cache` / `comparison_cache`：统计缓存与对比任务缓存状态和清理。
- `database_observability`：数据库读写观测、慢查询和错误记录。

## MCP

服务端点：

```text
ANY /mcp
ANY /mcp/
ANY /sse
ANY /message
```

Hermes Agent 示例配置：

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

## 开发与审计

安装前端审计依赖：

```bash
npm install
```

基础检查：

```bash
go test ./...
npm run audit:static-js
```

任务中心页面审计：

```bash
npm run audit:task-center
```

如果已经手动启动服务，可指定地址：

```powershell
$env:TASK_CENTER_BASE_URL = "http://127.0.0.1:5030"
npm run audit:task-center
```

未设置 `TASK_CENTER_BASE_URL` 时，Playwright 配置会启动隔离测试服务。

## 仓库发布边界

建议提交：

- Go 源码、测试、静态页面和构建脚本。
- `package.json`、`package-lock.json`、`playwright.config.js`、`tests/`。
- `docs/` 文档和 `docs/assets/` 下的审计截图证据。

不要提交：

- `bin/`、`dist/`、`release/`、本地 exe。
- `data/`、`work/`、`media/`、`downloads/`。
- `*.db`、`*.sqlite`、语义索引库和 WAL/SHM 文件。
- `.env`、本地配置、API Key、token、secret。
- `.cache/`、`.gocache/`、`.gopath/`、`node_modules/`、Playwright 临时报告。

## 免责声明

详见 [DISCLAIMER.md](DISCLAIMER.md)。
