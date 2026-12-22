package http

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/sjzar/chatlog/internal/chatlog/digest"
	"github.com/sjzar/chatlog/internal/errors"
)

// GET /api/v1/digest/config
func (s *Service) handleDigestConfigGet(c *gin.Context) {
	cfg := s.conf.GetDigestConfig()
	c.JSON(http.StatusOK, gin.H{
		"enabled":            cfg.Enabled,
		"interval_seconds":   cfg.IntervalSec,
		"msg_threshold":      cfg.MsgLimit,
		"keep_history":       cfg.KeepHistory,
		"max_events":         cfg.MaxEvents,
		"max_topics":         cfg.MaxTopics,
		"max_conclusions":    cfg.MaxConclusions,
		"max_todos":          cfg.MaxTodos,
		"min_importance":     cfg.MinImportance,
		"todo_pattern":       cfg.TodoPattern,
		"topic_words":        splitHookTargets(cfg.TopicWords),
		"topic_words_raw":    cfg.TopicWords,
		"exclude_self":       cfg.ExcludeSelf,
		"digests_file":       s.digest.StorePath(),
	})
}

type digestConfigReq struct {
	Enabled         bool     `json:"enabled"`
	IntervalSec     int      `json:"interval_seconds"`
	MsgThreshold    int      `json:"msg_threshold"`
	KeepHistory     int      `json:"keep_history"`
	MaxEvents       int      `json:"max_events"`
	MaxTopics       int      `json:"max_topics"`
	MaxConclusions  int      `json:"max_conclusions"`
	MaxTodos        int      `json:"max_todos"`
	MinImportance   string   `json:"min_importance"`
	TodoPattern     string   `json:"todo_pattern"`
	TopicWords      string   `json:"topic_words"`
	ExcludeSelf     bool     `json:"exclude_self"`
}

// POST /api/v1/digest/config
func (s *Service) handleDigestConfigSet(c *gin.Context) {
	var req digestConfigReq
	if err := c.ShouldBindJSON(&req); err != nil {
		errors.Err(c, errors.InvalidArg("body"))
		return
	}
	if req.IntervalSec < 0 || req.MsgThreshold < 0 || req.KeepHistory < 0 {
		errors.Err(c, errors.InvalidArg("thresholds"))
		return
	}
	if req.MinImportance != "" {
		if _, ok := validImportanceLabels()[req.MinImportance]; !ok {
			errors.Err(c, errors.InvalidArg("min_importance"))
			return
		}
	}
	cfg := s.conf.GetDigestConfig()
	cfg.Enabled = req.Enabled
	cfg.IntervalSec = req.IntervalSec
	cfg.MsgLimit = req.MsgThreshold
	cfg.KeepHistory = req.KeepHistory
	cfg.MaxEvents = req.MaxEvents
	cfg.MaxTopics = req.MaxTopics
	cfg.MaxConclusions = req.MaxConclusions
	cfg.MaxTodos = req.MaxTodos
	cfg.MinImportance = req.MinImportance
	cfg.TodoPattern = req.TodoPattern
	cfg.TopicWords = req.TopicWords
	cfg.ExcludeSelf = req.ExcludeSelf
	s.conf.SetDigestConfig(cfg)
	s.handleDigestConfigGet(c)
}

// GET /api/v1/digest/status
func (s *Service) handleDigestStatus(c *gin.Context) {
	status := s.digest.Status()
	c.JSON(http.StatusOK, gin.H{
		"enabled":             status.Enabled,
		"interval_seconds":    status.IntervalSeconds,
		"msg_threshold":       status.MsgThreshold,
		"min_importance":      status.MinImportance,
		"min_importance_value": status.MinImportanceValue,
		"keep_history":        status.KeepHistory,
		"pending":             status.Pending,
		"total":               status.Total,
		"last_run_at":         status.LastRunAt,
		"last_id":             status.LastID,
		"last_created_at":     status.LastCreatedAt,
		"digests_file":        status.DigestsFile,
	})
}

// GET /api/v1/digests?limit=20
func (s *Service) handleDigestList(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	out := s.digest.History(limit)
	c.JSON(http.StatusOK, gin.H{
		"limit":  limit,
		"total":  len(out),
		"digests": out,
	})
}

// POST /api/v1/digests/generate 手动触发一次摘要生成。
func (s *Service) handleDigestGenerate(c *gin.Context) {
	d, err := s.digest.GenerateNow()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if d == nil {
		c.JSON(http.StatusOK, gin.H{
			"ok":    true,
			"reason": "no pending events",
		})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":      true,
		"digest":  d,
	})
}

// POST /api/v1/digests/generate 的 SSE 通知在 /api/v1/digest/stream 实现。
func (s *Service) handleDigestStream(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan digest.Digest, 16)
	s.digest.SetNotifier(func(d digest.Digest) {
		select {
		case ch <- d:
		default:
		}
	})
	defer s.digest.SetNotifier(nil)

	c.SSEvent("snapshot", gin.H{"pending": s.digest.PendingCount(), "total": len(s.digest.History(200))})
	c.Writer.Flush()

	done := c.Request.Context().Done()
	for {
		select {
		case <-done:
			return
		case d, ok := <-ch:
			if !ok {
				return
			}
			c.SSEvent("digest", d)
			return
		}
	}
}

func validImportanceLabels() map[string]bool {
	return map[string]bool{
		"low": true,
		"normal": true,
		"important": true,
		"urgent": true,
	}
}
