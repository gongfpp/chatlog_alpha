package http

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

type cacheGovernanceStatus struct {
	MemoryStatsCount    int                  `json:"memory_stats_count"`
	MemorySummaryCount  int                  `json:"memory_summary_count"`
	MemoryStatsHits     int64                `json:"memory_stats_hits"`
	MemoryStatsMisses   int64                `json:"memory_stats_misses"`
	MemorySummaryHits   int64                `json:"memory_summary_hits"`
	MemorySummaryMisses int64                `json:"memory_summary_misses"`
	PersistentEnabled   bool                 `json:"persistent_enabled"`
	Persistent          analyticsCacheStatus `json:"persistent"`
}

type cacheClearResult struct {
	Scope         string                `json:"scope"`
	Model         string                `json:"model,omitempty"`
	Deleted       int64                 `json:"deleted"`
	Status        cacheGovernanceStatus `json:"status"`
	PersistentErr string                `json:"persistent_error,omitempty"`
}

type analyticsCacheStatus struct {
	Path           string         `json:"path,omitempty"`
	SizeBytes      int64          `json:"size_bytes"`
	StatsRows      int            `json:"stats_rows"`
	OverviewCount  int            `json:"overview_count"`
	SummaryCount   int            `json:"summary_count"`
	SummaryByModel map[string]int `json:"summary_by_model"`
	Hits           int64          `json:"hits"`
	Misses         int64          `json:"misses"`
}

type analyticsCacheClearOptions struct {
	Scope string
	Model string
}

func (s *Service) CacheGovernanceStatus() cacheGovernanceStatus {
	out := cacheGovernanceStatus{}
	if s == nil {
		return out
	}
	s.statsCacheMu.RLock()
	out.MemoryStatsCount = len(s.statsCache)
	s.statsCacheMu.RUnlock()
	s.summaryCacheMu.RLock()
	out.MemorySummaryCount = len(s.summaryCache)
	s.summaryCacheMu.RUnlock()
	out.MemoryStatsHits = atomic.LoadInt64(&s.statsCacheHits)
	out.MemoryStatsMisses = atomic.LoadInt64(&s.statsCacheMisses)
	out.MemorySummaryHits = atomic.LoadInt64(&s.summaryCacheHits)
	out.MemorySummaryMisses = atomic.LoadInt64(&s.summaryCacheMisses)
	out.PersistentEnabled = s.analyticsCache != nil
	if s.analyticsCache != nil {
		out.Persistent = s.analyticsCache.status()
	}
	return out
}

func (s *Service) cacheGovernanceTaskCenterItem(now string) gin.H {
	status := s.CacheGovernanceStatus()
	state := "ready"
	if !status.PersistentEnabled {
		state = "unavailable"
	}
	message := fmt.Sprintf(
		"memory stats %d, memory summaries %d, persistent summaries %d, cache db %d B",
		status.MemoryStatsCount,
		status.MemorySummaryCount,
		status.Persistent.SummaryCount,
		status.Persistent.SizeBytes,
	)
	return taskCenterItem("cache-governance", "cache_governance", "缓存治理", state, 0, message, "", now, status, []gin.H{
		taskCenterAction("清理内存统计缓存", "POST", "/api/v1/cache/manage/clear?format=json&scope=memory_stats", "clear", true, true, true),
		taskCenterAction("清理内存摘要缓存", "POST", "/api/v1/cache/manage/clear?format=json&scope=memory_summary", "clear", true, true, true),
		taskCenterAction("清理持久摘要缓存", "POST", "/api/v1/cache/manage/clear?format=json&scope=persistent_summary", "clear", true, true, true),
	})
}

func (s *Service) ClearManagedCache(scope, model string) (cacheClearResult, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = "all"
	}
	model = strings.TrimSpace(model)
	result := cacheClearResult{Scope: scope, Model: model}
	if s == nil {
		return result, fmt.Errorf("service unavailable")
	}

	switch scope {
	case "memory_stats":
		result.Deleted += s.clearMemoryStatsCache()
	case "memory_summary":
		result.Deleted += s.clearMemorySummaryCache()
	case "memory_all":
		result.Deleted += s.clearMemoryStatsCache()
		result.Deleted += s.clearMemorySummaryCache()
	case "persistent_overview", "persistent_summary", "persistent_stats", "persistent_all":
		deleted, err := s.clearPersistentCache(scope, model)
		result.Deleted += deleted
		if err != nil {
			result.PersistentErr = err.Error()
		}
	case "all":
		result.Deleted += s.clearMemoryStatsCache()
		result.Deleted += s.clearMemorySummaryCache()
		deleted, err := s.clearPersistentCache("persistent_all", model)
		result.Deleted += deleted
		if err != nil {
			result.PersistentErr = err.Error()
		}
	default:
		return result, fmt.Errorf("unknown cache clear scope: %s", scope)
	}
	result.Status = s.CacheGovernanceStatus()
	return result, nil
}

