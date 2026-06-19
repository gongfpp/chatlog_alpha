package http

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	_ "github.com/mattn/go-sqlite3"
	"github.com/rs/zerolog/log"
)

type analyticsCache struct {
	mu     sync.Mutex
	path   string
	db     *sql.DB
	hits   int64
	misses int64
}

func newAnalyticsCache(conf Config) (*analyticsCache, error) {
	base := ""
	if conf != nil {
		base = strings.TrimSpace(conf.GetWorkDir())
		if base == "" {
			base = strings.TrimSpace(conf.GetDataDir())
		}
	}
	if base == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil {
			base = filepath.Join(cacheDir, "chatlog")
		}
	}
	if base == "" {
		return nil, nil
	}
	return newAnalyticsCacheInDir(base)
}

func newAnalyticsCacheInDir(base string) (*analyticsCache, error) {
	base = strings.TrimSpace(base)
	if base == "" {
		return nil, nil
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return nil, err
	}
	path := filepath.Join(base, "analytics_cache.db")
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	cache := &analyticsCache{path: path, db: db}
	if err := cache.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return cache, nil
}

func (c *analyticsCache) initSchema() error {
	if c == nil || c.db == nil {
		return nil
	}
	schema := `
CREATE TABLE IF NOT EXISTS daily_talker_stats (
	talker TEXT NOT NULL,
	stat_date TEXT NOT NULL,
	total INTEGER NOT NULL DEFAULT 0,
	sent_count INTEGER NOT NULL DEFAULT 0,
	received_count INTEGER NOT NULL DEFAULT 0,
	active_senders INTEGER NOT NULL DEFAULT 0,
	first_message_time INTEGER NOT NULL DEFAULT 0,
	last_message_time INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (talker, stat_date)
);
CREATE TABLE IF NOT EXISTS hourly_talker_stats (
	talker TEXT NOT NULL,
	stat_date TEXT NOT NULL,
	hour INTEGER NOT NULL,
	total INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (talker, stat_date, hour)
);
CREATE TABLE IF NOT EXISTS talker_sender_stats (
	talker TEXT NOT NULL,
	stat_date TEXT NOT NULL,
	sender TEXT NOT NULL,
	total INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (talker, stat_date, sender)
);
CREATE TABLE IF NOT EXISTS message_type_stats (
	talker TEXT NOT NULL,
	stat_date TEXT NOT NULL,
	message_type TEXT NOT NULL,
	total INTEGER NOT NULL DEFAULT 0,
	updated_at INTEGER NOT NULL,
	PRIMARY KEY (talker, stat_date, message_type)
);
CREATE TABLE IF NOT EXISTS dashboard_overview_cache (
	cache_key TEXT PRIMARY KEY,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS dashboard_summary_cache (
	cache_key TEXT PRIMARY KEY,
	payload_json TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	model TEXT NOT NULL DEFAULT '',
	prompt_version TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_daily_talker_stats_date ON daily_talker_stats(stat_date);
CREATE INDEX IF NOT EXISTS idx_hourly_talker_stats_date ON hourly_talker_stats(stat_date);
CREATE INDEX IF NOT EXISTS idx_talker_sender_stats_date ON talker_sender_stats(stat_date);
CREATE INDEX IF NOT EXISTS idx_message_type_stats_date ON message_type_stats(stat_date);
CREATE INDEX IF NOT EXISTS idx_dashboard_overview_cache_expires ON dashboard_overview_cache(expires_at);
CREATE INDEX IF NOT EXISTS idx_dashboard_summary_cache_expires ON dashboard_summary_cache(expires_at);
`
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.db.Exec(schema)
	return err
}

func (c *analyticsCache) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}

