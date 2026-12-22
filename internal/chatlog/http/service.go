package http

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/mark3labs/mcp-go/server"
	"github.com/rs/zerolog/log"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/database"
	"github.com/sjzar/chatlog/internal/chatlog/digest"
	"github.com/sjzar/chatlog/internal/chatlog/messagehook"
	"github.com/sjzar/chatlog/internal/chatlog/semantic"
	"github.com/sjzar/chatlog/internal/chatlog/temporalgraph"
	"github.com/sjzar/chatlog/internal/errors"
)

type Service struct {
	conf Config
	db   *database.Service

	router *gin.Engine
	server *http.Server

	mcpServer           *server.MCPServer
	mcpSSEServer        *server.SSEServer
	mcpStreamableServer *server.StreamableHTTPServer

	// md5 到 path 的缓存（用于图片、视频等媒体文件）
	md5PathCache map[string]string
	md5PathMu    sync.RWMutex

	// 朋友圈媒体 URL 到解密 key 的缓存
	snsMediaKeyCache map[string]string
	snsMediaKeyMu    sync.RWMutex

	// 失败时自动刷新图片密钥的节流控制
	imgKeyRefreshMu   sync.Mutex
	lastImgKeyRefresh time.Time

	// 关键词触发事件缓存与前端实时推送
	hookMu          sync.RWMutex
	hookEvents      []messagehook.Event
	hookEventCount  int64
	hookLastEventAt string
	hookSubscribers map[chan messagehook.Event]struct{}

	statsCacheMu     sync.RWMutex
	statsCache       map[string]statsCacheEntry
	statsCacheHits   int64
	statsCacheMisses int64

	analyticsCache *analyticsCache

	dashboardComparisonJobsMu sync.Mutex
	dashboardComparisonJobs   map[string]struct{}

	summaryCacheMu     sync.RWMutex
	summaryCache       map[string]dashboardSummaryCacheEntry
	summaryCacheHits   int64
	summaryCacheMisses int64

	summaryJobsMu         sync.Mutex
	summaryJobs           map[string]*dashboardSummaryJob
	summaryJobsByCacheKey map[string]string
	summaryJobSeq         int64
	summaryJobSem         chan struct{}

	semantic *semantic.Manager
	graph    *temporalgraph.Manager
	digest   *digest.Service

	semanticWatchMu      sync.Mutex
	semanticWatchCancel  context.CancelFunc
	semanticLastSessionN int

	digestCancel context.CancelFunc
}

type statsCacheEntry struct {
	Payload   gin.H
	ExpiresAt time.Time
}

type dashboardSummaryCacheEntry struct {
	Summary  string
	CachedAt time.Time
}

const (
	dashboardSummaryStatusQueued    = "queued"
	dashboardSummaryStatusRunning   = "running"
	dashboardSummaryStatusCompleted = "completed"
	dashboardSummaryStatusFailed    = "failed"
	dashboardSummaryStatusCached    = "cached"

	dashboardSummaryJobTTL     = 30 * time.Minute
	dashboardSummaryJobMaxKeep = 100
	dashboardSummaryCacheTTL   = 7 * 24 * time.Hour
)

type dashboardSummaryJob struct {
	ID                   string
	CacheKey             string
	Status               string
	BasePayload          gin.H
	SummaryPayload       gin.H
	SummaryTitle         string
	Summary              string
	SummaryError         string
	SummaryErrorKind     string
	SummaryErrorMessage  string
	Diagnostics          gin.H
	Model                string
	PromptVersion        string
	Timeout              time.Duration
	CreatedAt            time.Time
	UpdatedAt            time.Time
	StartedAt            time.Time
	FinishedAt           time.Time
	PersistentCacheHit   bool
	PersistentCacheWrite bool
}

