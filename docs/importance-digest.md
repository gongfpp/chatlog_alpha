# 群消息重要性识别 + 结构化摘要

> 本文档描述 2026-10 迭代新增的两项能力：**实时重要性识别**（能力1）与 **结构化摘要**（能力3），
> 以及它们的架构位置、配置项、默认阈值、HTTP 端点、启动与验证方式。

---

## 1. 能力概述

| 能力 | 说明 |
| --- | --- |
| **重要性识别** | 群消息进入 `messagehook` 扫描管道后，先经过 `importance.Classifier`，按关键词 / @提及 / 关注发言人 / 紧急度词 / 紧急度正则五类规则打分，输出 `Low(0) / Important(2) / Urgent(3)` 三级；命中结果与原有的关键词规则合并后统一作为 hook 事件下发。 |
| **结构化摘要** | 已筛出的重要事件被推入 `digest.Service` 的 `pending` 队列；每 `interval_seconds`（默认 15 分钟）或累计 `msg_threshold`（默认 20 条）触发一次生成，输出结构化 JSON（时间范围、来源群、核心议题、关键结论、待办事项、规则命中、可读文本摘要），持久化到 `~/.chatlog/chatlog_digests.jsonl`（JSONL，一行一份），最多保留 `keep_history`（默认 50 份）。 |

两能力共享一套配置，都可在服务运行中通过 HTTP 或配置文件修改。

---

## 2. 架构位置（改动概览）

### 新增包

- `internal/chatlog/importance/` — 分类器（`Classifier.Classify`）+ 配置结构 `importance.Config`；纯规则、零外部依赖。
- `internal/chatlog/digest/` — 摘要生成器 `GenerateDigest` + 定时/阈值服务 `digest.Service` + JSONL 持久化。
- `internal/chatlog/conf/digest.go` — `DigestConfig` 及默认值常量。
- `internal/chatlog/http/digest.go` — 摘要相关 HTTP handler。
- `scripts/verify-importance-digest.sh` — 三段式验证脚本（build / test / demo）。

### 修改包

- `internal/chatlog/conf/message_hook.go` — 追加 6 个字段：`mention_enabled` / `mention_pattern` / `watched_senders` / `urgency_keywords` / `urgency_regex` / `digest_include_normal`；新增默认常量 `DefaultUrgencyKeywords`、`DefaultMentionPattern`、`DefaultWatchedSenders`。
- `internal/chatlog/conf/server.go` — `ServerConfig` 追加 `Digest *DigestConfig`；`GetMessageHook()` 补齐新字段默认值；新增 `GetDigestConfig / SetDigestConfig` 与 `SetHookMentionEnabled / SetHookMentionPattern / SetHookWatchedSenders / SetHookUrgencyKeywords / SetHookUrgencyRegex / SetHookDigestIncludeNormal`。
- `internal/chatlog/messagehook/service.go` — `Event` 追加 `Importance / ImportanceLabel / MatchedRules` 字段；`Service` 持有一个 `*importance.Classifier` 实例；`scanOnce` 在扫表时先跑 `classifyContent` 再合并旧有关键词命中；`RefreshClassifier()` 供配置变更后重建。
- `internal/chatlog/database/service.go` — 追加 `RefreshMessageHookClassifier()` 供服务层调用。
- `internal/chatlog/http/service.go` — 挂载 `digest.Service`，`Start / ListenAndServe` 时启动；`pushMessageHookEvent` 中把 hook 事件通过 `feedDigestEvent` 转发到 digest；`Stop` 时优雅取消。
- `internal/chatlog/http/route.go` — 注册 6 条 `/api/v1/digest*` 路由；`hookConfigReq` 追加新字段。
- `internal/chatlog/ctx/context.go` — 追加 `Hook*` 字段与 `Digest` 字段，供其他组件读取。

### 依赖关系

```
              conf.DigestConfig
                    ▲
                    │
   messagehook ──── importance.Classifier  ────► Event{Importance,MatchedRules}
      (扫描)                        ▲                        │
                                    │                        │ feed
      conf.MessageHook              │                        ▼
                    ┌───────────────┴──────────  digest.Service ◄──────── http.Service
                    │                            (ticker / threshold)         │
                    │                                                         │
                    └── digest.Digest ──► chatlog_digests.jsonl ◄── /api/v1/digests*
```

---

## 3. 配置项与默认阈值

所有配置都在 `~/.chatlog/chatlog-server.json`（或 `--config` 指定路径）中定义；也可在运行中通过 HTTP 修改。

