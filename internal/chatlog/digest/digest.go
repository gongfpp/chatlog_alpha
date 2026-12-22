package digest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Event 是 digest 服务的输入单元；刻意只保留生成摘要所需的字段，
// 与 messagehook.Event 解耦以避免循环依赖。
type Event struct {
	CreatedAt     string   `json:"created_at"`
	RuleType      string   `json:"rule_type"`
	RuleLabel     string   `json:"rule_label"`
	Keyword       string   `json:"keyword"`
	Talker        string   `json:"talker"`
	TalkerName    string   `json:"talker_name"`
	Sender        string   `json:"sender"`
	SenderName    string   `json:"sender_name"`
	TriggerSeq    int64    `json:"trigger_seq"`
	TriggerTime   string   `json:"trigger_time"`
	TriggerContent string  `json:"trigger_content"`
	Importance    int      `json:"importance"`
	ImportanceLabel string `json:"importance_label"`
	MatchedRules  []RuleHit `json:"matched_rules,omitempty"`
}

// RuleHit 一次规则命中详情；与 messagehook.MatchedRule 对齐。
type RuleHit struct {
	Rule    string `json:"rule"`
	Label   string `json:"label"`
	Level   int    `json:"level"`
	Excerpt string `json:"excerpt,omitempty"`
}

// TimeRange 是摘要覆盖的时间窗口。
type TimeRange struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// SourceGroup 表示一个来源会话（群或联系人）在摘要窗口内的表现。
type SourceGroup struct {
	Talker      string `json:"talker"`
	TalkerName  string `json:"talker_name"`
	EventCount  int    `json:"event_count"`
	ImportanceSum int  `json:"importance_sum"`
}

// Topic 一个核心议题。
type Topic struct {
	Topic    string `json:"topic"`
	Count    int    `json:"count"`
	Examples []string `json:"examples,omitempty"`
}

// Conclusion 关键结论条目。
type Conclusion struct {
	Time     string `json:"time"`
	Talker   string `json:"talker"`
	TalkerName string `json:"talker_name"`
	Sender   string `json:"sender"`
	SenderName string `json:"sender_name"`
	Content  string `json:"content"`
	Level    int    `json:"level"`
	Rules    []string `json:"rules,omitempty"`
}

// Todo 待办事项。
type Todo struct {
	Time     string `json:"time"`
	Talker   string `json:"talker"`
	TalkerName string `json:"talker_name"`
	Sender   string `json:"sender"`
	SenderName string `json:"sender_name"`
	Content  string `json:"content"`
	Marker   string `json:"marker,omitempty"`
}

// Digest 一份结构化摘要的完整输出。
type Digest struct {
	ID              string        `json:"id"`
	CreatedAt       string        `json:"created_at"`
	Trigger         string        `json:"trigger"` // "interval" | "threshold" | "manual"
	TimeRange       TimeRange     `json:"time_range"`
	EventCount      int           `json:"event_count"`
	SourceGroups    []SourceGroup `json:"source_groups"`
	ImportanceBreakdown map[string]int `json:"importance_breakdown"`
	CoreTopics      []Topic       `json:"core_topics"`
	KeyConclusions  []Conclusion  `json:"key_conclusions"`
	Todos           []Todo        `json:"todos"`
	RuleHits        map[string]int `json:"rule_hits"`
	TextSummary     string        `json:"text_summary"`
}

// DigestOptions 是 GenerateDigest 的可选参数。
type DigestOptions struct {
	MaxEvents       int
	MaxTopics       int
	MaxConclusions  int
	MaxTodos        int
	MinImportance   int
	ExcludeSelf     bool
	TodoPattern     string
	TopicWords      []string
	Trigger         string // interval / threshold / manual
}

