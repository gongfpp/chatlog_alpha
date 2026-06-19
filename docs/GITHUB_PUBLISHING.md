# GitHub 发布检查清单

本项目会处理本地微信数据库、媒体文件、语义索引、模型配置和缓存文件。发布到 GitHub 前，先确认安全边界，再提交和推送。

## 当前建议交付版本

- 本地 exe：`bin/chatlog-fixed58.exe`（Release 附件候选，不提交到 Git）
- 本地验收日期：2026-06-19
- 任务中心最终审计报告：[task-center-final-audit.md](task-center-final-audit.md)
- 截图证据：
  - [desktop](assets/task-center/task-center-desktop.png)
  - [mobile](assets/task-center/task-center-mobile.png)

fixed58 的发布整理范围仅包含任务中心最终收口、审计测试、Playwright 页面审计、报告和 GitHub 发布文档整理，不引入新的产品功能。

## fixed58 已验收能力

- 任务中心统一入口：`GET /api/v1/tasks?format=json`
- 覆盖任务域：
  - 语义索引
  - 时间知识图谱
  - 摘要生成
  - 缓存治理
  - 统计/对比缓存
  - 数据库观测
- 后端审计：
  - 每个非导航 action 都映射到真实 Gin route。
  - destructive action 要求确认。
  - 删除索引、图谱、缓存类 action 标记为危险。
  - 任务记录和观测记录清理在隔离测试状态下执行。
- 前端审计：
  - desktop/mobile 均可渲染任务中心主区域、筛选按钮、诊断摘要、分组和操作历史。
  - 刷新、GET 类 view/refresh action、确认弹窗、重复点击 busy/disabled 状态均通过 Playwright 验证。
  - desktop/mobile 无明显水平溢出和按钮文字重叠。

## 发布前安全检查

不要提交以下内容：

- `data/`、`work/`、`media/`、`downloads/`
- `*.db`、`*.sqlite`、`*.sqlite3`
- `semantic_index.db` 及其 WAL/SHM 文件
- `.env`、本地配置、API Key、token、secret
- `bin/`、`dist/`、`release/`、本地 exe
- `.gocache/`、`.gomodcache/`、`.gopath/`、`.gotelemetry/`、`.cache/`
- `node_modules/`
- Playwright 临时报告和 trace

建议提交以下内容：

- Go 源码、测试、静态页面和构建脚本
- `package.json`、`package-lock.json`、`playwright.config.js`
- `scripts/check-static-index-js.mjs`
- `scripts/start-task-center-audit-server.ps1`
- `scripts/task_center_audit_server.go`
- `tests/task-center.audit.spec.js`
- `docs/task-center-final-audit.md`
- `docs/assets/task-center/*.png`
- `docs/GITHUB_PUBLISHING.md`
- `README.md`

推送前执行：

```powershell
git status --short
git ls-files | Select-String -Pattern '\.db$|\.sqlite$|\.sqlite3$|\.exe$|^data/|^work/|^media/|^downloads/|^bin/|^dist/|^release/'
```

第二条命令不应输出任何已跟踪的敏感数据或构建产物。

## 推荐发布流程

1. 安装 Playwright 审计依赖：

```powershell
npm install
```

2. 运行后端和静态检查：

```powershell
go test ./...
npm run audit:static-js
```

3. 运行任务中心页面审计：

```powershell
npm run audit:task-center
```

如果服务已经手动启动：

```powershell
$env:TASK_CENTER_BASE_URL = "http://127.0.0.1:5030"
npm run audit:task-center
```

4. 构建 fixed58：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber 58
```

5. 检查状态并按清单 stage：

```powershell
git status --short
git add README.md docs/GITHUB_PUBLISHING.md docs/task-center-final-audit.md docs/assets/task-center/task-center-desktop.png docs/assets/task-center/task-center-mobile.png
```

再按实际发布范围加入源码、测试、脚本和 Playwright 配置。

6. 提交并推送：

```powershell
git commit -m "Prepare fixed58 GitHub release"
git push origin main
```

7. GitHub Release：

- 不把 `bin/chatlog-fixed58.exe` 提交进仓库。
- 如需要分发本地构建产物，将 `bin/chatlog-fixed58.exe` 作为 Release asset 上传。
- 也可以等待 GitHub Actions 自动构建平台产物。

## 本次发布后仍需人工确认

- 仓库最终保持公开还是私有。
- 是否创建 tag，例如 `fixed58` 或 `v0.1.0-alpha.58`。
- 是否把 `bin/chatlog-fixed58.exe` 上传为 Release 附件。
- Release notes 是否直接引用 [task-center-final-audit.md](task-center-final-audit.md)。
