package digest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/importance"
)

// Config 由上层注入：既包括 digest 参数，也包括 messagehook 参数（用于读取最小重要度）。
type Config interface {
	GetDigestConfig() conf.DigestConfig
	GetMessageHook() *conf.MessageHook
	GetDataDir() string
	GetWorkDir() string
}

// Service 聚合已筛出重要事件并按时间/条数阈值生成结构化摘要。
type Service struct {
	conf Config

	mu        sync.Mutex
	pending   []Event
	digests   []Digest
	lastRunAt time.Time
	notify    func(Digest)

	// 生成时的临时锁，避免同时触发。
	genMu sync.Mutex

	// 运行状态
	cancel context.CancelFunc
	running bool
}

func New(conf Config) *Service {
	return &Service{
		conf:    conf,
		pending: make([]Event, 0, 128),
		digests: make([]Digest, 0, 32),
	}
}

// SetNotifier 注入 digest 生成后的回调（例如 SSE 推送、MCP 通知）。
func (s *Service) SetNotifier(fn func(Digest)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.notify = fn
}

// Run 启动轮询循环；阻塞直到 ctx 结束。
func (s *Service) Run(ctx context.Context) {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return
	}
	s.running = true
	s.cancel = func() {} // placeholder
	s.mu.Unlock()

	s.loadDigestsFromDisk()
	ticker := time.NewTicker(s.interval())
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			// 收尾：若仍有累积且达到阈值，可在此强制触发一次；此处默认不触发，避免关机时阻塞。
			s.mu.Lock()
			s.running = false
			s.mu.Unlock()
			return
		case <-ticker.C:
			s.maybeGenerate("interval")
		}
	}
}

func (s *Service) interval() time.Duration {
	cfg := s.conf.GetDigestConfig()
	if cfg.IntervalSec <= 0 {
		cfg.IntervalSec = conf.DefaultDigestIntervalSec
	}
	return time.Duration(cfg.IntervalSec) * time.Second
}

// AddEvents 接收已筛选出的重要事件（通常由 messagehook 的 notifier 回调驱动）。
// 若累积数量达到阈值会立即触发一次生成。
func (s *Service) AddEvents(events ...Event) {
	if len(events) == 0 {
		return
	}
	cfg := s.conf.GetDigestConfig()
	if !cfg.Enabled {
		return
	}
	minLevel := importance.ParseImportanceLevel(cfg.MinImportance)
	s.mu.Lock()
	added := 0
	for _, e := range events {
		if e.Importance < minLevel {
			continue
		}
		s.pending = append(s.pending, e)
		added++
	}
	pendingCount := len(s.pending)
	s.mu.Unlock()

	if added > 0 {
		log.Debug().Int("added", added).Int("pending", pendingCount).Msg("digest event accumulated")
	}
	if pendingCount >= cfg.MsgLimit && cfg.MsgLimit > 0 {
		s.maybeGenerate("threshold")
	}
}

// GenerateNow 手动触发一次生成（用于 HTTP 接口 / 测试）。
func (s *Service) GenerateNow() (*Digest, error) {
	return s.forceGenerate("manual")
}

func (s *Service) maybeGenerate(trigger string) {
	cfg := s.conf.GetDigestConfig()
	if !cfg.Enabled {
		return
	}
	d, err := s.forceGenerate(trigger)
	if err != nil {
		log.Warn().Err(err).Msg("digest generate failed")
		return
	}
	if d == nil {
		return
	}
	log.Info().
		Str("trigger", trigger).
		Int("events", d.EventCount).
		Str("id", d.ID).
		Msg("digest generated")
}

func (s *Service) forceGenerate(trigger string) (*Digest, error) {
	s.genMu.Lock()
	defer s.genMu.Unlock()

	s.mu.Lock()
	if len(s.pending) == 0 {
		s.mu.Unlock()
		return nil, nil
	}
	snapshot := make([]Event, len(s.pending))
	copy(snapshot, s.pending)
	s.pending = s.pending[:0]
	s.lastRunAt = time.Now()
	s.mu.Unlock()

	opts := s.buildOptions()
	d := GenerateDigest(snapshot, opts)
	if d.EventCount == 0 {
		return nil, nil
	}

	s.mu.Lock()
	s.digests = append(s.digests, d)
	keep := s.conf.GetDigestConfig().KeepHistory
	if keep > 0 && len(s.digests) > keep {
		s.digests = s.digests[len(s.digests)-keep:]
	}
	notify := s.notify
	s.mu.Unlock()

	if err := s.saveDigestsToDisk(); err != nil {
		log.Warn().Err(err).Msg("digest persist failed")
	}
	if notify != nil {
		notify(d)
	}
	return &d, nil
}