// GenerateDigest 从事件列表生成结构化摘要。事件列表按 CreatedAt 升序传入。
func GenerateDigest(events []Event, opts DigestOptions) Digest {
	now := time.Now()
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = 200
	}
	if opts.MaxTopics <= 0 {
		opts.MaxTopics = 8
	}
	if opts.MaxConclusions <= 0 {
		opts.MaxConclusions = 6
	}
	if opts.MaxTodos <= 0 {
		opts.MaxTodos = 10
	}
	if opts.Trigger == "" {
		opts.Trigger = "manual"
	}

	filtered := make([]Event, 0, len(events))
	for _, e := range events {
		if e.Importance < opts.MinImportance {
			continue
		}
		if opts.ExcludeSelf && e.ImportanceLabel != "" {
			// 保留所有非本人事件；此项目前无 IsSelf 字段，故只依据 Importance。
			_ = e
		}
		filtered = append(filtered, e)
	}

	d := Digest{
		ID:                  newID(now),
		CreatedAt:           now.Format(time.RFC3339),
		Trigger:             opts.Trigger,
		EventCount:          len(filtered),
		ImportanceBreakdown: map[string]int{"urgent": 0, "important": 0, "normal": 0, "low": 0},
		RuleHits:            map[string]int{},
	}

	// 时间窗口：优先使用事件自身时间。
	var first, last time.Time
	for _, e := range filtered {
		t, err := parseEventTime(e.TriggerTime)
		if err != nil {
			continue
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if t.After(last) {
			last = t
		}
	}
	d.TimeRange = TimeRange{Start: first, End: last}

	// 来源群聚合。
	groups := map[string]*SourceGroup{}
	for _, e := range filtered {
		key := strings.TrimSpace(e.Talker)
		if key == "" {
			key = e.TalkerName
		}
		if key == "" {
			key = "-"
		}
		g, ok := groups[key]
		if !ok {
			g = &SourceGroup{
				Talker:     key,
				TalkerName: firstNonEmpty(e.TalkerName, e.Talker, "-"),
			}
			groups[key] = g
		}
		g.EventCount++
		g.ImportanceSum += e.Importance
	}
	d.SourceGroups = make([]SourceGroup, 0, len(groups))
	for _, g := range groups {
		d.SourceGroups = append(d.SourceGroups, *g)
	}
	sort.Slice(d.SourceGroups, func(i, j int) bool {
		if d.SourceGroups[i].ImportanceSum != d.SourceGroups[j].ImportanceSum {
			return d.SourceGroups[i].ImportanceSum > d.SourceGroups[j].ImportanceSum
		}
		return d.SourceGroups[i].EventCount > d.SourceGroups[j].EventCount
	})

	// 议题：MatchedRules.Label 频次 + TopicWords 补充；每条最多 3 个样例。
	topicCounts := map[string]int{}
	topicExamples := map[string][]string{}
	ruleCounts := map[string]int{}
	for _, e := range filtered {
		if e.ImportanceLabel != "" {
			d.ImportanceBreakdown[e.ImportanceLabel]++
		}
		for _, hit := range e.MatchedRules {
			ruleCounts[hit.Rule]++
			label := strings.TrimSpace(hit.Label)
			if label == "" {
				continue
			}
			topicCounts[label]++
			example := strings.TrimSpace(hit.Excerpt)
			if example == "" {
				example = trimContent(e.TriggerContent, 80)
			}
			exs := topicExamples[label]
			if len(exs) < 3 {
				exs = append(exs, example)
			} else {
				// 已有 3 个样例后不再追加，但计数继续累加。
				_ = exs
			}
			topicExamples[label] = exs
		}
	}
	d.RuleHits = ruleCounts
	topicItems := make([]Topic, 0, len(topicCounts))
	for topic, count := range topicCounts {
		topicItems = append(topicItems, Topic{
			Topic:    topic,
			Count:    count,
			Examples: topicExamples[topic],
		})
	}
	sort.Slice(topicItems, func(i, j int) bool {
		if topicItems[i].Count != topicItems[j].Count {
			return topicItems[i].Count > topicItems[j].Count
		}
		return topicItems[i].Topic < topicItems[j].Topic
	})
	if len(topicItems) > opts.MaxTopics {
		topicItems = topicItems[:opts.MaxTopics]
	}
	d.CoreTopics = topicItems

	// 结论：按 importance 降序、同级按时间倒序取前 N 条。
	sorted := make([]Event, len(filtered))
	copy(sorted, filtered)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Importance != sorted[j].Importance {
			return sorted[i].Importance > sorted[j].Importance
		}
		return parseTimeOrZero(sorted[i].TriggerTime).After(parseTimeOrZero(sorted[j].TriggerTime))
	})
	conclusions := make([]Conclusion, 0, opts.MaxConclusions)
	for _, e := range sorted {
		if len(conclusions) >= opts.MaxConclusions {
			break
		}
		rules := make([]string, 0, len(e.MatchedRules))
		for _, h := range e.MatchedRules {
			rules = append(rules, h.Rule+"/"+h.Label)
		}
		conclusions = append(conclusions, Conclusion{
			Time:       e.TriggerTime,
			Talker:     e.Talker,
			TalkerName: e.TalkerName,
			Sender:     e.Sender,
			SenderName: e.SenderName,
			Content:    e.TriggerContent,
			Level:      e.Importance,
			Rules:      rules,
		})
	}
	d.KeyConclusions = conclusions

	// 待办：使用 TodoPattern 扫描原始触发内容。
	re := compileTodoPattern(opts.TodoPattern)
	todos := make([]Todo, 0)
	for _, e := range filtered {
		marker, hit := extractTodoMarker(e.TriggerContent, re)
		if !hit {
			continue
		}
		todos = append(todos, Todo{
			Time:       e.TriggerTime,
			Talker:     e.Talker,
			TalkerName: e.TalkerName,
			Sender:     e.Sender,
			SenderName: e.SenderName,
			Content:    e.TriggerContent,
			Marker:     marker,
		})
		if len(todos) >= opts.MaxTodos {
			break
		}
	}
	d.Todos = todos

	d.TextSummary = renderTextSummary(d)
	return d
}

