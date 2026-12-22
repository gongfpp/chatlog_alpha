package importance

import (
	"regexp"
	"strings"
)

// Classifier 是一个基于规则的群消息重要性分类器。
// 它没有外部依赖，可在任意线程安全场景下复用（内部无共享状态）。
type Classifier struct {
	cfg          Config
	mentionRe    *regexp.Regexp
	urgencyRe    *regexp.Regexp
}

// New 基于配置构造分类器。构造过程对正则做预编译；语法错误的正则会被静默忽略。
func New(cfg Config) *Classifier {
	c := &Classifier{cfg: cfg}
	if cfg.MentionEnabled {
		pattern := strings.TrimSpace(cfg.MentionPattern)
		if pattern != "" {
			if re, err := regexp.Compile(pattern); err == nil {
				c.mentionRe = re
			}
		}
	}
	if cfg.UrgencyRegex != "" {
		if re, err := regexp.Compile(cfg.UrgencyRegex); err == nil {
			c.urgencyRe = re
		}
	}
	return c
}

// Classify 依据规则评估单条消息。senderName 与 senderID 至少提供其一；
// 若都缺省，则跳过「关注发言人」匹配。
func (c *Classifier) Classify(content, senderName, senderID string) Result {
	if c == nil {
		return Result{}
	}
	content = strings.TrimSpace(content)

	hits := make([]Hit, 0, 4)
	topLevel := int(c.cfg.DefaultLevel)

	// 1) 紧急度关键词（最高优先级，先扫）
	if hits2, level := c.matchKeywords(content, c.cfg.UrgencyKeywords, "urgency_keyword", ConfUrgent); len(hits2) > 0 {
		hits = append(hits, hits2...)
		if level > topLevel {
			topLevel = level
		}
	}
	// 2) 紧急度正则
	if c.urgencyRe != nil {
		if m := c.urgencyRe.FindString(content); m != "" {
			hits = append(hits, Hit{
				Rule: "urgency_regex", Label: strings.TrimSpace(m),
				Level: LevelUrgent, Excerpt: excerptAround(content, m),
			})
			if ConfUrgent > topLevel {
				topLevel = ConfUrgent
			}
		}
	}
	// 3) 关键词命中
	if hits2, _ := c.matchKeywords(content, c.cfg.Keywords, "keyword", ConfImportant); len(hits2) > 0 {
		hits = append(hits, hits2...)
		if ConfImportant > topLevel {
			topLevel = ConfImportant
		}
	}
	// 4) @提及
	if c.mentionRe != nil {
		for _, sub := range c.mentionRe.FindAllStringSubmatch(content, -1) {
			target := strings.TrimSpace(sub[1])
			if target == "" {
				continue
			}
			label := "@" + target
			hits = append(hits, Hit{
				Rule: "mention", Label: label, Level: LevelImportant,
				Excerpt: excerptAround(content, label),
			})
			if ConfImportant > topLevel {
				topLevel = ConfImportant
			}
		}
	}
	// 5) 关注发言人
	senderNorm := normalizeTarget(senderName)
	senderIDNorm := normalizeTarget(senderID)
	for _, sender := range c.cfg.WatchedSenders {
		target := normalizeTarget(sender)
		if target == "" {
			continue
		}
		if senderNorm != "" && target == senderNorm {
			hits = append(hits, Hit{Rule: "sender", Label: sender, Level: LevelImportant})
			if ConfImportant > topLevel {
				topLevel = ConfImportant
			}
			break
		}
		if senderIDNorm != "" && target == senderIDNorm {
			hits = append(hits, Hit{Rule: "sender", Label: sender, Level: LevelImportant})
			if ConfImportant > topLevel {
				topLevel = ConfImportant
			}
			break
		}
	}

	label := LevelLabel(topLevel)
	if len(hits) == 0 {
		return Result{Level: topLevel, Label: label, Hits: nil}
	}
	return Result{Level: topLevel, Label: label, Hits: hits}
}

// matchKeywords 在 content 中搜索 keywords；返回命中详情和最高等级。
func (c *Classifier) matchKeywords(content string, keywords []string, rule string, level int) ([]Hit, int) {
	hits := make([]Hit, 0)
	maxLevel := 0
	if content == "" || len(keywords) == 0 {
		return hits, maxLevel
	}
	for _, kw := range keywords {
		kw = strings.TrimSpace(kw)
		if kw == "" {
			continue
		}
		if strings.Contains(content, kw) {
			hits = append(hits, Hit{Rule: rule, Label: kw, Level: Level(level), Excerpt: excerptAround(content, kw)})
			if level > maxLevel {
				maxLevel = level
			}
		}
	}
	return hits, maxLevel
}

// excerptAround 返回命中词左右的短片段（<=40 字符），便于调试与展示。
func excerptAround(text, hit string) string {
	if text == "" || hit == "" {
		return ""
	}
	idx := strings.Index(text, hit)
	if idx < 0 {
		return strings.TrimSpace(text)
	}
	start := idx
	end := idx + len(hit)
	runes := []rune(text)
	hitRunes := []rune(hit)
	idxR := 0
	for i := 0; i < len(runes); i++ {
		if i+len(hitRunes) > len(runes) {
			break
		}
		if string(runes[i:i+len(hitRunes)]) == hit {
			idxR = i
			break
		}
	}
	if idxR >= 0 {
		s := max(0, idxR-8)
		e := min(len(runes), idxR+len(hitRunes)+8)
		ex := string(runes[s:e])
		if s > 0 {
			ex = "…" + ex
		}
		if e < len(runes) {
			ex = ex + "…"
		}
		return ex
	}
	if end > len(text) {
		end = len(text)
	}
	ex := text[start:min(end+20, len(text))]
	if start > 0 {
		ex = "…" + ex
	}
	return strings.TrimSpace(ex)
}

func normalizeTarget(s string) string {
	s = strings.TrimSpace(s)
	return strings.ToLower(s)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
