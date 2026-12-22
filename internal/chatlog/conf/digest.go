package conf

// DigestConfig 描述定时/阈值摘要服务的行为参数。
// 所有阈值均可在 ~/.chatlog/chatlog-server.json 中通过 digest 段覆盖，
// 也可通过 /api/v1/digest/config 接口动态修改。
type DigestConfig struct {
	Enabled     bool   `mapstructure:"enabled" json:"enabled"`
	IntervalSec int    `mapstructure:"interval_seconds" json:"interval_seconds"`
	MsgLimit    int    `mapstructure:"msg_threshold" json:"msg_threshold"`
	KeepHistory int    `mapstructure:"keep_history" json:"keep_history"`
	MaxEvents   int    `mapstructure:"max_events" json:"max_events"`
	MaxTopics   int    `mapstructure:"max_topics" json:"max_topics"`
	MaxConclusions int `mapstructure:"max_conclusions" json:"max_conclusions"`
	MaxTodos    int    `mapstructure:"max_todos" json:"max_todos"`
	MinImportance string `mapstructure:"min_importance" json:"min_importance"`
	TodoPattern string `mapstructure:"todo_pattern" json:"todo_pattern"`
	TopicWords  string `mapstructure:"topic_words" json:"topic_words"`
	ExcludeSelf bool   `mapstructure:"exclude_self" json:"exclude_self"`
}

const (
	// 重要性标签（数值越大越重要，便于排序）。
	ImportanceLow       = 0
	ImportanceNormal    = 1
	ImportanceImportant = 2
	ImportanceUrgent    = 3

	// 默认待办标记正则：捕捉「请…」「跟进」「待办」「TODO」「截止」等常见动作表达。
	DefaultTodoPattern = `(?i)(\b(?:todo|todo|tbd|tbc|action|follow\s?up|deadline|due)\b|(请|帮忙|麻烦|待办|跟进|截止|尽快|立即|安排|跟进一下|催|提醒我|别忘了|确认一下|回复一下|同步一下|拉一下|评估一下))`
	// 默认话题词表：用于对未命中关键词的消息补充「核心议题」线索。
	DefaultTopicWords = "上线,发布,评审,对齐,复盘,需求,方案,评审,评审会,验收,验收,交付,验收,评审"
)

func NormalizeDigestConfig(c DigestConfig) DigestConfig {
	if !c.Enabled {
		return c
	}
	if c.IntervalSec <= 0 {
		c.IntervalSec = DefaultDigestIntervalSec
	}
	if c.MsgLimit <= 0 {
		c.MsgLimit = DefaultDigestMsgLimit
	}
	if c.KeepHistory <= 0 {
		c.KeepHistory = DefaultDigestKeepHistory
	}
	if c.MaxEvents <= 0 {
		c.MaxEvents = DefaultDigestMaxEvents
	}
	if c.MaxTopics <= 0 {
		c.MaxTopics = DefaultDigestMaxTopics
	}
	if c.MaxConclusions <= 0 {
		c.MaxConclusions = DefaultDigestMaxConclusions
	}
	if c.MaxTodos <= 0 {
		c.MaxTodos = DefaultDigestMaxTodos
	}
	if c.MinImportance == "" {
		c.MinImportance = "important"
	}
	if c.TodoPattern == "" {
		c.TodoPattern = DefaultTodoPattern
	}
	if c.TopicWords == "" {
		c.TopicWords = DefaultTopicWords
	}
	return c
}

const (
	DefaultDigestIntervalSec = 900   // 15 分钟
	DefaultDigestMsgLimit    = 20    // 累计 20 条重要事件触发
	DefaultDigestKeepHistory = 50    // 保留最近 50 份摘要
	DefaultDigestMaxEvents   = 200   // 单份摘要最多纳入 200 条事件
	DefaultDigestMaxTopics   = 8     // 摘要中最多展示 8 个议题
	DefaultDigestMaxConclusions = 6  // 结论条目上限
	DefaultDigestMaxTodos    = 10    // 待办条目上限
)

// DefaultDigestConfig 返回一份启用默认阈值的 DigestConfig。
func DefaultDigestConfig() DigestConfig {
	return DigestConfig{
		Enabled:        true,
		IntervalSec:    DefaultDigestIntervalSec,
		MsgLimit:       DefaultDigestMsgLimit,
		KeepHistory:    DefaultDigestKeepHistory,
		MaxEvents:      DefaultDigestMaxEvents,
		MaxTopics:      DefaultDigestMaxTopics,
		MaxConclusions: DefaultDigestMaxConclusions,
		MaxTodos:       DefaultDigestMaxTodos,
		MinImportance:  "important",
		TodoPattern:    DefaultTodoPattern,
		TopicWords:     DefaultTopicWords,
		ExcludeSelf:    true,
	}
}