type Config interface {
	GetHTTPAddr() string
	GetDataDir() string
	GetSaveDecryptedMedia() bool
	GetDataKey() string
	GetWorkDir() string
	GetPlatform() string
	GetVersion() int
	GetWalEnabled() bool
	GetAutoDecryptDebounce() int
	GetMessageHook() *conf.MessageHook
	SetHookKeywords(keywords string)
	SetHookNotifyMode(mode string)
	SetHookPostURL(url string)
	SetHookBeforeCount(n int)
	SetHookAfterCount(n int)
	SetHookForwardAll(enabled bool)
	SetHookForwardContacts(raw string)
	SetHookForwardChatRooms(raw string)
	SetHookMentionEnabled(enabled bool)
	SetHookMentionPattern(raw string)
	SetHookWatchedSenders(raw string)
	SetHookUrgencyKeywords(raw string)
	SetHookUrgencyRegex(raw string)
	GetSemanticConfig() *conf.SemanticConfig
	SetSemanticConfig(cfg conf.SemanticConfig)
	GetDigestConfig() conf.DigestConfig
	SetDigestConfig(cfg conf.DigestConfig)
}

func NewService(conf Config, db *database.Service) *Service {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()

	// Handle error from SetTrustedProxies
	if err := router.SetTrustedProxies(nil); err != nil {
		log.Err(err).Msg("Failed to set trusted proxies")
	}

	// Middleware
	router.Use(
		errors.RecoveryMiddleware(),
		errors.ErrorHandlerMiddleware(),
		gin.LoggerWithWriter(log.Logger, "/health"),
		corsMiddleware(),
	)

	s := &Service{
		conf:                    conf,
		db:                      db,
		router:                  router,
		md5PathCache:            make(map[string]string),
		snsMediaKeyCache:        make(map[string]string),
		hookEvents:              make([]messagehook.Event, 0, 200),
		hookSubscribers:         map[chan messagehook.Event]struct{}{},
		statsCache:              map[string]statsCacheEntry{},
		summaryCache:            map[string]dashboardSummaryCacheEntry{},
		summaryJobs:             map[string]*dashboardSummaryJob{},
		summaryJobsByCacheKey:   map[string]string{},
		summaryJobSem:           make(chan struct{}, 1),
		dashboardComparisonJobs: map[string]struct{}{},
	}
	if analyticsCache, err := newAnalyticsCache(conf); err != nil {
		log.Warn().Err(err).Msg("analytics cache init failed")
	} else {
		s.analyticsCache = analyticsCache
	}
	sem, err := semantic.NewManager(conf, db)
	if err != nil {
		log.Warn().Err(err).Msg("semantic manager init failed")
	} else {
		s.semantic = sem
	}
	graph, err := temporalgraph.NewManager(conf, db)
	if err != nil {
		log.Warn().Err(err).Msg("temporal graph manager init failed")
	} else {
		s.graph = graph
	}
	s.loadHookEventsFromDisk()
	s.db.SetMessageHookNotifier(s.pushMessageHookEvent)

	s.digest = digest.New(conf)
	s.digest.SetNotifier(func(d digest.Digest) {
		// 目前仅记录；后续可扩展为 SSE/MCP 通知。
		log.Info().Str("id", d.ID).Int("events", d.EventCount).Msg("digest generated (http)")
	})

	s.initMCPServer()
	s.initRouter()
	return s
}

func (s *Service) Start() error {

	s.server = &http.Server{
		Addr:    s.conf.GetHTTPAddr(),
		Handler: s.router,
	}

	go func() {
		// Handle error from Run
		if err := s.server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Err(err).Msg("Failed to start HTTP server")
		}
	}()
	s.startSemanticIncrementalWatcher()
	s.startDigestService()

	log.Info().Msg("Starting HTTP server on " + s.conf.GetHTTPAddr())

	return nil
}

func (s *Service) ListenAndServe() error {

	s.server = &http.Server{
		Addr:    s.conf.GetHTTPAddr(),
		Handler: s.router,
	}
	s.startSemanticIncrementalWatcher()
	s.startDigestService()

	log.Info().Msg("Starting HTTP server on " + s.conf.GetHTTPAddr())
	return s.server.ListenAndServe()
}

