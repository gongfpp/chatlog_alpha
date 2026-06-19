# GitHub 发布检查

本文档记录 `chatlog_alpha` 初始版本的 GitHub 发布边界。目标是让仓库可公开阅读、可复现构建、可下载试用，同时避免提交本地数据、密钥、缓存和二进制产物。

## 当前发布口径

- 对外版本：初始版本
- Release tag：`v0.1.0-alpha.1`
- 推荐资产：`chatlog-alpha-initial-windows-amd64.exe`
- Release 页面：<https://github.com/waawei/chatlog_alpha/releases/tag/v0.1.0-alpha.1>
- Windows amd64：本地实机验收版优先推荐。
- Windows arm64：CI 构建，未实机验收。
- macOS amd64/arm64：CI 构建，未实机验收。

## 已验收能力

本轮发布整理基于任务中心最终收口审计，覆盖：

- 语义索引任务状态、失败原因、刷新、重试和清理。
- 时间知识图谱任务状态、失败原因、刷新、重试和清理。
- 摘要生成任务状态、失败原因、刷新和清理。
- 缓存治理、统计缓存、对比缓存状态和清理。
- 数据库观测状态、失败记录和观测记录清理。
- 任务中心页面 desktop/mobile 交互和截图证据。

详细审计见 [task-center-final-audit.md](task-center-final-audit.md)。

## 应提交到 Git

代码和页面：

- Go 源码、测试、静态页面和脚本。
- `.github/workflows/release.yml`。
- `package.json`、`package-lock.json`、`playwright.config.js`。
- `tests/` 下的 Playwright 审计脚本。

文档和证据：

- `README.md`。
- `docs/` 下的发布说明和审计报告。
- `docs/assets/task-center/` 下的任务中心截图证据。

配置模板：

- 可公开的示例配置、说明文档和脚本。
- 不包含真实数据、真实密钥、真实 token 的占位配置。

## 不应提交到 Git

本地二进制和构建目录：

- `bin/`
- `dist/`
- `release/`
- `*.exe`
- `*.dll`
- `*.so`
- `*.dylib`

本地微信数据和解密产物：

- `data/`
- `work/`
- `media/`
- `downloads/`
- `*.db`
- `*.sqlite`
- `*.db-wal`
- `*.db-shm`
- 语义索引库、向量库、图谱缓存和本地任务缓存。

密钥和本地配置：

- `.env`
- `chatlog.json`
- API Key、token、secret。
- 微信数据库密钥、图片密钥、媒体解密 key。

依赖缓存和测试临时产物：

- `node_modules/`
- `.cache/`
- `.gocache/`
- `.gopath/`
- Playwright 临时报告、trace、video、失败截图。

## Release 资产

Release 资产用于分发，不提交到 Git。

| 文件 | 支持级别 | 说明 |
| --- | --- | --- |
| `chatlog-alpha-initial-windows-amd64.exe` | 本地实机验收 | 推荐普通 Windows 64 位用户下载。 |
| `chatlog-windows-amd64.exe` | CI 构建 | GitHub Actions 自动构建产物，可用于对比验证。 |
| `chatlog-windows-arm64.exe` | CI 构建，未实机验收 | Windows ARM64 自动构建产物；部分依赖 CGO 的能力可能受限。 |
| `chatlog-darwin-amd64` | CI 构建，未实机验收 | macOS Intel 自动构建产物；未完成真实 macOS 验收。 |
| `chatlog-darwin-arm64` | CI 构建，未实机验收 | macOS Apple Silicon 自动构建产物；未完成真实 macOS 验收。 |
| `chatlog_*.zip` | CI 构建 | 对应平台压缩包，通常包含二进制、`LICENSE` 和 `README.md`。 |

## 发布流程

1. 确认工作区不包含本地数据和密钥：

```powershell
git status -sb
git status --ignored -s
```

2. 运行基础验证：

```powershell
go test ./...
npm run audit:static-js
npm run audit:task-center
```

3. 构建 Windows 本地验收产物：

```powershell
powershell -ExecutionPolicy Bypass -File scripts\build-fixed.ps1 -FixedNumber <编号>
```

4. 提交源码、文档、测试和截图证据：

```powershell
git add README.md docs .github package.json package-lock.json playwright.config.js tests
git commit -m "Prepare initial GitHub release"
git push origin main
```

5. 创建并推送版本 tag：

```powershell
git tag v0.1.0-alpha.1
git push origin v0.1.0-alpha.1
```

6. 等待 GitHub Actions 创建 Release 和 CI 构建资产。

7. 将本地实机验收过的 Windows amd64 exe 额外上传为：

```text
chatlog-alpha-initial-windows-amd64.exe
```

8. 核对 Release 资产、README 下载链接和 macOS 支持级别说明。

## 发布前检查项

- `README.md` 不暴露内部构建编号。
- README 的推荐下载链接指向 `v0.1.0-alpha.1`。
- macOS 在 README 和 Release 表格中标为“CI 构建，未实机验收”。
- Release 不再使用 `latest` 作为发布 tag。
- 本地验收 exe 只作为 Release asset 上传，不提交进 Git。
- 任务中心截图链接可以正常打开。
- 仓库没有提交微信数据、数据库、密钥、缓存、模型产物或 node_modules。