### 3.1 messagehook 段（重要性识别相关）

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `keywords` | string | `""` | 逗号/竖线/换行分隔的关键词列表。原有字段，命中即视为重要。 |
| `mention_enabled` | bool | `true` | 是否启用 @提及 检测。 |
| `mention_pattern` | string | `@([\p{Han}\p{L}\p{N}_.\-]{1,32}\|所有人\|all)` | @提及匹配正则，必须捕获被 @ 的对象。 |
| `watched_senders` | string | `""` | 关注发言人名单（逗号/竖线/换行分隔），比对 senderName 与 senderID 的小写归一结果。留空则关闭该规则。 |
| `urgency_keywords` | string | `紧急\|urgent\|asap\|立即\|立刻\|马上\|尽快\|截止\|deadline\|blocker\|事故\|故障\|宕机\|线上` | 紧急度词表；命中即判为 `Urgent(3)`。 |
| `urgency_regex` | string | `""` | 额外的紧急度正则；命中即判为 `Urgent(3)`。 |
| `digest_include_normal` | bool | `false` | 是否为摘要保留 `normal` 级别事件。默认 false，仅保留 important+ 及以上。 |

> **规则优先级**：紧急度词 / 紧急度正则 → Urgent；关键词 / @提及 / 关注发言人 → Important；未命中 → Low（`0`）。
> **合并策略**：多条规则同时命中时，取最高等级作为事件 `Importance`，所有命中会同时写入 `MatchedRules` 数组，摘要中的议题频次会用到。

### 3.2 digest 段（结构化摘要相关）

| 字段 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `enabled` | bool | `true` | 是否启用摘要服务；false 时服务不启动 ticker，也不接受事件。 |
| `interval_seconds` | int | `900` | 定时触发间隔（秒），默认 15 分钟。 |
| `msg_threshold` | int | `20` | 累计重要事件数达到此值时立即触发一次生成。 |
| `keep_history` | int | `50` | 磁盘 + 内存保留的历史摘要份数上限，超出从最早的截断。 |
| `max_events` | int | `200` | 单份摘要最多纳入的事件数（超出按时间窗截断）。 |
| `max_topics` | int | `8` | 摘要中最多展示的议题数（按 `MatchedRules.Label` 频次排序）。 |
| `max_conclusions` | int | `6` | 关键结论条目上限；按 `importance desc` 排序取前 N。 |
| `max_todos` | int | `10` | 待办条目上限。 |
| `min_importance` | string | `"important"` | 进入摘要的最小重要度：`low / normal / important / urgent`。 |
| `todo_pattern` | string | 见下 | 待办标记正则；命中子串会被抽出为一条 Todo。 |
| `topic_words` | string | `"上线,发布,评审,对齐,复盘,需求,方案,验收,交付"` | 议题词表；对未命中关键词但含这些词的消息补充议题线索。 |
| `exclude_self` | bool | `true` | 排除「我自己发送」的事件（依赖 messagehook 提供的 `SenderID == selfID` 判断）。 |

**默认 TodoPattern**（`conf.DefaultTodoPattern`）：

```regex
(?i)(\b(?:todo|tbd|tbc|action|follow\s?up|deadline|due)\b|
     (请|帮忙|麻烦|待办|跟进|截止|尽快|立即|安排|催|提醒我|别忘了|确认一下|回复一下|同步一下|拉一下|评估一下))
```

> **持久化文件**：`~/.chatlog/chatlog_digests.jsonl`，一行一份 JSON，可通过 `StorePath` / `digests_file` 字段查询。

### 3.3 示例配置片段

```jsonc
{
  "message_hook": {
    "keywords": "上线, 事故, P0, 复盘",
    "mention_enabled": true,
    "watched_senders": "张总, 李四, zhangsan",
    "urgency_keywords": "紧急|P0|ASAP|立即|宕机",
    "urgency_regex": "(?:\\bP[0-3]\\b|生产事故|线上故障)",
    "digest_include_normal": false,
    "notify_mode": "mcp"
  },
  "digest": {
    "enabled": true,
    "interval_seconds": 900,
    "msg_threshold": 20,
    "keep_history": 50,
    "max_topics": 8,
    "min_importance": "important",
    "exclude_self": true
  }
}
```

---

## 4. HTTP 端点