// startDigestService 启动定时/阈值摘要服务；重复调用是幂等的。
func (s *Service) startDigestService() {
	if s.digest == nil {
		return
	}
	if !s.conf.GetDigestConfig().Enabled {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.digestCancel = cancel
	go s.digest.Run(ctx)
	log.Info().Msg("digest service started")
}

func (s *Service) stopDigestService() {
	if s.digestCancel != nil {
		s.digestCancel()
		s.digestCancel = nil
	}
}

func (s *Service) Stop() error {

	if s.server == nil {
		return nil
	}
	if s.semantic != nil {
		_ = s.semantic.Close()
	}
	if s.graph != nil {
		_ = s.graph.Close()
	}
	if s.analyticsCache != nil {
		_ = s.analyticsCache.Close()
	}
	s.stopSemanticIncrementalWatcher()
	s.stopDigestService()

	// 使用超时上下文优雅关闭
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := s.server.Shutdown(ctx); err != nil {
		log.Debug().Err(err).Msg("Failed to shutdown HTTP server")
		return nil
	}

	log.Info().Msg("HTTP server stopped")
	return nil
}

func (s *Service) startSemanticIncrementalWatcher() {
	if s.semantic == nil || s.db == nil {
		return
	}
	s.semanticWatchMu.Lock()
	defer s.semanticWatchMu.Unlock()
	if s.semanticWatchCancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.semanticWatchCancel = cancel
	go s.runSemanticIncrementalWatcher(ctx)
}

func (s *Service) stopSemanticIncrementalWatcher() {
	s.semanticWatchMu.Lock()
	defer s.semanticWatchMu.Unlock()
	if s.semanticWatchCancel != nil {
		s.semanticWatchCancel()
		s.semanticWatchCancel = nil
	}
}

func (s *Service) runSemanticIncrementalWatcher(ctx context.Context) {
	const pollEvery = 3 * time.Second
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()

	tryIncremental := func() {
		cfg := s.conf.GetSemanticConfig()
		if cfg == nil || !cfg.Enabled || !cfg.RealtimeIndex {
			return
		}
		if s.semantic == nil || s.db == nil {
			return
		}
		sessions, err := s.db.GetSessions("", 200, 0)
		if err != nil || sessions == nil || len(sessions.Items) == 0 {
			return
		}
		latest := 0
		for _, item := range sessions.Items {
			if item == nil {
				continue
			}
			if item.NOrder > latest {
				latest = item.NOrder
			}
		}
		if latest <= 0 {
			return
		}
		// 首轮仅建立基线，避免启动时重复触发。
		if s.semanticLastSessionN <= 0 {
			s.semanticLastSessionN = latest
			return
		}
		if latest <= s.semanticLastSessionN {
			return
		}
		s.semanticLastSessionN = latest

		runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		if err := s.semantic.Incremental(runCtx); err != nil {
			log.Debug().Err(err).Msg("semantic auto incremental failed")
		}
	}

	// 启动后主动跑一次增量，补齐服务关闭期间产生的消息。
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	if err := s.semantic.Incremental(runCtx); err != nil {
		log.Debug().Err(err).Msg("semantic startup incremental failed")
	}
	cancel()
	tryIncremental()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			tryIncremental()
		}
	}
}

func (s *Service) GetRouter() *gin.Engine {
	return s.router
}

func (s *Service) pushMessageHookEvent(evt messagehook.Event) {
	s.appendHookEvent(evt)
	s.saveHookEventsToDisk()
	s.broadcastHookEvent(evt)
	s.feedDigestEvent(evt)
	if eventHasDeliveryTarget(evt, "mcp") {
		params := map[string]any{}
		raw, err := json.Marshal(evt)
		if err == nil {
			_ = json.Unmarshal(raw, &params)
		}
		if len(params) == 0 {
			params = map[string]any{
				"created_at":  evt.CreatedAt,
				"keyword":     evt.Keyword,
				"talker":      evt.Talker,
				"trigger_seq": evt.TriggerSeq,
			}
		}
		s.mcpServer.SendNotificationToAllClients("notifications/chatlog/keyword_hit", params)
	}
}