func (s *Service) clearMemoryStatsCache() int64 {
	s.statsCacheMu.Lock()
	defer s.statsCacheMu.Unlock()
	n := int64(len(s.statsCache))
	s.statsCache = map[string]statsCacheEntry{}
	return n
}

func (s *Service) clearMemorySummaryCache() int64 {
	s.summaryCacheMu.Lock()
	defer s.summaryCacheMu.Unlock()
	n := int64(len(s.summaryCache))
	s.summaryCache = map[string]dashboardSummaryCacheEntry{}
	return n
}

func (s *Service) clearPersistentCache(scope, model string) (int64, error) {
	if s == nil || s.analyticsCache == nil {
		return 0, nil
	}
	return s.analyticsCache.clear(analyticsCacheClearOptions{Scope: scope, Model: model})
}

func (s *Service) recordMemoryCacheAccess(kind string, hit bool) {
	if s == nil {
		return
	}
	switch kind {
	case "stats":
		if hit {
			atomic.AddInt64(&s.statsCacheHits, 1)
		} else {
			atomic.AddInt64(&s.statsCacheMisses, 1)
		}
	case "summary":
		if hit {
			atomic.AddInt64(&s.summaryCacheHits, 1)
		} else {
			atomic.AddInt64(&s.summaryCacheMisses, 1)
		}
	}
}

func (c *analyticsCache) status() analyticsCacheStatus {
	out := analyticsCacheStatus{SummaryByModel: map[string]int{}}
	if c == nil || c.db == nil {
		return out
	}
	out.Path = c.path
	if st, err := os.Stat(c.path); err == nil {
		out.SizeBytes = st.Size()
	}
	out.Hits = atomic.LoadInt64(&c.hits)
	out.Misses = atomic.LoadInt64(&c.misses)

	c.mu.Lock()
	defer c.mu.Unlock()
	out.OverviewCount = c.countRowsLocked("dashboard_overview_cache")
	out.SummaryCount = c.countRowsLocked("dashboard_summary_cache")
	out.StatsRows = c.countRowsLocked("daily_talker_stats") +
		c.countRowsLocked("hourly_talker_stats") +
		c.countRowsLocked("talker_sender_stats") +
		c.countRowsLocked("message_type_stats")

	rows, err := c.db.Query("SELECT model, COUNT(*) FROM dashboard_summary_cache GROUP BY model ORDER BY model")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		model := ""
		count := 0
		if err := rows.Scan(&model, &count); err == nil {
			if strings.TrimSpace(model) == "" {
				model = "(empty)"
			}
			out.SummaryByModel[model] = count
		}
	}
	return out
}

func (c *analyticsCache) countRowsLocked(table string) int {
	if c == nil || c.db == nil || strings.TrimSpace(table) == "" {
		return 0
	}
	var n int
	if err := c.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		return 0
	}
	return n
}

func (c *analyticsCache) clear(opts analyticsCacheClearOptions) (int64, error) {
	if c == nil || c.db == nil {
		return 0, nil
	}
	scope := strings.ToLower(strings.TrimSpace(opts.Scope))
	model := strings.TrimSpace(opts.Model)
	if scope == "" {
		scope = "persistent_all"
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	switch scope {
	case "persistent_overview":
		return c.execDeleteLocked("DELETE FROM dashboard_overview_cache")
	case "persistent_summary":
		if model != "" {
			return c.execDeleteLocked("DELETE FROM dashboard_summary_cache WHERE model = ?", model)
		}
		return c.execDeleteLocked("DELETE FROM dashboard_summary_cache")
	case "persistent_stats":
		return c.clearStatsLocked()
	case "persistent_all":
		total, err := c.clearStatsLocked()
		if err != nil {
			return total, err
		}
		n, err := c.execDeleteLocked("DELETE FROM dashboard_overview_cache")
		total += n
		if err != nil {
			return total, err
		}
		n, err = c.execDeleteLocked("DELETE FROM dashboard_summary_cache")
		total += n
		return total, err
	default:
		return 0, fmt.Errorf("unknown analytics cache clear scope: %s", scope)
	}
}

func (c *analyticsCache) clearStatsLocked() (int64, error) {
	total := int64(0)
	for _, stmt := range []string{
		"DELETE FROM daily_talker_stats",
		"DELETE FROM hourly_talker_stats",
		"DELETE FROM talker_sender_stats",
		"DELETE FROM message_type_stats",
	} {
		n, err := c.execDeleteLocked(stmt)
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

func (c *analyticsCache) execDeleteLocked(query string, args ...any) (int64, error) {
	res, err := c.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil && err != sql.ErrNoRows {
		return 0, err
	}
	return n, nil
}

func (c *analyticsCache) recordAccess(hit bool) {
	if c == nil {
		return
	}
	if hit {
		atomic.AddInt64(&c.hits, 1)
		return
	}
	atomic.AddInt64(&c.misses, 1)
}
