package importance

import (
	"strings"
)

// Level 重要性等级；数值越大越重要。
type Level int

const (
	LevelLow       Level = 0 // 常规消息
	LevelImportant Level = 2 // 重要：命中关键词/@提及/关注发言人
	LevelUrgent    Level = 3 // 紧急：命中紧急度关键词或紧急正则
)

// 与 conf 中数字常量对齐，避免耦合两个 package。
const (
	ConfLow       = 0
	ConfNormal    = 1
	ConfImportant = 2
	ConfUrgent    = 3
)

// Config 是分类器输入配置。所有字段可选，留空/零值表示使用默认或跳过该规则。
type Config struct {
	// Keywords 用户配置的关键词列表；命中即视为 Important。
	Keywords []string
	// MentionEnabled 是否启用 @提及检测。
	MentionEnabled bool
	// MentionPattern @提及匹配的正则表达式，必须捕获被 @ 的对象。
	MentionPattern string
	// WatchedSenders 关注发言人名单（小写归一后比对）；命中 sender 即视为 Important。
	WatchedSenders []string
	// UrgencyKeywords 紧急度关键词列表；命中即视为 Urgent。
	UrgencyKeywords []string
	// UrgencyRegex 紧急度正则；命中即视为 Urgent。
	UrgencyRegex string
	// DefaultLevel 未命中任何规则时的默认等级（默认 LevelLow）。
	DefaultLevel Level
}

// Hit 表示一次命中详情，用于输出可审计的分类依据。
type Hit struct {
	Rule     string `json:"rule"`     // keyword / mention / sender / urgency_keyword / urgency_regex / forward_all
	Label    string `json:"label"`    // 命中的具体词或对象
	Level    Level  `json:"level"`    // 本次命中贡献的等级
	Excerpt  string `json:"excerpt,omitempty"` // 命中所在的原文片段
}

// Result 分类器结果。
type Result struct {
	Level int // 使用 int 便于直接与 conf.ImportanceXxx 常量对齐
	Label string
	Hits  []Hit
}

// String 返回人类可读的等级标签。
func (r Level) String() string {
	switch r {
	case LevelLow:
		return "low"
	case LevelImportant:
		return "important"
	case LevelUrgent:
		return "urgent"
	default:
		return "unknown"
	}
}

// LevelLabel 将数值等级（0..3）转成文本标签。
func LevelLabel(level int) string {
	switch level {
	case ConfUrgent:
		return "urgent"
	case ConfImportant:
		return "important"
	case ConfNormal:
		return "normal"
	default:
		return "low"
	}
}

// ParseImportanceLevel 将文本标签映射到数值等级；未知标签回落到 Important。
func ParseImportanceLevel(raw string) int {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "urgent":
		return ConfUrgent
	case "important":
		return ConfImportant
	case "normal":
		return ConfNormal
	case "low":
		return ConfLow
	default:
		return ConfImportant
	}
}