// feedDigestEvent 将 hook 事件转发给 digest 服务，供后续定时/阈值摘要消费。
func (s *Service) feedDigestEvent(evt messagehook.Event) {
	if s.digest == nil {
		return
	}
	de := digest.Event{
		CreatedAt:      evt.CreatedAt,
		RuleType:       evt.RuleType,
		RuleLabel:      evt.RuleLabel,
		Keyword:        evt.Keyword,
		Talker:         evt.Talker,
		TalkerName:     evt.TalkerName,
		Sender:         evt.Sender,
		SenderName:     evt.SenderName,
		TriggerSeq:     evt.TriggerSeq,
		TriggerTime:    evt.TriggerTime,
		TriggerContent: evt.TriggerContent,
		Importance:     evt.Importance,
		ImportanceLabel: evt.ImportanceLabel,
	}
	if len(evt.MatchedRules) > 0 {
		de.MatchedRules = make([]digest.RuleHit, 0, len(evt.MatchedRules))
		for _, r := range evt.MatchedRules {
			de.MatchedRules = append(de.MatchedRules, digest.RuleHit{
				Rule:    r.Rule,
				Label:   r.Label,
				Level:   r.Level,
				Excerpt: r.Excerpt,
			})
		}
	}
	s.digest.AddEvents(de)
}

func eventHasDeliveryTarget(evt messagehook.Event, target string) bool {
	target = strings.TrimSpace(strings.ToLower(target))
	if target == "" {
		return false
	}
	for _, item := range evt.Deliveries {
		if strings.TrimSpace(strings.ToLower(item.Target)) == target {
			return true
		}
	}
	return false
}

func (s *Service) appendHookEvent(evt messagehook.Event) {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	s.hookEventCount++
	s.hookLastEventAt = time.Now().Format(time.RFC3339)
	s.hookEvents = append(s.hookEvents, evt)
	if len(s.hookEvents) > 200 {
		s.hookEvents = s.hookEvents[len(s.hookEvents)-200:]
	}
}

func (s *Service) clearHookEvents() int {
	s.hookMu.Lock()
	defer s.hookMu.Unlock()
	n := len(s.hookEvents)
	s.hookEvents = s.hookEvents[:0]
	s.hookEventCount = 0
	s.hookLastEventAt = ""
	return n
}

func (s *Service) broadcastHookEvent(evt messagehook.Event) {
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	for ch := range s.hookSubscribers {
		select {
		case ch <- evt:
		default:
		}
	}
}

func (s *Service) addHookSubscriber() chan messagehook.Event {
	ch := make(chan messagehook.Event, 32)
	s.hookMu.Lock()
	s.hookSubscribers[ch] = struct{}{}
	s.hookMu.Unlock()
	return ch
}

func (s *Service) removeHookSubscriber(ch chan messagehook.Event) {
	s.hookMu.Lock()
	delete(s.hookSubscribers, ch)
	s.hookMu.Unlock()
	close(ch)
}

func (s *Service) getHookStats() (eventCount int64, lastEventAt string, subscribers int) {
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	return s.hookEventCount, s.hookLastEventAt, len(s.hookSubscribers)
}

func (s *Service) getRecentHookEvents(limit int) []messagehook.Event {
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	s.hookMu.RLock()
	defer s.hookMu.RUnlock()
	if len(s.hookEvents) == 0 {
		return []messagehook.Event{}
	}
	start := len(s.hookEvents) - limit
	if start < 0 {
		start = 0
	}
	out := make([]messagehook.Event, 0, len(s.hookEvents)-start)
	for i := len(s.hookEvents) - 1; i >= start; i-- {
		out = append(out, s.hookEvents[i])
	}
	return out
}

func (s *Service) getStatsCache(key string) (gin.H, bool) {
	if strings.TrimSpace(key) == "" {
		s.recordMemoryCacheAccess("stats", false)
		return nil, false
	}
	now := time.Now()
	s.statsCacheMu.RLock()
	entry, ok := s.statsCache[key]
	s.statsCacheMu.RUnlock()
	if !ok || now.After(entry.ExpiresAt) {
		s.recordMemoryCacheAccess("stats", false)
		return nil, false
	}
	s.recordMemoryCacheAccess("stats", true)
	return cloneStatsPayload(entry.Payload), true
}

