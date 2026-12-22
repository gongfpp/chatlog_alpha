package digest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func makeEvent(createdAt string, importance int, label string, talker, talkerName, sender, senderName, content string) Event {
	return Event{
		CreatedAt:      createdAt,
		TriggerTime:    createdAt,
		TriggerContent: content,
		Talker:         talker,
		TalkerName:     talkerName,
		Sender:         sender,
		SenderName:     senderName,
		Importance:     importance,
		ImportanceLabel: label,
		MatchedRules: []RuleHit{
			{Rule: "keyword", Label: "上线", Level: importance},
		},
	}
}

func TestGenerateDigest_GroupAggregationAndTimeRange(t *testing.T) {
	now := time.Now()
	e1 := makeEvent(fmtTime(addMinutes(now, -30)), 3, "urgent", "r1@chatroom", "技术群", "wxid_a", "张三", "紧急：今晚上线")
	e2 := makeEvent(fmtTime(addMinutes(now, -10)), 2, "important", "r1@chatroom", "技术群", "wxid_b", "李四", "上线对齐")
	e3 := makeEvent(fmtTime(addMinutes(now, -5)), 2, "important", "r2@chatroom", "产品群", "wxid_c", "王五", "评审上线节奏")
	d := GenerateDigest([]Event{e1, e2, e3}, DigestOptions{MinImportance: 2, Trigger: "test"})
	if d.EventCount != 3 {
		t.Fatalf("expected 3 events, got %d", d.EventCount)
	}
	if len(d.SourceGroups) != 2 {
		t.Fatalf("expected 2 source groups, got %d", len(d.SourceGroups))
	}
	// 技术群应排在前，因为其 importantSum=5 > 产品群 2
	if d.SourceGroups[0].TalkerName != "技术群" {
		t.Fatalf("expected 技术群 first, got %v", d.SourceGroups[0])
	}
	if d.ImportanceBreakdown["urgent"] != 1 || d.ImportanceBreakdown["important"] != 2 {
		t.Fatalf("unexpected breakdown: %v", d.ImportanceBreakdown)
	}
	if d.TimeRange.Start.IsZero() || d.TimeRange.End.IsZero() {
		t.Fatalf("time range not set")
	}
	if !d.TimeRange.End.After(d.TimeRange.Start) {
		t.Fatalf("time range order wrong: %v ~ %v", d.TimeRange.Start, d.TimeRange.End)
	}
}

func TestGenerateDigest_TodoExtraction(t *testing.T) {
	now := time.Now()
	events := []Event{
		makeEvent(fmtTime(now), 2, "important", "r@chatroom", "群", "wxid", "某人", "请跟进一下上线细节"),
		makeEvent(fmtTime(now), 2, "important", "r@chatroom", "群", "wxid", "某人", "这个方案没有行动"),
	}
	d := GenerateDigest(events, DigestOptions{
		MinImportance: 2,
		TodoPattern:   `(?i)(请|跟进|待办|TODO|截止)`,
		Trigger:       "test",
	})
	if len(d.Todos) != 1 {
		t.Fatalf("expected 1 todo, got %d: %v", len(d.Todos), d.Todos)
	}
	if d.Todos[0].Marker == "" {
		t.Fatalf("todo marker missing")
	}
}

func TestGenerateDigest_ConclusionOrdering(t *testing.T) {
	now := time.Now()
	events := []Event{
		makeEvent(fmtTime(addMinutes(now, -20)), 2, "important", "r@chatroom", "群", "wxid_a", "张三", "上线细节"),
		makeEvent(fmtTime(addMinutes(now, -10)), 3, "urgent", "r@chatroom", "群", "wxid_b", "李四", "紧急处理"),
		makeEvent(fmtTime(addMinutes(now, -5)), 3, "urgent", "r@chatroom", "群", "wxid_c", "王五", "P0 处理"),
	}
	d := GenerateDigest(events, DigestOptions{MinImportance: 2, MaxConclusions: 2, Trigger: "test"})
	if len(d.KeyConclusions) != 2 {
		t.Fatalf("expected 2 conclusions, got %d", len(d.KeyConclusions))
	}
	// 应都是 urgent（level 3）
	if d.KeyConclusions[0].Level != 3 || d.KeyConclusions[1].Level != 3 {
		t.Fatalf("expected top-2 urgent, got %d, %d", d.KeyConclusions[0].Level, d.KeyConclusions[1].Level)
	}
}

func TestGenerateDigest_MinImportanceFilter(t *testing.T) {
	now := time.Now()
	events := []Event{
		makeEvent(fmtTime(now), 0, "low", "r@chatroom", "群", "wxid", "某人", "日常闲聊"),
		makeEvent(fmtTime(now), 2, "important", "r@chatroom", "群", "wxid", "某人", "上线讨论"),
	}
	d := GenerateDigest(events, DigestOptions{MinImportance: 2, Trigger: "test"})
	if d.EventCount != 1 {
		t.Fatalf("expected 1 event after filtering, got %d", d.EventCount)
	}
}

func TestDigestsPersistRoundTrip(t *testing.T) {
	dir, err := os.MkdirTemp("", "digest-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "digests.jsonl")

	now := time.Now()
	e := makeEvent(fmtTime(now), 3, "urgent", "r@chatroom", "群", "wxid", "某人", "紧急事项")
	d := GenerateDigest([]Event{e}, DigestOptions{MinImportance: 2, Trigger: "test"})
	if err := SaveDigests(path, []Digest{d}); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadDigests(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 digest, got %d", len(loaded))
	}
	if loaded[0].ID != d.ID {
		t.Fatalf("id mismatch: %s vs %s", loaded[0].ID, d.ID)
	}
}

func TestGenerateDigest_TodoPatternInvalidIgnored(t *testing.T) {
	// 无效正则应被静默忽略，不影响生成。
	now := time.Now()
	events := []Event{makeEvent(fmtTime(now), 2, "important", "r@chatroom", "群", "wxid", "某人", "请跟进一下")}
	d := GenerateDigest(events, DigestOptions{MinImportance: 2, TodoPattern: `(unclosed`, Trigger: "test"})
	if d.EventCount != 1 {
		t.Fatalf("expected 1 event, got %d", d.EventCount)
	}
	// 无效正则 -> 无 todo
	if len(d.Todos) != 0 {
		t.Fatalf("expected 0 todos with invalid pattern, got %d", len(d.Todos))
	}
}

// ---- test helpers ----

func fmtTime(t time.Time) string {
	return t.Format("2006-01-02 15:04:05")
}

func addMinutes(base time.Time, n int) time.Time {
	return base.Add(time.Duration(n) * time.Minute)
}