所有端点都挂在 `http://127.0.0.1:8080`（默认端口，实际以 `~/.chatlog/chatlog-server.json` 的 `listen` 为准），返回 JSON。

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET`  | `/api/v1/digest/config` | 读取摘要配置。 |
| `POST` | `/api/v1/digest/config` | 更新摘要配置；返回更新后的配置。 |
| `GET`  | `/api/v1/digest/status` | 摘要服务运行时状态：pending 数、总数、last_run_at、last_id、digests_file。 |
| `GET`  | `/api/v1/digests?limit=N` | 拉取最近 N 份摘要（默认 20，上限 200），倒序。 |
| `POST` | `/api/v1/digests/generate` | 手动触发一次生成；pending 为空时返回 `{"ok":true,"reason":"no pending events"}`。 |
| `GET`  | `/api/v1/digest/stream` | SSE 长连接：先发 `snapshot` 事件，再在生成完成后推送一次 `digest` 事件。 |

### 4.1 curl 示例

```bash
# 查看摘要配置
curl -s http://127.0.0.1:8080/api/v1/digest/config | jq .

# 缩短触发间隔为 5 分钟、阈值降到 10 条
curl -s -X POST http://127.0.0.1:8080/api/v1/digest/config \
  -H 'Content-Type: application/json' \
  -d '{"interval_seconds":300,"msg_threshold":10,"min_importance":"important"}' | jq .

# 查看服务状态
curl -s http://127.0.0.1:8080/api/v1/digest/status | jq .

# 拉取最近 10 份摘要
curl -s 'http://127.0.0.1:8080/api/v1/digests?limit=10' | jq .

# 手动触发一次摘要生成
curl -s -X POST http://127.0.0.1:8080/api/v1/digests/generate | jq .

# 订阅 SSE（Ctrl+C 断开）
curl -N http://127.0.0.1:8080/api/v1/digest/stream
```

### 4.2 端点错误码

- `POST /api/v1/digest/config`：
  - `invalid arg (body)`：JSON 解析失败。
  - `invalid arg (thresholds)`：`interval_seconds / msg_threshold / keep_history` 负数。
  - `invalid arg (min_importance)`：不是 `low / normal / important / urgent` 之一。
- `POST /api/v1/digests/generate`：内部错误返回 `{"error":"..."}` 500；pending 为空返回 200 + `reason:"no pending events"`。

---

## 5. 启动与验证

### 5.1 前置依赖

- Go `1.24+`（本项目使用 go1.27.0 darwin/arm64 构建）。
- CGO（`sqlite3` 依赖）。
- **完整 HTTP 服务启动需要 `data_key`**：即需要先通过 TUI 或密钥生成流程从本机微信客户端拿到解密 key 并写入 `~/.chatlog/config.json`，否则 `cmd/serve` 启动会 `panic: dataKey is required`（无法读取解密后的 `Msg_0.db`）。这是环境/凭据问题，与本次改动无关。

### 5.2 三段式验证脚本

`scripts/verify-importance-digest.sh` 支持 3 个子命令，按需在独立进程里跑：

```bash
# 1) 编译期检查（所有包都能编译过）
bash scripts/verify-importance-digest.sh build

# 2) 关键包单元测试（分类器 / 消息钩子 / 摘要生成 / HTTP handler）
bash scripts/verify-importance-digest.sh test

# 3) 端到端 demo（不依赖微信数据，直接调分类器 + digest 服务打印 JSON）
bash scripts/verify-importance-digest.sh demo
```

`demo` 会临时创建 `tmp/verify-demo/main.go`（该目录已在 `.gitignore` 中），构造 5 条模拟群消息：

| 消息 | 期望分类 |
| --- | --- |
| `紧急：P0 故障需要立即处理，请跟进` | `urgent`（urgency_keyword 命中「紧急」+ keyword「P0」+ todo 触发「请」） |
| `@产品张三 明天上线前请对齐方案` | `important`（mention 命中「@产品张三」+ keyword「上线」+ sender「李四」+ todo「请」） |
| `只是闲聊` | `low`（未命中任何规则，被过滤） |
| `张总让我评审一下这个需求` | `important`（sender「张总」+ keyword「评审」+ todo「一下」） |
| `今晚 8 点验收一下上线` | `important`（keyword「验收」+「上线」+ todo「一下」） |

demo 输出摘要 JSON 会包含：
- `time_range`: 时间窗
- `source_groups`: 1 个来源群
- `importance_breakdown`: `{urgent:1, important:3, normal:0, low:0}`
- `core_topics`: 按频次排序的议题
- `key_conclusions`: 按重要度降序的结论
- `todos`: 正则抽出的待办（"请跟进"、"@产品张三 请对齐"等）
- `rule_hits`: `{keyword, mention, sender, urgency_keyword}` 计数
- `text_summary`: 人类可读纯文本

### 5.3 完整 HTTP 服务的验证路径

前提：已具备微信解密 dataKey，能通过 TUI 启动完整服务。

```bash
# 启动服务（假设端口默认 8080）
go run ./cmd/serve --config ~/.chatlog/chatlog-server.json