func (s *Service) setStatsCache(key string, payload gin.H, ttl time.Duration) {
	if strings.TrimSpace(key) == "" || payload == nil {
		return
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	now := time.Now()
	expireAt := now.Add(ttl)

	s.statsCacheMu.Lock()
	defer s.statsCacheMu.Unlock()
	for k, item := range s.statsCache {
		if now.After(item.ExpiresAt) {
			delete(s.statsCache, k)
		}
	}
	s.statsCache[key] = statsCacheEntry{
		Payload:   cloneStatsPayload(payload),
		ExpiresAt: expireAt,
	}
}

func (s *Service) getDashboardSummaryCache(key string) (dashboardSummaryCacheEntry, bool) {
	if strings.TrimSpace(key) == "" {
		s.recordMemoryCacheAccess("summary", false)
		return dashboardSummaryCacheEntry{}, false
	}
	s.summaryCacheMu.RLock()
	entry, ok := s.summaryCache[key]
	s.summaryCacheMu.RUnlock()
	if !ok || strings.TrimSpace(entry.Summary) == "" {
		s.recordMemoryCacheAccess("summary", false)
		return dashboardSummaryCacheEntry{}, false
	}
	s.recordMemoryCacheAccess("summary", true)
	return entry, true
}

func (s *Service) setDashboardSummaryCache(key, summary string) {
	if strings.TrimSpace(key) == "" || strings.TrimSpace(summary) == "" {
		return
	}
	s.summaryCacheMu.Lock()
	defer s.summaryCacheMu.Unlock()
	if len(s.summaryCache) > 128 {
		type cacheKeyTime struct {
			Key string
			At  time.Time
		}
		items := make([]cacheKeyTime, 0, len(s.summaryCache))
		for k, item := range s.summaryCache {
			items = append(items, cacheKeyTime{Key: k, At: item.CachedAt})
		}
		sort.Slice(items, func(i, j int) bool { return items[i].At.Before(items[j].At) })
		for i := 0; i < len(items)-96; i++ {
			delete(s.summaryCache, items[i].Key)
		}
	}
	s.summaryCache[key] = dashboardSummaryCacheEntry{
		Summary:  summary,
		CachedAt: time.Now(),
	}
}

func (s *Service) registerDashboardSummaryJob(job *dashboardSummaryJob) (*dashboardSummaryJob, bool) {
	if s == nil || job == nil {
		return job, false
	}
	now := time.Now()
	s.summaryJobsMu.Lock()
	defer s.summaryJobsMu.Unlock()
	if s.summaryJobs == nil {
		s.summaryJobs = map[string]*dashboardSummaryJob{}
	}
	if s.summaryJobsByCacheKey == nil {
		s.summaryJobsByCacheKey = map[string]string{}
	}
	s.cleanupDashboardSummaryJobsLocked(now)
	if existingID := s.summaryJobsByCacheKey[job.CacheKey]; existingID != "" {
		if existing := s.summaryJobs[existingID]; existing != nil && dashboardSummaryJobInFlight(existing.Status) {
			return existing, true
		}
	}
	if strings.TrimSpace(job.ID) == "" {
		s.summaryJobSeq++
		job.ID = fmt.Sprintf("summary-%d-%d", now.UnixNano(), s.summaryJobSeq)
	}
	if job.CreatedAt.IsZero() {
		job.CreatedAt = now
	}
	if job.UpdatedAt.IsZero() {
		job.UpdatedAt = now
	}
	if strings.TrimSpace(job.Status) == "" {
		job.Status = dashboardSummaryStatusQueued
	}
	s.summaryJobs[job.ID] = job
	if strings.TrimSpace(job.CacheKey) != "" && dashboardSummaryJobInFlight(job.Status) {
		s.summaryJobsByCacheKey[job.CacheKey] = job.ID
	}
	return job, false
}

func (s *Service) getDashboardSummaryJob(id string) (*dashboardSummaryJob, bool) {
	if s == nil || strings.TrimSpace(id) == "" {
		return nil, false
	}
	s.summaryJobsMu.Lock()
	defer s.summaryJobsMu.Unlock()
	s.cleanupDashboardSummaryJobsLocked(time.Now())
	job, ok := s.summaryJobs[id]
	return job, ok
}

func (s *Service) updateDashboardSummaryJob(id string, update func(*dashboardSummaryJob)) {
	if s == nil || strings.TrimSpace(id) == "" || update == nil {
		return
	}
	s.summaryJobsMu.Lock()
	defer s.summaryJobsMu.Unlock()
	job := s.summaryJobs[id]
	if job == nil {
		return
	}
	prevStatus := job.Status
	update(job)
	job.UpdatedAt = time.Now()
	if dashboardSummaryJobInFlight(prevStatus) && !dashboardSummaryJobInFlight(job.Status) {
		if s.summaryJobsByCacheKey != nil && s.summaryJobsByCacheKey[job.CacheKey] == id {
			delete(s.summaryJobsByCacheKey, job.CacheKey)
		}
	}
	if dashboardSummaryJobInFlight(job.Status) && strings.TrimSpace(job.CacheKey) != "" {
		if s.summaryJobsByCacheKey == nil {
			s.summaryJobsByCacheKey = map[string]string{}
		}
		s.summaryJobsByCacheKey[job.CacheKey] = id
	}
}

func (s *Service) cleanupDashboardSummaryJobsLocked(now time.Time) {
	if s == nil || len(s.summaryJobs) == 0 {
		return
	}
	type jobAge struct {
		ID        string
		UpdatedAt time.Time
	}
	items := make([]jobAge, 0, len(s.summaryJobs))
	for id, job := range s.summaryJobs {
		if job == nil {
			delete(s.summaryJobs, id)
			continue
		}
		if !dashboardSummaryJobInFlight(job.Status) && now.Sub(job.UpdatedAt) > dashboardSummaryJobTTL {
			delete(s.summaryJobs, id)
			if s.summaryJobsByCacheKey != nil && s.summaryJobsByCacheKey[job.CacheKey] == id {
				delete(s.summaryJobsByCacheKey, job.CacheKey)
			}
			continue
		}
		items = append(items, jobAge{ID: id, UpdatedAt: job.UpdatedAt})
	}
	if len(s.summaryJobs) <= dashboardSummaryJobMaxKeep {
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.Before(items[j].UpdatedAt) })
	for _, item := range items {
		if len(s.summaryJobs) <= dashboardSummaryJobMaxKeep {
			break
		}
		job := s.summaryJobs[item.ID]
		if job != nil && dashboardSummaryJobInFlight(job.Status) {
			continue
		}
		delete(s.summaryJobs, item.ID)
		if job != nil && s.summaryJobsByCacheKey != nil && s.summaryJobsByCacheKey[job.CacheKey] == item.ID {
			delete(s.summaryJobsByCacheKey, job.CacheKey)
		}
	}
}