func (c *analyticsCache) setTalkerStats(statDate string, items []statsResponse) {
	if c == nil || c.db == nil || strings.TrimSpace(statDate) == "" || len(items) == 0 {
		return
	}
	now := time.Now().Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	tx, err := c.db.Begin()
	if err != nil {
		log.Debug().Err(err).Msg("analytics stats cache begin failed")
		return
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	for _, item := range items {
		talker := strings.TrimSpace(item.UserName)
		if talker == "" {
			talker = strings.TrimSpace(item.Chat)
		}
		if talker == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO daily_talker_stats
(talker, stat_date, total, sent_count, received_count, active_senders, first_message_time, last_message_time, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			talker, statDate, item.Total, item.SentCount, item.ReceivedCount, item.ActiveSenders, item.FirstMessageTime, item.LastMessageTime, now,
		); err != nil {
			log.Debug().Err(err).Str("talker", talker).Msg("analytics daily stats cache write failed")
			continue
		}
		_, _ = tx.Exec("DELETE FROM hourly_talker_stats WHERE talker = ? AND stat_date = ?", talker, statDate)
		for _, hour := range item.ByHour {
			_, _ = tx.Exec(`INSERT OR REPLACE INTO hourly_talker_stats(talker, stat_date, hour, total, updated_at)
VALUES (?, ?, ?, ?, ?)`, talker, statDate, hour.Hour, hour.Count, now)
		}
		_, _ = tx.Exec("DELETE FROM talker_sender_stats WHERE talker = ? AND stat_date = ?", talker, statDate)
		for _, sender := range item.TopSenders {
			senderKey := strings.TrimSpace(sender.SenderID)
			if senderKey == "" {
				senderKey = strings.TrimSpace(sender.Sender)
			}
			if senderKey == "" {
				continue
			}
			_, _ = tx.Exec(`INSERT OR REPLACE INTO talker_sender_stats(talker, stat_date, sender, total, updated_at)
VALUES (?, ?, ?, ?, ?)`, talker, statDate, senderKey, sender.Count, now)
		}
		_, _ = tx.Exec("DELETE FROM message_type_stats WHERE talker = ? AND stat_date = ?", talker, statDate)
		for _, msgType := range item.ByType {
			typeKey := strings.TrimSpace(msgType.Type)
			if typeKey == "" {
				continue
			}
			_, _ = tx.Exec(`INSERT OR REPLACE INTO message_type_stats(talker, stat_date, message_type, total, updated_at)
VALUES (?, ?, ?, ?, ?)`, talker, statDate, typeKey, msgType.Count, now)
		}
	}
	if err := tx.Commit(); err != nil {
		log.Debug().Err(err).Msg("analytics stats cache commit failed")
		return
	}
	committed = true
}

func (c *analyticsCache) getOverview(key string) (gin.H, bool) {
	if c == nil || c.db == nil || strings.TrimSpace(key) == "" {
		return nil, false
	}
	now := time.Now().Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	var payloadJSON string
	var expiresAt int64
	err := c.db.QueryRow(
		"SELECT payload_json, expires_at FROM dashboard_overview_cache WHERE cache_key = ?",
		key,
	).Scan(&payloadJSON, &expiresAt)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Debug().Err(err).Msg("analytics overview cache read failed")
		}
		c.recordAccess(false)
		return nil, false
	}
	if expiresAt <= now {
		_, _ = c.db.Exec("DELETE FROM dashboard_overview_cache WHERE cache_key = ?", key)
		c.recordAccess(false)
		return nil, false
	}
	var payload gin.H
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		log.Debug().Err(err).Msg("analytics overview cache decode failed")
		c.recordAccess(false)
		return nil, false
	}
	c.recordAccess(true)
	return cloneStatsPayload(payload), true
}

func (c *analyticsCache) setOverview(key string, payload gin.H, ttl time.Duration) {
	if c == nil || c.db == nil || strings.TrimSpace(key) == "" || payload == nil {
		return
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	now := time.Now()
	payloadJSON, err := json.Marshal(cloneStatsPayload(payload))
	if err != nil {
		log.Debug().Err(err).Msg("analytics overview cache encode failed")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.db.Exec("DELETE FROM dashboard_overview_cache WHERE expires_at <= ?", now.Unix())
	if _, err := c.db.Exec(
		`INSERT OR REPLACE INTO dashboard_overview_cache(cache_key, payload_json, created_at, expires_at)
VALUES (?, ?, ?, ?)`,
		key,
		string(payloadJSON),
		now.Unix(),
		now.Add(ttl).Unix(),
	); err != nil {
		log.Debug().Err(err).Msg("analytics overview cache write failed")
	}
}

func (c *analyticsCache) getDashboardSummary(key string) (gin.H, bool) {
	if c == nil || c.db == nil || strings.TrimSpace(key) == "" {
		return nil, false
	}
	now := time.Now().Unix()
	c.mu.Lock()
	defer c.mu.Unlock()
	var payloadJSON string
	var expiresAt int64
	err := c.db.QueryRow(
		"SELECT payload_json, expires_at FROM dashboard_summary_cache WHERE cache_key = ?",
		key,
	).Scan(&payloadJSON, &expiresAt)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Debug().Err(err).Msg("analytics dashboard summary cache read failed")
		}
		c.recordAccess(false)
		return nil, false
	}
	if expiresAt <= now {
		_, _ = c.db.Exec("DELETE FROM dashboard_summary_cache WHERE cache_key = ?", key)
		c.recordAccess(false)
		return nil, false
	}
	var payload gin.H
	if err := json.Unmarshal([]byte(payloadJSON), &payload); err != nil {
		log.Debug().Err(err).Msg("analytics dashboard summary cache decode failed")
		c.recordAccess(false)
		return nil, false
	}
	c.recordAccess(true)
	return cloneStatsPayload(payload), true
}

func (c *analyticsCache) setDashboardSummary(key string, payload gin.H, model, promptVersion string, ttl time.Duration) {
	if c == nil || c.db == nil || strings.TrimSpace(key) == "" || payload == nil {
		return
	}
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	now := time.Now()
	payloadJSON, err := json.Marshal(cloneStatsPayload(payload))
	if err != nil {
		log.Debug().Err(err).Msg("analytics dashboard summary cache encode failed")
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, _ = c.db.Exec("DELETE FROM dashboard_summary_cache WHERE expires_at <= ?", now.Unix())
	if _, err := c.db.Exec(
		`INSERT OR REPLACE INTO dashboard_summary_cache(cache_key, payload_json, created_at, expires_at, model, prompt_version)
VALUES (?, ?, ?, ?, ?, ?)`,
		key,
		string(payloadJSON),
		now.Unix(),
		now.Add(ttl).Unix(),
		strings.TrimSpace(model),
		strings.TrimSpace(promptVersion),
	); err != nil {
		log.Debug().Err(err).Msg("analytics dashboard summary cache write failed")
	}
}