# 另开终端探测
curl -s http://127.0.0.1:8080/api/v1/digest/status | jq .pending  # 期望 0
curl -s http://127.0.0.1:8080/api/v1/digest/config  | jq .enabled # 期望 true

# 在微信里发几条命中关键词的消息（或直接对 DB 插入测试数据）
sleep 3  # 等 messagehook 2s 轮询周期完成

curl -s http://127.0.0.1:8080/api/v1/digest/status | jq .pending  # 期望 > 0

# 手动触发一次摘要
curl -s -X POST http://127.0.0.1:8080/api/v1/digests/generate | jq '.digest.key_conclusions'
curl -s -X POST http://127.0.0.1:8080/api/v1/digests/generate | jq '.digest.todos'

# 验证持久化
ls -l ~/.chatlog/chatlog_digests.jsonl

# 验证定时触发（把间隔调短到 30 秒，观察 last_run_at 变化）
curl -s -X POST http://127.0.0.1:8080/api/v1/digest/config \
     -H 'Content-Type: application/json' \
     -d '{"interval_seconds":30}'
```

### 5.4 单元测试覆盖

- `internal/chatlog/importance/classifier_test.go` — 6 用例：紧急词、关键词、@提及、关注发言人、无命中、空内容、紧急正则。
- `internal/chatlog/messagehook/importance_integration_test.go` — 3 用例：解析器解析、多规则合并、字段一致性。
- `internal/chatlog/digest/digest_test.go` — 6 用例：群聚合、待办抽取、结论排序、过滤、JSONL 持久化、无效正则降级。
- `internal/chatlog/http/digest_test.go` — 8 用例：config get/set、参数校验、列表、生成、状态、SSE 事件。

运行：

```bash
go test ./internal/chatlog/importance/... ./internal/chatlog/digest/... \
        ./internal/chatlog/messagehook/... ./internal/chatlog/http/...
```

---

## 6. 常见问题与限制

1. **为什么 demo 输出不是完整服务？** 完整 HTTP 服务读取微信 DB 需要 data_key；demo 走 `digest.Service` + `importance.Classifier` 两个纯函数包，跳过 DB 层，便于在无微信凭据的机器上验证。
2. **`digest_include_normal` 与 `min_importance` 的关系**：前者控制「事件进入 digest 之前」的过滤（`messagehook` 层），后者控制「生成摘要时」的过滤（`digest` 层）。两层过滤互相独立，`AddEvents` 时会按 `min_importance` 再过滤一次。
3. **`exclude_self` 依赖什么？** 需要 `messagehook.Event.SenderID` 与 config 中的 `self_id`（微信当前账号 wxid）比对。若未配置 self_id，`exclude_self` 相当于不生效。
4. **`todo_pattern` 报错怎么办？** 无效正则会降级为空 regex，摘要仍然能生成，但不会抽出待办；日志会有一条 `digest todo pattern invalid` 警告。
5. **如何回滚？** 删除 `internal/chatlog/{importance,digest}` 目录，还原 `conf/message_hook.go / conf/server.go / messagehook/service.go / http/{service,route}.go / ctx/context.go` 的改动即可；`~/.chatlog/chatlog_digests.jsonl` 是纯数据文件，可直接删。

---

## 7. 后续可扩展点

- **LLM 摘要**：在 `digest.Service` 中把 `GenerateDigest` 替换为调用大模型，输出更自然的 `text_summary`。
- **多通道分发**：`SetNotifier` 已暴露回调入口，可直接接 Weixin / QQ / Post 通知（复用 `messagehook` 已有的 `notify_mode` 机制）。
- **分群摘要**：当前所有群汇总为一份 digest；未来可改成按 `Talker` 分组分别生成。
- **规则热更新**：目前需重启服务或改配置后调 `/api/v1/hook/config` 触发 `RefreshMessageHookClassifier`；可加一个 fsnotify 监听 config 文件变更。