func (s *Service) clearDashboardSummaryJobHistory() int {
	if s == nil {
		return 0
	}
	s.summaryJobsMu.Lock()
	defer s.summaryJobsMu.Unlock()
	deleted := 0
	for id, job := range s.summaryJobs {
		if job != nil && dashboardSummaryJobInFlight(job.Status) {
			continue
		}
		if job != nil && s.summaryJobsByCacheKey != nil && s.summaryJobsByCacheKey[job.CacheKey] == id {
			delete(s.summaryJobsByCacheKey, job.CacheKey)
		}
		delete(s.summaryJobs, id)
		deleted++
	}
	for key, id := range s.summaryJobsByCacheKey {
		if _, ok := s.summaryJobs[id]; !ok {
			delete(s.summaryJobsByCacheKey, key)
		}
	}
	return deleted
}

func dashboardSummaryJobInFlight(status string) bool {
	switch strings.TrimSpace(status) {
	case dashboardSummaryStatusQueued, dashboardSummaryStatusRunning:
		return true
	default:
		return false
	}
}

func dashboardSummaryJobTerminal(status string) bool {
	switch strings.TrimSpace(status) {
	case dashboardSummaryStatusCompleted, dashboardSummaryStatusFailed, dashboardSummaryStatusCached:
		return true
	default:
		return false
	}
}

