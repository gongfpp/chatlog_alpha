package importance

import (
	"testing"
)

func TestClassifier_UrgentKeyword(t *testing.T) {
	c := New(Config{
		UrgencyKeywords: []string{"紧急", "ASAP"},
		Keywords:        []string{"上线"},
	})
	r := c.Classify("今天上线之前请再确认一次 紧急", "张三", "wxid_a")
	if r.Level != ConfUrgent {
		t.Fatalf("expected urgent level, got %d (%s)", r.Level, r.Label)
	}
	found := false
	for _, h := range r.Hits {
		if h.Rule == "urgency_keyword" && h.Label == "紧急" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected urgency_keyword hit for 紧急, hits=%v", r.Hits)
	}
}

func TestClassifier_ImportantKeyword(t *testing.T) {
	c := New(Config{
		Keywords:        []string{"上线", "评审"},
		UrgencyKeywords: []string{"紧急"},
	})
	r := c.Classify("明天评审一下上线方案", "李四", "wxid_b")
	if r.Level != ConfImportant {
		t.Fatalf("expected important level, got %d", r.Level)
	}
}

func TestClassifier_Mention(t *testing.T) {
	c := New(Config{
		MentionEnabled: true,
		MentionPattern: `@([\p{Han}\p{L}\p{N}_.\-]{1,32}|所有人|all)`,
	})
	r := c.Classify("李四 @张三 麻烦看一下这个需求", "王五", "wxid_c")
	if r.Level != ConfImportant {
		t.Fatalf("expected important level from mention, got %d", r.Level)
	}
	found := false
	for _, h := range r.Hits {
		if h.Rule == "mention" && h.Label == "@张三" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected mention hit for @张三, hits=%v", r.Hits)
	}
}

func TestClassifier_WatchedSender(t *testing.T) {
	c := New(Config{
		Keywords:       []string{},
		WatchedSenders: []string{"张三", "zhangsan"},
	})
	r := c.Classify("只是闲聊一句", "张三", "wxid_x")
	if r.Level != ConfImportant {
		t.Fatalf("expected important from watched sender, got %d", r.Level)
	}
	r2 := c.Classify("闲聊", "其他人", "wxid_y")
	if r2.Level != ConfLow {
		t.Fatalf("expected low, got %d", r2.Level)
	}
}

func TestClassifier_NoHit(t *testing.T) {
	c := New(Config{
		Keywords: []string{"上线"},
	})
	r := c.Classify("今天天气不错", "某人", "wxid_z")
	if r.Level != 0 || len(r.Hits) != 0 {
		t.Fatalf("expected no hits and low level, got %+v", r)
	}
}

func TestClassifier_EmptyContent(t *testing.T) {
	c := New(Config{
		Keywords:        []string{"上线"},
		MentionEnabled:  true,
		MentionPattern:  `@([\p{Han}]{1,16})`,
		UrgencyKeywords: []string{"紧急"},
	})
	r := c.Classify("   ", "", "")
	if r.Level != 0 || len(r.Hits) != 0 {
		t.Fatalf("empty content should produce no hits, got %+v", r)
	}
}

func TestClassifier_UrgentRegex(t *testing.T) {
	c := New(Config{
		UrgencyRegex: `(?i)\b(p[01]|sev[0-9])\b`,
	})
	r := c.Classify("P0 故障立刻处理", "某人", "wxid")
	if r.Level != ConfUrgent {
		t.Fatalf("expected urgent from regex, got %d", r.Level)
	}
}