// renderTextSummary 生成便于阅读/推送的纯文本摘要。
func renderTextSummary(d Digest) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("【摘要 %s %s】\n", d.Trigger, d.CreatedAt))
	if !d.TimeRange.Start.IsZero() && !d.TimeRange.End.IsZero() {
		b.WriteString(fmt.Sprintf("时间范围: %s ~ %s\n", d.TimeRange.Start.Format("01-02 15:04"), d.TimeRange.End.Format("01-02 15:04")))
	}
	b.WriteString(fmt.Sprintf("覆盖事件: %d 条\n", d.EventCount))
	if len(d.SourceGroups) > 0 {
		b.WriteString(fmt.Sprintf("来源: %d 个会话\n", len(d.SourceGroups)))
		for i, g := range d.SourceGroups {
			if i >= 5 {
				b.WriteString(fmt.Sprintf("  ... 另有 %d 个会话\n", len(d.SourceGroups)-5))
				break
			}
			b.WriteString(fmt.Sprintf("  - %s（%d 条，重要度合计 %d）\n", firstNonEmpty(g.TalkerName, g.Talker, "-"), g.EventCount, g.ImportanceSum))
		}
	}
	if len(d.CoreTopics) > 0 {
		b.WriteString("核心议题:\n")
		for _, t := range d.CoreTopics {
			b.WriteString(fmt.Sprintf("  · %s ×%d\n", t.Topic, t.Count))
		}
	}
	if len(d.KeyConclusions) > 0 {
		b.WriteString("关键结论:\n")
		for _, c := range d.KeyConclusions {
			name := firstNonEmpty(c.SenderName, c.Sender, "-")
			b.WriteString(fmt.Sprintf("  - [%s] %s %s: %s\n", firstNonEmpty(c.TalkerName, c.Talker, "-"), name, c.Time, trimContent(c.Content, 100)))
		}
	}
	if len(d.Todos) > 0 {
		b.WriteString("待办事项:\n")
		for _, t := range d.Todos {
			name := firstNonEmpty(t.SenderName, t.Sender, "-")
			b.WriteString(fmt.Sprintf("  - [%s] %s: %s\n", firstNonEmpty(t.TalkerName, t.Talker, "-"), name, trimContent(t.Content, 100)))
		}
	}
	return b.String()
}

func compileTodoPattern(pattern string) *regexp.Regexp {
	if pattern == "" {
		return nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	return re
}

func extractTodoMarker(content string, re *regexp.Regexp) (string, bool) {
	if re == nil {
		return "", false
	}
	loc := re.FindStringIndex(content)
	if loc == nil {
		return "", false
	}
	marker := content[loc[0]:loc[1]]
	marker = strings.TrimSpace(marker)
	return marker, true
}

func parseEventTime(raw string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, time.RFC3339Nano} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized time format: %q", raw)
}

func parseTimeOrZero(raw string) time.Time {
	t, err := parseEventTime(raw)
	if err != nil {
		return time.Time{}
	}
	return t
}

func newID(now time.Time) string {
	return fmt.Sprintf("d-%d", now.UnixNano())
}

func trimContent(s string, max int) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// LoadDigests 从 JSONL 文件加载历史摘要。
func LoadDigests(path string) ([]Digest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Digest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	for dec.More() {
		var d Digest
		if err := dec.Decode(&d); err != nil {
			return out, err
		}
		out = append(out, d)
	}
	return out, nil
}

// SaveDigests 覆盖写入 JSONL 摘要文件（原子写）。
func SaveDigests(path string, digests []Digest) error {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	for _, d := range digests {
		if err := enc.Encode(d); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