func dashboardSummaryJobResponse(job *dashboardSummaryJob) gin.H {
	if job == nil {
		return gin.H{}
	}
	payload := cloneStatsPayload(job.BasePayload)
	if payload == nil {
		payload = gin.H{}
	}
	payload["job_id"] = job.ID
	payload["cache_key"] = job.CacheKey
	payload["status"] = job.Status
	payload["poll_after_ms"] = dashboardSummaryPollAfterMS(job.Status)
	payload["summary"] = job.Summary
	payload["summary_error"] = job.SummaryError
	payload["summary_error_kind"] = job.SummaryErrorKind
	payload["summary_error_message"] = job.SummaryErrorMessage
	payload["summary_cached"] = job.Status == dashboardSummaryStatusCached || job.PersistentCacheHit
	if job.FinishedAt.IsZero() {
		payload["summary_cached_at"] = ""
	} else {
		payload["summary_cached_at"] = job.FinishedAt.Format(time.RFC3339)
	}
	payload["created_at"] = job.CreatedAt.Format(time.RFC3339)
	payload["updated_at"] = job.UpdatedAt.Format(time.RFC3339)
	if !job.StartedAt.IsZero() {
		payload["started_at"] = job.StartedAt.Format(time.RFC3339)
	}
	if !job.FinishedAt.IsZero() {
		payload["finished_at"] = job.FinishedAt.Format(time.RFC3339)
	}
	diagnostics := cloneStatsPayload(job.Diagnostics)
	if diagnostics == nil {
		diagnostics = gin.H{}
	}
	if !job.StartedAt.IsZero() && !job.FinishedAt.IsZero() {
		diagnostics["duration_ms"] = job.FinishedAt.Sub(job.StartedAt).Milliseconds()
	}
	payload["diagnostics"] = diagnostics
	return payload
}

func dashboardSummaryPollAfterMS(status string) int {
	switch strings.TrimSpace(status) {
	case dashboardSummaryStatusQueued:
		return 1000
	case dashboardSummaryStatusRunning:
		return 1500
	default:
		return 0
	}
}

func cloneStatsPayload(in gin.H) gin.H {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		out := make(gin.H, len(in))
		for k, v := range in {
			out[k] = v
		}
		return out
	}
	var out gin.H
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(gin.H, len(in))
		for k, v := range in {
			out[k] = v
		}
	}
	return out
}

func (s *Service) hookEventsStorePath() string {
	base := strings.TrimSpace(s.conf.GetDataDir())
	if base == "" {
		base = strings.TrimSpace(s.conf.GetWorkDir())
	}
	if base == "" {
		return ""
	}
	return filepath.Join(base, "chatlog_hook_events.json")
}

func (s *Service) loadHookEventsFromDisk() {
	path := s.hookEventsStorePath()
	if path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var events []messagehook.Event
	if err := json.Unmarshal(data, &events); err != nil {
		log.Warn().Err(err).Str("path", path).Msg("load hook events failed")
		return
	}
	if len(events) > 200 {
		events = events[len(events)-200:]
	}
	s.hookMu.Lock()
	s.hookEvents = events
	s.hookEventCount = int64(len(events))
	if len(events) > 0 {
		s.hookLastEventAt = strings.TrimSpace(events[len(events)-1].CreatedAt)
	}
	s.hookMu.Unlock()
}

func (s *Service) saveHookEventsToDisk() {
	path := s.hookEventsStorePath()
	if path == "" {
		return
	}
	s.hookMu.RLock()
	events := make([]messagehook.Event, len(s.hookEvents))
	copy(events, s.hookEvents)
	s.hookMu.RUnlock()

	data, err := json.Marshal(events)
	if err != nil {
		log.Warn().Err(err).Msg("marshal hook events failed")
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		log.Warn().Err(err).Str("path", path).Msg("create hook events dir failed")
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		log.Warn().Err(err).Str("path", tmp).Msg("write hook events temp file failed")
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Warn().Err(err).Str("path", path).Msg("save hook events failed")
	}
}
