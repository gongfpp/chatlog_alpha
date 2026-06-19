package database

import (
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	defaultQuerySlowThreshold = 800 * time.Millisecond
	defaultQueryRecordLimit   = 80
)

type QueryObservation struct {
	ID              int64  `json:"id"`
	Operation       string `json:"operation"`
	Source          string `json:"source"`
	Query           string `json:"query,omitempty"`
	Talker          string `json:"talker,omitempty"`
	TalkerCount     int    `json:"talker_count,omitempty"`
	Sender          string `json:"sender,omitempty"`
	Keyword         string `json:"keyword,omitempty"`
	WindowStart     string `json:"window_start,omitempty"`
	WindowEnd       string `json:"window_end,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	Offset          int    `json:"offset,omitempty"`
	Rows            int    `json:"rows"`
	ScannedMessages int64  `json:"scanned_messages,omitempty"`
	DurationMS      int64  `json:"duration_ms"`
	Slow            bool   `json:"slow"`
	Error           string `json:"error,omitempty"`
	CreatedAt       string `json:"created_at"`
}

type QueryObservabilitySnapshot struct {
	Enabled         bool               `json:"enabled"`
	SlowThresholdMS int64              `json:"slow_threshold_ms"`
	TotalCount      int64              `json:"total_count"`
	SlowCount       int64              `json:"slow_count"`
	ErrorCount      int64              `json:"error_count"`
	Recent          []QueryObservation `json:"recent"`
	Slow            []QueryObservation `json:"slow"`
}

type queryRecorder struct {
	mu        sync.Mutex
	threshold time.Duration
	max       int
	nextID    int64
	total     int64
	slow      int64
	errors    int64
	recent    []QueryObservation
	slowItems []QueryObservation
}

func newQueryRecorder(threshold time.Duration, max int) *queryRecorder {
	if threshold <= 0 {
		threshold = defaultQuerySlowThreshold
	}
	if max <= 0 {
		max = defaultQueryRecordLimit
	}
	return &queryRecorder{threshold: threshold, max: max}
}

func (r *queryRecorder) Record(started time.Time, obs QueryObservation, err error) {
	if r == nil {
		return
	}
	now := time.Now()
	if started.IsZero() {
		started = now
	}
	duration := now.Sub(started)
	if duration < 0 {
		duration = 0
	}
	obs.DurationMS = duration.Milliseconds()
	if obs.DurationMS <= 0 && duration > 0 {
		obs.DurationMS = 1
	}
	obs.Slow = duration >= r.threshold
	obs.CreatedAt = now.Format(time.RFC3339)
	obs.Operation = strings.TrimSpace(obs.Operation)
	obs.Source = strings.TrimSpace(obs.Source)
	if obs.Source == "" {
		obs.Source = findDatabaseCaller()
	}
	obs.Query = compactQueryText(obs.Query)
	obs.Talker = strings.TrimSpace(obs.Talker)
	obs.Sender = strings.TrimSpace(obs.Sender)
	obs.Keyword = strings.TrimSpace(obs.Keyword)
	if err != nil {
		obs.Error = err.Error()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	r.total++
	obs.ID = r.nextID
	if obs.Slow {
		r.slow++
	}
	if strings.TrimSpace(obs.Error) != "" {
		r.errors++
	}
	r.recent = prependCapped(r.recent, obs, r.max)
	if obs.Slow || obs.Error != "" {
		r.slowItems = prependCapped(r.slowItems, obs, r.max)
	}
}

func (r *queryRecorder) Snapshot() QueryObservabilitySnapshot {
	if r == nil {
		return QueryObservabilitySnapshot{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return QueryObservabilitySnapshot{
		Enabled:         true,
		SlowThresholdMS: r.threshold.Milliseconds(),
		TotalCount:      r.total,
		SlowCount:       r.slow,
		ErrorCount:      r.errors,
		Recent:          cloneObservations(r.recent),
		Slow:            cloneObservations(r.slowItems),
	}
}

func (r *queryRecorder) Reset() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	deleted := int(r.total)
	r.nextID = 0
	r.total = 0
	r.slow = 0
	r.errors = 0
	r.recent = nil
	r.slowItems = nil
	return deleted
}

func prependCapped(items []QueryObservation, item QueryObservation, max int) []QueryObservation {
	if max <= 0 {
		max = defaultQueryRecordLimit
	}
	items = append([]QueryObservation{item}, items...)
	if len(items) > max {
		items = items[:max]
	}
	return items
}

func cloneObservations(items []QueryObservation) []QueryObservation {
	if len(items) == 0 {
		return []QueryObservation{}
	}
	out := make([]QueryObservation, len(items))
	copy(out, items)
	return out
}

func compactQueryText(query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	query = strings.Join(strings.Fields(query), " ")
	const maxRunes = 500
	runes := []rune(query)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return query
}

func formatObservationTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func countCSV(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n := 0
	for _, part := range strings.Split(raw, ",") {
		if strings.TrimSpace(part) != "" {
			n++
		}
	}
	return n
}

func findDatabaseCaller() string {
	var pcs [24]uintptr
	n := runtime.Callers(4, pcs[:])
	for i := 0; i < n; i++ {
		fn := runtime.FuncForPC(pcs[i])
		if fn == nil {
			continue
		}
		name := fn.Name()
		if shouldSkipDatabaseCaller(name) {
			continue
		}
		return shortenFuncName(name)
	}
	return "unknown"
}

func shouldSkipDatabaseCaller(name string) bool {
	return strings.Contains(name, "/internal/chatlog/database.") ||
		strings.Contains(name, "/internal/wechatdb.") ||
		strings.Contains(name, "/internal/wechatdb/")
}

func shortenFuncName(name string) string {
	if idx := strings.Index(name, "/internal/"); idx >= 0 {
		return name[idx+len("/internal/"):]
	}
	return name
}
