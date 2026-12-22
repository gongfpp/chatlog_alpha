package conf

import "strings"

const (
	HookNotifyMCP    = "mcp"
	HookNotifyPost   = "post"
	HookNotifyBoth   = "both"
	HookNotifyWeixin = "weixin"
	HookNotifyQQ     = "qq"
	HookNotifyAll    = "all"
)

// 默认紧急度关键词（分隔符使用中文竖线 ｜ 或英文 |，解析时统一规范化）。
const DefaultUrgencyKeywords = "紧急|urgent|urgent|asap|立即|立刻|马上|尽快|截止|deadline|blocker|事故|故障|宕机|线上"

// 默认 @提及 正则（微信文本内使用 @nickname 表达提及；群聊内 @所有人 也视为强提醒）。
const DefaultMentionPattern = `@([\p{Han}\p{L}\p{N}_.\-]{1,32}|所有人|all)`

// 默认「关注发言人」白名单（空 = 不启用）；支持昵称、微信号或备注名，逗号/换行/分号分隔。
// 例如："张三,李四|zhangsan"。
const DefaultWatchedSenders = ""

type MessageHook struct {
	Keywords         string `mapstructure:"keywords" json:"keywords"`
	NotifyMode       string `mapstructure:"notify_mode" json:"notify_mode"`
	PostURL          string `mapstructure:"post_url" json:"post_url"`
	BeforeCount      int    `mapstructure:"before_count" json:"before_count"`
	AfterCount       int    `mapstructure:"after_count" json:"after_count"`
	ForwardAll       bool   `mapstructure:"forward_all" json:"forward_all"`
	ForwardContacts  string `mapstructure:"forward_contacts" json:"forward_contacts"`
	ForwardChatRooms string `mapstructure:"forward_chatrooms" json:"forward_chatrooms"`

	// 重要性识别：@提及检测开关（默认开启）。
	MentionEnabled bool `mapstructure:"mention_enabled" json:"mention_enabled"`
	// 自定义 @提及 正则；留空则使用 DefaultMentionPattern。
	MentionPattern string `mapstructure:"mention_pattern" json:"mention_pattern"`
	// 关注发言人白名单；留空表示不启用发言人过滤。
	WatchedSenders string `mapstructure:"watched_senders" json:"watched_senders"`
	// 紧急度关键词（分隔符支持 | ｜ , ; 换行）；命中即判为「紧急」。
	UrgencyKeywords string `mapstructure:"urgency_keywords" json:"urgency_keywords"`
	// 额外紧急度正则；留空则不启用正则判断。
	UrgencyRegex string `mapstructure:"urgency_regex" json:"urgency_regex"`
	// 是否仅保留重要及以上的事件进入 digest（默认 true）。
	DigestIncludeNormal bool `mapstructure:"digest_include_normal" json:"digest_include_normal"`
}

type HookNotifyTargets struct {
	MCP    bool
	Post   bool
	Weixin bool
	QQ     bool
}

func (t HookNotifyTargets) HasAny() bool {
	return t.MCP || t.Post || t.Weixin || t.QQ
}

func ParseHookNotifyTargets(raw string) (HookNotifyTargets, bool) {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return HookNotifyTargets{MCP: true}, true
	}

	var targets HookNotifyTargets
	for _, token := range splitHookNotifyMode(raw) {
		switch token {
		case HookNotifyMCP:
			targets.MCP = true
		case HookNotifyPost:
			targets.Post = true
		case HookNotifyWeixin:
			targets.Weixin = true
		case HookNotifyQQ:
			targets.QQ = true
		case HookNotifyBoth:
			targets.MCP = true
			targets.Post = true
		case HookNotifyAll:
			targets.MCP = true
			targets.Post = true
			targets.Weixin = true
			targets.QQ = true
		default:
			return HookNotifyTargets{}, false
		}
	}
	if !targets.HasAny() {
		return HookNotifyTargets{}, false
	}
	return targets, true
}

func CanonicalHookNotifyMode(raw string) string {
	targets, ok := ParseHookNotifyTargets(raw)
	if !ok {
		return HookNotifyMCP
	}
	if targets.MCP && targets.Post && targets.Weixin && targets.QQ {
		return HookNotifyAll
	}
	if targets.MCP && targets.Post && !targets.Weixin && !targets.QQ {
		return HookNotifyBoth
	}
	parts := make([]string, 0, 4)
	if targets.MCP {
		parts = append(parts, HookNotifyMCP)
	}
	if targets.Post {
		parts = append(parts, HookNotifyPost)
	}
	if targets.Weixin {
		parts = append(parts, HookNotifyWeixin)
	}
	if targets.QQ {
		parts = append(parts, HookNotifyQQ)
	}
	if len(parts) == 0 {
		return HookNotifyMCP
	}
	return strings.Join(parts, ",")
}

func splitHookNotifyMode(raw string) []string {
	raw = strings.NewReplacer("|", ",", ";", ",", "+", ",", " ", ",").Replace(raw)
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		out = append(out, part)
	}
	return out
}
