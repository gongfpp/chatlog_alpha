#!/usr/bin/env bash
# Verify: chatlog_alpha 群消息重要性识别 + 定时/阈值摘要
#
# 用法：
#   1) 编译期检查：     bash scripts/verify-importance-digest.sh build
#   2) 单元测试（关键包）：bash scripts/verify-importance-digest.sh test
#   3) 端到端演示：    bash scripts/verify-importance-digest.sh demo
#      （demo 会在独立 Go 进程里跑一段模拟，打印摘要 JSON，无需真实微信数据）
#
# 备注：完整 HTTP 服务要启动需要先通过 TUI 获取微信 data_key；此脚本仅验证
# 本次新增的能力链路（分类器 + 摘要生成 + HTTP handler）。
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

MODE="${1:-test}"

case "$MODE" in
  build)
    echo "== go build ./... =="
    go build ./...
    echo "== 通过：所有包编译成功 =="
    ;;

  test)
    echo "== 关键包单元测试 =="
    go test -count=1 ./internal/chatlog/importance/... \
             ./internal/chatlog/messagehook/... \
             ./internal/chatlog/digest/... \
             ./internal/chatlog/http/... 2>&1 | grep -E "^(ok|FAIL|---)"
    ;;

  demo)
    echo "== 端到端演示（独立进程）=="
    DEMO_DIR="tmp/verify-demo"
    rm -rf "$DEMO_DIR"
    mkdir -p "$DEMO_DIR"
    trap 'rm -rf "$DEMO_DIR"' EXIT
    cat > "$DEMO_DIR/main.go" <<'GO'
package main

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/digest"
	"github.com/sjzar/chatlog/internal/chatlog/importance"
)

type fakeConfig struct {
	dir string
}

func (c *fakeConfig) GetDataDir() string { return c.dir }
func (c *fakeConfig) GetWorkDir() string { return c.dir }
func (c *fakeConfig) GetDigestConfig() conf.DigestConfig { return conf.DefaultDigestConfig() }
func (c *fakeConfig) GetMessageHook() *conf.MessageHook { return &conf.MessageHook{} }

func main() {
	// 1) 构造分类器：关键词、@提及、关注发言人、紧急度
	clf := importance.New(importance.Config{
		Keywords:        []string{"上线", "评审", "验收"},
		MentionEnabled:  true,
		MentionPattern:  `@([\p{Han}\p{L}\p{N}_.\-]{1,32}|所有人|all)`,
		WatchedSenders:  []string{"张总", "李四"},
		UrgencyKeywords: []string{"紧急", "P0", "ASAP", "立即"},
	})

	// 2) 模拟一组群消息（含不同重要性等级）
	msgs := []struct {
		content, sender, senderID string
	}{
		{"紧急：P0 故障需要立即处理，请跟进", "王五", "wxid_a"},
		{"@产品张三 明天上线前请对齐方案", "李四", "wxid_b"},
		{"只是闲聊", "其他人", "wxid_c"},
		{"张总让我评审一下这个需求", "某同事", "wxid_d"},
		{"今晚 8 点验收一下上线", "王五", "wxid_e"},
	}

	events := make([]digest.Event, 0, len(msgs))
	now := time.Now()
	for i, m := range msgs {
		res := clf.Classify(m.content, m.sender, m.senderID)
		// 保留 important 及以上（与默认 min_importance=important 对齐）
		if res.Level < importance.ConfImportant {
			continue
		}
		ts := now.Add(time.Duration(i) * time.Second).Format("2006-01-02 15:04:05")
		events = append(events, digest.Event{
			CreatedAt:   ts,
			TriggerTime: ts,
			Talker:      "test_room@chatroom",
			TalkerName:  "测试群",
			Sender:      m.senderID,
			SenderName:  m.sender,
			TriggerContent: m.content,
			Importance: res.Level,
			ImportanceLabel: res.Label,
			MatchedRules: sliceToHits(res.Hits),
		})
	}

	// 3) 生成摘要
	svc := digest.New(&fakeConfig{dir: "/tmp/chatlog-verify-demo"})
	svc.AddEvents(events...)
	d, err := svc.GenerateNow()
	if err != nil {
		panic(err)
	}
	if d == nil {
		fmt.Println("无符合条件事件，退出")
		return
	}

	out, _ := json.MarshalIndent(d, "", "  ")
	fmt.Println(string(out))
}

func sliceToHits(hits []importance.Hit) []digest.RuleHit {
	out := make([]digest.RuleHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, digest.RuleHit{
			Rule:    h.Rule,
			Label:   h.Label,
			Level:   int(h.Level),
			Excerpt: h.Excerpt,
		})
	}
	return out
}
GO

    go run "$DEMO_DIR/main.go"
    ;;

  *)
    echo "usage: $0 {build|test|demo}"
    exit 1
    ;;
esac
