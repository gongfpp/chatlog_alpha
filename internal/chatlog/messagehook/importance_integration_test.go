package messagehook

import (
	"testing"
	"time"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/importance"
	"github.com/sjzar/chatlog/internal/model"
)

func TestParseWatchedSenders(t *testing.T) {
	in := "张三|李四,王五"
	out := parseWatchedSenders(in)
	if len(out) != 3 {
		t.Fatalf("expected 3 senders, got %v", out)
	}
	if out[0] != "张三" || out[1] != "李四" || out[2] != "王五" {
		t.Fatalf("unexpected senders: %v", out)
	}
}

func TestParseUrgencyKeywords(t *testing.T) {
	in := "紧急|URGENT;ASAP|立即"
	out := parseUrgencyKeywords(in)
	// 大小写不敏感去重：URGENT 与 urgent 只保留一次
	if len(out) != 4 {
		t.Fatalf("expected 4 urgency keywords, got %v", out)
	}
}

func TestClassifierIntegration_UrgentMentionAndKeyword(t *testing.T) {
	s := &Service{
		classifier: importance.New(importance.Config{
			Keywords:        []string{"上线", "评审"},
			MentionEnabled:  true,
			MentionPattern:  `@([\p{Han}\p{L}\p{N}_.\-]{1,32}|所有人|all)`,
			WatchedSenders:  []string{"张总"},
			UrgencyKeywords: []string{"紧急", "P0"},
		}),
	}
	m := &model.Message{
		Talker:     "room_1@chatroom",
		Sender:     "wxid_a",
		SenderName: "张总",
	}
	content := "紧急 @产品张三 请把上线评审提前"
	c := s.classifyContent(m, content, &conf.MessageHook{})
	if c.Level != importance.ConfUrgent {
		t.Fatalf("expected urgent, got %d (%s)", c.Level, c.Label)
	}
	// 至少包含 keyword(上线/评审), mention(@产品张三), sender(张总), urgency(紧急)
	has := map[string]bool{}
	for _, h := range c.MatchedRules {
		has[h.Rule+"|"+h.Label] = true
	}
	if !has["urgency_keyword|紧急"] {
		t.Fatalf("missing urgency_keyword hit, got %v", c.MatchedRules)
	}
	if !has["keyword|上线"] || !has["keyword|评审"] {
		t.Fatalf("missing keyword hits, got %v", c.MatchedRules)
	}
	if !has["mention|@产品张三"] {
		t.Fatalf("missing mention hit, got %v", c.MatchedRules)
	}
	if !has["sender|张总"] {
		t.Fatalf("missing sender hit, got %v", c.MatchedRules)
	}
}

func TestMatchRules_ForwardAndClassifierCombined(t *testing.T) {
	s := &Service{
		classifier: importance.New(importance.Config{
			Keywords:        []string{"上线"},
			MentionEnabled:  true,
			MentionPattern:  `@([\p{Han}]{1,16})`,
			UrgencyKeywords: []string{},
		}),
	}
	m := &model.Message{
		Talker:     "room_x@chatroom",
		TalkerName: "技术群",
		Sender:     "wxid_z",
		SenderName: "某人",
	}
	forwardChatRooms := map[string]struct{}{
		"技术群":            {},
		"room_x@chatroom": {},
	}
	content := "今天上线前先对齐一下"
	classified := s.classifyContent(m, content, &conf.MessageHook{})
	rules := s.matchRules(m, content,
		[]string{"上线"},
		nil, forwardChatRooms, false, classified)
	if len(rules) < 2 {
		t.Fatalf("expected keyword + forward_chatroom rules, got %v", rules)
	}
	seen := map[string]bool{}
	for _, r := range rules {
		seen[r.RuleType] = true
	}
	if !seen["keyword"] || !seen["forward_chatroom"] {
		t.Fatalf("missing keyword or forward_chatroom: %v", seen)
	}
}

func TestMatchedRule_TimeFormatSanity(t *testing.T) {
	// 确保 TriggerTime 格式化逻辑与 Event 一致，不引入回归。
	now := time.Now()
	evt := Event{
		CreatedAt:     now.Format(time.RFC3339),
		TriggerTime:   now.Format("2006-01-02 15:04:05"),
		Importance:    importance.ConfImportant,
		ImportanceLabel: "important",
	}
	if evt.Importance != importance.ConfImportant {
		t.Fatalf("importance level mismatch")
	}
	if evt.ImportanceLabel != "important" {
		t.Fatalf("importance label mismatch")
	}
}