func (s *Service) buildOptions() DigestOptions {
	cfg := s.conf.GetDigestConfig()
	minLevel := importance.ParseImportanceLevel(cfg.MinImportance)
	return DigestOptions{
		MaxEvents:      cfg.MaxEvents,
		MaxTopics:      cfg.MaxTopics,
		MaxConclusions: cfg.MaxConclusions,
		MaxTodos:       cfg.MaxTodos,
		MinImportance:  minLevel,
		ExcludeSelf:    cfg.ExcludeSelf,
		TodoPattern:    cfg.TodoPattern,
		TopicWords:     splitCSV(cfg.TopicWords),
		Trigger:        "interval", // 由调用方覆盖
	}
}

// PendingCount 返回当前累积未摘要的事件数。
func (s *Service) PendingCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending)
}

// History 返回最近的历史摘要（最多 limit 条，倒序）。
func (s *Service) History(limit int) []Digest {
	if limit <= 0 {
		limit = 20
	}
	s.mu.Lock()
	total := len(s.digests)
	snapshot := make([]Digest, 0, total)
	start := 0
	if total > limit {
		start = total - limit
	}
	copy(snapshot, s.digests[start:])
	lastRunAt := s.lastRunAt
	s.mu.Unlock()

	out := make([]Digest, 0, len(snapshot))
	for i := len(snapshot) - 1; i >= 0; i-- {
		out = append(out, snapshot[i])
	}
	_ = lastRunAt
	return out
}

// Status 返回运行时状态信息。
func (s *Service) Status() ginStatus {
	cfg := s.conf.GetDigestConfig()
	minLevel := importance.ParseImportanceLevel(cfg.MinImportance)
	s.mu.Lock()
	pending := len(s.pending)
	total := len(s.digests)
	lastRunAt := s.lastRunAt
	lastID := ""
	lastCreatedAt := ""
	if total > 0 {
		last := s.digests[total-1]
		lastID = last.ID
		lastCreatedAt = last.CreatedAt
	}
	s.mu.Unlock()
	return ginStatus{
		Enabled:          cfg.Enabled,
		IntervalSeconds:  cfg.IntervalSec,
		MsgThreshold:     cfg.MsgLimit,
		MinImportance:    cfg.MinImportance,
		MinImportanceValue: minLevel,
		KeepHistory:      cfg.KeepHistory,
		Pending:          pending,
		Total:            total,
		LastRunAt:        lastRunAt.Format(time.RFC3339),
		LastID:           lastID,
		LastCreatedAt:    lastCreatedAt,
		DigestsFile:      s.digestsPath(),
	}
}

// ginStatus 是与 gin 无关的纯数据结构（命名保留以便未来直接输出 JSON）。
type ginStatus struct {
	Enabled            bool   `json:"enabled"`
	IntervalSeconds    int    `json:"interval_seconds"`
	MsgThreshold       int    `json:"msg_threshold"`
	MinImportance      string `json:"min_importance"`
	MinImportanceValue int    `json:"min_importance_value"`
	KeepHistory        int    `json:"keep_history"`
	Pending            int    `json:"pending"`
	Total              int    `json:"total"`
	LastRunAt          string `json:"last_run_at,omitempty"`
	LastID             string `json:"last_id,omitempty"`
	LastCreatedAt      string `json:"last_created_at,omitempty"`
	DigestsFile        string `json:"digests_file"`
}

func (s *Service) digestsPath() string {
	base := ""
	if s.conf != nil {
		base = s.conf.GetDataDir()
		if base == "" {
			base = s.conf.GetWorkDir()
		}
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "chatlog_digests.jsonl")
}

// StorePath 返回摘要持久化文件路径（供外部 HTTP handler 展示）。
func (s *Service) StorePath() string {
	return s.digestsPath()
}

func (s *Service) saveDigestsToDisk() error {
	path := s.digestsPath()
	if path == "" {
		return nil
	}
	s.mu.Lock()
	digests := make([]Digest, len(s.digests))
	copy(digests, s.digests)
	s.mu.Unlock()
	if err := SaveDigests(path, digests); err != nil {
		return err
	}
	return nil
}

func (s *Service) loadDigestsFromDisk() {
	path := s.digestsPath()
	if path == "" {
		return
	}
	digests, err := LoadDigests(path)
	if err != nil {
		log.Warn().Err(err).Str("path", path).Msg("digest load failed")
		return
	}
	s.mu.Lock()
	s.digests = digests
	s.mu.Unlock()
}

func splitCSV(raw string) []string {
	var out []string
	cur := ""
	for _, r := range raw {
		if r == ',' || r == '，' || r == '\n' || r == ';' || r == '；' || r == '|' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(r)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// ensureCompile 在启动前验证 DigestConfig 的正则可用性；返回诊断信息。
func ensureCompile(pattern string) error {
	if pattern == "" {
		return nil
	}
	re := compileTodoPattern(pattern)
	if re == nil {
		return fmt.Errorf("todo pattern invalid: %q", pattern)
	}
	return nil
}

// ensurePathWritable 提前创建摘要文件所在目录，避免触发时才发现权限问题。
func ensurePathWritable(path string) error {
	if path == "" {
		return nil
	}
	return os.MkdirAll(filepath.Dir(path), 0755)
}
