package http

import (
	"context"
	"embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"
	"github.com/xuri/excelize/v2"
	"gopkg.in/yaml.v3"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/hermespush"
	"github.com/sjzar/chatlog/internal/chatlog/semantic"
	chatwechat "github.com/sjzar/chatlog/internal/chatlog/wechat"
	"github.com/sjzar/chatlog/internal/errors"
	"github.com/sjzar/chatlog/internal/model"
	"github.com/sjzar/chatlog/internal/wechatdb/wcdbapi"
	"github.com/sjzar/chatlog/pkg/util"
	"github.com/sjzar/chatlog/pkg/util/dat2img"
	"github.com/sjzar/chatlog/pkg/util/silk"
)

// EFS holds embedded file system data for static assets.
//
//go:embed static
var EFS embed.FS

const (
	dashboardSummaryRawMessageLimit = 100
	dashboardSummaryDailyLimit      = 14
	dashboardSummaryTopicLimit      = 12
	dashboardSummaryMentionLimit    = 8
	dashboardSummaryPromptVersion   = "dashboard-summary-v1"
)

var (
	semanticWechatUsernamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{5,}$`)
	semanticDateWindowPattern     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	semanticMonthDayPattern       = regexp.MustCompile(`(\d{1,2})月(\d{1,2})[日号]?`)
	semanticASCIIAlnumTokenRe     = regexp.MustCompile(`^[a-z0-9._-]+$`)
	semanticHasCJKRe              = regexp.MustCompile(`[\p{Han}]`)
	semanticMentionRe             = regexp.MustCompile(`@([^\s@，,。；;：:！!？?\[\]\(\)（）<>《》"']{1,32})`)
)

func (s *Service) initRouter() {
	s.initBaseRouter()
	s.initMediaRouter()
	s.initAPIRouter()
	s.initMCPRouter()
}

func (s *Service) initBaseRouter() {
	staticDir, _ := fs.Sub(EFS, "static")

	s.router.StaticFS("/static", http.FS(staticDir))
	s.router.StaticFileFS("/favicon.ico", "./favicon.ico", http.FS(staticDir))
	s.router.StaticFileFS("/", "./index.htm", http.FS(staticDir))

	s.router.GET("/health", func(ctx *gin.Context) {
		ctx.JSON(http.StatusOK, gin.H{"status": "ok"})
	})
	// ping 不依赖数据库状态，放在中间件外层，保持可用性。
	s.router.GET("/api/v1/ping", s.handlePing)
	s.router.GET("/api/v1/hook/config", s.handleHookConfigGet)
	s.router.POST("/api/v1/hook/config", s.handleHookConfigSet)
	s.router.GET("/api/v1/hook/status", s.handleHookStatus)
	s.router.GET("/api/v1/hook/events", s.handleHookEvents)
	s.router.POST("/api/v1/hook/events/clear", s.handleHookEventsClear)
	s.router.GET("/api/v1/hook/hermes/weixin", s.handleHookHermesWeixinGet)
	s.router.POST("/api/v1/hook/hermes/weixin", s.handleHookHermesWeixinSet)
	s.router.GET("/api/v1/hook/hermes/qq", s.handleHookHermesQQGet)
	s.router.POST("/api/v1/hook/hermes/qq", s.handleHookHermesQQSet)
	s.router.GET("/api/v1/hook/stream", s.handleHookStream)

	// 摘要（重要性分类 & 定时/阈值聚合）
	s.router.GET("/api/v1/digest/config", s.handleDigestConfigGet)
	s.router.POST("/api/v1/digest/config", s.handleDigestConfigSet)
	s.router.GET("/api/v1/digest/status", s.handleDigestStatus)
	s.router.GET("/api/v1/digests", s.handleDigestList)
	s.router.POST("/api/v1/digests/generate", s.handleDigestGenerate)
	s.router.GET("/api/v1/digest/stream", s.handleDigestStream)
	s.router.GET("/api/v1/tasks", s.handleTaskCenterStatus)
	s.router.GET("/api/v1/db/observability", s.handleDatabaseObservability)
	s.router.POST("/api/v1/db/observability/clear", s.handleDatabaseObservabilityClear)
	s.router.GET("/api/v1/cache/status", s.handleCacheStatus)
	s.router.POST("/api/v1/cache/manage/clear", s.handleCacheManageClear)
	s.router.POST("/api/v1/cache/comparison/jobs/clear", s.handleDashboardComparisonJobsClear)
	s.router.GET("/api/v1/semantic/config", s.handleSemanticConfigGet)
	s.router.POST("/api/v1/semantic/config", s.handleSemanticConfigSet)
	s.router.POST("/api/v1/semantic/test", s.handleSemanticTest)
	s.router.POST("/api/v1/semantic/test/:target", s.handleSemanticTestCapability)
	s.router.GET("/api/v1/semantic/ollama/health", s.handleSemanticOllamaHealth)
	s.router.GET("/api/v1/semantic/index/status", s.handleSemanticIndexStatus)
	s.router.GET("/api/v1/semantic/index/preview", s.handleSemanticIndexPreview)
	s.router.POST("/api/v1/semantic/qa/stream", s.handleSemanticQAStream)
	s.router.POST("/api/v1/dashboard/summary/jobs/clear", s.handleDashboardSummaryJobsClear)
	s.router.GET("/api/v1/dashboard/summary/jobs/:job_id/stream", s.handleDashboardSummaryJobStream)
	s.router.POST("/api/v1/graph/ingest/message", s.handleGraphIngestMessage)
	s.router.POST("/api/v1/graph/ingest/business", s.handleGraphIngestBusiness)
	s.router.POST("/api/v1/graph/ingest/event", s.handleGraphIngestEvent)
	s.router.GET("/api/v1/graph/status", s.handleGraphStatus)
	s.router.GET("/api/v1/graph/config", s.handleGraphConfigGet)
	s.router.POST("/api/v1/graph/config", s.handleGraphConfigSet)
	s.router.POST("/api/v1/graph/rebuild", s.handleGraphRebuild)
	s.router.POST("/api/v1/graph/pause", s.handleGraphPause)
	s.router.POST("/api/v1/graph/resume", s.handleGraphResume)
	s.router.GET("/api/v1/graph/query", s.handleGraphQuery)
	s.router.GET("/api/v1/graph/timeline", s.handleGraphTimeline)
	s.router.GET("/api/v1/graph/visualize", s.handleGraphVisualize)
	s.router.POST("/api/v1/graph/qa", s.handleGraphQA)

	s.router.NoRoute(s.NoRoute)
}

func (s *Service) initMediaRouter() {
	s.router.GET("/image/*key", func(c *gin.Context) { s.handleMedia(c, "image") })
	s.router.GET("/video/*key", func(c *gin.Context) { s.handleMedia(c, "video") })
	s.router.GET("/file/*key", func(c *gin.Context) { s.handleMedia(c, "file") })
	s.router.GET("/voice/*key", func(c *gin.Context) { s.handleMedia(c, "voice") })
	s.router.GET("/data/*path", s.handleMediaData)
}

func (s *Service) initAPIRouter() {
	api := s.router.Group("/api/v1", s.checkDBStateMiddleware())
	{
		api.GET("/sessions", s.handleSessionsCompat)
		api.GET("/history", s.handleHistory)
		api.GET("/search", s.handleSearchCompat)
		api.GET("/unread", s.handleUnreadCompat)
		api.GET("/members", s.handleMembersCompat)
		api.GET("/new_messages", s.handleNewMessagesCompat)
		api.GET("/stats", s.handleStatsCompat)
		api.GET("/favorites", s.handleFavoritesCompat)
		api.GET("/sns_notifications", s.handleSNSNotificationsCompat)
		api.GET("/sns_feed", s.handleSNSFeedCompat)
		api.GET("/sns_search", s.handleSNSSearchCompat)
		api.GET("/sns/media/proxy", s.handleSNSMediaProxy)
		api.GET("/contacts", s.handleContactsCompat)
		api.GET("/chatrooms", s.handleChatRoomsCompat)
		api.GET("/db", s.handleGetDBs)
		api.GET("/db/search", s.handleSearchAllDBs)
		api.GET("/db/tables", s.handleGetDBTables)
		api.GET("/db/data", s.handleGetDBTableData)
		api.GET("/db/query", s.handleExecuteSQL)
		api.POST("/cache/clear", s.handleClearCache)
		api.POST("/semantic/index/rebuild", s.handleSemanticRebuild)
		api.POST("/semantic/index/pause", s.handleSemanticPause)
		api.POST("/semantic/index/resume", s.handleSemanticResume)
		api.POST("/semantic/index/clear", s.handleSemanticClear)
		api.GET("/semantic/search", s.handleSemanticSearch)
		api.POST("/semantic/qa", s.handleSemanticQA)
		api.GET("/semantic/topics", s.handleSemanticTopics)
		api.GET("/semantic/profiles", s.handleSemanticProfiles)
		api.GET("/dashboard/overview", s.handleDashboardOverview)
		api.GET("/dashboard/trend", s.handleDashboardTrend)
		api.POST("/dashboard/summary/jobs", s.handleDashboardSummaryJobCreate)
		api.GET("/dashboard/summary/jobs/:job_id", s.handleDashboardSummaryJobGet)
	}
}

func (s *Service) handlePing(c *gin.Context) {
	writeByFormat(c, gin.H{"pong": true}, c.Query("format"))
}

func (s *Service) handleTaskCenterStatus(c *gin.Context) {
	writeByFormat(c, s.buildTaskCenterStatus(), c.Query("format"))
}

func (s *Service) handleDatabaseObservability(c *gin.Context) {
	if s == nil || s.db == nil {
		writeByFormat(c, gin.H{"ok": false, "error": "database service unavailable"}, c.Query("format"))
		return
	}
	writeByFormat(c, gin.H{"ok": true, "observability": s.db.QueryObservability()}, c.Query("format"))
}

func (s *Service) handleDatabaseObservabilityClear(c *gin.Context) {
	if s == nil || s.db == nil {
		writeByFormat(c, gin.H{"ok": false, "error": "database service unavailable"}, c.Query("format"))
		return
	}
	deleted := s.db.ClearQueryObservability()
	writeByFormat(c, gin.H{
		"ok": true,
		"result": gin.H{
			"scope":   "database_observability",
			"deleted": deleted,
		},
	}, c.Query("format"))
}

func (s *Service) handleCacheStatus(c *gin.Context) {
	writeByFormat(c, gin.H{"ok": true, "status": s.CacheGovernanceStatus()}, c.Query("format"))
}

func (s *Service) handleCacheManageClear(c *gin.Context) {
	var req struct {
		Scope string `json:"scope"`
		Model string `json:"model"`
	}
	if c.Request != nil && c.Request.ContentLength != 0 {
		_ = c.ShouldBindJSON(&req)
	}
	scope := firstNonEmpty(c.Query("scope"), req.Scope, "all")
	model := firstNonEmpty(c.Query("model"), req.Model)
	result, err := s.ClearManagedCache(scope, model)
	if err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, gin.H{"ok": true, "result": result}, c.Query("format"))
}

func (s *Service) buildTaskCenterStatus() gin.H {
	tasks := make([]gin.H, 0, 7)
	now := time.Now().Format(time.RFC3339)

	if s.semantic == nil {
		tasks = append(tasks, taskCenterItem("semantic-index", "semantic_index", "语义索引构建", "unavailable", 0, "语义管理器不可用", "semantic manager unavailable", now, nil, semanticTaskCenterActions()))
	} else {
		st := s.semantic.Status()
		status := "idle"
		message := fmt.Sprintf("已索引会话 %d / %d，Chunk %d", st.IndexedTalkers, st.KnownTalkers, st.ChunkCount)
		errText := ""
		switch {
		case st.Running:
			status = "running"
			message = fmt.Sprintf("处理中 %d / %d，当前 %s", st.Processed+st.Failed, st.Total, strings.TrimSpace(st.CurrentTalker))
		case st.Paused:
			status = "paused"
		case strings.TrimSpace(st.LastError) != "":
			status = "failed"
			errText = st.LastError
		}
		tasks = append(tasks, taskCenterItem("semantic-index", "semantic_index", "语义索引构建", status, st.ProgressPct, message, errText, firstNonEmpty(st.UpdatedAt, now), st, semanticTaskCenterActions()))
	}

	if s.graph == nil {
		tasks = append(tasks, taskCenterItem("temporal-graph", "temporal_graph", "知识图谱构建", "unavailable", 0, "图谱管理器不可用", "temporal graph manager unavailable", now, nil, graphTaskCenterActions()))
	} else {
		st := s.graph.Status()
		status := "idle"
		message := fmt.Sprintf("实体 %d，关系 %d，待处理 %d", st.EntityCount, st.RelationCount, st.Pending)
		errText := ""
		switch {
		case st.Running || st.EnqueueRunning:
			status = "running"
			message = fmt.Sprintf("处理中 %d / %d，待处理 %d", st.Processed+st.Failed, st.SourceCount, st.Pending)
		case st.Paused:
			status = "paused"
		case strings.TrimSpace(st.LastError) != "":
			status = "failed"
			errText = st.LastError
		}
		tasks = append(tasks, taskCenterItem("temporal-graph", "temporal_graph", "知识图谱构建", status, st.ProgressPct, message, errText, firstNonEmpty(st.LastUpdatedAt, now), st, graphTaskCenterActions()))
	}

	tasks = append(tasks, s.dashboardSummaryTaskCenterItem(now))
	tasks = append(tasks, s.analyticsCacheTaskCenterItem(now))
	tasks = append(tasks, s.cacheGovernanceTaskCenterItem(now))
	tasks = append(tasks, s.comparisonCacheTaskCenterItem(now))
	tasks = append(tasks, s.databaseObservabilityTaskCenterItem(now))

	return gin.H{
		"ok":         true,
		"updated_at": now,
		"count":      len(tasks),
		"summary":    taskCenterStatusSummary(tasks),
		"groups":     taskCenterGroups(tasks),
		"tasks":      tasks,
	}
}

func semanticTaskCenterActions() []gin.H {
	return []gin.H{
		taskCenterAction("查看状态", "GET", "/api/v1/semantic/index/status?format=json", "view", false, false, false),
		taskCenterAction("重建", "POST", "/api/v1/semantic/index/rebuild?format=json", "retry", true, false, true),
		taskCenterAction("删除向量索引", "POST", "/api/v1/semantic/index/clear?format=json", "clear", true, true, true),
		taskCenterAction("暂停", "POST", "/api/v1/semantic/index/pause?format=json", "control", false, false, true),
		taskCenterAction("恢复", "POST", "/api/v1/semantic/index/resume?format=json", "control", false, false, true),
	}
}

func graphTaskCenterActions() []gin.H {
	return []gin.H{
		taskCenterAction("查看状态", "GET", "/api/v1/graph/status?format=json", "view", false, false, false),
		taskCenterAction("重建", "POST", "/api/v1/graph/rebuild?format=json", "retry", true, false, true),
		taskCenterActionWithBody("清空图谱并重建", "POST", "/api/v1/graph/rebuild?format=json", "clear", true, true, true, gin.H{"reset": true}),
		taskCenterAction("暂停", "POST", "/api/v1/graph/pause?format=json", "control", false, false, true),
		taskCenterAction("恢复", "POST", "/api/v1/graph/resume?format=json", "control", false, false, true),
	}
}

func taskCenterAction(label, method, url, typ string, confirm, danger, refreshAfter bool) gin.H {
	return taskCenterActionWithBody(label, method, url, typ, confirm, danger, refreshAfter, nil)
}

func taskCenterActionWithBody(label, method, url, typ string, confirm, danger, refreshAfter bool, body gin.H) gin.H {
	action := gin.H{
		"label":         strings.TrimSpace(label),
		"method":        strings.ToUpper(strings.TrimSpace(method)),
		"url":           strings.TrimSpace(url),
		"type":          strings.TrimSpace(typ),
		"confirm":       confirm,
		"danger":        danger,
		"refresh_after": refreshAfter,
	}
	if len(body) > 0 {
		action["body"] = body
	}
	return action
}

func taskCenterNavAction(label, targetTab string) gin.H {
	return gin.H{
		"label":      strings.TrimSpace(label),
		"type":       "nav",
		"target_tab": strings.TrimSpace(targetTab),
	}
}

func taskCenterItem(id, typ, title, status string, progress float64, message, errText, updatedAt string, details any, actions []gin.H) gin.H {
	if progress < 0 {
		progress = 0
	}
	if progress > 100 {
		progress = 100
	}
	group, groupLabel, groupOrder := taskCenterGroup(typ)
	statusKey := taskCenterGroupStatusKey(status)
	return gin.H{
		"id":              id,
		"type":            typ,
		"group":           group,
		"group_label":     groupLabel,
		"group_order":     groupOrder,
		"title":           title,
		"status":          status,
		"status_key":      statusKey,
		"needs_attention": statusKey != "ready",
		"progress":        progress,
		"message":         strings.TrimSpace(message),
		"error":           strings.TrimSpace(errText),
		"failure_reason":  taskCenterFailureReason(errText, details),
		"primary_action":  taskCenterPrimaryAction(actions),
		"updated_at":      updatedAt,
		"details":         details,
		"actions":         actions,
	}
}

func taskCenterPrimaryAction(actions []gin.H) gin.H {
	if len(actions) == 0 {
		return nil
	}
	for _, wantType := range []string{"retry", "view", "refresh", "clear", "nav", "control"} {
		for _, action := range actions {
			if strings.EqualFold(asStringFromGinH(action, "type"), wantType) {
				return action
			}
		}
	}
	return actions[0]
}

func taskCenterFailureReason(errText string, details any) string {
	if reason := strings.TrimSpace(errText); reason != "" {
		return reason
	}
	data := taskCenterDetailsMap(details)
	if len(data) == 0 {
		return ""
	}
	for _, key := range []string{"last_error", "persistent_error"} {
		if reason := strings.TrimSpace(fmt.Sprint(data[key])); reason != "" && reason != "<nil>" {
			return reason
		}
	}
	if lastFailed, ok := data["last_failed"].(gin.H); ok {
		if reason := asStringFromGinH(lastFailed, "message"); reason != "" {
			return reason
		}
	}
	if lastFailed, ok := data["last_failed"].(map[string]any); ok {
		if reason := strings.TrimSpace(fmt.Sprint(lastFailed["message"])); reason != "" && reason != "<nil>" {
			return reason
		}
	}
	return ""
}

func taskCenterDetailsMap(details any) map[string]any {
	switch v := details.(type) {
	case gin.H:
		return v
	case map[string]any:
		return v
	default:
		return nil
	}
}

func taskCenterGroups(tasks []gin.H) []gin.H {
	groups := map[string]gin.H{}
	for _, task := range tasks {
		group := asStringFromGinH(task, "group")
		label := asStringFromGinH(task, "group_label")
		order := intFromGinH(task, "group_order")
		if group == "" {
			group, label, order = taskCenterGroup(asStringFromGinH(task, "type"))
		}
		item := groups[group]
		if item == nil {
			item = gin.H{
				"id":              group,
				"label":           label,
				"order":           order,
				"count":           0,
				"attention_count": 0,
				"actions":         taskCenterGroupActions(group),
			}
			groups[group] = item
		}
		item["count"] = intFromGinH(item, "count") + 1
		if taskCenterNeedsAttentionFromTask(task) {
			item["attention_count"] = intFromGinH(item, "attention_count") + 1
		}
	}
	out := make([]gin.H, 0, len(groups))
	for _, group := range groups {
		out = append(out, group)
	}
	sort.Slice(out, func(i, j int) bool {
		oi, oj := intFromGinH(out[i], "order"), intFromGinH(out[j], "order")
		if oi != oj {
			return oi < oj
		}
		return asStringFromGinH(out[i], "label") < asStringFromGinH(out[j], "label")
	})
	return out
}

func taskCenterStatusSummary(tasks []gin.H) gin.H {
	summary := gin.H{
		"all":         len(tasks),
		"attention":   0,
		"running":     0,
		"failed":      0,
		"ready":       0,
		"unavailable": 0,
	}
	for _, task := range tasks {
		key := taskCenterStatusKeyFromTask(task)
		switch key {
		case "running":
			summary["running"] = intFromGinH(summary, "running") + 1
		case "failed":
			summary["failed"] = intFromGinH(summary, "failed") + 1
		case "ready":
			summary["ready"] = intFromGinH(summary, "ready") + 1
		case "unavailable":
			summary["unavailable"] = intFromGinH(summary, "unavailable") + 1
		}
		if key == "attention" || taskCenterNeedsAttentionFromTask(task) {
			summary["attention"] = intFromGinH(summary, "attention") + 1
		}
	}
	return summary
}

func taskCenterStatusKeyFromTask(task gin.H) string {
	if key := asStringFromGinH(task, "status_key"); key != "" {
		return key
	}
	return taskCenterGroupStatusKey(asStringFromGinH(task, "status"))
}

func taskCenterNeedsAttentionFromTask(task gin.H) bool {
	if task == nil {
		return true
	}
	if value, ok := task["needs_attention"].(bool); ok {
		return value
	}
	return taskCenterStatusKeyFromTask(task) != "ready"
}

func taskCenterGroupActions(group string) []gin.H {
	actions := []gin.H{
		taskCenterAction("刷新", "GET", "/api/v1/tasks?format=json", "refresh", false, false, false),
	}
	switch group {
	case "ai":
		actions = append(actions, taskCenterNavAction("模型设置", "settings"))
	case "cache":
		actions = append(actions, taskCenterNavAction("缓存治理", "settings"))
	case "observability":
		actions = append(actions, taskCenterAction("观测详情", "GET", "/api/v1/db/observability?format=json", "view", false, false, false))
	}
	return actions
}

func taskCenterGroupStatusKey(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "queued":
		return "running"
	case "failed", "paused":
		return "failed"
	case "unavailable":
		return "unavailable"
	case "ready", "completed", "cached", "idle":
		return "ready"
	default:
		return "attention"
	}
}

func taskCenterGroup(typ string) (string, string, int) {
	switch typ {
	case "semantic_index", "temporal_graph", "dashboard_summary":
		return "ai", "AI 任务", 10
	case "analytics_cache", "cache_governance", "comparison_cache":
		return "cache", "缓存任务", 20
	case "database_observability":
		return "observability", "数据库观测", 30
	default:
		return "system", "系统任务", 90
	}
}

func (s *Service) dashboardSummaryTaskCenterItem(now string) gin.H {
	counts := map[string]int{}
	recent := make([]gin.H, 0, 5)
	var lastFailed gin.H
	s.summaryJobsMu.Lock()
	s.cleanupDashboardSummaryJobsLocked(time.Now())
	jobs := make([]*dashboardSummaryJob, 0, len(s.summaryJobs))
	for _, job := range s.summaryJobs {
		if job != nil {
			jobs = append(jobs, job)
		}
	}
	s.summaryJobsMu.Unlock()
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].UpdatedAt.After(jobs[j].UpdatedAt) })
	for i, job := range jobs {
		counts[job.Status]++
		if lastFailed == nil && job.Status == dashboardSummaryStatusFailed {
			lastFailed = dashboardSummaryFailureDetail(job)
		}
		if i >= 5 {
			continue
		}
		recent = append(recent, gin.H{
			"job_id":      job.ID,
			"status":      job.Status,
			"summary":     strings.TrimSpace(job.Summary),
			"message":     dashboardSummaryJobErrorMessage(job),
			"updated_at":  job.UpdatedAt.Format(time.RFC3339),
			"diagnostics": cloneStatsPayload(job.Diagnostics),
		})
	}
	s.summaryCacheMu.RLock()
	summaryCacheCount := len(s.summaryCache)
	s.summaryCacheMu.RUnlock()
	status := "idle"
	message := fmt.Sprintf("摘要任务 %d 个，缓存 %d 条", len(jobs), summaryCacheCount)
	errText := ""
	if lastFailed != nil {
		errText = asStringFromGinH(lastFailed, "message")
	}
	if counts[dashboardSummaryStatusQueued]+counts[dashboardSummaryStatusRunning] > 0 {
		status = "running"
		message = fmt.Sprintf("运行中 %d，已完成 %d，失败 %d", counts[dashboardSummaryStatusQueued]+counts[dashboardSummaryStatusRunning], counts[dashboardSummaryStatusCompleted]+counts[dashboardSummaryStatusCached], counts[dashboardSummaryStatusFailed])
	} else if counts[dashboardSummaryStatusFailed] > 0 {
		status = "failed"
	}
	details := gin.H{"counts": counts, "recent": recent}
	if lastFailed != nil {
		details["last_failed"] = lastFailed
	}
	return taskCenterItem("dashboard-summary", "dashboard_summary", "首页热点摘要", status, 0, message, errText, now, details, []gin.H{
		taskCenterAction("重新生成首页摘要", "POST", "/api/v1/dashboard/summary/jobs?format=json&refresh=1", "retry", false, false, true),
		taskCenterAction("清理摘要任务记录", "POST", "/api/v1/dashboard/summary/jobs/clear?format=json", "clear", true, false, true),
	})
}

func (s *Service) handleDashboardSummaryJobsClear(c *gin.Context) {
	deleted := s.clearDashboardSummaryJobHistory()
	writeByFormat(c, gin.H{
		"ok": true,
		"result": gin.H{
			"scope":   "dashboard_summary_jobs",
			"deleted": deleted,
		},
	}, c.Query("format"))
}

func dashboardSummaryFailureDetail(job *dashboardSummaryJob) gin.H {
	if job == nil {
		return nil
	}
	return gin.H{
		"job_id":      job.ID,
		"status":      job.Status,
		"message":     dashboardSummaryJobErrorMessage(job),
		"kind":        strings.TrimSpace(job.SummaryErrorKind),
		"updated_at":  job.UpdatedAt.Format(time.RFC3339),
		"diagnostics": cloneStatsPayload(job.Diagnostics),
	}
}

func dashboardSummaryJobErrorMessage(job *dashboardSummaryJob) string {
	if job == nil {
		return ""
	}
	if msg := strings.TrimSpace(job.SummaryErrorMessage); msg != "" {
		return msg
	}
	if strings.TrimSpace(job.SummaryError) != "" {
		return dashboardSummaryErrorMessage(assertErrorString(job.SummaryError))
	}
	return ""
}

func asStringFromGinH(data gin.H, key string) string {
	if data == nil {
		return ""
	}
	if s, ok := data[key].(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(data[key]))
}

func intFromGinH(data gin.H, key string) int {
	if data == nil {
		return 0
	}
	switch v := data[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case float32:
		return int(v)
	default:
		return 0
	}
}

func (s *Service) analyticsCacheTaskCenterItem(now string) gin.H {
	s.statsCacheMu.RLock()
	statsCacheCount := len(s.statsCache)
	s.statsCacheMu.RUnlock()
	s.summaryCacheMu.RLock()
	summaryCacheCount := len(s.summaryCache)
	s.summaryCacheMu.RUnlock()
	status := "ready"
	message := fmt.Sprintf("内存统计缓存 %d 条，摘要缓存 %d 条", statsCacheCount, summaryCacheCount)
	details := gin.H{
		"memory_stats_cache_count":   statsCacheCount,
		"memory_summary_cache_count": summaryCacheCount,
		"persistent_enabled":         s.analyticsCache != nil,
	}
	if s.analyticsCache == nil {
		status = "unavailable"
		message = "持久统计缓存不可用"
	} else {
		details["path"] = s.analyticsCache.path
	}
	return taskCenterItem("analytics-cache", "analytics_cache", "统计缓存", status, 0, message, "", now, details, []gin.H{
		taskCenterAction("清理媒体缓存", "POST", "/api/v1/cache/clear?format=json", "clear", true, true, true),
	})
}

func (s *Service) comparisonCacheTaskCenterItem(now string) gin.H {
	s.dashboardComparisonJobsMu.Lock()
	running := len(s.dashboardComparisonJobs)
	s.dashboardComparisonJobsMu.Unlock()
	status := "idle"
	if running > 0 {
		status = "running"
	}
	return taskCenterItem("comparison-cache", "comparison_cache", "时间窗对比缓存", status, 0, fmt.Sprintf("后台对比任务 %d 个", running), "", now, gin.H{"running": running}, []gin.H{
		taskCenterAction("刷新任务中心", "GET", "/api/v1/tasks?format=json", "refresh", false, false, false),
		taskCenterAction("清理对比任务记录", "POST", "/api/v1/cache/comparison/jobs/clear?format=json", "clear", true, true, true),
	})
}

func (s *Service) handleDashboardComparisonJobsClear(c *gin.Context) {
	deleted := s.clearDashboardComparisonJobs()
	writeByFormat(c, gin.H{
		"ok": true,
		"result": gin.H{
			"scope":   "comparison_jobs",
			"deleted": deleted,
		},
	}, c.Query("format"))
}

func (s *Service) clearDashboardComparisonJobs() int {
	if s == nil {
		return 0
	}
	s.dashboardComparisonJobsMu.Lock()
	defer s.dashboardComparisonJobsMu.Unlock()
	deleted := len(s.dashboardComparisonJobs)
	s.dashboardComparisonJobs = map[string]struct{}{}
	return deleted
}

func (s *Service) databaseObservabilityTaskCenterItem(now string) gin.H {
	actions := []gin.H{
		taskCenterAction("查看观测详情", "GET", "/api/v1/db/observability?format=json", "view", false, false, false),
		taskCenterAction("清理观测记录", "POST", "/api/v1/db/observability/clear?format=json", "clear", true, false, true),
	}
	if s == nil || s.db == nil {
		return taskCenterItem("database-observability", "database_observability", "数据库读取观测", "unavailable", 0, "数据库服务不可用", "database service unavailable", now, nil, actions)
	}
	snap := s.db.QueryObservability()
	status := "ready"
	message := fmt.Sprintf("最近 %d 次读库，慢查询 %d 次，阈值 %dms", len(snap.Recent), snap.SlowCount, snap.SlowThresholdMS)
	errText := ""
	if snap.SlowCount > 0 {
		if len(snap.Slow) > 0 {
			last := snap.Slow[0]
			message = fmt.Sprintf("最近慢查询: %s · %dms · 扫描 %d 条", firstNonEmpty(last.Operation, "unknown"), last.DurationMS, last.ScannedMessages)
			errText = last.Error
			if strings.TrimSpace(errText) != "" {
				status = "failed"
			}
		}
	}
	return taskCenterItem("database-observability", "database_observability", "数据库读取观测", status, 0, message, errText, now, snap, actions)
}

type assertErrorString string

func (e assertErrorString) Error() string { return string(e) }

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func (s *Service) handleHookConfigGet(c *gin.Context) {
	cfg := s.conf.GetMessageHook()
	if cfg == nil {
		cfg = &conf.MessageHook{}
	}
	writeByFormat(c, gin.H{
		"keywords":          strings.TrimSpace(cfg.Keywords),
		"notify_mode":       conf.CanonicalHookNotifyMode(cfg.NotifyMode),
		"post_url":          strings.TrimSpace(cfg.PostURL),
		"before_count":      cfg.BeforeCount,
		"after_count":       cfg.AfterCount,
		"forward_all":       cfg.ForwardAll,
		"forward_contacts":  strings.TrimSpace(cfg.ForwardContacts),
		"forward_chatrooms": strings.TrimSpace(cfg.ForwardChatRooms),
		"mention_enabled":   cfg.MentionEnabled,
		"mention_pattern":   cfg.MentionPattern,
		"watched_senders":   strings.TrimSpace(cfg.WatchedSenders),
		"urgency_keywords":  strings.TrimSpace(cfg.UrgencyKeywords),
		"urgency_regex":     strings.TrimSpace(cfg.UrgencyRegex),
	}, c.Query("format"))
}

type hookConfigReq struct {
	Keywords         string `json:"keywords"`
	NotifyMode       string `json:"notify_mode"`
	PostURL          string `json:"post_url"`
	BeforeCount      int    `json:"before_count"`
	AfterCount       int    `json:"after_count"`
	ForwardAll       bool   `json:"forward_all"`
	ForwardContacts  string `json:"forward_contacts"`
	ForwardChatRooms string `json:"forward_chatrooms"`
	MentionEnabled   bool   `json:"mention_enabled"`
	MentionPattern   string `json:"mention_pattern"`
	WatchedSenders   string `json:"watched_senders"`
	UrgencyKeywords  string `json:"urgency_keywords"`
	UrgencyRegex     string `json:"urgency_regex"`
}

func (s *Service) handleHookConfigSet(c *gin.Context) {
	var req hookConfigReq
	if err := c.ShouldBindJSON(&req); err != nil {
		errors.Err(c, errors.InvalidArg("body"))
		return
	}

	if _, ok := conf.ParseHookNotifyTargets(req.NotifyMode); !ok {
		errors.Err(c, errors.InvalidArg("notify_mode"))
		return
	}
	if req.BeforeCount < 0 {
		errors.Err(c, errors.InvalidArg("before_count"))
		return
	}
	if req.AfterCount < 0 {
		errors.Err(c, errors.InvalidArg("after_count"))
		return
	}
	mode := conf.CanonicalHookNotifyMode(req.NotifyMode)
	targets, _ := conf.ParseHookNotifyTargets(mode)
	if targets.Weixin {
		install := hermespush.DetectInstallation()
		if !install.Installed {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未安装，无法启用 weixin 推送"})
			return
		}
		if _, err := hermespush.DiscoverWeixinConfig(); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未完成微信渠道配置: " + err.Error()})
			return
		}
	}
	if targets.QQ {
		install := hermespush.DetectInstallation()
		if !install.Installed {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未安装，无法启用 qq 推送"})
			return
		}
		if _, err := hermespush.DiscoverQQConfig(); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未完成 QQ 渠道配置: " + err.Error()})
			return
		}
	}
	keywords := strings.TrimSpace(req.Keywords)
	forwardContacts := strings.TrimSpace(req.ForwardContacts)
	forwardChatRooms := strings.TrimSpace(req.ForwardChatRooms)
	if req.ForwardAll {
		keywords = ""
		forwardContacts = ""
		forwardChatRooms = ""
	}

	s.conf.SetHookKeywords(keywords)
	s.conf.SetHookNotifyMode(mode)
	s.conf.SetHookPostURL(strings.TrimSpace(req.PostURL))
	s.conf.SetHookBeforeCount(req.BeforeCount)
	s.conf.SetHookAfterCount(req.AfterCount)
	s.conf.SetHookForwardAll(req.ForwardAll)
	s.conf.SetHookForwardContacts(forwardContacts)
	s.conf.SetHookForwardChatRooms(forwardChatRooms)
	s.conf.SetHookMentionEnabled(req.MentionEnabled)
	s.conf.SetHookMentionPattern(req.MentionPattern)
	s.conf.SetHookWatchedSenders(strings.TrimSpace(req.WatchedSenders))
	s.conf.SetHookUrgencyKeywords(strings.TrimSpace(req.UrgencyKeywords))
	s.conf.SetHookUrgencyRegex(strings.TrimSpace(req.UrgencyRegex))
	if s.db != nil {
		s.db.RefreshMessageHookClassifier()
	}
	s.handleHookConfigGet(c)
}

type semanticConfigReq struct {
	Enabled               bool    `json:"enabled"`
	APIKey                string  `json:"api_key"`
	BaseURL               string  `json:"base_url"`
	OllamaBaseURL         string  `json:"ollama_base_url"`
	DeepSeekAPIKey        string  `json:"deepseek_api_key"`
	DeepSeekBaseURL       string  `json:"deepseek_base_url"`
	CustomChatAPIKey      string  `json:"custom_chat_api_key"`
	CustomChatBaseURL     string  `json:"custom_chat_base_url"`
	EmbeddingProvider     string  `json:"embedding_provider"`
	RerankProvider        string  `json:"rerank_provider"`
	ChatProvider          string  `json:"chat_provider"`
	EmbeddingModel        string  `json:"embedding_model"`
	RerankModel           string  `json:"rerank_model"`
	ChatModel             string  `json:"chat_model"`
	ChatThinking          bool    `json:"chat_thinking"`
	ChatMaxTokens         int     `json:"chat_max_tokens"`
	ChatTemperature       float64 `json:"chat_temperature"`
	EmbeddingDimension    int     `json:"embedding_dimension"`
	EnableRerank          bool    `json:"enable_rerank"`
	EnableQA              bool    `json:"enable_qa"`
	EnableTopics          bool    `json:"enable_topics"`
	EnableProfiles        bool    `json:"enable_profiles"`
	EnableLLMChunk        bool    `json:"enable_llm_chunk"`
	SummaryUseLLMTopics   bool    `json:"summary_use_llm_topics"`
	SummaryTimeoutSeconds int     `json:"summary_timeout_seconds"`
	RealtimeIndex         bool    `json:"realtime_index"`
	IndexWorkers          int     `json:"index_workers"`
	ScopeTopGroups        int     `json:"scope_top_groups"`
	RecallK               int     `json:"recall_k"`
	TopN                  int     `json:"top_n"`
	SimilarityThreshold   float64 `json:"similarity_threshold"`
}

func (s *Service) handleSemanticConfigGet(c *gin.Context) {
	cfg := s.conf.GetSemanticConfig()
	if cfg == nil {
		cfg = &conf.SemanticConfig{}
	}
	norm := conf.NormalizeSemanticConfig(*cfg)
	writeByFormat(c, gin.H{
		"enabled":                 norm.Enabled,
		"api_key":                 "",
		"has_api_key":             strings.TrimSpace(norm.APIKey) != "",
		"base_url":                norm.BaseURL,
		"ollama_base_url":         norm.OllamaBaseURL,
		"deepseek_api_key":        "",
		"has_deepseek_api_key":    strings.TrimSpace(norm.DeepSeekAPIKey) != "",
		"deepseek_base_url":       norm.DeepSeekBaseURL,
		"custom_chat_api_key":     "",
		"has_custom_chat_api_key": strings.TrimSpace(norm.CustomChatAPIKey) != "",
		"custom_chat_base_url":    norm.CustomChatBaseURL,
		"embedding_provider":      norm.EmbeddingProvider,
		"rerank_provider":         norm.RerankProvider,
		"chat_provider":           norm.ChatProvider,
		"embedding_model":         norm.EmbeddingModel,
		"rerank_model":            norm.RerankModel,
		"chat_model":              norm.ChatModel,
		"chat_thinking":           norm.ChatThinking,
		"chat_max_tokens":         norm.ChatMaxTokens,
		"chat_temperature":        norm.ChatTemperature,
		"embedding_dimension":     norm.EmbeddingDimension,
		"enable_rerank":           norm.EnableRerank,
		"enable_qa":               norm.EnableQA,
		"enable_topics":           norm.EnableTopics,
		"enable_profiles":         norm.EnableProfiles,
		"enable_llm_chunk":        norm.EnableLLMChunk,
		"summary_use_llm_topics":  norm.SummaryUseLLMTopics,
		"summary_timeout_seconds": norm.SummaryTimeoutSeconds,
		"realtime_index":          norm.RealtimeIndex,
		"index_workers":           norm.IndexWorkers,
		"scope_top_groups":        norm.ScopeTopGroups,
		"recall_k":                norm.RecallK,
		"top_n":                   norm.TopN,
		"similarity_threshold":    norm.SimilarityThreshold,
		"model_presets":           semanticModelPresets(),
	}, c.Query("format"))
}

func (s *Service) handleSemanticConfigSet(c *gin.Context) {
	var req semanticConfigReq
	if err := c.ShouldBindJSON(&req); err != nil {
		errors.Err(c, errors.InvalidArg("body"))
		return
	}
	cfg := conf.NormalizeSemanticConfig(conf.SemanticConfig{
		Enabled:               true,
		APIKey:                strings.TrimSpace(req.APIKey),
		BaseURL:               strings.TrimSpace(req.BaseURL),
		OllamaBaseURL:         strings.TrimSpace(req.OllamaBaseURL),
		DeepSeekAPIKey:        strings.TrimSpace(req.DeepSeekAPIKey),
		DeepSeekBaseURL:       strings.TrimSpace(req.DeepSeekBaseURL),
		CustomChatAPIKey:      strings.TrimSpace(req.CustomChatAPIKey),
		CustomChatBaseURL:     strings.TrimSpace(req.CustomChatBaseURL),
		EmbeddingProvider:     strings.TrimSpace(req.EmbeddingProvider),
		RerankProvider:        strings.TrimSpace(req.RerankProvider),
		ChatProvider:          strings.TrimSpace(req.ChatProvider),
		EmbeddingModel:        strings.TrimSpace(req.EmbeddingModel),
		RerankModel:           strings.TrimSpace(req.RerankModel),
		ChatModel:             strings.TrimSpace(req.ChatModel),
		ChatThinking:          req.ChatThinking,
		ChatMaxTokens:         req.ChatMaxTokens,
		ChatTemperature:       req.ChatTemperature,
		EmbeddingDimension:    req.EmbeddingDimension,
		EnableRerank:          req.EnableRerank,
		EnableQA:              true,
		EnableTopics:          true,
		EnableProfiles:        true,
		EnableLLMChunk:        req.EnableLLMChunk,
		SummaryUseLLMTopics:   req.SummaryUseLLMTopics,
		SummaryTimeoutSeconds: req.SummaryTimeoutSeconds,
		RealtimeIndex:         true,
		IndexWorkers:          req.IndexWorkers,
		ScopeTopGroups:        req.ScopeTopGroups,
		RecallK:               req.RecallK,
		TopN:                  req.TopN,
		SimilarityThreshold:   req.SimilarityThreshold,
	})
	if strings.TrimSpace(cfg.APIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.APIKey = strings.TrimSpace(old.APIKey)
		}
	}
	if strings.TrimSpace(cfg.DeepSeekAPIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.DeepSeekAPIKey = strings.TrimSpace(old.DeepSeekAPIKey)
		}
	}
	if strings.TrimSpace(cfg.CustomChatAPIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.CustomChatAPIKey = strings.TrimSpace(old.CustomChatAPIKey)
		}
	}
	if s.semantic == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "semantic manager unavailable"})
		return
	}
	s.conf.SetSemanticConfig(cfg)
	s.handleSemanticConfigGet(c)
}

func (s *Service) handleSemanticTest(c *gin.Context) {
	cfg := s.semanticConfigForTestRequest(c)
	if s.semantic == nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "semantic manager unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	if err := s.semantic.TestConnection(ctx, cfg); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true})
}

func (s *Service) handleSemanticTestCapability(c *gin.Context) {
	target := strings.TrimSpace(c.Param("target"))
	cfg := s.semanticConfigForTestRequest(c)
	if s.semantic == nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "target": target, "error": "semantic manager unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	if err := s.semantic.TestConnectionCapability(ctx, cfg, target); err != nil {
		c.JSON(http.StatusOK, gin.H{"ok": false, "target": target, "error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "target": target})
}

func (s *Service) handleSemanticOllamaHealth(c *gin.Context) {
	cfg := conf.SemanticConfig{}
	if cur := s.conf.GetSemanticConfig(); cur != nil {
		cfg = *cur
	}
	cfg = conf.NormalizeSemanticConfig(cfg)
	if s.semantic == nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "semantic manager unavailable"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	report := s.semantic.OllamaHealth(ctx, cfg)
	ok := report.Online && len(report.MissingModels) == 0
	if cfg.ChatProvider == conf.ProviderOllama && strings.TrimSpace(cfg.ChatModel) != "" && !report.ThinkFalseSupported {
		ok = false
	}
	writeByFormat(c, gin.H{
		"ok":     ok,
		"report": report,
	}, c.Query("format"))
}

func (s *Service) semanticConfigForTestRequest(c *gin.Context) conf.SemanticConfig {
	cfg := conf.SemanticConfig{}
	if cur := s.conf.GetSemanticConfig(); cur != nil {
		cfg = *cur
	}
	if err := c.ShouldBindJSON(&cfg); err != nil {
		// body optional: if empty, use saved config
	}
	cfg = conf.NormalizeSemanticConfig(cfg)
	if strings.TrimSpace(cfg.APIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.APIKey = strings.TrimSpace(old.APIKey)
		}
	}
	if strings.TrimSpace(cfg.DeepSeekAPIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.DeepSeekAPIKey = strings.TrimSpace(old.DeepSeekAPIKey)
		}
	}
	if strings.TrimSpace(cfg.CustomChatAPIKey) == "" {
		if old := s.conf.GetSemanticConfig(); old != nil {
			cfg.CustomChatAPIKey = strings.TrimSpace(old.CustomChatAPIKey)
		}
	}
	return cfg
}

func (s *Service) handleSemanticIndexStatus(c *gin.Context) {
	if s.semantic == nil {
		writeByFormat(c, gin.H{
			"ready":   false,
			"enabled": false,
			"error":   "semantic manager unavailable",
		}, c.Query("format"))
		return
	}
	writeByFormat(c, s.semantic.Status(), c.Query("format"))
}

func (s *Service) handleSemanticIndexPreview(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	kind := strings.TrimSpace(c.Query("kind"))
	talker := strings.TrimSpace(c.Query("talker"))
	limit := parseIntDefault(c.Query("limit"), 20)
	offset := parseIntDefault(c.Query("offset"), 0)
	preview, err := s.semantic.PreviewIndexScoped(kind, talker, limit, offset)
	if err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, preview, c.Query("format"))
}

func semanticRebuildBoolQuery(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Service) handleSemanticRebuild(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	reset := semanticRebuildBoolQuery(c.Query("reset"))
	if semanticRebuildBoolQuery(c.Query("resume")) {
		status := s.semantic.Status()
		if status.Paused {
			if err := s.semantic.Resume(12 * time.Hour); err != nil {
				c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": s.semantic.Status()})
				return
			}
			if status.PausedMode == "rebuild" {
				writeByFormat(c, gin.H{"ok": true, "accepted": true, "resumed": true, "status": s.semantic.Status()}, c.Query("format"))
				return
			}
		}
	}
	if err := s.semantic.StartRebuild(12*time.Hour, reset); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": s.semantic.Status()})
		return
	}
	writeByFormat(c, gin.H{"ok": true, "accepted": true, "status": s.semantic.Status()}, c.Query("format"))
}

func (s *Service) handleSemanticPause(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	if err := s.semantic.Pause(); err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, gin.H{"ok": true, "status": s.semantic.Status()}, c.Query("format"))
}

func (s *Service) handleSemanticResume(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	if err := s.semantic.Resume(12 * time.Hour); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": s.semantic.Status()})
		return
	}
	writeByFormat(c, gin.H{"ok": true, "status": s.semantic.Status()}, c.Query("format"))
}

func (s *Service) handleSemanticClear(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	if err := s.semantic.Clear(); err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, gin.H{"ok": true, "status": s.semantic.Status()}, c.Query("format"))
}

func (s *Service) handleSemanticSearch(c *gin.Context) {
	if s.semantic == nil {
		errors.Err(c, fmt.Errorf("semantic manager unavailable"))
		return
	}
	if err := s.ensureSemanticIndexReady(); err != nil {
		errors.Err(c, err)
		return
	}
	query := strings.TrimSpace(c.Query("query"))
	if query == "" {
		query = strings.TrimSpace(c.Query("keyword"))
	}
	if query == "" {
		errors.Err(c, errors.InvalidArg("query"))
		return
	}
	limit := 0
	if strings.TrimSpace(c.Query("limit")) != "" {
		limit, _ = strconv.Atoi(c.Query("limit"))
	}
	limit = semanticSearchTopN(limit, c.Query("depth"))
	rerank := strings.EqualFold(strings.TrimSpace(c.DefaultQuery("rerank", "1")), "1") ||
		strings.EqualFold(strings.TrimSpace(c.Query("rerank")), "true")
	talker := strings.TrimSpace(c.Query("chat"))
	sourceLimit, _ := strconv.Atoi(c.DefaultQuery("source_limit", "50"))
	talkers, err := s.semanticTalkerScope(talker, c.Query("chats"), sourceLimit)
	if err != nil {
		errors.Err(c, err)
		return
	}
	windowKey := semanticEffectiveWindow(query, c.DefaultQuery("window", "7d"))
	_, _, start, end := parseSemanticWindow(windowKey)
	result, err := s.semantic.SearchWithMetaScoped(c.Request.Context(), query, talkers, start, end, limit, rerank)
	if err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, gin.H{
		"query":          query,
		"chat":           talker,
		"source_count":   len(talkers),
		"window":         windowKey,
		"depth":          normalizeSemanticDepth(c.Query("depth")),
		"count":          len(result.Hits),
		"rerank":         rerank,
		"rerank_tried":   result.RerankTried,
		"rerank_applied": result.RerankApplied,
		"rerank_error":   result.RerankError,
		"results":        result.Hits,
	}, c.Query("format"))
}

func (s *Service) handleSemanticQA(c *gin.Context) {
	req, err := s.parseSemanticQARequest(c)
	if err != nil {
		errors.Err(c, err)
		return
	}
	payload, err := s.executeSemanticQA(c.Request.Context(), req, nil)
	if err != nil {
		errors.Err(c, err)
		return
	}
	writeByFormat(c, payload, c.Query("format"))
}

func (s *Service) handleSemanticQAStream(c *gin.Context) {
	req, err := s.parseSemanticQARequest(c)
	if err != nil {
		errors.Err(c, err)
		return
	}

	w := c.Writer
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	writeEvent := func(event string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	payload, err := s.executeSemanticQA(c.Request.Context(), req, func(delta string) error {
		return writeEvent("delta", gin.H{"text": delta})
	})
	if err != nil {
		_ = writeEvent("error", gin.H{"error": err.Error()})
		return
	}
	_ = writeEvent("done", payload)
}

func (s *Service) handleSemanticTopics(c *gin.Context) {
	if err := s.ensureSemanticIndexReady(); err != nil {
		errors.Err(c, err)
		return
	}
	chat := strings.TrimSpace(c.Query("chat"))
	windowKey, windowLabel, start, end := parseSemanticWindow(c.Query("window"))
	msgs, truncated, err := s.collectSemanticMessages(chat, start, end)
	if err != nil {
		errors.Err(c, err)
		return
	}
	topics := summarizeTopics(msgs, 50)
	daily := summarizeDailyMessages(msgs, start, end)
	summary, summaryErr := s.summarizeSemantic(c.Request.Context(), "主题趋势分析", gin.H{
		"window": windowLabel,
		"chat":   chat,
		"count":  len(msgs),
		"topics": topics,
		"daily":  daily,
	})
	writeByFormat(c, gin.H{
		"chat":          chat,
		"window":        windowKey,
		"window_label":  windowLabel,
		"from":          formatWindowTime(start),
		"to":            formatWindowTime(end),
		"count":         len(msgs),
		"truncated":     truncated,
		"topics":        topics,
		"daily":         daily,
		"summary":       summary,
		"summary_error": errorString(summaryErr),
	}, c.Query("format"))
}

func (s *Service) handleDashboardTrend(c *gin.Context) {
	chat := strings.TrimSpace(c.Query("chat"))
	windowKey, windowLabel, start, end := parseSemanticWindow(c.Query("window"))
	sampleStrategy := normalizeDashboardSampleStrategy(c.DefaultQuery("sample", "balanced"))
	summaryConfig := conf.NormalizeSemanticConfig(conf.SemanticConfig{})
	summaryOptions := dashboardSummaryOptions(summaryConfig)
	if s.conf != nil {
		if cfg := s.conf.GetSemanticConfig(); cfg != nil {
			summaryConfig = conf.NormalizeSemanticConfig(*cfg)
			summaryOptions = dashboardSummaryOptions(summaryConfig)
		}
	}
	wantSummary := strings.EqualFold(strings.TrimSpace(c.DefaultQuery("summary", "1")), "1")
	wantPreview := strings.EqualFold(strings.TrimSpace(c.Query("preview")), "1")
	if !wantSummary && !wantPreview {
		daily, count, truncated, err := s.fastDashboardTrendDaily(chat, start, end)
		if err != nil {
			errors.Err(c, err)
			return
		}
		writeByFormat(c, gin.H{
			"chat":            chat,
			"window":          windowKey,
			"window_label":    windowLabel,
			"from":            formatWindowTime(start),
			"to":              formatWindowTime(end),
			"count":           count,
			"truncated":       truncated,
			"topics":          []map[string]any{},
			"topics_source":   "daily_counts",
			"topics_error":    "",
			"mentions":        []map[string]any{},
			"preview":         dashboardSummaryPreview{},
			"daily":           daily,
			"sample_strategy": sampleStrategy,
			"summary":         "",
			"summary_error":   "",
			"source":          "daily_counts",
		}, c.Query("format"))
		return
	}
	msgs, truncated, err := s.collectSemanticMessages(chat, start, end)
	if err != nil {
		errors.Err(c, err)
		return
	}
	daily := summarizeDailyMessages(msgs, start, end)
	topicsSource := "local_fallback"
	topicsErr := error(nil)
	topics := summarizeTopics(msgs, 50)
	if wantSummary && summaryOptions.UseLLMTopics {
		if llmTopics, err := s.extractDashboardTopicsWithLLM(c.Request.Context(), msgs, 50); err == nil && len(llmTopics) > 0 {
			topics = llmTopics
			topicsSource = "llm"
		} else if err != nil {
			topicsErr = err
		}
	}
	mentions := summarizeMentions(msgs, 20)
	preview := buildDashboardSummaryPreview(msgs, topics, 10)
	summary := ""
	summaryErr := error(nil)
	summaryCached := false
	summaryCachedAt := ""
	summaryCacheKey := dashboardSummaryCacheKeyForConfig(chat, windowKey, sampleStrategy, start, end, msgs, summaryConfig)
	if wantSummary && !strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "1") {
		if cached, ok := s.getDashboardSummaryCache(summaryCacheKey); ok {
			summary = cached.Summary
			summaryCached = true
			summaryCachedAt = cached.CachedAt.Format(time.RFC3339)
			wantSummary = false
		}
	}
	if wantSummary {
		rawMessages := dashboardSummaryMessageRowsByStrategy(msgs, dashboardSummaryRawMessageLimit, sampleStrategy, topics)
		summary, summaryErr = s.summarizeSemanticWithTimeout(c.Request.Context(), "仪表盘热点摘要", gin.H{
			"window":              windowLabel,
			"chat":                chat,
			"count":               len(msgs),
			"sample_strategy":     sampleStrategy,
			"raw_message_sampled": len(rawMessages) < len(msgs),
			"raw_message_count":   len(rawMessages),
			"raw_message_limit":   dashboardSummaryRawMessageLimit,
			"raw_messages":        rawMessages,
			"daily":               lastN(daily, dashboardSummaryDailyLimit),
			"llm_topics":          firstN(topics, dashboardSummaryTopicLimit),
			"topics_source":       topicsSource,
			"top_mentions":        firstN(mentions, dashboardSummaryMentionLimit),
			"instruction":         "请优先基于 raw_messages 原始聊天内容自行提炼热点，llm_topics 是已由模型归并过的候选主题，top_mentions 表示被 @ 最多的人。输出 Markdown 中文仪表盘热点摘要，包含：1. 主要结论；2. 值得关注的变化；3. 被 @ 关注点；4. 不确定性与使用提醒。不要逐条复述原始消息，不要编造统计中没有的信息。",
		}, summaryOptions.Timeout)
		if summaryErr == nil && strings.TrimSpace(summary) != "" {
			s.setDashboardSummaryCache(summaryCacheKey, summary)
		}
	}
	writeByFormat(c, gin.H{
		"chat":                  chat,
		"window":                windowKey,
		"window_label":          windowLabel,
		"from":                  formatWindowTime(start),
		"to":                    formatWindowTime(end),
		"count":                 len(msgs),
		"truncated":             truncated,
		"topics":                topics,
		"topics_source":         topicsSource,
		"topics_error":          errorString(topicsErr),
		"mentions":              mentions,
		"preview":               preview,
		"daily":                 daily,
		"sample_strategy":       sampleStrategy,
		"summary":               summary,
		"summary_error":         errorString(summaryErr),
		"summary_error_kind":    dashboardSummaryErrorKind(summaryErr),
		"summary_error_message": dashboardSummaryErrorMessage(summaryErr),
		"summary_cached":        summaryCached,
		"summary_cached_at":     summaryCachedAt,
		"source":                "messages",
	}, c.Query("format"))
}

func (s *Service) handleDashboardSummaryJobCreate(c *gin.Context) {
	job, refresh, err := s.prepareDashboardSummaryJob(c)
	if err != nil {
		errors.Err(c, err)
		return
	}
	if !refresh && s.analyticsCache != nil {
		if cached, ok := s.analyticsCache.getDashboardSummary(job.CacheKey); ok {
			cachedJob := dashboardSummaryJobFromCachedPayload(job.CacheKey, cached)
			cachedJob.BasePayload = mergeDashboardSummaryPayload(job.BasePayload, cachedJob.BasePayload)
			cachedJob.Diagnostics = mergeDashboardSummaryPayload(job.Diagnostics, cachedJob.Diagnostics)
			cachedJob.Model = job.Model
			cachedJob.PromptVersion = job.PromptVersion
			registered, _ := s.registerDashboardSummaryJob(cachedJob)
			writeByFormat(c, dashboardSummaryJobResponse(registered), c.Query("format"))
			return
		}
	}
	registered, reused := s.registerDashboardSummaryJob(job)
	if !reused {
		go s.runDashboardSummaryJob(registered.ID)
	}
	writeByFormat(c, dashboardSummaryJobResponse(registered), c.Query("format"))
}

func (s *Service) handleDashboardSummaryJobGet(c *gin.Context) {
	jobID := strings.TrimSpace(c.Param("job_id"))
	job, ok := s.getDashboardSummaryJob(jobID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "summary job not found"})
		return
	}
	writeByFormat(c, dashboardSummaryJobResponse(job), c.Query("format"))
}

func (s *Service) handleDashboardSummaryJobStream(c *gin.Context) {
	jobID := strings.TrimSpace(c.Param("job_id"))
	job, ok := s.getDashboardSummaryJob(jobID)
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "summary job not found"})
		return
	}

	w := c.Writer
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	writeEvent := func(event string, payload any) error {
		raw, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw); err != nil {
			return err
		}
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}
	emit := func(event string, job *dashboardSummaryJob, delta string) error {
		payload := dashboardSummaryJobResponse(job)
		if delta != "" {
			payload["delta"] = delta
		}
		return writeEvent(event, payload)
	}

	if err := emit("snapshot", job, ""); err != nil {
		return
	}
	lastStatus := job.Status
	lastSummary := job.Summary
	lastUpdated := job.UpdatedAt
	if dashboardSummaryJobTerminal(job.Status) {
		_ = emit("done", job, "")
		return
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-c.Request.Context().Done():
			return
		case <-keepalive.C:
			if err := writeEvent("keepalive", gin.H{"ts": time.Now().Format(time.RFC3339)}); err != nil {
				return
			}
		case <-ticker.C:
			job, ok := s.getDashboardSummaryJob(jobID)
			if !ok {
				_ = writeEvent("error", gin.H{"error": "summary job not found"})
				return
			}
			event := ""
			delta := ""
			if job.Summary != lastSummary {
				event = "delta"
				if strings.HasPrefix(job.Summary, lastSummary) {
					delta = strings.TrimPrefix(job.Summary, lastSummary)
				}
			} else if job.Status != lastStatus || !job.UpdatedAt.Equal(lastUpdated) {
				event = "snapshot"
			}
			if event != "" {
				if err := emit(event, job, delta); err != nil {
					return
				}
			}
			lastStatus = job.Status
			lastSummary = job.Summary
			lastUpdated = job.UpdatedAt
			if dashboardSummaryJobTerminal(job.Status) {
				_ = emit("done", job, "")
				return
			}
		}
	}
}

func (s *Service) prepareDashboardSummaryJob(c *gin.Context) (*dashboardSummaryJob, bool, error) {
	chat := strings.TrimSpace(c.Query("chat"))
	windowKey, windowLabel, start, end := parseSemanticWindow(c.Query("window"))
	sampleStrategy := normalizeDashboardSampleStrategy(c.DefaultQuery("sample", "balanced"))
	refresh := strings.EqualFold(strings.TrimSpace(c.Query("refresh")), "1")
	cfg := conf.NormalizeSemanticConfig(conf.SemanticConfig{})
	if s.conf != nil {
		if cur := s.conf.GetSemanticConfig(); cur != nil {
			cfg = conf.NormalizeSemanticConfig(*cur)
		}
	}
	summaryOptions := dashboardSummaryOptions(cfg)
	msgs, truncated, err := s.collectSemanticMessages(chat, start, end)
	if err != nil {
		return nil, refresh, err
	}
	daily := summarizeDailyMessages(msgs, start, end)
	topics := summarizeTopics(msgs, 50)
	mentions := summarizeMentions(msgs, 20)
	preview := buildDashboardSummaryPreview(msgs, topics, 10)
	rawMessages := dashboardSummaryMessageRowsByStrategy(msgs, dashboardSummaryRawMessageLimit, sampleStrategy, topics)
	cacheKey := dashboardSummaryCacheKeyForConfig(chat, windowKey, sampleStrategy, start, end, msgs, cfg)
	diagnostics := gin.H{
		"cache_key":                cacheKey,
		"chat_provider":            strings.TrimSpace(cfg.ChatProvider),
		"chat_model":               strings.TrimSpace(cfg.ChatModel),
		"model":                    strings.TrimSpace(cfg.ChatProvider) + "/" + strings.TrimSpace(cfg.ChatModel),
		"prompt_version":           dashboardSummaryPromptVersion,
		"summary_token_cap":        semantic.SummaryChatMaxTokens,
		"think":                    false,
		"timeout_seconds":          int(summaryOptions.Timeout / time.Second),
		"raw_message_count":        len(rawMessages),
		"raw_message_limit":        dashboardSummaryRawMessageLimit,
		"raw_message_sampled":      len(rawMessages) < len(msgs),
		"source_message_count":     len(msgs),
		"sample_strategy":          sampleStrategy,
		"persistent_cache_enabled": s.analyticsCache != nil,
	}
	basePayload := gin.H{
		"chat":                  chat,
		"window":                windowKey,
		"window_label":          windowLabel,
		"from":                  formatWindowTime(start),
		"to":                    formatWindowTime(end),
		"count":                 len(msgs),
		"truncated":             truncated,
		"topics":                topics,
		"topics_source":         "local_fallback",
		"topics_error":          "",
		"mentions":              mentions,
		"preview":               preview,
		"daily":                 daily,
		"sample_strategy":       sampleStrategy,
		"summary":               "",
		"summary_error":         "",
		"summary_error_kind":    "",
		"summary_error_message": "",
		"summary_cached":        false,
		"summary_cached_at":     "",
		"source":                "summary_job",
	}
	summaryPayload := gin.H{
		"window":              windowLabel,
		"chat":                chat,
		"count":               len(msgs),
		"sample_strategy":     sampleStrategy,
		"raw_message_sampled": len(rawMessages) < len(msgs),
		"raw_message_count":   len(rawMessages),
		"raw_message_limit":   dashboardSummaryRawMessageLimit,
		"raw_messages":        rawMessages,
		"daily":               lastN(daily, dashboardSummaryDailyLimit),
		"llm_topics":          firstN(topics, dashboardSummaryTopicLimit),
		"topics_source":       "local_fallback",
		"top_mentions":        firstN(mentions, dashboardSummaryMentionLimit),
		"instruction":         "请基于 raw_messages 原始聊天内容提炼热点，输出简洁中文仪表盘热点摘要，不要逐条复述原始消息，不要编造统计中没有的信息。",
	}
	now := time.Now()
	return &dashboardSummaryJob{
		CacheKey:       cacheKey,
		Status:         dashboardSummaryStatusQueued,
		BasePayload:    basePayload,
		SummaryPayload: summaryPayload,
		SummaryTitle:   "仪表盘热点摘要",
		Diagnostics:    diagnostics,
		Model:          strings.TrimSpace(cfg.ChatProvider) + "/" + strings.TrimSpace(cfg.ChatModel),
		PromptVersion:  dashboardSummaryPromptVersion,
		Timeout:        summaryOptions.Timeout,
		CreatedAt:      now,
		UpdatedAt:      now,
	}, refresh, nil
}

func (s *Service) runDashboardSummaryJob(jobID string) {
	if s == nil || strings.TrimSpace(jobID) == "" {
		return
	}
	if s.summaryJobSem == nil {
		s.summaryJobSem = make(chan struct{}, 1)
	}
	s.summaryJobSem <- struct{}{}
	defer func() { <-s.summaryJobSem }()

	var title string
	var payload gin.H
	var timeout time.Duration
	s.updateDashboardSummaryJob(jobID, func(job *dashboardSummaryJob) {
		job.Status = dashboardSummaryStatusRunning
		job.StartedAt = time.Now()
		title = job.SummaryTitle
		payload = cloneStatsPayload(job.SummaryPayload)
		timeout = job.Timeout
	})
	if strings.TrimSpace(title) == "" || payload == nil {
		return
	}
	summary, summaryErr := s.summarizeSemanticStreamWithTimeout(context.Background(), title, payload, timeout, func(delta string) error {
		if strings.TrimSpace(delta) == "" {
			return nil
		}
		s.updateDashboardSummaryJob(jobID, func(job *dashboardSummaryJob) {
			job.Summary += delta
		})
		return nil
	})
	if summaryErr == nil && strings.TrimSpace(summary) == "" {
		summaryErr = fmt.Errorf("summary returned empty content")
	}
	finishedAt := time.Now()
	s.updateDashboardSummaryJob(jobID, func(job *dashboardSummaryJob) {
		job.FinishedAt = finishedAt
		if summaryErr != nil {
			job.Status = dashboardSummaryStatusFailed
			job.SummaryError = errorString(summaryErr)
			job.SummaryErrorKind = dashboardSummaryErrorKind(summaryErr)
			job.SummaryErrorMessage = dashboardSummaryErrorMessage(summaryErr)
			if job.SummaryErrorMessage == "" {
				job.SummaryErrorMessage = "AI 摘要暂时不可用，已显示本地统计和高频主题词。"
			}
			return
		}
		job.Status = dashboardSummaryStatusCompleted
		job.Summary = strings.TrimSpace(summary)
		job.SummaryError = ""
		job.SummaryErrorKind = ""
		job.SummaryErrorMessage = ""
	})
	job, ok := s.getDashboardSummaryJob(jobID)
	if !ok || job == nil || job.Status != dashboardSummaryStatusCompleted {
		return
	}
	if s.analyticsCache != nil {
		s.analyticsCache.setDashboardSummary(job.CacheKey, dashboardSummaryJobResponse(job), job.Model, job.PromptVersion, dashboardSummaryCacheTTL)
		s.updateDashboardSummaryJob(jobID, func(job *dashboardSummaryJob) {
			job.PersistentCacheWrite = true
		})
	}
	s.setDashboardSummaryCache(job.CacheKey, job.Summary)
}

func dashboardSummaryJobFromCachedPayload(cacheKey string, payload gin.H) *dashboardSummaryJob {
	now := time.Now()
	diagnostics := gin.H{}
	if raw, ok := payload["diagnostics"].(map[string]any); ok {
		for k, v := range raw {
			diagnostics[k] = v
		}
	} else if raw, ok := payload["diagnostics"].(gin.H); ok {
		diagnostics = cloneStatsPayload(raw)
	}
	return &dashboardSummaryJob{
		CacheKey:            cacheKey,
		Status:              dashboardSummaryStatusCached,
		BasePayload:         cloneStatsPayload(payload),
		Summary:             stringFromDashboardSummaryPayload(payload["summary"]),
		SummaryError:        "",
		SummaryErrorKind:    "",
		SummaryErrorMessage: "",
		Diagnostics:         diagnostics,
		CreatedAt:           now,
		UpdatedAt:           now,
		FinishedAt:          now,
		PersistentCacheHit:  true,
	}
}

func mergeDashboardSummaryPayload(base, overlay gin.H) gin.H {
	out := cloneStatsPayload(base)
	if out == nil {
		out = gin.H{}
	}
	for k, v := range overlay {
		out[k] = v
	}
	return out
}

func stringFromDashboardSummaryPayload(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

type dashboardSummaryRuntimeOptions struct {
	UseLLMTopics bool
	Timeout      time.Duration
}

func dashboardSummaryOptions(cfg conf.SemanticConfig) dashboardSummaryRuntimeOptions {
	cfg = conf.NormalizeSemanticConfig(cfg)
	return dashboardSummaryRuntimeOptions{
		UseLLMTopics: cfg.SummaryUseLLMTopics,
		Timeout:      time.Duration(cfg.SummaryTimeoutSeconds) * time.Second,
	}
}

func dashboardSummaryErrorKind(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "context deadline exceeded"),
		strings.Contains(msg, "deadline exceeded"),
		strings.Contains(msg, "timeout"),
		strings.Contains(msg, "timed out"):
		return "timeout"
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "connectex"),
		strings.Contains(msg, "no connection could be made"):
		return "unavailable"
	default:
		return "error"
	}
}

func dashboardSummaryErrorMessage(err error) string {
	switch dashboardSummaryErrorKind(err) {
	case "timeout":
		return "本地 AI 摘要生成超时。已保留本地主题词和统计结果；可以缩小时间范围、选择单个群聊、换用更小模型或稍后重试。"
	case "unavailable":
		return "本地 AI 服务不可用。请确认 Ollama 已启动，并且聊天模型已下载。"
	case "error":
		return "AI 摘要暂时不可用，已显示本地统计和高频主题词。"
	default:
		return ""
	}
}

type dashboardOverviewSummary struct {
	TotalMessages   int64    `json:"total_messages" yaml:"total_messages"`
	ActiveGroups    int      `json:"active_groups" yaml:"active_groups"`
	ActiveSenders   int      `json:"active_senders" yaml:"active_senders"`
	ActiveSenderIDs []string `json:"active_sender_ids" yaml:"active_sender_ids"`
}

type dashboardComparisonMetric struct {
	Current  int64   `json:"current" yaml:"current"`
	Previous int64   `json:"previous" yaml:"previous"`
	Delta    int64   `json:"delta" yaml:"delta"`
	DeltaPct float64 `json:"delta_pct" yaml:"delta_pct"`
}

type dashboardOverviewComparison struct {
	WindowLabel   string                    `json:"window_label" yaml:"window_label"`
	BaselineLabel string                    `json:"baseline_label" yaml:"baseline_label"`
	TotalMessages dashboardComparisonMetric `json:"total_messages" yaml:"total_messages"`
	ActiveGroups  dashboardComparisonMetric `json:"active_groups" yaml:"active_groups"`
	ActiveSenders dashboardComparisonMetric `json:"active_senders" yaml:"active_senders"`
	BaselineFrom  string                    `json:"baseline_from" yaml:"baseline_from"`
	BaselineTo    string                    `json:"baseline_to" yaml:"baseline_to"`
}

func buildDashboardOverviewSummary(items []statsResponse) dashboardOverviewSummary {
	summary := dashboardOverviewSummary{}
	activeSenderIDs := map[string]struct{}{}
	for _, item := range items {
		if item.Total <= 0 {
			continue
		}
		summary.TotalMessages += int64(item.Total)
		summary.ActiveGroups++
		for _, rawID := range item.ActiveSenderIDs {
			id := strings.TrimSpace(rawID)
			if id == "" {
				continue
			}
			activeSenderIDs[id] = struct{}{}
		}
	}
	summary.ActiveSenderIDs = make([]string, 0, len(activeSenderIDs))
	for id := range activeSenderIDs {
		summary.ActiveSenderIDs = append(summary.ActiveSenderIDs, id)
	}
	sort.Strings(summary.ActiveSenderIDs)
	summary.ActiveSenders = len(summary.ActiveSenderIDs)
	return summary
}

func topDashboardGroupStats(items []statsResponse, limit int) []statsResponse {
	if limit <= 0 {
		return nil
	}
	filtered := make([]statsResponse, 0, len(items))
	for _, item := range items {
		if item.Total <= 0 {
			continue
		}
		filtered = append(filtered, item)
	}
	sort.SliceStable(filtered, func(i, j int) bool {
		if filtered[i].Total != filtered[j].Total {
			return filtered[i].Total > filtered[j].Total
		}
		left := strings.TrimSpace(filtered[i].Chat)
		if left == "" {
			left = filtered[i].UserName
		}
		right := strings.TrimSpace(filtered[j].Chat)
		if right == "" {
			right = filtered[j].UserName
		}
		return left < right
	})
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered
}

func dashboardComparisonWindow(start, end time.Time) (time.Time, time.Time, bool) {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return time.Time{}, time.Time{}, false
	}
	startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	endDay := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())
	days := int(endDay.Sub(startDay)/(24*time.Hour)) + 1
	if days <= 0 || days > 370 {
		return time.Time{}, time.Time{}, false
	}
	prevEnd := startDay.Add(-time.Nanosecond)
	prevStart := startDay.AddDate(0, 0, -days)
	return prevStart, prevEnd, true
}

func dashboardSingleDayStatDate(start, end time.Time) (string, bool) {
	if start.IsZero() || end.IsZero() || end.Before(start) {
		return "", false
	}
	startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	endDay := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())
	if !startDay.Equal(endDay) {
		return "", false
	}
	return startDay.Format("2006-01-02"), true
}

func buildDashboardOverviewComparison(current, previous dashboardOverviewSummary, windowLabel, baselineLabel string) dashboardOverviewComparison {
	return dashboardOverviewComparison{
		WindowLabel:   windowLabel,
		BaselineLabel: baselineLabel,
		TotalMessages: dashboardComparisonMetricFrom(current.TotalMessages, previous.TotalMessages),
		ActiveGroups:  dashboardComparisonMetricFrom(int64(current.ActiveGroups), int64(previous.ActiveGroups)),
		ActiveSenders: dashboardComparisonMetricFrom(int64(current.ActiveSenders), int64(previous.ActiveSenders)),
	}
}

func dashboardComparisonMetricFrom(current, previous int64) dashboardComparisonMetric {
	delta := current - previous
	pct := 0.0
	if previous > 0 {
		pct = float64(delta) * 100 / float64(previous)
	}
	return dashboardComparisonMetric{
		Current:  current,
		Previous: previous,
		Delta:    delta,
		DeltaPct: pct,
	}
}

func dashboardComparisonLabels(start, end time.Time) (string, string) {
	if start.IsZero() || end.IsZero() {
		return "当前窗口", "上一窗口"
	}
	startDay := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	endDay := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())
	days := int(endDay.Sub(startDay)/(24*time.Hour)) + 1
	today := time.Now()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, today.Location())
	if days == 1 && startDay.Equal(todayStart) {
		return "今天", "昨天"
	}
	if days > 0 && days <= 370 {
		return fmt.Sprintf("近%d天", days), fmt.Sprintf("上个%d天", days)
	}
	return "当前窗口", "上一窗口"
}

func dashboardComparisonCacheKey(sinceUnix, untilUnix int64, rawTime string) string {
	return fmt.Sprintf("dashboard-comparison:%d:%d:%s", sinceUnix, untilUnix, strings.TrimSpace(rawTime))
}

func (s *Service) handleDashboardOverview(c *gin.Context) {
	format := c.Query("format")
	rawTime := strings.TrimSpace(c.Query("time"))
	comparisonMode := strings.ToLower(strings.TrimSpace(c.DefaultQuery("comparison", "1")))
	includeComparison := true
	asyncComparison := false
	switch comparisonMode {
	case "0", "false", "off", "no":
		includeComparison = false
	case "async", "background":
		asyncComparison = true
	}
	start, end, _, err := parseSinceUntil(c.Query("time"), c.Query("since"), c.Query("until"))
	if err != nil {
		errors.Err(c, err)
		return
	}
	sinceUnix := int64(0)
	untilUnix := int64(0)
	if !start.IsZero() {
		sinceUnix = start.Unix()
	}
	if !end.IsZero() {
		untilUnix = end.Unix()
	}
	cacheKey := fmt.Sprintf("dashboard-overview:%d:%d:%s:%t", sinceUnix, untilUnix, rawTime, includeComparison)
	if cached, ok := s.getStatsCache(cacheKey); ok {
		writeByFormat(c, cached, format)
		return
	}
	if s.analyticsCache != nil {
		if cached, ok := s.analyticsCache.getOverview(cacheKey); ok {
			s.setStatsCache(cacheKey, cached, 5*time.Minute)
			writeByFormat(c, cached, format)
			return
		}
	}

	sessions, err := s.db.GetSessions("", 5000, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	groupTalkers := make([]string, 0)
	totalGroups := 0
	if sessions != nil {
		for _, sess := range sessions.Items {
			if sess == nil || classifyChatType(sess.UserName) != "group" {
				continue
			}
			totalGroups++
			groupTalkers = append(groupTalkers, sess.UserName)
		}
	}
	responses := s.buildDashboardOverviewStatsResponses(groupTalkers, start, end, rawTime, sinceUnix, untilUnix)
	summary := buildDashboardOverviewSummary(responses)
	if statDate, ok := dashboardSingleDayStatDate(start, end); ok && s.analyticsCache != nil {
		items := append([]statsResponse(nil), responses...)
		go s.analyticsCache.setTalkerStats(statDate, items)
	}
	payload := gin.H{
		"total_messages":    summary.TotalMessages,
		"active_groups":     summary.ActiveGroups,
		"total_groups":      totalGroups,
		"active_senders":    summary.ActiveSenders,
		"active_sender_ids": summary.ActiveSenderIDs,
		"top_groups":        topDashboardGroupStats(responses, 10),
		"query_since":       sinceUnix,
		"query_until":       untilUnix,
		"query_range_label": statsQueryRangeLabel(rawTime, sinceUnix, untilUnix),
	}
	if includeComparison && asyncComparison {
		comparisonKey := dashboardComparisonCacheKey(sinceUnix, untilUnix, rawTime)
		if s.analyticsCache != nil {
			if cached, ok := s.analyticsCache.getOverview(comparisonKey); ok {
				if comparison, ok := cached["comparison"]; ok {
					payload["comparison"] = comparison
				}
			}
		}
		if _, ok := payload["comparison"]; !ok {
			payload["comparison_pending"] = true
			groupCopy := append([]string(nil), groupTalkers...)
			s.startDashboardOverviewComparisonJob(comparisonKey, groupCopy, start, end, rawTime, summary)
		}
	} else if includeComparison {
		if prevStart, prevEnd, ok := dashboardComparisonWindow(start, end); ok {
			prevSince := prevStart.Unix()
			prevUntil := prevEnd.Unix()
			prevResponses := s.buildDashboardOverviewStatsResponses(groupTalkers, prevStart, prevEnd, rawTime, prevSince, prevUntil)
			prevSummary := buildDashboardOverviewSummary(prevResponses)
			windowLabel, baselineLabel := dashboardComparisonLabels(start, end)
			comparison := buildDashboardOverviewComparison(summary, prevSummary, windowLabel, baselineLabel)
			comparison.BaselineFrom = formatWindowTime(prevStart)
			comparison.BaselineTo = formatWindowTime(prevEnd)
			payload["comparison"] = comparison
		}
	}
	cacheTTL := 5 * time.Minute
	if pending, _ := payload["comparison_pending"].(bool); pending {
		cacheTTL = 2 * time.Second
	}
	s.setStatsCache(cacheKey, payload, cacheTTL)
	if s.analyticsCache != nil && cacheTTL > 2*time.Second {
		s.analyticsCache.setOverview(cacheKey, payload, 15*time.Minute)
	}
	writeByFormat(c, payload, format)
}

func (s *Service) buildDashboardOverviewStatsResponses(groupTalkers []string, start, end time.Time, rawTime string, sinceUnix, untilUnix int64) []statsResponse {
	responses := make([]statsResponse, 0, len(groupTalkers))
	if len(groupTalkers) == 0 {
		return responses
	}
	if statsByTalker, err := s.db.GetMessageStatsForTalkers(start, end, groupTalkers); err == nil {
		for _, talker := range groupTalkers {
			stats := statsByTalker[talker]
			if stats == nil {
				continue
			}
			responses = append(responses, s.buildStatsResponseFromAggregate(talker, rawTime, sinceUnix, untilUnix, stats))
		}
		return responses
	} else {
		log.Debug().Err(err).Msg("batch dashboard overview stats unavailable, falling back to per-group stats")
	}

	for _, talker := range groupTalkers {
		stats, err := s.db.GetMessageStats(start, end, talker)
		if err != nil {
			continue
		}
		responses = append(responses, s.buildStatsResponseFromAggregate(talker, rawTime, sinceUnix, untilUnix, stats))
	}
	return responses
}

func (s *Service) startDashboardOverviewComparisonJob(cacheKey string, groupTalkers []string, start, end time.Time, rawTime string, summary dashboardOverviewSummary) {
	if s == nil || strings.TrimSpace(cacheKey) == "" {
		return
	}
	s.dashboardComparisonJobsMu.Lock()
	if s.dashboardComparisonJobs == nil {
		s.dashboardComparisonJobs = map[string]struct{}{}
	}
	if _, exists := s.dashboardComparisonJobs[cacheKey]; exists {
		s.dashboardComparisonJobsMu.Unlock()
		return
	}
	s.dashboardComparisonJobs[cacheKey] = struct{}{}
	s.dashboardComparisonJobsMu.Unlock()

	go func() {
		defer func() {
			s.dashboardComparisonJobsMu.Lock()
			delete(s.dashboardComparisonJobs, cacheKey)
			s.dashboardComparisonJobsMu.Unlock()
		}()
		s.buildAndCacheDashboardOverviewComparison(cacheKey, groupTalkers, start, end, rawTime, summary)
	}()
}

func (s *Service) buildAndCacheDashboardOverviewComparison(cacheKey string, groupTalkers []string, start, end time.Time, rawTime string, summary dashboardOverviewSummary) {
	if s == nil || s.analyticsCache == nil || strings.TrimSpace(cacheKey) == "" {
		return
	}
	prevStart, prevEnd, ok := dashboardComparisonWindow(start, end)
	if !ok {
		return
	}
	prevSince := prevStart.Unix()
	prevUntil := prevEnd.Unix()
	prevResponses := s.buildDashboardOverviewStatsResponses(groupTalkers, prevStart, prevEnd, rawTime, prevSince, prevUntil)
	prevSummary := buildDashboardOverviewSummary(prevResponses)
	windowLabel, baselineLabel := dashboardComparisonLabels(start, end)
	comparison := buildDashboardOverviewComparison(summary, prevSummary, windowLabel, baselineLabel)
	comparison.BaselineFrom = formatWindowTime(prevStart)
	comparison.BaselineTo = formatWindowTime(prevEnd)
	s.analyticsCache.setOverview(cacheKey, gin.H{"comparison": comparison}, 30*time.Minute)
}

func (s *Service) fastDashboardTrendDaily(chat string, start, end time.Time) ([]map[string]any, int, bool, error) {
	talkers := make([]string, 0, 128)
	chat = strings.TrimSpace(chat)
	if chat != "" {
		talkers = append(talkers, chat)
	} else {
		sessions, err := s.db.GetSessions("", 5000, 0)
		if err != nil {
			return nil, 0, false, err
		}
		if sessions != nil {
			for _, sess := range sessions.Items {
				if sess == nil || classifyChatType(sess.UserName) != "group" {
					continue
				}
				if talker := strings.TrimSpace(sess.UserName); talker != "" {
					talkers = append(talkers, talker)
				}
			}
		}
	}
	if len(talkers) == 0 {
		return fillDailyMessageCounts(nil, start, end), 0, false, nil
	}
	counts, err := s.db.GetDailyMessageCountsForTalkers(start, end, talkers)
	if err != nil {
		return nil, 0, false, err
	}
	total := int64(0)
	for _, item := range counts {
		total += item.Count
	}
	return fillDailyMessageCounts(counts, start, end), int(total), false, nil
}

func (s *Service) handleSemanticProfiles(c *gin.Context) {
	if err := s.ensureSemanticIndexReady(); err != nil {
		errors.Err(c, err)
		return
	}
	chat := strings.TrimSpace(c.Query("chat"))
	windowKey, windowLabel, start, end := parseSemanticWindow(c.Query("window"))
	msgs, truncated, err := s.collectSemanticMessages(chat, start, end)
	if err != nil {
		errors.Err(c, err)
		return
	}
	type prof struct {
		Sender      string           `json:"sender"`
		SenderName  string           `json:"sender_name"`
		Messages    int              `json:"messages"`
		TopKeywords []map[string]any `json:"top_keywords"`
	}
	counts := map[string]int{}
	names := map[string]string{}
	texts := map[string][]string{}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		sender := strings.TrimSpace(m.Sender)
		if sender == "" {
			continue
		}
		counts[sender]++
		if n := strings.TrimSpace(m.SenderName); n != "" {
			names[sender] = n
		}
		if txt := semantic.NormalizeMessageText(m); txt != "" {
			texts[sender] = append(texts[sender], txt)
		}
	}
	list := make([]prof, 0, len(counts))
	typeDist := map[string]int{}
	for sender, n := range counts {
		list = append(list, prof{
			Sender:      sender,
			SenderName:  pickText(names[sender], sender),
			Messages:    n,
			TopKeywords: topWords(texts[sender], 6),
		})
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		typeDist[strconv.FormatInt(m.Type, 10)]++
	}
	typeRows := make([]map[string]any, 0, len(typeDist))
	for t, n := range typeDist {
		typeRows = append(typeRows, map[string]any{
			"type":  t,
			"count": n,
		})
	}
	sort.Slice(typeRows, func(i, j int) bool {
		return toInt64(typeRows[i]["count"]) > toInt64(typeRows[j]["count"])
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Messages > list[j].Messages })
	summary, summaryErr := s.summarizeSemantic(c.Request.Context(), "联系人画像分析", gin.H{
		"window":            windowLabel,
		"chat":              chat,
		"count":             len(msgs),
		"profiles":          firstN(list, 40),
		"type_distribution": typeRows,
	})
	writeByFormat(c, gin.H{
		"chat":              chat,
		"window":            windowKey,
		"window_label":      windowLabel,
		"from":              formatWindowTime(start),
		"to":                formatWindowTime(end),
		"count":             len(msgs),
		"truncated":         truncated,
		"profiles":          list,
		"type_distribution": typeRows,
		"summary":           summary,
		"summary_error":     errorString(summaryErr),
	}, c.Query("format"))
}

func (s *Service) collectSemanticMessages(chat string, start, end time.Time) ([]*model.Message, bool, error) {
	const maxSemanticAnalyticsMessages = 200000
	chat = strings.TrimSpace(chat)
	if chat != "" {
		msgs, err := s.db.GetMessages(start, end, chat, "", "", 0, 0)
		if err != nil {
			return nil, false, err
		}
		if len(msgs) > maxSemanticAnalyticsMessages {
			return msgs[:maxSemanticAnalyticsMessages], true, nil
		}
		return msgs, false, nil
	}
	sessions, err := s.db.GetSessions("", 2000, 0)
	if err != nil {
		return nil, false, err
	}
	if sessions == nil || len(sessions.Items) == 0 {
		return nil, false, nil
	}
	all := make([]*model.Message, 0, 4096)
	truncated := false
	for _, sess := range sessions.Items {
		if sess == nil || strings.TrimSpace(sess.UserName) == "" {
			continue
		}
		items, err := s.db.GetMessages(start, end, strings.TrimSpace(sess.UserName), "", "", 0, 0)
		if err != nil {
			continue
		}
		all = append(all, items...)
		if len(all) >= maxSemanticAnalyticsMessages {
			all = all[:maxSemanticAnalyticsMessages]
			truncated = true
			break
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Seq > all[j].Seq })
	return all, truncated, nil
}

func parseStartEndTime(c *gin.Context) (time.Time, time.Time) {
	start, end, _, err := parseSinceUntil(
		strings.TrimSpace(c.Query("time")),
		strings.TrimSpace(c.Query("since")),
		strings.TrimSpace(c.Query("until")),
	)
	if err != nil {
		return time.Time{}, time.Time{}
	}
	return start, end
}

func (s *Service) semanticTalkerScope(chat, chats string, limit int) ([]string, error) {
	if strings.TrimSpace(chat) != "" {
		return []string{strings.TrimSpace(chat)}, nil
	}
	out := make([]string, 0)
	seen := map[string]struct{}{}
	for _, item := range util.Str2List(chats, ",") {
		talker := strings.TrimSpace(item)
		if talker == "" {
			continue
		}
		if _, ok := seen[talker]; ok {
			continue
		}
		seen[talker] = struct{}{}
		out = append(out, talker)
	}
	if len(out) > 0 {
		return out, nil
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	sessions, err := s.db.GetSessions("", limit, 0)
	if err != nil {
		return nil, err
	}
	if sessions == nil {
		return nil, nil
	}
	for _, sess := range sessions.Items {
		if sess == nil {
			continue
		}
		talker := strings.TrimSpace(sess.UserName)
		if talker == "" {
			continue
		}
		if _, ok := seen[talker]; ok {
			continue
		}
		seen[talker] = struct{}{}
		out = append(out, talker)
	}
	return out, nil
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) != "" {
		return strings.TrimSpace(value)
	}
	return fallback
}

type semanticDirectMessageResult struct {
	Window   string
	Count    int
	Answer   string
	Evidence []gin.H
	Debug    gin.H
	Reason   string
}

type semanticEntityCandidate struct {
	Username string  `json:"username"`
	Display  string  `json:"display"`
	Kind     string  `json:"kind"`
	Source   string  `json:"source"`
	Score    float64 `json:"score,omitempty"`
}

type semanticEntityResolution struct {
	Query      string                    `json:"query"`
	Candidates []semanticEntityCandidate `json:"candidates"`
	Ambiguous  bool                      `json:"ambiguous"`
}

type semanticQueryPlan struct {
	Intent      string  `json:"intent"`
	Entity      string  `json:"entity"`
	Topic       string  `json:"topic"`
	Window      string  `json:"window"`
	Chat        string  `json:"chat"`
	MsgType     string  `json:"msg_type"`
	AnswerMode  string  `json:"answer_mode"`
	NeedsVector bool    `json:"needs_vector"`
	Confidence  float64 `json:"confidence"`
	Reason      string  `json:"reason"`
	Source      string  `json:"source"`
}

func (s *Service) planSemanticQuery(ctx context.Context, query, fallbackWindow string, talkers []string) semanticQueryPlan {
	rule := ruleSemanticPlan(query, fallbackWindow)
	if s.semantic == nil {
		return rule
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	prompt := semanticPlanPrompt(query, fallbackWindow, len(talkers), "")
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		raw, err := s.semantic.PlanJSON(ctx, prompt)
		if err != nil {
			lastErr = err
			break
		}
		plan, err := parseSemanticPlanJSON(raw)
		if err != nil {
			lastErr = err
			prompt = semanticPlanPrompt(query, fallbackWindow, len(talkers), "上次输出不是合法 JSON 或字段不完整，请严格按 schema 只输出 JSON。")
			continue
		}
		plan = normalizeSemanticPlan(plan, fallbackWindow)
		if err := validateSemanticPlan(plan); err != nil || strings.TrimSpace(plan.Intent) == "" || plan.Confidence < 0.35 {
			lastErr = err
			prompt = semanticPlanPrompt(query, fallbackWindow, len(talkers), fmt.Sprintf("上次路由无效: %v。请重新输出合法 JSON。", err))
			continue
		}
		plan.Source = "llm"
		if rule.Intent != "" && rule.Intent != "semantic_search" && rule.Confidence >= 0.9 && plan.Confidence < 0.75 {
			return rule
		}
		return plan
	}
	rule.Reason = strings.TrimSpace(rule.Reason + "；LLM 路由失败，使用规则兜底: " + errorString(lastErr))
	return rule
}

func semanticPlanPrompt(query, fallbackWindow string, sourceCount int, retryHint string) string {
	return fmt.Sprintf(`请把用户问题路由为一个严格 JSON 对象。
可选 intent: sender_messages, sender_semantic_search, chat_summary, stats, keyword_search, semantic_search, media_filter, unknown。
字段:
- intent: 上述之一
- entity: 联系人/群成员/群名，无法确定则空
- topic: 语义主题或关键词，精确列消息可空
- window: today/yesterday/7d/30d/90d/1y/all 或 YYYY-MM-DD，无法判断用 %q
- chat: 明确群/会话名，无法确定则空
- msg_type: image/file/voice/video/sticker/text，非媒体可空
- answer_mode: list/summary/stats，无法判断用 summary
- needs_vector: 是否需要语义向量检索
- confidence: 0-1
- reason: 简短中文理由
规则:
- “某人今天发的消息/说了什么” => sender_messages
- “某人有没有提到某事/说过某事” => sender_semantic_search
- “某群最近聊什么/总结某群” => chat_summary
- “多少条/统计/活跃” => stats
- “包含/查找/搜索关键词” => keyword_search
- “图片/文件/语音/视频/表情” => media_filter
- 模糊语义问题 => semantic_search
禁止输出 Markdown、代码块、解释文字。
只输出 JSON。
%s
当前数据源会话数: %d
用户问题: %s`, fallbackWindow, retryHint, sourceCount, query)
}

func ruleSemanticPlan(query, fallbackWindow string) semanticQueryPlan {
	entity, _, _, _, ok := parseDirectSenderMessageQuery(query, fallbackWindow)
	if ok {
		_, windowKey := stripDirectTimeWord(strings.TrimSpace(strings.Split(query, "发")[0]))
		if windowKey == "" {
			windowKey = fallbackWindow
		}
		return normalizeSemanticPlan(semanticQueryPlan{
			Intent:      "sender_messages",
			Entity:      entity,
			Window:      windowKey,
			NeedsVector: false,
			Confidence:  0.95,
			Reason:      "规则命中发言人消息查询",
			Source:      "rule",
		}, fallbackWindow)
	}
	raw := strings.TrimSpace(query)
	if mediaType, ok := detectMediaIntent(raw); ok {
		_, windowKey := stripDirectTimeWord(raw)
		return normalizeSemanticPlan(semanticQueryPlan{
			Intent:      "media_filter",
			MsgType:     mediaType,
			Window:      defaultString(windowKey, fallbackWindow),
			NeedsVector: false,
			Confidence:  0.78,
			Reason:      "规则命中媒体消息查询",
			Source:      "rule",
		}, fallbackWindow)
	}
	if strings.Contains(raw, "有没有提到") || strings.Contains(raw, "是否提到") || strings.Contains(raw, "说过") {
		for _, marker := range []string{"有没有提到", "是否提到", "说过"} {
			if idx := strings.Index(raw, marker); idx > 0 {
				entity, windowKey := stripDirectTimeWord(strings.TrimSpace(raw[:idx]))
				topic := strings.Trim(strings.TrimSpace(raw[idx+len(marker):]), " ？?。.!！")
				return normalizeSemanticPlan(semanticQueryPlan{
					Intent:      "sender_semantic_search",
					Entity:      entity,
					Topic:       topic,
					Window:      defaultString(windowKey, fallbackWindow),
					NeedsVector: true,
					Confidence:  0.82,
					Reason:      "规则命中发言人语义查询",
					Source:      "rule",
				}, fallbackWindow)
			}
		}
	}
	return normalizeSemanticPlan(semanticQueryPlan{
		Intent:      "semantic_search",
		Topic:       query,
		Window:      fallbackWindow,
		NeedsVector: true,
		Confidence:  0.5,
		Reason:      "默认语义检索",
		Source:      "rule",
	}, fallbackWindow)
}

func detectMediaIntent(raw string) (string, bool) {
	if !(strings.Contains(raw, "哪些") || strings.Contains(raw, "发了") || strings.Contains(raw, "发的") || strings.Contains(raw, "消息") || strings.Contains(raw, "查找")) {
		return "", false
	}
	for _, item := range []struct {
		Word string
		Type string
	}{
		{"图片", "image"},
		{"照片", "image"},
		{"文件", "file"},
		{"语音", "voice"},
		{"视频", "video"},
		{"表情", "sticker"},
	} {
		if strings.Contains(raw, item.Word) {
			return item.Type, true
		}
	}
	return "", false
}

func parseSemanticPlanJSON(raw string) (semanticQueryPlan, error) {
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		raw = raw[start : end+1]
	}
	var plan semanticQueryPlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		return plan, err
	}
	return plan, nil
}

func normalizeSemanticPlan(plan semanticQueryPlan, fallbackWindow string) semanticQueryPlan {
	plan.Intent = strings.TrimSpace(strings.ToLower(plan.Intent))
	plan.Entity = strings.TrimSpace(plan.Entity)
	plan.Topic = strings.TrimSpace(plan.Topic)
	plan.Window = normalizeSemanticWindowKey(plan.Window)
	plan.Chat = strings.TrimSpace(plan.Chat)
	plan.MsgType = strings.TrimSpace(strings.ToLower(plan.MsgType))
	plan.AnswerMode = strings.TrimSpace(strings.ToLower(plan.AnswerMode))
	if plan.Window == "" {
		plan.Window = fallbackWindow
	}
	if plan.Intent == "" {
		plan.Intent = "semantic_search"
	}
	switch plan.AnswerMode {
	case "", "answer":
		if plan.Intent == "sender_messages" || plan.Intent == "keyword_search" || plan.Intent == "media_filter" {
			plan.AnswerMode = "list"
		} else if plan.Intent == "stats" {
			plan.AnswerMode = "stats"
		} else {
			plan.AnswerMode = "summary"
		}
	case "列表":
		plan.AnswerMode = "list"
	case "总结", "摘要":
		plan.AnswerMode = "summary"
	case "统计":
		plan.AnswerMode = "stats"
	}
	if plan.Confidence < 0 {
		plan.Confidence = 0
	}
	if plan.Confidence > 1 {
		plan.Confidence = 1
	}
	return plan
}

func validateSemanticPlan(plan semanticQueryPlan) error {
	switch plan.Intent {
	case "sender_messages", "sender_semantic_search", "chat_summary", "stats", "keyword_search", "semantic_search", "media_filter", "unknown":
	default:
		return fmt.Errorf("invalid intent %q", plan.Intent)
	}
	switch plan.Window {
	case "", "today", "yesterday", "7d", "30d", "90d", "1y", "all":
	default:
		if !semanticDateWindowPattern.MatchString(plan.Window) {
			return fmt.Errorf("invalid window %q", plan.Window)
		}
	}
	switch plan.AnswerMode {
	case "", "list", "summary", "stats":
	default:
		return fmt.Errorf("invalid answer_mode %q", plan.AnswerMode)
	}
	if plan.Intent == "sender_messages" && strings.TrimSpace(plan.Entity) == "" {
		return fmt.Errorf("sender_messages requires entity")
	}
	if plan.Intent == "sender_semantic_search" && (strings.TrimSpace(plan.Entity) == "" || strings.TrimSpace(plan.Topic) == "") {
		return fmt.Errorf("sender_semantic_search requires entity and topic")
	}
	if plan.Intent == "media_filter" && strings.TrimSpace(plan.MsgType) == "" {
		return fmt.Errorf("media_filter requires msg_type")
	}
	return nil
}

func (s *Service) trySemanticRoutedDirect(ctx context.Context, query string, talkers []string, fallbackWindow string, entityOverride string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	plan := s.planSemanticQuery(ctx, query, fallbackWindow, talkers)
	if override := strings.TrimSpace(entityOverride); override != "" {
		plan.Entity = override
		if strings.TrimSpace(plan.Intent) == "" || plan.Intent == "unknown" || plan.Intent == "semantic_search" {
			plan.Intent = "sender_messages"
		}
		plan.Reason = appendChineseReason(plan.Reason, "使用前端确认的实体候选")
	}
	switch plan.Intent {
	case "sender_messages":
		return s.runSenderMessagesPlan(ctx, plan, talkers, fallbackWindow, topN)
	case "sender_semantic_search":
		return s.runSenderTopicPlan(ctx, plan, talkers, fallbackWindow, topN)
	case "keyword_search":
		return s.runKeywordPlan(ctx, plan, query, talkers, fallbackWindow, topN)
	case "chat_summary":
		return s.runChatSummaryPlan(ctx, plan, talkers, fallbackWindow, topN)
	case "stats":
		return s.runStatsPlan(ctx, plan, talkers, fallbackWindow)
	case "media_filter":
		return s.runMediaPlan(ctx, plan, talkers, fallbackWindow, topN)
	}
	return nil, plan, nil
}

func (s *Service) runSenderTopicPlan(ctx context.Context, plan semanticQueryPlan, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	entity := strings.TrimSpace(plan.Entity)
	topic := strings.TrimSpace(plan.Topic)
	if entity == "" || topic == "" {
		return nil, plan, nil
	}
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	if plan.Window == "yesterday" {
		label, start, end = yesterdayWindow()
	}
	raw, err := s.collectSenderMessages(ctx, entity, talkers, start, end, label, 300)
	if err != nil || raw == nil {
		return raw, plan, err
	}
	summary, summaryErr := s.summarizeSemantic(ctx, "判断发言人是否提到主题", gin.H{
		"entity":   entity,
		"topic":    topic,
		"window":   label,
		"messages": raw.Evidence,
	})
	if summaryErr == nil && strings.TrimSpace(summary) != "" {
		raw.Answer = summary
	}
	raw.Debug = mergeDebug(raw.Debug, semanticPlanDebug(plan, talkers, "direct/sender+llm"))
	return raw, plan, nil
}

func (s *Service) runSenderMessagesPlan(ctx context.Context, plan semanticQueryPlan, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	entity := strings.TrimSpace(plan.Entity)
	if entity == "" {
		return nil, plan, nil
	}
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	if plan.Window == "yesterday" {
		label, start, end = yesterdayWindow()
	}
	result, err := s.collectSenderMessages(ctx, entity, talkers, start, end, label, topN)
	if result != nil {
		result.Debug = mergeDebug(result.Debug, semanticPlanDebug(plan, talkers, "direct/sql"))
		s.applyDirectAnswerMode(ctx, plan, result, "发言人消息总结")
	}
	return result, plan, err
}

func (s *Service) runKeywordPlan(ctx context.Context, plan semanticQueryPlan, query string, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	keyword := strings.TrimSpace(plan.Topic)
	if keyword == "" {
		keyword = strings.TrimSpace(plan.Entity)
	}
	if keyword == "" {
		keyword = strings.Trim(strings.TrimSpace(query), " ？?。.!！")
	}
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	msgs, err := s.collectMessagesInTalkers(ctx, talkers, start, end, keyword, topN)
	if err != nil {
		return nil, plan, err
	}
	result := messagesDirectResult(fmt.Sprintf("包含“%s”的消息", keyword), label, msgs, topN)
	result.Debug = semanticPlanDebug(plan, talkers, "direct/keyword")
	s.applyDirectAnswerMode(ctx, plan, result, "关键词消息总结")
	return result, plan, nil
}

func (s *Service) runChatSummaryPlan(ctx context.Context, plan semanticQueryPlan, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	scopedTalkers := s.resolvePlanTalkers(plan, talkers)
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	msgs, err := s.collectMessagesInTalkers(ctx, scopedTalkers, start, end, "", 500)
	if err != nil {
		return nil, plan, err
	}
	summary, summaryErr := s.summarizeSemantic(ctx, "会话聊天总结", gin.H{
		"query":    plan,
		"window":   label,
		"messages": firstN(messagesToPlainRows(msgs), 120),
	})
	if summaryErr != nil || strings.TrimSpace(summary) == "" {
		summary = fmt.Sprintf("找到%s内 %d 条消息，但摘要生成失败: %s", label, len(msgs), errorString(summaryErr))
	}
	result := messagesDirectResult("会话总结证据", label, firstN(msgs, topN), topN)
	result.Answer = summary
	result.Count = len(msgs)
	result.Debug = semanticPlanDebug(plan, scopedTalkers, "direct/summary")
	return result, plan, nil
}

func (s *Service) runStatsPlan(ctx context.Context, plan semanticQueryPlan, talkers []string, fallbackWindow string) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	scopedTalkers := s.resolvePlanTalkers(plan, talkers)
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	msgs, err := s.collectMessagesInTalkers(ctx, scopedTalkers, start, end, "", 0)
	if err != nil {
		return nil, plan, err
	}
	result := &semanticDirectMessageResult{
		Window:   label,
		Count:    len(msgs),
		Answer:   fmt.Sprintf("%s内共找到 %d 条消息，数据源会话数 %d。", label, len(msgs), len(scopedTalkers)),
		Evidence: []gin.H{},
		Debug:    semanticPlanDebug(plan, scopedTalkers, "direct/stats"),
	}
	return result, plan, nil
}

func (s *Service) runMediaPlan(ctx context.Context, plan semanticQueryPlan, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, semanticQueryPlan, error) {
	_, label, start, end := parseSemanticWindow(defaultString(plan.Window, fallbackWindow))
	msgs, err := s.collectMessagesInTalkers(ctx, talkers, start, end, "", 1000)
	if err != nil {
		return nil, plan, err
	}
	msgType, subType, mediaLabel := semanticMediaType(plan.MsgType)
	filtered := make([]*model.Message, 0, len(msgs))
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		if msgType > 0 && msg.Type != msgType {
			continue
		}
		if subType > 0 && msg.SubType != subType {
			continue
		}
		if msgType == 0 && !messageHasMediaType(msg) {
			continue
		}
		filtered = append(filtered, msg)
	}
	result := messagesDirectResult(mediaLabel+"消息", label, filtered, topN)
	result.Debug = semanticPlanDebug(plan, talkers, "direct/media")
	s.applyDirectAnswerMode(ctx, plan, result, "媒体消息总结")
	return result, plan, nil
}

func (s *Service) applyDirectAnswerMode(ctx context.Context, plan semanticQueryPlan, result *semanticDirectMessageResult, title string) {
	if result == nil || result.Count == 0 || plan.AnswerMode != "summary" {
		return
	}
	summary, err := s.summarizeSemantic(ctx, title, gin.H{
		"plan":     plan,
		"window":   result.Window,
		"evidence": result.Evidence,
	})
	if err == nil && strings.TrimSpace(summary) != "" {
		result.Answer = summary
	}
}

func semanticMediaType(raw string) (int64, int64, string) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "image", "图片":
		return model.MessageTypeImage, 0, "图片"
	case "file", "文件":
		return model.MessageTypeShare, model.MessageSubTypeFile, "文件"
	case "voice", "语音":
		return model.MessageTypeVoice, 0, "语音"
	case "video", "视频":
		return model.MessageTypeVideo, 0, "视频"
	case "sticker", "表情", "动画表情":
		return model.MessageTypeAnimation, 0, "表情"
	case "text", "文本":
		return model.MessageTypeText, 0, "文本"
	default:
		return 0, 0, "媒体"
	}
}

func messageHasMediaType(msg *model.Message) bool {
	if msg == nil {
		return false
	}
	switch msg.Type {
	case model.MessageTypeImage, model.MessageTypeVoice, model.MessageTypeVideo, model.MessageTypeAnimation:
		return true
	case model.MessageTypeShare:
		return msg.SubType == model.MessageSubTypeFile ||
			msg.SubType == model.MessageSubTypeLink ||
			msg.SubType == model.MessageSubTypeMiniProgram ||
			msg.SubType == model.MessageSubTypeChannel
	default:
		return false
	}
}

func (s *Service) resolvePlanTalkers(plan semanticQueryPlan, fallback []string) []string {
	for _, key := range []string{plan.Chat, plan.Entity} {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if room, err := s.db.GetChatRoom(key); err == nil && room != nil {
			return []string{room.Name}
		}
		if contact, err := s.db.GetContact(key); err == nil && contact != nil {
			return []string{contact.UserName}
		}
		if s.semantic != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			hits, err := s.semantic.SearchEntities(ctx, key, fallback, 5)
			cancel()
			if err == nil {
				for _, hit := range hits {
					if hit.Kind == "chatroom" || hit.Kind == "contact" {
						return []string{hit.Username}
					}
				}
			}
		}
	}
	return fallback
}

func semanticPlanDebug(plan semanticQueryPlan, talkers []string, retrieval string) gin.H {
	return gin.H{
		"intent":       plan.Intent,
		"entity":       plan.Entity,
		"topic":        plan.Topic,
		"window":       plan.Window,
		"chat":         plan.Chat,
		"msg_type":     plan.MsgType,
		"answer_mode":  plan.AnswerMode,
		"needs_vector": plan.NeedsVector,
		"confidence":   plan.Confidence,
		"reason":       plan.Reason,
		"source":       plan.Source,
		"retrieval":    retrieval,
		"talker_count": len(talkers),
	}
}

func attachEntityDebug(debug gin.H, resolution semanticEntityResolution) gin.H {
	if debug == nil {
		debug = gin.H{}
	}
	debug["entity_query"] = resolution.Query
	debug["entity_candidates"] = resolution.Candidates
	debug["entity_candidate_count"] = len(resolution.Candidates)
	debug["entity_ambiguous"] = resolution.Ambiguous
	return debug
}

func mergeDebug(base gin.H, extra gin.H) gin.H {
	if base == nil {
		base = gin.H{}
	}
	for k, v := range extra {
		base[k] = v
	}
	return base
}

func attachEmptyReason(debug gin.H, reason string) gin.H {
	if strings.TrimSpace(reason) == "" {
		return debug
	}
	if debug == nil {
		debug = gin.H{}
	}
	debug["empty_reason"] = reason
	return debug
}

func appendChineseReason(base, extra string) string {
	base = strings.Trim(strings.TrimSpace(base), "；; ")
	extra = strings.Trim(strings.TrimSpace(extra), "；; ")
	if base == "" {
		return extra
	}
	if extra == "" {
		return base
	}
	return base + "；" + extra
}

func semanticEffectiveWindow(query, fallback string) string {
	if inferred := inferSemanticWindowFromQuery(query); inferred != "" {
		return inferred
	}
	fallback = normalizeSemanticWindowKey(fallback)
	if fallback == "" {
		return "7d"
	}
	return fallback
}

func semanticPlanWindow(plan semanticQueryPlan, fallback string) string {
	window := normalizeSemanticWindowKey(plan.Window)
	if window == "" {
		return semanticEffectiveWindow("", fallback)
	}
	return window
}

func inferSemanticWindowFromQuery(query string) string {
	raw := strings.TrimSpace(query)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if semanticDateWindowPattern.MatchString(lower) {
		return lower
	}
	if match := semanticDateWindowPattern.FindString(lower); match != "" {
		return match
	}
	if match := semanticMonthDayPattern.FindStringSubmatch(raw); len(match) == 3 {
		month, _ := strconv.Atoi(match[1])
		day, _ := strconv.Atoi(match[2])
		if month >= 1 && month <= 12 && day >= 1 && day <= 31 {
			now := time.Now()
			return fmt.Sprintf("%04d-%02d-%02d", now.Year(), month, day)
		}
	}
	switch {
	case strings.Contains(raw, "昨天") || strings.Contains(raw, "昨日") || strings.Contains(lower, "yesterday"):
		return "yesterday"
	case strings.Contains(raw, "今天") || strings.Contains(raw, "今日") || strings.Contains(lower, "today"):
		return "today"
	case strings.Contains(raw, "近七天") || strings.Contains(raw, "最近七天") || strings.Contains(raw, "近7天") || strings.Contains(raw, "最近7天") || strings.Contains(raw, "这周") || strings.Contains(raw, "本周"):
		return "7d"
	case strings.Contains(raw, "近一月") || strings.Contains(raw, "最近一月") || strings.Contains(raw, "近1月") || strings.Contains(raw, "最近1月") || strings.Contains(raw, "这个月") || strings.Contains(raw, "本月"):
		return "30d"
	case strings.Contains(raw, "近季度") || strings.Contains(raw, "最近季度") || strings.Contains(raw, "近三月") || strings.Contains(raw, "最近三月") || strings.Contains(raw, "近3月") || strings.Contains(raw, "最近3月"):
		return "90d"
	case strings.Contains(raw, "近一年") || strings.Contains(raw, "最近一年") || strings.Contains(raw, "近1年") || strings.Contains(raw, "最近1年") || strings.Contains(raw, "今年"):
		return "1y"
	case strings.Contains(raw, "全部") || strings.Contains(raw, "所有") || strings.Contains(raw, "历史") || strings.Contains(lower, "all"):
		return "all"
	default:
		return ""
	}
}

func normalizeSemanticWindowKey(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	switch raw {
	case "", "auto", "default":
		return ""
	case "今天", "今日", "today", "1d":
		return "today"
	case "昨天", "昨日", "yesterday":
		return "yesterday"
	case "近七天", "最近七天", "近7天", "最近7天", "week", "7d":
		return "7d"
	case "近一月", "最近一月", "近1月", "最近1月", "month", "1m", "30d":
		return "30d"
	case "近季度", "最近季度", "近三月", "最近三月", "近3月", "最近3月", "quarter", "3m", "90d":
		return "90d"
	case "近一年", "最近一年", "近1年", "最近1年", "year", "1y":
		return "1y"
	case "全部", "所有", "历史", "all":
		return "all"
	default:
		if semanticDateWindowPattern.MatchString(raw) {
			return raw
		}
		return raw
	}
}

func normalizeSemanticDepth(depth string) string {
	switch strings.ToLower(strings.TrimSpace(depth)) {
	case "deep", "深入":
		return "deep"
	case "wide", "广泛":
		return "wide"
	default:
		return "standard"
	}
}

func semanticQATopN(requested int, depth string) int {
	if requested > 0 {
		return clampInt(requested, 1, 60)
	}
	switch normalizeSemanticDepth(depth) {
	case "deep":
		return 16
	case "wide":
		return 30
	default:
		return 8
	}
}

func semanticSearchTopN(requested int, depth string) int {
	if requested > 0 {
		return clampInt(requested, 1, 200)
	}
	switch normalizeSemanticDepth(depth) {
	case "deep":
		return 50
	case "wide":
		return 100
	default:
		return 20
	}
}

func clampInt(v, min, max int) int {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func semanticVectorQuery(query string, plan semanticQueryPlan) string {
	switch plan.Intent {
	case "sender_semantic_search", "chat_semantic_search", "semantic_search":
		if strings.TrimSpace(plan.Topic) != "" {
			return strings.TrimSpace(plan.Topic)
		}
	}
	return query
}

func (s *Service) collectMessagesInTalkers(ctx context.Context, talkers []string, start, end time.Time, keyword string, limit int) ([]*model.Message, error) {
	if len(talkers) == 0 {
		var err error
		talkers, err = s.semanticTalkerScope("", "", 50)
		if err != nil {
			return nil, err
		}
	}
	out := make([]*model.Message, 0)
	perTalkerLimit := limit
	if perTalkerLimit <= 0 {
		perTalkerLimit = 5000
	} else if perTalkerLimit < 200 {
		perTalkerLimit = 200
	}
	for _, talker := range talkers {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
		msgs, err := s.db.GetMessages(start, end, talker, "", regexp.QuoteMeta(keyword), perTalkerLimit, 0)
		if err != nil {
			continue
		}
		out = append(out, msgs...)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func messagesDirectResult(title, window string, msgs []*model.Message, topN int) *semanticDirectMessageResult {
	total := len(msgs)
	if topN <= 0 {
		topN = 20
	}
	if len(msgs) > topN {
		msgs = msgs[len(msgs)-topN:]
	}
	evidence := messagesToEvidence(msgs)
	lines := make([]string, 0, len(msgs))
	for i, msg := range msgs {
		lines = append(lines, fmt.Sprintf("%d. [%s][%s/%s] %s",
			i+1,
			msg.Time.Format("2006-01-02 15:04:05"),
			pickText(msg.TalkerName, msg.Talker),
			pickText(msg.SenderName, msg.Sender),
			singleLineText(msg.PlainTextContent()),
		))
	}
	answer := fmt.Sprintf("%s：%s内没有找到匹配消息。", title, window)
	reason := "时间窗和数据源范围内没有匹配消息"
	if total > 0 {
		answer = fmt.Sprintf("%s：%s内找到 %d 条消息，展示最近 %d 条：\n%s", title, window, total, len(msgs), strings.Join(lines, "\n"))
		reason = ""
	}
	return &semanticDirectMessageResult{
		Window:   window,
		Count:    total,
		Answer:   answer,
		Evidence: evidence,
		Reason:   reason,
	}
}

func messagesToEvidence(msgs []*model.Message) []gin.H {
	out := make([]gin.H, 0, len(msgs))
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		content := singleLineText(msg.PlainTextContent())
		if content == "" {
			content = formatMessageType(msg.Type)
		}
		out = append(out, gin.H{
			"talker":      msg.Talker,
			"talker_name": pickText(msg.TalkerName, msg.Talker),
			"sender":      msg.Sender,
			"sender_name": pickText(msg.SenderName, msg.Sender),
			"seq":         msg.Seq,
			"time":        msg.Time.Unix(),
			"type":        msg.Type,
			"sub_type":    msg.SubType,
			"content":     content,
		})
	}
	return out
}

func messagesToPlainRows(msgs []*model.Message) []gin.H {
	out := make([]gin.H, 0, len(msgs))
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		out = append(out, gin.H{
			"time":   msg.Time.Format("2006-01-02 15:04:05"),
			"chat":   pickText(msg.TalkerName, msg.Talker),
			"sender": pickText(msg.SenderName, msg.Sender),
			"text":   singleLineText(msg.PlainTextContent()),
		})
	}
	return out
}

func dashboardSummaryMessageRows(msgs []*model.Message, maxRows int) []gin.H {
	return dashboardMessagesToRows(selectDashboardSummaryMessagesBalanced(msgs, maxRows))
}

func dashboardSummaryMessageRowsByStrategy(msgs []*model.Message, maxRows int, strategy string, topics []map[string]any) []gin.H {
	switch normalizeDashboardSampleStrategy(strategy) {
	case "topic":
		if selected := selectDashboardSummaryMessagesByTopic(msgs, maxRows, topics); len(selected) > 0 {
			return dashboardMessagesToRows(selected)
		}
	case "interactive":
		if selected := selectDashboardSummaryMessagesByInteraction(msgs, maxRows); len(selected) > 0 {
			return dashboardMessagesToRows(selected)
		}
	}
	return dashboardSummaryMessageRows(msgs, maxRows)
}

func selectDashboardSummaryMessagesBalanced(msgs []*model.Message, maxRows int) []*model.Message {
	if maxRows <= 0 {
		maxRows = 200
	}
	type bucket struct {
		Day    string
		Talker string
		Items  []*model.Message
	}
	buckets := map[string]*bucket{}
	hashSeen := map[string]struct{}{}
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		text := semantic.NormalizeMessageText(msg)
		if strings.TrimSpace(text) == "" {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(singleLineText(text)))
		if len([]rune(hash)) > 120 {
			hash = string([]rune(hash)[:120])
		}
		if hash != "" {
			if _, ok := hashSeen[hash]; ok {
				continue
			}
			hashSeen[hash] = struct{}{}
		}
		day := msg.Time.Format("2006-01-02")
		key := day + "\x00" + msg.Talker
		b := buckets[key]
		if b == nil {
			b = &bucket{Day: day, Talker: msg.Talker}
			buckets[key] = b
		}
		b.Items = append(b.Items, msg)
	}
	bucketList := make([]*bucket, 0, len(buckets))
	for _, b := range buckets {
		sort.Slice(b.Items, func(i, j int) bool { return b.Items[i].Time.Before(b.Items[j].Time) })
		bucketList = append(bucketList, b)
	}
	sort.Slice(bucketList, func(i, j int) bool {
		if bucketList[i].Day == bucketList[j].Day {
			return bucketList[i].Talker < bucketList[j].Talker
		}
		return bucketList[i].Day < bucketList[j].Day
	})
	selected := make([]*model.Message, 0, maxRows)
	for _, b := range bucketList {
		if len(selected) >= maxRows {
			break
		}
		quota := 2
		if len(b.Items) >= 20 {
			quota = 3
		}
		for _, msg := range sampleMessagesEvenly(b.Items, quota) {
			selected = append(selected, msg)
			if len(selected) >= maxRows {
				break
			}
		}
	}
	if len(selected) < maxRows {
		all := make([]*model.Message, 0)
		selectedSeen := map[*model.Message]struct{}{}
		for _, msg := range selected {
			selectedSeen[msg] = struct{}{}
		}
		for _, b := range bucketList {
			for _, msg := range b.Items {
				if _, ok := selectedSeen[msg]; ok {
					continue
				}
				all = append(all, msg)
			}
		}
		sort.Slice(all, func(i, j int) bool { return all[i].Time.Before(all[j].Time) })
		for _, msg := range sampleMessagesEvenly(all, maxRows-len(selected)) {
			selected = append(selected, msg)
		}
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Time.Before(selected[j].Time) })
	return selected
}

func dashboardMessagesToRows(selected []*model.Message) []gin.H {
	out := make([]gin.H, 0, len(selected))
	for _, msg := range selected {
		text := semantic.NormalizeMessageText(msg)
		runes := []rune(singleLineText(text))
		if len(runes) > 260 {
			text = string(runes[:260]) + "..."
		} else {
			text = string(runes)
		}
		out = append(out, gin.H{
			"time":   msg.Time.Format("2006-01-02 15:04:05"),
			"chat":   pickText(msg.TalkerName, msg.Talker),
			"sender": pickText(msg.SenderName, msg.Sender),
			"text":   text,
		})
	}
	return out
}

func normalizeDashboardSampleStrategy(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "topic", "topics":
		return "topic"
	case "interactive", "interaction":
		return "interactive"
	default:
		return "balanced"
	}
}

func selectDashboardSummaryMessagesByTopic(msgs []*model.Message, maxRows int, topics []map[string]any) []*model.Message {
	if maxRows <= 0 {
		maxRows = 200
	}
	terms := make([]string, 0, len(topics))
	for _, item := range topics {
		if topic := strings.TrimSpace(toString(item["topic"])); topic != "" {
			terms = append(terms, strings.ToLower(topic))
		}
	}
	if len(terms) == 0 {
		return nil
	}
	type scored struct {
		Msg   *model.Message
		Score int
	}
	rows := make([]scored, 0, len(msgs))
	for _, msg := range msgs {
		text := strings.ToLower(stripMentionsForTopics(semantic.NormalizeMessageText(msg)))
		if strings.TrimSpace(text) == "" {
			continue
		}
		score := 0
		for _, term := range terms {
			if term != "" && strings.Contains(text, term) {
				score++
			}
		}
		if score > 0 {
			rows = append(rows, scored{Msg: msg, Score: score})
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Score == rows[j].Score {
			return rows[i].Msg.Time.Before(rows[j].Msg.Time)
		}
		return rows[i].Score > rows[j].Score
	})
	if len(rows) > maxRows {
		rows = rows[:maxRows]
	}
	selected := make([]*model.Message, 0, len(rows))
	for _, row := range rows {
		selected = append(selected, row.Msg)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Time.Before(selected[j].Time) })
	return selected
}

func selectDashboardSummaryMessagesByInteraction(msgs []*model.Message, maxRows int) []*model.Message {
	if maxRows <= 0 {
		maxRows = 200
	}
	type scored struct {
		Msg   *model.Message
		Score int
	}
	rows := make([]scored, 0, len(msgs))
	for i, msg := range msgs {
		if strings.TrimSpace(semantic.NormalizeMessageText(msg)) == "" {
			continue
		}
		score := 0
		senders := map[string]struct{}{}
		for j := i - 8; j <= i+8; j++ {
			if j < 0 || j >= len(msgs) || msgs[j] == nil {
				continue
			}
			if msg.Time.Sub(msgs[j].Time) > 10*time.Minute || msgs[j].Time.Sub(msg.Time) > 10*time.Minute {
				continue
			}
			score++
			sender := strings.TrimSpace(pickText(msgs[j].SenderID, msgs[j].Sender, msgs[j].SenderName))
			if sender != "" {
				senders[sender] = struct{}{}
			}
		}
		score += len(senders) * 2
		rows = append(rows, scored{Msg: msg, Score: score})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Score == rows[j].Score {
			return rows[i].Msg.Time.Before(rows[j].Msg.Time)
		}
		return rows[i].Score > rows[j].Score
	})
	if len(rows) > maxRows {
		rows = rows[:maxRows]
	}
	selected := make([]*model.Message, 0, len(rows))
	for _, row := range rows {
		selected = append(selected, row.Msg)
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].Time.Before(selected[j].Time) })
	return selected
}

type dashboardSummaryPreview struct {
	MessageCount  int              `json:"message_count" yaml:"message_count"`
	ActiveSenders int              `json:"active_senders" yaml:"active_senders"`
	TopTopics     []map[string]any `json:"top_topics" yaml:"top_topics"`
	TopSenders    []map[string]any `json:"top_senders" yaml:"top_senders"`
}

func buildDashboardSummaryPreview(msgs []*model.Message, topics []map[string]any, topN int) dashboardSummaryPreview {
	if topN <= 0 {
		topN = 10
	}
	senders := map[string]struct{}{}
	senderNames := map[string]string{}
	senderCounts := map[string]int{}
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		id := strings.TrimSpace(pickText(msg.SenderID, msg.Sender, msg.SenderName))
		if id == "" {
			continue
		}
		senders[id] = struct{}{}
		senderCounts[id]++
		if name := strings.TrimSpace(pickText(msg.SenderName, msg.Sender, msg.SenderID)); name != "" {
			senderNames[id] = name
		}
	}
	type kv struct {
		Key string
		Val int
	}
	rows := make([]kv, 0, len(senderCounts))
	for k, v := range senderCounts {
		rows = append(rows, kv{k, v})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Val == rows[j].Val {
			return rows[i].Key < rows[j].Key
		}
		return rows[i].Val > rows[j].Val
	})
	if len(rows) > topN {
		rows = rows[:topN]
	}
	topSenders := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		topSenders = append(topSenders, map[string]any{
			"sender":    pickText(senderNames[row.Key], row.Key),
			"sender_id": row.Key,
			"count":     row.Val,
		})
	}
	topicsOut := firstN(topics, topN)
	return dashboardSummaryPreview{
		MessageCount:  len(msgs),
		ActiveSenders: len(senders),
		TopTopics:     topicsOut,
		TopSenders:    topSenders,
	}
}

func dashboardSummaryCacheKey(chat, window, sample string, start, end time.Time, msgs []*model.Message) string {
	lastUnix := int64(0)
	lastSeq := int64(0)
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		if ts := msg.Time.UnixNano(); ts > lastUnix {
			lastUnix = ts
		}
		if msg.Seq > lastSeq {
			lastSeq = msg.Seq
		}
	}
	return fmt.Sprintf("%s|%s|%s|%d|%d|%d|%d|%d", chat, window, normalizeDashboardSampleStrategy(sample), start.Unix(), end.Unix(), len(msgs), lastUnix, lastSeq)
}

func dashboardSummaryCacheKeyForConfig(chat, window, sample string, start, end time.Time, msgs []*model.Message, cfg conf.SemanticConfig) string {
	cfg = conf.NormalizeSemanticConfig(cfg)
	base := dashboardSummaryCacheKey(chat, window, sample, start, end, msgs)
	return fmt.Sprintf("%s|provider=%s|model=%s|prompt=%s|summary_tokens=%d|think=false",
		base,
		strings.TrimSpace(cfg.ChatProvider),
		strings.TrimSpace(cfg.ChatModel),
		dashboardSummaryPromptVersion,
		semantic.SummaryChatMaxTokens,
	)
}

func sampleMessagesEvenly(items []*model.Message, limit int) []*model.Message {
	if limit <= 0 || len(items) == 0 {
		return nil
	}
	if len(items) <= limit {
		return append([]*model.Message(nil), items...)
	}
	out := make([]*model.Message, 0, limit)
	seen := map[int]struct{}{}
	step := float64(len(items)) / float64(limit)
	for i := 0; i < limit; i++ {
		idx := int(float64(i) * step)
		if idx >= len(items) {
			idx = len(items) - 1
		}
		if _, ok := seen[idx]; ok {
			continue
		}
		seen[idx] = struct{}{}
		out = append(out, items[idx])
	}
	return out
}

func yesterdayWindow() (string, time.Time, time.Time) {
	now := time.Now()
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	return "昨天", todayStart.AddDate(0, 0, -1), todayStart.Add(-time.Nanosecond)
}

func (s *Service) trySemanticDirectSenderMessages(ctx context.Context, query string, talkers []string, fallbackWindow string, topN int) (*semanticDirectMessageResult, error) {
	entity, window, start, end, ok := parseDirectSenderMessageQuery(query, fallbackWindow)
	if !ok {
		return nil, nil
	}
	if topN <= 0 {
		topN = 20
	}
	if len(talkers) == 0 {
		var err error
		talkers, err = s.semanticTalkerScope("", "", 50)
		if err != nil {
			return nil, err
		}
	}
	return s.collectSenderMessages(ctx, entity, talkers, start, end, window, topN)
}

func (s *Service) collectSenderMessages(ctx context.Context, entity string, talkers []string, start, end time.Time, window string, topN int) (*semanticDirectMessageResult, error) {
	resolution := s.resolveSenderEntity(entity, talkers)
	senderIDs := map[string]struct{}{}
	for _, candidate := range resolution.Candidates {
		if strings.TrimSpace(candidate.Username) != "" {
			senderIDs[candidate.Username] = struct{}{}
		}
	}
	hits := make([]*model.Message, 0, topN)
	const perTalkerLimit = 3000
	for _, talker := range talkers {
		if strings.TrimSpace(talker) == "" {
			continue
		}
		msgs, err := s.db.GetMessages(start, end, talker, "", "", perTalkerLimit, 0)
		if err != nil {
			continue
		}
		for _, msg := range msgs {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
			if senderMessageMatches(msg, entity, senderIDs) {
				hits = append(hits, msg)
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Seq < hits[j].Seq })
	total := len(hits)
	if len(hits) > topN {
		hits = hits[len(hits)-topN:]
	}
	evidence := make([]gin.H, 0, len(hits))
	lines := make([]string, 0, len(hits))
	for i, msg := range hits {
		content := singleLineText(msg.PlainTextContent())
		if content == "" {
			content = formatMessageType(msg.Type)
		}
		ts := msg.Time.Format("2006-01-02 15:04:05")
		talkerName := pickText(msg.TalkerName, msg.Talker)
		senderName := pickText(msg.SenderName, msg.Sender)
		lines = append(lines, fmt.Sprintf("%d. [%s][%s/%s] %s", i+1, ts, talkerName, senderName, content))
		evidence = append(evidence, gin.H{
			"talker":      msg.Talker,
			"talker_name": talkerName,
			"sender":      msg.Sender,
			"sender_name": senderName,
			"seq":         msg.Seq,
			"time":        msg.Time.Unix(),
			"type":        msg.Type,
			"sub_type":    msg.SubType,
			"content":     content,
		})
	}
	answer := fmt.Sprintf("没有找到 %s 在%s发的消息。", entity, window)
	reason := "实体未解析到候选，或候选在时间窗和数据源范围内没有发言"
	if total > 0 {
		answer = fmt.Sprintf("找到 %s 在%s发的 %d 条消息，展示最近 %d 条：\n%s", entity, window, total, len(hits), strings.Join(lines, "\n"))
		reason = ""
	}
	return &semanticDirectMessageResult{
		Window:   window,
		Count:    total,
		Answer:   answer,
		Evidence: evidence,
		Debug:    attachEntityDebug(nil, resolution),
		Reason:   reason,
	}, nil
}

func parseDirectSenderMessageQuery(query, fallbackWindow string) (string, string, time.Time, time.Time, bool) {
	raw := strings.TrimSpace(query)
	if raw == "" {
		return "", "", time.Time{}, time.Time{}, false
	}
	raw = strings.Trim(raw, " ？?。.!！")
	needMessageIntent := strings.Contains(raw, "发的消息") ||
		strings.Contains(raw, "发送的消息") ||
		strings.Contains(raw, "说的消息") ||
		strings.Contains(raw, "讲的消息") ||
		strings.Contains(raw, "发了什么") ||
		strings.Contains(raw, "说了什么") ||
		strings.Contains(raw, "讲了什么")
	if !needMessageIntent {
		return "", "", time.Time{}, time.Time{}, false
	}
	verbIdx := len(raw)
	for _, marker := range []string{"发的消息", "发送的消息", "说的消息", "讲的消息", "发了什么", "说了什么", "讲了什么"} {
		if idx := strings.Index(raw, marker); idx >= 0 && idx < verbIdx {
			verbIdx = idx
		}
	}
	if verbIdx <= 0 || verbIdx >= len(raw) {
		return "", "", time.Time{}, time.Time{}, false
	}
	entityPart := strings.TrimSpace(raw[:verbIdx])
	entity, windowKey := stripDirectTimeWord(entityPart)
	if strings.TrimSpace(entity) == "" {
		return "", "", time.Time{}, time.Time{}, false
	}
	if windowKey == "" {
		windowKey = fallbackWindow
	}
	window, label, start, end := parseSemanticWindow(windowKey)
	if windowKey == "yesterday" {
		now := time.Now()
		loc := now.Location()
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
		start = todayStart.AddDate(0, 0, -1)
		end = todayStart.Add(-time.Nanosecond)
		window = "yesterday"
		label = "昨天"
	}
	return entity, labelOrKey(label, window), start, end, true
}

func stripDirectTimeWord(s string) (string, string) {
	s = strings.TrimSpace(s)
	if window := inferSemanticWindowFromQuery(s); window != "" {
		clean := strings.TrimSpace(strings.ReplaceAll(s, window, ""))
		for _, word := range []string{"今天", "今日", "昨天", "昨日", "近七天", "最近七天", "近7天", "最近7天", "近一月", "最近一月", "近1月", "最近1月", "本周", "这周", "本月", "这个月", "全部", "所有", "历史"} {
			clean = strings.TrimSpace(strings.ReplaceAll(clean, word, ""))
		}
		if m := semanticMonthDayPattern.FindString(s); m != "" {
			clean = strings.TrimSpace(strings.ReplaceAll(clean, m, ""))
		}
		return clean, window
	}
	timeWords := []struct {
		Word string
		Key  string
	}{
		{"今天", "today"},
		{"昨日", "yesterday"},
		{"昨天", "yesterday"},
		{"近七天", "7d"},
		{"最近七天", "7d"},
		{"近7天", "7d"},
		{"最近7天", "7d"},
		{"近一月", "30d"},
		{"近1月", "30d"},
		{"最近一月", "30d"},
		{"最近1月", "30d"},
	}
	for _, item := range timeWords {
		if strings.HasSuffix(s, item.Word) {
			return strings.TrimSpace(strings.TrimSuffix(s, item.Word)), item.Key
		}
		if strings.HasPrefix(s, item.Word) {
			return strings.TrimSpace(strings.TrimPrefix(s, item.Word)), item.Key
		}
	}
	return s, ""
}

func (s *Service) resolveSenderIDs(entity string) map[string]struct{} {
	out := map[string]struct{}{}
	entity = strings.TrimSpace(entity)
	if entity == "" {
		return out
	}
	if contact, err := s.db.GetContact(entity); err == nil && contact != nil {
		out[contact.UserName] = struct{}{}
	}
	if contacts, err := s.db.GetContacts(entity, 20, 0); err == nil && contacts != nil {
		for _, contact := range contacts.Items {
			if contact != nil && strings.TrimSpace(contact.UserName) != "" {
				out[contact.UserName] = struct{}{}
			}
		}
	}
	if s.semantic != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if hits, err := s.semantic.SearchEntities(ctx, entity, nil, 8); err == nil {
			for _, hit := range hits {
				if hit.Kind == "contact" || hit.Kind == "room_member" {
					out[hit.Username] = struct{}{}
				}
			}
		}
	}
	return out
}

func (s *Service) resolveSenderEntity(entity string, talkers []string) semanticEntityResolution {
	res := semanticEntityResolution{Query: strings.TrimSpace(entity)}
	seen := map[string]int{}
	add := func(username, display, kind, source string, score float64) {
		username = strings.TrimSpace(username)
		if username == "" {
			return
		}
		key := senderEntityCandidateKey(username, kind, source)
		rank := senderEntityCandidateRank(source, kind)
		if prev, ok := seen[key]; ok && prev >= rank {
			return
		}
		seen[key] = rank
		candidate := semanticEntityCandidate{
			Username: username,
			Display:  strings.TrimSpace(display),
			Kind:     kind,
			Source:   source,
			Score:    score,
		}
		for i := range res.Candidates {
			if senderEntityCandidateKey(res.Candidates[i].Username, res.Candidates[i].Kind, res.Candidates[i].Source) == key {
				res.Candidates[i] = candidate
				return
			}
		}
		res.Candidates = append(res.Candidates, candidate)
	}
	entity = strings.TrimSpace(entity)
	if entity == "" {
		return res
	}
	if entity == "我" || entity == "自己" || strings.EqualFold(entity, "me") {
		add("self", "我", "self", "builtin", 1)
		return res
	}
	if looksLikeWechatUsername(entity) {
		add(entity, entity, "username", "direct", 1)
	}
	if contact, err := s.db.GetContact(entity); err == nil && contact != nil {
		add(contact.UserName, contact.DisplayName(), "contact", "exact", 1)
	}
	if contacts, err := s.db.GetContacts(entity, 20, 0); err == nil && contacts != nil {
		for _, contact := range contacts.Items {
			if contact == nil {
				continue
			}
			add(contact.UserName, contact.DisplayName(), "contact", "search", 0.75)
		}
	}
	if s.semantic != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if hits, err := s.semantic.SearchEntities(ctx, entity, talkers, 8); err == nil {
			for _, hit := range hits {
				if hit.Kind == "contact" || hit.Kind == "room_member" {
					add(hit.Username, hit.Display, hit.Kind, hit.Source, hit.Score)
				}
			}
		}
	}
	for _, talker := range talkers {
		room, err := s.db.GetChatRoom(talker)
		if err != nil || room == nil {
			continue
		}
		for _, user := range room.Users {
			display := strings.TrimSpace(room.User2DisplayName[user.UserName])
			if display == "" {
				display = strings.TrimSpace(user.DisplayName)
			}
			if directNameMatch(entity, display) || directNameMatch(entity, user.UserName) {
				add(user.UserName, display, "room_member", "room_exact", 0.95)
			}
		}
	}
	sort.SliceStable(res.Candidates, func(i, j int) bool {
		ri := senderEntityCandidateRank(res.Candidates[i].Source, res.Candidates[i].Kind)
		rj := senderEntityCandidateRank(res.Candidates[j].Source, res.Candidates[j].Kind)
		if ri == rj {
			if res.Candidates[i].Score == res.Candidates[j].Score {
				return res.Candidates[i].Display < res.Candidates[j].Display
			}
			return res.Candidates[i].Score > res.Candidates[j].Score
		}
		return ri > rj
	})
	res.Ambiguous = senderEntityAmbiguous(res.Candidates)
	return res
}

func senderEntityCandidateKey(username, kind, source string) string {
	scope := kind
	if source == "room_exact" || kind == "room_member" {
		scope = "room_member"
	}
	return strings.TrimSpace(username) + "\x00" + scope
}

func senderEntityCandidateRank(source, kind string) int {
	switch source {
	case "builtin":
		return 120
	case "direct":
		return 115
	case "exact":
		return 110
	case "room_exact":
		return 105
	case "entity_exact":
		if kind == "room_member" {
			return 102
		}
		return 100
	case "search":
		return 85
	case "entity_fuzzy":
		return 75
	case "entity_vector":
		return 55
	default:
		return 50
	}
}

func senderEntityAmbiguous(candidates []semanticEntityCandidate) bool {
	if len(candidates) <= 1 {
		return false
	}
	first := candidates[0]
	for _, item := range candidates[1:] {
		if item.Username == first.Username {
			continue
		}
		if senderEntityCandidateRank(first.Source, first.Kind)-senderEntityCandidateRank(item.Source, item.Kind) >= 20 {
			continue
		}
		if first.Score > 0 && item.Score > 0 && first.Score-item.Score >= 0.08 {
			continue
		}
		return true
	}
	return false
}

func looksLikeWechatUsername(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "wxid_") ||
		strings.HasSuffix(s, "@chatroom") ||
		strings.Contains(s, "@") ||
		semanticWechatUsernamePattern.MatchString(s)
}

func senderMessageMatches(msg *model.Message, entity string, senderIDs map[string]struct{}) bool {
	if msg == nil {
		return false
	}
	entity = strings.TrimSpace(entity)
	if entity == "" {
		return false
	}
	if entity == "我" || entity == "自己" || strings.EqualFold(entity, "me") {
		return msg.IsSelf
	}
	if _, ok := senderIDs["self"]; ok && msg.IsSelf {
		return true
	}
	if _, ok := senderIDs[msg.Sender]; ok {
		return true
	}
	candidates := []string{msg.Sender, msg.SenderName}
	if !msg.IsChatRoom && !msg.IsSelf {
		candidates = append(candidates, msg.Talker, msg.TalkerName)
	}
	for _, item := range candidates {
		if directNameMatch(entity, item) {
			return true
		}
	}
	return false
}

func directNameMatch(queryName, candidate string) bool {
	queryName = strings.TrimSpace(strings.ToLower(queryName))
	candidate = strings.TrimSpace(strings.ToLower(candidate))
	if queryName == "" || candidate == "" {
		return false
	}
	return queryName == candidate || strings.Contains(candidate, queryName)
}

func labelOrKey(label, key string) string {
	if strings.TrimSpace(label) != "" {
		return label
	}
	return key
}

func parseIntDefault(raw string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return fallback
	}
	return n
}

func (s *Service) ensureSemanticIndexReady() error {
	if s.semantic == nil {
		return fmt.Errorf("semantic manager unavailable")
	}
	st := s.semantic.Status()
	if st.Running {
		return fmt.Errorf("semantic index is building, please wait")
	}
	if st.IndexedCount <= 0 {
		return fmt.Errorf("semantic index is empty, please build index first")
	}
	if st.Pending > 0 {
		return fmt.Errorf("semantic index not ready: pending=%d failed=%d", st.Pending, st.Failed)
	}
	return nil
}

func summarizeTopics(msgs []*model.Message, topN int) []map[string]any {
	texts := make([]string, 0, len(msgs))
	for _, m := range msgs {
		if m == nil {
			continue
		}
		txt := semantic.NormalizeMessageText(m)
		if txt != "" {
			txt = stripMentionsForTopics(txt)
			texts = append(texts, txt)
		}
	}
	return topWords(texts, topN)
}

type llmTopicExtraction struct {
	Topics []llmTopicItem `json:"topics"`
}

type llmTopicItem struct {
	Topic        string   `json:"topic"`
	Aliases      []string `json:"aliases"`
	SupportCount int      `json:"support_count"`
	Reason       string   `json:"reason"`
}

func (s *Service) extractDashboardTopicsWithLLM(ctx context.Context, msgs []*model.Message, topN int) ([]map[string]any, error) {
	if s.semantic == nil {
		return nil, fmt.Errorf("semantic manager unavailable")
	}
	if topN <= 0 {
		topN = 30
	}
	rawMessages := dashboardSummaryMessageRows(msgs, 320)
	if len(rawMessages) == 0 {
		return nil, nil
	}
	payload := gin.H{
		"total_message_count": len(msgs),
		"sample_count":        len(rawMessages),
		"sampled":             len(rawMessages) < len(msgs),
		"messages":            rawMessages,
	}
	instruction := fmt.Sprintf(`请从 messages 中抽取最多 %d 个中文热点主题，完成中文分词、同义归并和噪声过滤。
要求：
- 主题必须是有业务或语义价值的短语，不要输出“图片/视频/文件/pdf/日期/头像/聊天记录/合并转发”等媒体或格式词。
- 不要输出纯数字、无意义英文、单字词、URL、文件后缀、@昵称。
- aliases 放可用于匹配原文的同义词或原始表达，最多 5 个。
- support_count 是该主题在样本中被多少条消息支持的估计值，必须是整数。
- reason 用一句话说明主题依据。
- 只能输出 JSON：{"topics":[{"topic":"...","aliases":["..."],"support_count":3,"reason":"..."}]}`, topN)

	sumCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	raw, err := s.semantic.AnalyzeJSON(sumCtx, "仪表盘热点主题抽取", toJSONString(payload), instruction)
	if err != nil {
		return nil, err
	}
	parsed, err := parseLLMTopicExtraction(raw)
	if err != nil {
		return nil, err
	}
	return rankLLMTopicsByMessages(parsed.Topics, msgs, topN), nil
}

func parseLLMTopicExtraction(raw string) (llmTopicExtraction, error) {
	var out llmTopicExtraction
	raw = strings.TrimSpace(raw)
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		raw = raw[start : end+1]
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, err
	}
	return out, nil
}

func rankLLMTopicsByMessages(items []llmTopicItem, msgs []*model.Message, topN int) []map[string]any {
	seen := map[string]struct{}{}
	type rankedTopic struct {
		Topic     string
		Count     int
		Reason    string
		CountMode string
	}
	ranked := make([]rankedTopic, 0, len(items))
	for _, item := range items {
		topic := cleanLLMTopicLabel(item.Topic)
		if topic == "" {
			continue
		}
		key := strings.ToLower(topic)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		terms := append([]string{topic}, item.Aliases...)
		count := countTopicSupportMessages(msgs, terms)
		countMode := "full_text_match"
		if count <= 0 && item.SupportCount > 0 {
			count = item.SupportCount
			countMode = "llm_sample_estimate"
		}
		if count <= 0 {
			continue
		}
		ranked = append(ranked, rankedTopic{
			Topic:     topic,
			Count:     count,
			Reason:    strings.TrimSpace(item.Reason),
			CountMode: countMode,
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].Count == ranked[j].Count {
			return ranked[i].Topic < ranked[j].Topic
		}
		return ranked[i].Count > ranked[j].Count
	})
	if topN > 0 && len(ranked) > topN {
		ranked = ranked[:topN]
	}
	out := make([]map[string]any, 0, len(ranked))
	for _, item := range ranked {
		row := map[string]any{
			"topic":      item.Topic,
			"count":      item.Count,
			"source":     "llm",
			"count_mode": item.CountMode,
		}
		if item.Reason != "" {
			row["reason"] = item.Reason
		}
		out = append(out, row)
	}
	return out
}

func cleanLLMTopicLabel(topic string) string {
	topic = strings.Trim(strings.TrimSpace(topic), " /\\|_-·~：:，,。.!！?？#*`\"'")
	if topic == "" {
		return ""
	}
	runes := []rune(topic)
	if len(runes) < 2 || len(runes) > 32 {
		return ""
	}
	if strings.HasPrefix(topic, "@") || strings.Contains(topic, "http") {
		return ""
	}
	if !isUsefulTopicToken(topic) {
		return ""
	}
	return topic
}

func countTopicSupportMessages(msgs []*model.Message, terms []string) int {
	cleanTerms := make([]string, 0, len(terms))
	for _, term := range terms {
		term = strings.ToLower(strings.TrimSpace(term))
		if term == "" || !isUsefulTopicToken(term) {
			continue
		}
		cleanTerms = append(cleanTerms, term)
	}
	if len(cleanTerms) == 0 {
		return 0
	}
	count := 0
	for _, msg := range msgs {
		if msg == nil {
			continue
		}
		text := strings.ToLower(stripMentionsForTopics(semantic.NormalizeMessageText(msg)))
		if strings.TrimSpace(text) == "" {
			continue
		}
		for _, term := range cleanTerms {
			if strings.Contains(text, term) {
				count++
				break
			}
		}
	}
	return count
}

func summarizeMentions(msgs []*model.Message, topN int) []map[string]any {
	counter := map[string]int{}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		txt := semantic.NormalizeMessageText(m)
		for _, name := range extractMentions(txt) {
			counter[name]++
		}
	}
	type kv struct {
		Key string
		Val int
	}
	rows := make([]kv, 0, len(counter))
	for k, v := range counter {
		rows = append(rows, kv{k, v})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Val > rows[j].Val })
	if topN <= 0 {
		topN = 10
	}
	if len(rows) > topN {
		rows = rows[:topN]
	}
	out := make([]map[string]any, 0, len(rows))
	for _, item := range rows {
		out = append(out, map[string]any{
			"name":  item.Key,
			"count": item.Val,
		})
	}
	return out
}

func extractMentions(text string) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	matches := semanticMentionRe.FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	seen := map[string]struct{}{}
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		name := cleanMentionName(match[1])
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

func stripMentionsForTopics(text string) string {
	return semanticMentionRe.ReplaceAllString(text, " ")
}

func cleanMentionName(name string) string {
	name = strings.Trim(strings.TrimSpace(name), " @\t\r\n，,。；;：:！!？?()（）[]【】<>《》\"'")
	if name == "" {
		return ""
	}
	if !isUsefulTopicToken(name) {
		return ""
	}
	return name
}

func topWords(texts []string, topN int) []map[string]any {
	counter := map[string]int{}
	for _, text := range texts {
		for _, token := range splitTopicTokens(text) {
			counter[token]++
		}
	}
	type kv struct {
		Key string
		Val int
	}
	rows := make([]kv, 0, len(counter))
	for k, v := range counter {
		rows = append(rows, kv{k, v})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Val > rows[j].Val })
	if topN <= 0 {
		topN = 10
	}
	if len(rows) > topN {
		rows = rows[:topN]
	}
	out := make([]map[string]any, 0, len(rows))
	for _, item := range rows {
		out = append(out, map[string]any{
			"topic": item.Key,
			"count": item.Val,
		})
	}
	return out
}

func splitTopicTokens(text string) []string {
	text = strings.ToLower(strings.TrimSpace(text))
	replacer := strings.NewReplacer(
		"\n", " ", "\r", " ", "\t", " ",
		"，", " ", "。", " ", "；", " ", "：", " ", "！", " ", "？", " ",
		",", " ", ".", " ", ";", " ", ":", " ", "!", " ", "?", " ",
		"(", " ", ")", " ", "[", " ", "]", " ", "{", " ", "}", " ",
		"\"", " ", "'", " ", "`", " ",
	)
	text = replacer.Replace(text)
	parts := strings.Fields(text)
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if len([]rune(part)) < 2 {
			continue
		}
		if len([]rune(part)) > 24 {
			continue
		}
		if !isUsefulTopicToken(part) {
			continue
		}
		out = append(out, part)
	}
	return out
}

func isUsefulTopicToken(token string) bool {
	token = strings.Trim(strings.TrimSpace(strings.ToLower(token)), " /\\|_-·~：:，,。.!！?？")
	if token == "" {
		return false
	}
	if _, ok := semanticStopTopicTokens[token]; ok {
		return false
	}
	if strings.HasPrefix(token, "http") || strings.HasPrefix(token, "www.") {
		return false
	}
	if semanticASCIIAlnumTokenRe.MatchString(token) {
		if _, ok := semanticAllowedASCIIKeywords[token]; ok {
			return true
		}
		return false
	}
	if strings.ContainsAny(token, "0123456789") && !semanticHasCJKRe.MatchString(token) {
		return false
	}
	if strings.Contains(token, "聊天记录") || strings.Contains(token, "合并转发") {
		return false
	}
	return true
}

var semanticStopTopicTokens = map[string]struct{}{
	"图片":          {},
	"视频":          {},
	"语音":          {},
	"文件":          {},
	"表情":          {},
	"动画表情":        {},
	"gif表情":       {},
	"红包":          {},
	"红包封面":        {},
	"链接":          {},
	"分享":          {},
	"小程序":         {},
	"公众号":         {},
	"聊天记录":        {},
	"合并转发":        {},
	"合并转发群聊的聊天记录": {},
	"日期":          {},
	"头像":          {},
	"pdf":         {},
	"doc":         {},
	"docx":        {},
	"xls":         {},
	"xlsx":        {},
	"ppt":         {},
	"pptx":        {},
	"zip":         {},
	"rar":         {},
	"jpg":         {},
	"jpeg":        {},
	"png":         {},
	"gif":         {},
	"mp4":         {},
	"mov":         {},
	"mp3":         {},
	"m4a":         {},
	"silk":        {},
	"txt":         {},
	"csv":         {},
	"dat":         {},
}

var semanticAllowedASCIIKeywords = map[string]struct{}{
	"ai":  {},
	"api": {},
	"ios": {},
	"mac": {},
	"sql": {},
	"glm": {},
}

func parseSemanticWindow(raw string) (string, string, time.Time, time.Time) {
	now := time.Now()
	loc := now.Location()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	raw = normalizeSemanticWindowKey(raw)
	if semanticDateWindowPattern.MatchString(raw) {
		if day, err := time.ParseInLocation("2006-01-02", raw, loc); err == nil {
			return raw, raw, day, day.AddDate(0, 0, 1).Add(-time.Nanosecond)
		}
	}
	switch raw {
	case "", "today", "1d":
		return "today", "今天", todayStart, now
	case "yesterday":
		label, start, end := yesterdayWindow()
		return "yesterday", label, start, end
	case "3d":
		return "3d", "近3天", todayStart.AddDate(0, 0, -2), now
	case "7d", "week":
		return "7d", "近7天", todayStart.AddDate(0, 0, -6), now
	case "30d", "month", "1m":
		return "30d", "近1月", todayStart.AddDate(0, 0, -29), now
	case "90d", "quarter", "3m":
		return "90d", "近季度", todayStart.AddDate(0, -3, 0), now
	case "1y", "year":
		return "1y", "近1年", todayStart.AddDate(-1, 0, 0), now
	case "all":
		return "all", "全部", time.Time{}, time.Time{}
	default:
		return "today", "今天", todayStart, now
	}
}

func formatWindowTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func summarizeDailyMessages(msgs []*model.Message, start, end time.Time) []map[string]any {
	type row struct {
		Date  string
		Count int
	}
	counter := map[string]int{}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		day := m.Time.Format("2006-01-02")
		counter[day]++
	}
	out := make([]row, 0, len(counter))
	for d, n := range counter {
		out = append(out, row{Date: d, Count: n})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })

	// Ensure contiguous day axis for bounded windows.
	if !start.IsZero() && !end.IsZero() {
		loc := start.Location()
		cur := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
		last := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, loc)
		filled := make([]row, 0, int(last.Sub(cur).Hours()/24)+1)
		existing := map[string]int{}
		for _, r := range out {
			existing[r.Date] = r.Count
		}
		for !cur.After(last) {
			d := cur.Format("2006-01-02")
			filled = append(filled, row{Date: d, Count: existing[d]})
			cur = cur.AddDate(0, 0, 1)
		}
		out = filled
	}

	resp := make([]map[string]any, 0, len(out))
	for _, r := range out {
		resp = append(resp, map[string]any{
			"date":  r.Date,
			"count": r.Count,
		})
	}
	return resp
}

func fillDailyMessageCounts(counts []wcdbapi.DailyMessageCount, start, end time.Time) []map[string]any {
	existing := map[string]int64{}
	for _, item := range counts {
		day := strings.TrimSpace(item.Date)
		if day == "" {
			continue
		}
		existing[day] += item.Count
	}
	if !start.IsZero() && !end.IsZero() {
		loc := start.Location()
		cur := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, loc)
		last := time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, loc)
		if last.Sub(cur) > 370*24*time.Hour {
			last = cur.AddDate(0, 0, 370)
		}
		out := make([]map[string]any, 0, int(last.Sub(cur).Hours()/24)+1)
		for !cur.After(last) {
			day := cur.Format("2006-01-02")
			out = append(out, map[string]any{"date": day, "count": existing[day]})
			cur = cur.AddDate(0, 0, 1)
		}
		return out
	}
	out := make([]map[string]any, 0, len(existing))
	days := make([]string, 0, len(existing))
	for day := range existing {
		days = append(days, day)
	}
	sort.Strings(days)
	for _, day := range days {
		out = append(out, map[string]any{"date": day, "count": existing[day]})
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func pickText(values ...string) string {
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return ""
}

func singleLineText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > 200 {
		return string([]rune(s)[:200]) + "..."
	}
	return s
}

func toJSONString(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

func (s *Service) summarizeSemantic(ctx context.Context, title string, payload any) (string, error) {
	return s.summarizeSemanticWithTimeout(ctx, title, payload, 12*time.Second)
}

func (s *Service) summarizeSemanticWithTimeout(ctx context.Context, title string, payload any, timeout time.Duration) (string, error) {
	if s.semantic == nil {
		return "", nil
	}
	raw := toJSONString(payload)
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	sumCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.semantic.Summarize(sumCtx, title, raw)
}

func (s *Service) summarizeSemanticStreamWithTimeout(ctx context.Context, title string, payload any, timeout time.Duration, onDelta func(string) error) (string, error) {
	if s.semantic == nil {
		return "", nil
	}
	raw := toJSONString(payload)
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	sumCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return s.semantic.SummarizeStream(sumCtx, title, raw, onDelta)
}

func firstN[T any](items []T, n int) []T {
	if n <= 0 || len(items) <= n {
		return items
	}
	return items[:n]
}

func lastN[T any](items []T, n int) []T {
	if n <= 0 || len(items) <= n {
		return items
	}
	return items[len(items)-n:]
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

type hookHermesWeixinReq struct {
	HermesHome      string `json:"hermes_home"`
	AccountID       string `json:"account_id"`
	Token           string `json:"token"`
	BaseURL         string `json:"base_url"`
	CdnBaseURL      string `json:"cdn_base_url"`
	HomeChannel     string `json:"home_channel"`
	HomeChannelName string `json:"home_channel_name"`
}

type hookHermesQQReq struct {
	HermesHome      string `json:"hermes_home"`
	AppID           string `json:"app_id"`
	ClientSecret    string `json:"client_secret"`
	HomeChannel     string `json:"home_channel"`
	HomeChannelName string `json:"home_channel_name"`
}

func (s *Service) handleHookHermesWeixinGet(c *gin.Context) {
	mode := ""
	if cfg := s.conf.GetMessageHook(); cfg != nil {
		mode = conf.CanonicalHookNotifyMode(cfg.NotifyMode)
	}
	status := s.getHermesWeixinStatus(mode)
	c.JSON(http.StatusOK, status)
}

func (s *Service) handleHookHermesWeixinSet(c *gin.Context) {
	var req hookHermesWeixinReq
	if err := c.ShouldBindJSON(&req); err != nil {
		errors.Err(c, errors.InvalidArg("body"))
		return
	}
	install := hermespush.DetectInstallation()
	if !install.Installed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未安装，无法保存微信渠道配置"})
		return
	}
	if _, err := hermespush.DiscoverWeixinConfig(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前无法读取 Hermes Weixin 配置，已禁止编辑: " + err.Error()})
		return
	}
	cfg, err := hermespush.SaveWeixinConfig(hermespush.WeixinConfig{
		HermesHome:      strings.TrimSpace(req.HermesHome),
		AccountID:       strings.TrimSpace(req.AccountID),
		Token:           strings.TrimSpace(req.Token),
		BaseURL:         strings.TrimSpace(req.BaseURL),
		CdnBaseURL:      strings.TrimSpace(req.CdnBaseURL),
		HomeChannel:     strings.TrimSpace(req.HomeChannel),
		HomeChannelName: strings.TrimSpace(req.HomeChannelName),
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status := s.getHermesWeixinStatus("")
	status.Available = true
	status.Editable = cfg.EnvFile != "" || cfg.ConfigFile != "" || cfg.AccountFile != ""
	status.HermesHome = cfg.HermesHome
	status.EnvFile = cfg.EnvFile
	status.ConfigFile = cfg.ConfigFile
	status.ChannelFile = cfg.ChannelFile
	status.AccountFile = cfg.AccountFile
	status.AccountID = cfg.AccountID
	status.Token = cfg.Token
	status.BaseURL = cfg.BaseURL
	status.CdnBaseURL = cfg.CdnBaseURL
	status.HomeChannel = cfg.HomeChannel
	status.HomeChannelName = cfg.HomeChannelName
	status.HomeChannelFrom = cfg.HomeChannelFrom
	c.JSON(http.StatusOK, status)
}

func (s *Service) handleHookHermesQQGet(c *gin.Context) {
	mode := ""
	if cfg := s.conf.GetMessageHook(); cfg != nil {
		mode = conf.CanonicalHookNotifyMode(cfg.NotifyMode)
	}
	status := s.getHermesQQStatus(mode)
	c.JSON(http.StatusOK, status)
}

func (s *Service) handleHookHermesQQSet(c *gin.Context) {
	var req hookHermesQQReq
	if err := c.ShouldBindJSON(&req); err != nil {
		errors.Err(c, errors.InvalidArg("body"))
		return
	}
	install := hermespush.DetectInstallation()
	if !install.Installed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Hermes agent 未安装，无法保存 QQ 渠道配置"})
		return
	}
	if _, err := hermespush.DiscoverQQConfig(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "当前无法读取 Hermes QQ 配置，已禁止编辑: " + err.Error()})
		return
	}
	cfg, err := hermespush.SaveQQConfig(hermespush.QQConfig{
		HermesHome:      strings.TrimSpace(req.HermesHome),
		AppID:           strings.TrimSpace(req.AppID),
		ClientSecret:    strings.TrimSpace(req.ClientSecret),
		HomeChannel:     strings.TrimSpace(req.HomeChannel),
		HomeChannelName: strings.TrimSpace(req.HomeChannelName),
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	status := s.getHermesQQStatus("")
	status.Available = true
	status.Editable = cfg.EnvFile != "" || cfg.ConfigFile != ""
	status.HermesHome = cfg.HermesHome
	status.EnvFile = cfg.EnvFile
	status.ConfigFile = cfg.ConfigFile
	status.AppID = cfg.AppID
	status.ClientSecret = cfg.ClientSecret
	status.HomeChannel = cfg.HomeChannel
	status.HomeChannelName = cfg.HomeChannelName
	c.JSON(http.StatusOK, status)
}

func splitHookKeywords(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "|", "｜")
	parts := strings.Split(raw, "｜")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, p := range parts {
		k := strings.TrimSpace(p)
		if k == "" {
			continue
		}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out
}

func (s *Service) handleHookStatus(c *gin.Context) {
	cfg := s.conf.GetMessageHook()
	eventCount, lastEventAt, subscribers := s.getHookStats()
	running := s.db != nil && s.db.GetDB() != nil
	var keywords []string
	mode := ""
	postURL := ""
	before := 5
	after := 5
	keywordsRaw := ""
	forwardAll := false
	forwardContacts := ""
	forwardChatRooms := ""
	if cfg != nil {
		keywordsRaw = strings.TrimSpace(cfg.Keywords)
		keywords = splitHookKeywords(cfg.Keywords)
		mode = conf.CanonicalHookNotifyMode(cfg.NotifyMode)
		postURL = strings.TrimSpace(cfg.PostURL)
		if cfg.BeforeCount >= 0 {
			before = cfg.BeforeCount
		}
		if cfg.AfterCount >= 0 {
			after = cfg.AfterCount
		}
		forwardAll = cfg.ForwardAll
		forwardContacts = strings.TrimSpace(cfg.ForwardContacts)
		forwardChatRooms = strings.TrimSpace(cfg.ForwardChatRooms)
	}
	c.JSON(http.StatusOK, gin.H{
		"running":                 running,
		"keywords":                keywords,
		"keywords_raw":            keywordsRaw,
		"keywords_count":          len(keywords),
		"notify_mode":             mode,
		"post_url":                postURL,
		"before_count":            before,
		"after_count":             after,
		"forward_all":             forwardAll,
		"forward_contacts":        splitHookTargets(forwardContacts),
		"forward_contacts_raw":    forwardContacts,
		"forward_chatrooms":       splitHookTargets(forwardChatRooms),
		"forward_chatrooms_raw":   forwardChatRooms,
		"mcp_notification_method": "notifications/chatlog/keyword_hit",
		"sse_clients":             subscribers,
		"event_count":             eventCount,
		"last_event_at":           lastEventAt,
		"events_store_file":       s.hookEventsStorePath(),
		"weixin":                  s.getHermesWeixinStatus(mode),
		"qq":                      s.getHermesQQStatus(mode),
	})
}

func splitHookTargets(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	replacer := strings.NewReplacer("\n", ",", "，", ",", ";", ",", "|", ",")
	parts := strings.Split(replacer.Replace(raw), ",")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key := strings.ToLower(part)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, part)
	}
	return out
}

func (s *Service) handleHookEvents(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	c.JSON(http.StatusOK, gin.H{
		"events": s.getRecentHookEvents(limit),
	})
}

func (s *Service) handleHookEventsClear(c *gin.Context) {
	deleted := s.clearHookEvents()
	s.saveHookEventsToDisk()
	c.JSON(http.StatusOK, gin.H{
		"ok":          true,
		"deleted":     deleted,
		"store_file":  s.hookEventsStorePath(),
		"event_count": 0,
	})
}

func (s *Service) handleHookStream(c *gin.Context) {
	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")

	ch := s.addHookSubscriber()
	defer s.removeHookSubscriber(ch)

	c.SSEvent("snapshot", gin.H{"events": s.getRecentHookEvents(20)})
	c.Writer.Flush()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	clientGone := c.Request.Context().Done()

	c.Stream(func(w io.Writer) bool {
		select {
		case <-clientGone:
			return false
		case evt := <-ch:
			c.SSEvent("hook_event", evt)
			return true
		case <-ticker.C:
			c.SSEvent("keepalive", gin.H{"ts": time.Now().Format(time.RFC3339)})
			return true
		}
	})
}

func (s *Service) initMCPRouter() {
	s.router.Any("/mcp", func(c *gin.Context) {
		s.mcpStreamableServer.ServeHTTP(c.Writer, c.Request)
	})
	s.router.Any("/mcp/", func(c *gin.Context) {
		s.mcpStreamableServer.ServeHTTP(c.Writer, c.Request)
	})
	s.router.Any("/sse", func(c *gin.Context) {
		s.mcpSSEServer.ServeHTTP(c.Writer, c.Request)
	})
	s.router.Any("/message", func(c *gin.Context) {
		s.mcpSSEServer.ServeHTTP(c.Writer, c.Request)
	})
}

// NoRoute handles 404 Not Found errors. If the request URL starts with "/api"
// or "/static", it responds with a JSON error. Otherwise, it redirects to the root path.
func (s *Service) NoRoute(c *gin.Context) {
	path := c.Request.URL.Path
	switch {
	case strings.HasPrefix(path, "/api"), strings.HasPrefix(path, "/static"):
		c.JSON(http.StatusNotFound, gin.H{"error": "Not found"})
	default:
		c.Header("Cache-Control", "no-cache, no-store, max-age=0, must-revalidate, value")
		c.Redirect(http.StatusFound, "/")
	}
}

func formatMessageType(t int64) string {
	switch t {
	case model.MessageTypeText:
		return "text"
	case model.MessageTypeImage:
		return "image"
	case model.MessageTypeVoice:
		return "voice"
	case model.MessageTypeCard:
		return "card"
	case model.MessageTypeVideo:
		return "video"
	case model.MessageTypeAnimation:
		return "sticker"
	case model.MessageTypeLocation:
		return "location"
	case model.MessageTypeShare:
		return "share"
	case model.MessageTypeVOIP:
		return "voip"
	case model.MessageTypeSystem:
		return "system"
	default:
		return strconv.FormatInt(t, 10)
	}
}

func normalizeOutputFormat(raw string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		return "yaml", nil
	}
	if f == "yaml" || f == "yml" {
		return "yaml", nil
	}
	if f == "json" {
		return "json", nil
	}
	return "", errors.InvalidArg("format")
}

func writeByFormat(c *gin.Context, payload interface{}, rawFormat string) {
	format, err := normalizeOutputFormat(rawFormat)
	if err != nil {
		errors.Err(c, err)
		return
	}
	if format == "json" {
		c.JSON(http.StatusOK, payload)
		return
	}
	out, err := yaml.Marshal(payload)
	if err != nil {
		errors.Err(c, err)
		return
	}
	c.Data(http.StatusOK, "application/x-yaml; charset=utf-8", out)
}

func parseSinceUntil(qTime, qSince, qUntil string) (time.Time, time.Time, bool, error) {
	qTime = strings.TrimSpace(qTime)
	if qTime != "" {
		start, end, ok := util.TimeRangeOf(qTime)
		if !ok {
			return time.Time{}, time.Time{}, false, errors.InvalidArg("time")
		}
		return start, end, true, nil
	}

	var (
		start time.Time
		end   time.Time
		ok    bool
	)
	if strings.TrimSpace(qSince) != "" {
		ts, err := strconv.ParseInt(strings.TrimSpace(qSince), 10, 64)
		if err != nil {
			return time.Time{}, time.Time{}, false, errors.InvalidArg("since")
		}
		start = time.Unix(ts, 0)
		ok = true
	}
	if strings.TrimSpace(qUntil) != "" {
		ts, err := strconv.ParseInt(strings.TrimSpace(qUntil), 10, 64)
		if err != nil {
			return time.Time{}, time.Time{}, false, errors.InvalidArg("until")
		}
		end = time.Unix(ts, 0)
		ok = true
	}
	return start, end, ok, nil
}

func toInt64(v interface{}) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return n
	case []byte:
		n, _ := strconv.ParseInt(strings.TrimSpace(string(t)), 10, 64)
		return n
	default:
		return 0
	}
}

func toString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(v)
	}
}

func appendUnique(list []string, v string) []string {
	v = strings.TrimSpace(v)
	if v == "" {
		return list
	}
	for _, it := range list {
		if it == v {
			return list
		}
	}
	return append(list, v)
}

func extractMediaRef(m *model.Message) (mediaType string, keys []string) {
	if m == nil || m.Contents == nil {
		return "", nil
	}
	get := func(k string) string {
		v, ok := m.Contents[k]
		if !ok {
			return ""
		}
		return strings.TrimSpace(toString(v))
	}

	switch m.Type {
	case model.MessageTypeImage:
		mediaType = "image"
		keys = appendUnique(keys, get("md5"))
		keys = appendUnique(keys, get("path"))
	case model.MessageTypeVideo:
		mediaType = "video"
		keys = appendUnique(keys, get("md5"))
		keys = appendUnique(keys, get("rawmd5"))
		keys = appendUnique(keys, get("path"))
	case model.MessageTypeVoice:
		mediaType = "voice"
		keys = appendUnique(keys, get("voice"))
		keys = appendUnique(keys, get("voice_local_id"))
		if m.Seq > 0 {
			keys = appendUnique(keys, fmt.Sprintf("%d", m.Seq%1000000))
		}
	case model.MessageTypeShare:
		if m.SubType == model.MessageSubTypeFile {
			mediaType = "file"
			keys = appendUnique(keys, get("md5"))
			keys = appendUnique(keys, get("path"))
		}
	}
	return mediaType, keys
}

func buildMediaPath(mediaType, key string) string {
	mediaType = strings.TrimSpace(mediaType)
	key = strings.TrimSpace(key)
	if mediaType == "" || key == "" {
		return ""
	}
	return "/" + mediaType + "/" + key
}

func filterByMsgType(messages []*model.Message, msgType int64) []*model.Message {
	if msgType == 0 {
		return messages
	}
	out := make([]*model.Message, 0, len(messages))
	for _, m := range messages {
		if m.Type == msgType {
			out = append(out, m)
		}
	}
	return out
}

func parseOptionalBool(raw string) (*bool, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return nil, nil
	}
	switch v {
	case "1", "true", "yes", "y":
		b := true
		return &b, nil
	case "0", "false", "no", "n":
		b := false
		return &b, nil
	default:
		return nil, errors.InvalidArg(raw)
	}
}

func parseOptionalHour(raw string) (int, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return -1, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return -1, errors.InvalidArg("hour")
	}
	if n < 0 || n > 23 {
		return -1, errors.InvalidArg("hour")
	}
	return n, nil
}

func filterHistoryMessages(messages []*model.Message, msgType, subType int64, hour int, isSelf, hasMedia *bool) []*model.Message {
	out := make([]*model.Message, 0, len(messages))
	for _, m := range messages {
		if m == nil {
			continue
		}
		if msgType != 0 && m.Type != msgType {
			continue
		}
		if subType != 0 && m.SubType != subType {
			continue
		}
		if hour >= 0 && m.Time.Hour() != hour {
			continue
		}
		if isSelf != nil && m.IsSelf != *isSelf {
			continue
		}
		if hasMedia != nil {
			mediaType, keys := extractMediaRef(m)
			has := mediaType != "" && len(keys) > 0
			if has != *hasMedia {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func paginateMessages(messages []*model.Message, limit, offset int) []*model.Message {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(messages) {
		return []*model.Message{}
	}
	if offset > 0 {
		messages = messages[offset:]
	}
	if limit > 0 && len(messages) > limit {
		messages = messages[:limit]
	}
	return messages
}

func paginateRows(rows []gin.H, limit, offset int) []gin.H {
	if offset < 0 {
		offset = 0
	}
	if offset >= len(rows) {
		return []gin.H{}
	}
	if offset > 0 {
		rows = rows[offset:]
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

type historyMessageOut struct {
	Timestamp int64    `json:"timestamp" yaml:"timestamp"`
	Time      string   `json:"time,omitempty" yaml:"time,omitempty"`
	Sender    string   `json:"sender,omitempty" yaml:"sender,omitempty"`
	Type      string   `json:"type,omitempty" yaml:"type,omitempty"`
	Content   string   `json:"content,omitempty" yaml:"content,omitempty"`
	LocalID   int64    `json:"local_id,omitempty" yaml:"local_id,omitempty"`
	MediaType string   `json:"media_type,omitempty" yaml:"media_type,omitempty"`
	MediaKey  string   `json:"media_key,omitempty" yaml:"media_key,omitempty"`
	MediaKeys []string `json:"media_keys,omitempty" yaml:"media_keys,omitempty"`
	MediaPath string   `json:"media_path,omitempty" yaml:"media_path,omitempty"`
	MediaURL  string   `json:"media_url,omitempty" yaml:"media_url,omitempty"`
	ImageKey  string   `json:"image_key,omitempty" yaml:"image_key,omitempty"`
	ImageKeys []string `json:"image_keys,omitempty" yaml:"image_keys,omitempty"`
	ImagePath string   `json:"image_path,omitempty" yaml:"image_path,omitempty"`
	ImageURL  string   `json:"image_url,omitempty" yaml:"image_url,omitempty"`
	Chat      string   `json:"chat,omitempty" yaml:"chat,omitempty"`
	UserName  string   `json:"username,omitempty" yaml:"username,omitempty"`
	IsGroup   bool     `json:"is_group,omitempty" yaml:"is_group,omitempty"`
	ChatType  string   `json:"chat_type,omitempty" yaml:"chat_type,omitempty"`
}

type historyResponse struct {
	Chat       string              `json:"chat,omitempty" yaml:"chat,omitempty"`
	UserName   string              `json:"username,omitempty" yaml:"username,omitempty"`
	IsGroup    bool                `json:"is_group" yaml:"is_group"`
	ChatType   string              `json:"chat_type,omitempty" yaml:"chat_type,omitempty"`
	TotalCount int                 `json:"total_count" yaml:"total_count"`
	Count      int                 `json:"count" yaml:"count"`
	Limit      int                 `json:"limit,omitempty" yaml:"limit,omitempty"`
	Offset     int                 `json:"offset,omitempty" yaml:"offset,omitempty"`
	Messages   []historyMessageOut `json:"messages" yaml:"messages"`
}

type searchResponse struct {
	TotalCount int                 `json:"total_count" yaml:"total_count"`
	Count      int                 `json:"count" yaml:"count"`
	Limit      int                 `json:"limit,omitempty" yaml:"limit,omitempty"`
	Offset     int                 `json:"offset,omitempty" yaml:"offset,omitempty"`
	Messages   []historyMessageOut `json:"messages" yaml:"messages"`
}

type statsCountByType struct {
	Type  string `json:"type" yaml:"type"`
	Count int64  `json:"count" yaml:"count"`
}

type statsCountBySender struct {
	Sender   string `json:"sender" yaml:"sender"`
	SenderID string `json:"sender_id,omitempty" yaml:"sender_id,omitempty"`
	Count    int64  `json:"count" yaml:"count"`
}

type statsCountByHour struct {
	Hour  int `json:"hour" yaml:"hour"`
	Count int `json:"count" yaml:"count"`
}

type statsResponse struct {
	Chat             string               `json:"chat" yaml:"chat"`
	UserName         string               `json:"username" yaml:"username"`
	IsGroup          bool                 `json:"is_group" yaml:"is_group"`
	ChatType         string               `json:"chat_type" yaml:"chat_type"`
	Total            int                  `json:"total" yaml:"total"`
	SentCount        int                  `json:"sent_count" yaml:"sent_count"`
	ReceivedCount    int                  `json:"received_count" yaml:"received_count"`
	ActiveSenders    int                  `json:"active_senders" yaml:"active_senders"`
	ActiveSenderIDs  []string             `json:"active_sender_ids" yaml:"active_sender_ids"`
	ActiveDays       int                  `json:"active_days" yaml:"active_days"`
	FirstMessageTime int64                `json:"first_message_time" yaml:"first_message_time"`
	LastMessageTime  int64                `json:"last_message_time" yaml:"last_message_time"`
	QuerySince       int64                `json:"query_since" yaml:"query_since"`
	QueryUntil       int64                `json:"query_until" yaml:"query_until"`
	QueryRangeLabel  string               `json:"query_range_label" yaml:"query_range_label"`
	ByType           []statsCountByType   `json:"by_type" yaml:"by_type"`
	TopSenders       []statsCountBySender `json:"top_senders" yaml:"top_senders"`
	ByHour           []statsCountByHour   `json:"by_hour" yaml:"by_hour"`
}

func toStringSlice(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			s := strings.TrimSpace(toString(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func toHistoryMessageOut(row gin.H) historyMessageOut {
	return historyMessageOut{
		Timestamp: toInt64(row["timestamp"]),
		Time:      strings.TrimSpace(toString(row["time"])),
		Sender:    strings.TrimSpace(toString(row["sender"])),
		Type:      strings.TrimSpace(toString(row["type"])),
		Content:   toString(row["content"]),
		LocalID:   toInt64(row["local_id"]),
		MediaType: strings.TrimSpace(toString(row["media_type"])),
		MediaKey:  strings.TrimSpace(toString(row["media_key"])),
		MediaKeys: toStringSlice(row["media_keys"]),
		MediaPath: strings.TrimSpace(toString(row["media_path"])),
		MediaURL:  strings.TrimSpace(toString(row["media_url"])),
		ImageKey:  strings.TrimSpace(toString(row["image_key"])),
		ImageKeys: toStringSlice(row["image_keys"]),
		ImagePath: strings.TrimSpace(toString(row["image_path"])),
		ImageURL:  strings.TrimSpace(toString(row["image_url"])),
		Chat:      strings.TrimSpace(toString(row["chat"])),
		UserName:  strings.TrimSpace(toString(row["username"])),
		IsGroup:   toInt64(row["is_group"]) == 1 || strings.EqualFold(strings.TrimSpace(toString(row["is_group"])), "true"),
		ChatType:  strings.TrimSpace(toString(row["chat_type"])),
	}
}

func toHistoryMessageOutList(rows []gin.H) []historyMessageOut {
	out := make([]historyMessageOut, 0, len(rows))
	for _, row := range rows {
		out = append(out, toHistoryMessageOut(row))
	}
	return out
}

func toHistoryMessage(m *model.Message, host string) gin.H {
	if strings.TrimSpace(host) != "" {
		m.SetContent("host", host)
	}
	content := m.Content
	if content == "" {
		content = m.PlainTextContent()
	}
	sender := m.SenderName
	if sender == "" {
		sender = m.Sender
	}
	out := gin.H{
		"timestamp": m.Time.Unix(),
		"time":      m.Time.Format("2006-01-02 15:04"),
		"sender":    sender,
		"content":   content,
		"type":      formatMessageType(m.Type),
		"local_id":  m.ID,
	}
	mediaType, mediaKeys := extractMediaRef(m)
	if mediaType != "" && len(mediaKeys) > 0 {
		mediaKey := mediaKeys[0]
		mediaPath := buildMediaPath(mediaType, mediaKey)
		out["media_type"] = mediaType
		out["media_key"] = mediaKey
		out["media_keys"] = mediaKeys
		out["media_path"] = mediaPath
		if strings.TrimSpace(host) != "" {
			out["media_url"] = "http://" + host + mediaPath
		}
		if mediaType == "image" {
			out["image_key"] = mediaKey
			out["image_keys"] = mediaKeys
			out["image_path"] = mediaPath
			if strings.TrimSpace(host) != "" {
				out["image_url"] = "http://" + host + mediaPath
			}
		}
	}
	return out
}

func (s *Service) handleChatlog(c *gin.Context) {

	q := struct {
		Time     string `form:"time"`
		Since    string `form:"since"`
		Until    string `form:"until"`
		Chat     string `form:"chat"`
		Talker   string `form:"talker"`
		Sender   string `form:"sender"`
		Keyword  string `form:"keyword"`
		MsgType  int64  `form:"msg_type"`
		SubType  int64  `form:"sub_type"`
		Hour     string `form:"hour"`
		IsSelf   string `form:"is_self"`
		HasMedia string `form:"has_media"`
		Limit    int    `form:"limit"`
		Offset   int    `form:"offset"`
		Format   string `form:"format"`
	}{}

	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}

	talker := strings.TrimSpace(q.Talker)
	if talker == "" {
		talker = strings.TrimSpace(q.Chat)
	}
	if talker == "" {
		errors.Err(c, errors.InvalidArg("talker"))
		return
	}
	start, end, _, err := parseSinceUntil(q.Time, q.Since, q.Until)
	if err != nil {
		errors.Err(c, err)
		return
	}
	if q.Limit < 0 {
		q.Limit = 0
	}

	if q.Offset < 0 {
		q.Offset = 0
	}
	hour, err := parseOptionalHour(q.Hour)
	if err != nil {
		errors.Err(c, err)
		return
	}
	isSelfFilter, err := parseOptionalBool(q.IsSelf)
	if err != nil {
		errors.Err(c, errors.InvalidArg("is_self"))
		return
	}
	hasMediaFilter, err := parseOptionalBool(q.HasMedia)
	if err != nil {
		errors.Err(c, errors.InvalidArg("has_media"))
		return
	}

	keyword := q.Keyword
	if strings.TrimSpace(keyword) != "" {
		keyword = regexp.QuoteMeta(keyword)
	}
	needPostFilter := q.MsgType != 0 || q.SubType != 0 || hour >= 0 || isSelfFilter != nil || hasMediaFilter != nil
	fetchLimit := q.Limit
	fetchOffset := q.Offset
	if needPostFilter {
		// Ensure filters are applied on full result set, then paginate locally.
		fetchLimit = 0
		fetchOffset = 0
	}
	messages, err := s.db.GetMessages(start, end, talker, q.Sender, keyword, fetchLimit, fetchOffset)
	if err != nil {
		errors.Err(c, err)
		return
	}
	messages = filterHistoryMessages(messages, q.MsgType, q.SubType, hour, isSelfFilter, hasMediaFilter)
	if needPostFilter {
		messages = paginateMessages(messages, q.Limit, q.Offset)
	}

	// Populate md5->path cache for media files
	s.populateMD5PathCache(messages)

	switch strings.ToLower(q.Format) {
	case "csv":
		c.Writer.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c.Writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s_%s.csv", q.Talker, start.Format("2006-01-02"), end.Format("2006-01-02")))
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Flush()

		csvWriter := csv.NewWriter(c.Writer)
		csvWriter.Write([]string{"MessageID", "Time", "SenderName", "Sender", "TalkerName", "Talker", "Content"})
		for _, m := range messages {
			csvWriter.Write(m.CSV(c.Request.Host))
		}
		csvWriter.Flush()
	case "xlsx", "excel":
		f := excelize.NewFile()
		defer func() {
			if err := f.Close(); err != nil {
				log.Error().Err(err).Msg("Failed to close excel file")
			}
		}()
		// Create a new sheet.
		index, err := f.NewSheet("Sheet1")
		if err != nil {
			errors.Err(c, err)
			return
		}
		// Set value of a cell.
		headers := []string{"MessageID", "Time", "SenderName", "Sender", "TalkerName", "Talker", "Content"}
		for i, header := range headers {
			cell, _ := excelize.CoordinatesToCellName(i+1, 1)
			f.SetCellValue("Sheet1", cell, header)
		}
		for i, m := range messages {
			row := m.CSV(c.Request.Host)
			for j, val := range row {
				cell, _ := excelize.CoordinatesToCellName(j+1, i+2)
				f.SetCellValue("Sheet1", cell, val)
			}
		}
		f.SetActiveSheet(index)
		// Set headers
		c.Writer.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		c.Writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s_%s_%s.xlsx", q.Talker, start.Format("2006-01-02"), end.Format("2006-01-02")))
		if err := f.Write(c.Writer); err != nil {
			errors.Err(c, err)
			return
		}
	case "json":
		// json
		for _, m := range messages {
			if m.Content == "" {
				m.Content = m.PlainTextContent()
			}
		}
		c.JSON(http.StatusOK, messages)
	default:
		// plain text
		c.Writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Header().Set("Connection", "keep-alive")
		c.Writer.Flush()

		for _, m := range messages {
			// format=text 时，不传入 host，只显示 [图片] 等标签，保持简洁
			c.Writer.WriteString(m.PlainText(strings.Contains(talker, ","), util.PerfectTimeFormat(start, end), ""))
			c.Writer.WriteString("\n")
			c.Writer.Flush()
		}
	}
}

func (s *Service) handleSessionsCompat(c *gin.Context) {
	q := struct {
		Query  string `form:"query"`
		Limit  int    `form:"limit"`
		Format string `form:"format"`
	}{}
	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	sessions, err := s.db.GetSessions(q.Query, q.Limit, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	items := make([]gin.H, 0, len(sessions.Items))
	for _, sess := range sessions.Items {
		isGroup := strings.HasSuffix(sess.UserName, "@chatroom")
		chatType := "private"
		if isGroup {
			chatType = "group"
		}
		chat := sess.NickName
		if isGroup {
			if room, _ := s.db.GetChatRoom(sess.UserName); room != nil {
				if display := strings.TrimSpace(room.DisplayName()); display != "" {
					chat = display
				}
			}
		} else {
			if contact, _ := s.db.GetContact(sess.UserName); contact != nil {
				if display := strings.TrimSpace(contact.DisplayName()); display != "" {
					chat = display
				}
			}
		}
		if chat == "" {
			chat = sess.UserName
		}
		items = append(items, gin.H{
			"chat":          chat,
			"username":      sess.UserName,
			"is_group":      isGroup,
			"chat_type":     chatType,
			"unread":        0,
			"last_msg_type": "",
			"last_sender":   "",
			"summary":       sess.Content,
			"timestamp":     sess.NTime.Unix(),
			"time":          sess.NTime.Format("01-02 15:04"),
		})
	}
	writeByFormat(c, gin.H{"sessions": items}, q.Format)
}

func (s *Service) handleHistory(c *gin.Context) {
	q := struct {
		Chat     string `form:"chat"`
		Time     string `form:"time"`
		Since    string `form:"since"`
		Until    string `form:"until"`
		MsgType  int64  `form:"msg_type"`
		SubType  int64  `form:"sub_type"`
		Hour     string `form:"hour"`
		IsSelf   string `form:"is_self"`
		HasMedia string `form:"has_media"`
		Limit    int    `form:"limit"`
		Offset   int    `form:"offset"`
		Format   string `form:"format"`
	}{}
	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}
	if strings.TrimSpace(q.Chat) == "" {
		errors.Err(c, errors.InvalidArg("chat"))
		return
	}
	if q.Limit <= 0 {
		q.Limit = 50
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	hour, err := parseOptionalHour(q.Hour)
	if err != nil {
		errors.Err(c, err)
		return
	}
	isSelfFilter, err := parseOptionalBool(q.IsSelf)
	if err != nil {
		errors.Err(c, errors.InvalidArg("is_self"))
		return
	}
	hasMediaFilter, err := parseOptionalBool(q.HasMedia)
	if err != nil {
		errors.Err(c, errors.InvalidArg("has_media"))
		return
	}
	start, end, _, err := parseSinceUntil(q.Time, q.Since, q.Until)
	if err != nil {
		errors.Err(c, err)
		return
	}
	needPostFilter := q.MsgType != 0 || q.SubType != 0 || hour >= 0 || isSelfFilter != nil || hasMediaFilter != nil
	fetchLimit := q.Limit + q.Offset
	if needPostFilter {
		// Ensure filters are applied on full result set, then paginate locally.
		fetchLimit = 0
	}
	messages, err := s.db.GetMessages(start, end, q.Chat, "", "", fetchLimit, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	messages = filterHistoryMessages(messages, q.MsgType, q.SubType, hour, isSelfFilter, hasMediaFilter)
	totalCount := len(messages)
	if needPostFilter {
		messages = paginateMessages(messages, q.Limit, q.Offset)
	} else {
		// Keep previous behavior when no post-filter is used.
		messages = paginateMessages(messages, q.Limit, q.Offset)
	}
	chat := q.Chat
	username := q.Chat
	if len(messages) > 0 {
		if messages[0].TalkerName != "" {
			chat = messages[0].TalkerName
		}
		if messages[0].Talker != "" {
			username = messages[0].Talker
		}
	}
	isGroup := strings.HasSuffix(username, "@chatroom")
	chatType := "private"
	if isGroup {
		chatType = "group"
	}
	rows := make([]gin.H, 0, len(messages))
	// Keep media key/path cache warm for direct /image/{md5} access.
	s.populateMD5PathCache(messages)
	for _, m := range messages {
		rows = append(rows, toHistoryMessage(m, c.Request.Host))
	}
	writeByFormat(c, historyResponse{
		Chat:       chat,
		UserName:   username,
		IsGroup:    isGroup,
		ChatType:   chatType,
		TotalCount: totalCount,
		Count:      len(rows),
		Limit:      q.Limit,
		Offset:     q.Offset,
		Messages:   toHistoryMessageOutList(rows),
	}, q.Format)
}

func (s *Service) handleSearchCompat(c *gin.Context) {
	q := struct {
		Keyword string `form:"keyword"`
		Chats   string `form:"chats"`
		Time    string `form:"time"`
		Since   string `form:"since"`
		Until   string `form:"until"`
		MsgType int64  `form:"msg_type"`
		Limit   int    `form:"limit"`
		Offset  int    `form:"offset"`
		Format  string `form:"format"`
	}{}
	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}
	if strings.TrimSpace(q.Keyword) == "" {
		errors.Err(c, errors.InvalidArg("keyword"))
		return
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	start, end, _, err := parseSinceUntil(q.Time, q.Since, q.Until)
	if err != nil {
		errors.Err(c, err)
		return
	}

	chats := util.Str2List(q.Chats, ",")
	if len(chats) == 0 {
		sessions, err := s.db.GetSessions("", 300, 0)
		if err == nil {
			for _, sess := range sessions.Items {
				chats = append(chats, sess.UserName)
			}
		}
	}

	target := q.Limit + q.Offset
	if target <= 0 {
		target = q.Limit
	}
	out := make([]gin.H, 0, target*2)
	kwPattern := regexp.QuoteMeta(q.Keyword)
	for _, chat := range chats {
		fetchLimit := target * 3
		if fetchLimit < 60 {
			fetchLimit = 60
		}
		if q.MsgType != 0 {
			// Keep search semantics aligned with history/stats:
			// when type filter is applied, avoid pre-truncation before filtering.
			fetchLimit = 0
		}
		msgs, err := s.db.GetMessages(start, end, chat, "", kwPattern, fetchLimit, 0)
		if err != nil {
			continue
		}
		msgs = filterByMsgType(msgs, q.MsgType)
		for _, m := range msgs {
			row := toHistoryMessage(m, c.Request.Host)
			row["chat"] = m.TalkerName
			if row["chat"] == "" {
				row["chat"] = m.Talker
			}
			row["username"] = m.Talker
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti := toInt64(out[i]["timestamp"])
		tj := toInt64(out[j]["timestamp"])
		if ti == tj {
			return toInt64(out[i]["local_id"]) > toInt64(out[j]["local_id"])
		}
		return ti > tj
	})
	totalCount := len(out)
	out = paginateRows(out, q.Limit, q.Offset)
	writeByFormat(c, searchResponse{
		TotalCount: totalCount,
		Count:      len(out),
		Limit:      q.Limit,
		Offset:     q.Offset,
		Messages:   toHistoryMessageOutList(out),
	}, q.Format)
}

func classifyChatType(username string) string {
	u := strings.ToLower(strings.TrimSpace(username))
	switch {
	case strings.HasSuffix(u, "@chatroom"):
		return "group"
	case strings.HasPrefix(u, "gh_"):
		return "official_account"
	case strings.HasPrefix(u, "notifymessage"), strings.HasPrefix(u, "notification_messages"), strings.HasPrefix(u, "floatbottle"):
		return "folded"
	default:
		return "private"
	}
}

func parseFilterSet(c *gin.Context) map[string]bool {
	parts := make([]string, 0, 4)
	parts = append(parts, c.QueryArray("filter")...)
	if v := strings.TrimSpace(c.Query("filter")); v != "" {
		parts = append(parts, util.Str2List(v, ",")...)
	}
	set := map[string]bool{}
	for _, p := range parts {
		x := strings.ToLower(strings.TrimSpace(p))
		switch x {
		case "", "all":
			return nil
		case "private":
			set["private"] = true
		case "group":
			set["group"] = true
		case "official", "official_account":
			set["official_account"] = true
		case "folded", "fold":
			set["folded"] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func (s *Service) findDBFile(group string, preferContains ...string) (string, error) {
	db := s.db.GetDB()
	if db == nil {
		return "", fmt.Errorf("database not ready")
	}
	dbs, err := db.GetDBs()
	if err != nil {
		return "", err
	}
	files := dbs[strings.ToLower(group)]
	if len(files) == 0 {
		return "", fmt.Errorf("%s database not found", group)
	}
	for _, prefer := range preferContains {
		for _, f := range files {
			if strings.Contains(strings.ToLower(filepath.Base(f)), strings.ToLower(prefer)) {
				return f, nil
			}
		}
	}
	return files[0], nil
}

func (s *Service) handleUnreadCompat(c *gin.Context) {
	format := c.Query("format")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 {
		limit = 20
	}
	filterSet := parseFilterSet(c)

	file, err := s.findDBFile("session", "session.db")
	if err != nil {
		errors.Err(c, err)
		return
	}
	sql := fmt.Sprintf(`SELECT username, unread_count, summary, last_timestamp, last_msg_type, last_msg_sender, last_sender_display_name
FROM SessionTable
WHERE unread_count > 0
ORDER BY last_timestamp DESC
LIMIT %d`, limit*4)
	rows, err := s.db.ExecuteSQL("session", file, sql)
	if err != nil {
		errors.Err(c, err)
		return
	}

	out := make([]gin.H, 0, limit)
	for _, row := range rows {
		username := toString(row["username"])
		chatType := classifyChatType(username)
		if filterSet != nil && !filterSet[chatType] {
			continue
		}
		display := username
		if contact, _ := s.db.GetContact(username); contact != nil {
			display = contact.DisplayName()
		} else if room, _ := s.db.GetChatRoom(username); room != nil {
			display = room.DisplayName()
		}
		ts := toInt64(row["last_timestamp"])
		lastSender := toString(row["last_sender_display_name"])
		if lastSender == "" {
			lastSender = toString(row["last_msg_sender"])
		}
		out = append(out, gin.H{
			"chat":          display,
			"username":      username,
			"is_group":      chatType == "group",
			"chat_type":     chatType,
			"unread":        toInt64(row["unread_count"]),
			"last_msg_type": formatMessageType(toInt64(row["last_msg_type"])),
			"last_sender":   lastSender,
			"summary":       toString(row["summary"]),
			"timestamp":     ts,
			"time":          time.Unix(ts, 0).Format("01-02 15:04"),
		})
		if len(out) >= limit {
			break
		}
	}
	writeByFormat(c, gin.H{"sessions": out, "total": len(out)}, format)
}

func (s *Service) handleMembersCompat(c *gin.Context) {
	chat := strings.TrimSpace(c.Query("chat"))
	format := c.Query("format")
	if chat == "" {
		errors.Err(c, errors.InvalidArg("chat"))
		return
	}
	room, err := s.db.GetChatRoom(chat)
	if err != nil {
		errors.Err(c, err)
		return
	}
	members := make([]gin.H, 0, len(room.Users))
	for _, u := range room.Users {
		display := room.User2DisplayName[u.UserName]
		if display == "" {
			display = u.UserName
		}
		members = append(members, gin.H{
			"username": u.UserName,
			"display":  display,
			"is_owner": room.Owner != "" && room.Owner == u.UserName,
		})
	}
	writeByFormat(c, gin.H{
		"chat":     room.DisplayName(),
		"username": room.Name,
		"count":    len(members),
		"members":  members,
	}, format)
}

func (s *Service) handleNewMessagesCompat(c *gin.Context) {
	format := c.Query("format")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "200"))
	if limit <= 0 {
		limit = 200
	}
	state := map[string]int64{}
	if raw := strings.TrimSpace(c.Query("state")); raw != "" {
		_ = json.Unmarshal([]byte(raw), &state)
	}
	now := time.Now().Unix()
	fallback := now - 24*3600

	sessions, err := s.db.GetSessions("", 500, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	newState := make(map[string]int64, len(sessions.Items))
	changed := make([]*model.Session, 0, len(sessions.Items))
	for _, sess := range sessions.Items {
		ts := sess.NTime.Unix()
		newState[sess.UserName] = ts
		last := fallback
		if v, ok := state[sess.UserName]; ok {
			last = v
		}
		if ts > last {
			changed = append(changed, sess)
		}
	}
	if len(changed) == 0 {
		writeByFormat(c, gin.H{"count": 0, "messages": []gin.H{}, "new_state": newState}, format)
		return
	}
	out := make([]gin.H, 0, limit)
	for _, sess := range changed {
		last := fallback
		if v, ok := state[sess.UserName]; ok {
			last = v
		}
		msgs, err := s.db.GetMessages(time.Unix(last+1, 0), time.Now(), sess.UserName, "", "", limit*3, 0)
		if err != nil {
			continue
		}
		for _, m := range msgs {
			row := toHistoryMessage(m, c.Request.Host)
			row["chat"] = m.TalkerName
			if row["chat"] == "" {
				row["chat"] = m.Talker
			}
			row["username"] = m.Talker
			row["is_group"] = m.IsChatRoom
			row["chat_type"] = classifyChatType(m.Talker)
			out = append(out, row)
			if len(out) >= limit {
				break
			}
		}
		if len(out) >= limit {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return toInt64(out[i]["timestamp"]) < toInt64(out[j]["timestamp"])
	})
	writeByFormat(c, gin.H{
		"count":     len(out),
		"messages":  out,
		"new_state": newState,
	}, format)
}

func (s *Service) handleStatsCompat(c *gin.Context) {
	chat := strings.TrimSpace(c.Query("chat"))
	format := c.Query("format")
	rawTime := strings.TrimSpace(c.Query("time"))
	if chat == "" {
		errors.Err(c, errors.InvalidArg("chat"))
		return
	}
	chat = s.resolveStatsChat(chat)
	start, end, _, err := parseSinceUntil(c.Query("time"), c.Query("since"), c.Query("until"))
	if err != nil {
		errors.Err(c, err)
		return
	}
	sinceUnix := int64(0)
	untilUnix := int64(0)
	if !start.IsZero() {
		sinceUnix = start.Unix()
	}
	if !end.IsZero() {
		untilUnix = end.Unix()
	}
	cacheKey := fmt.Sprintf("stats:%s:%d:%d:%s", chat, sinceUnix, untilUnix, rawTime)
	if cached, ok := s.getStatsCache(cacheKey); ok {
		writeByFormat(c, cached, format)
		return
	}
	if stats, err := s.db.GetMessageStats(start, end, chat); err == nil {
		payload := s.buildStatsResponseFromAggregate(chat, rawTime, sinceUnix, untilUnix, stats)
		s.setStatsCache(cacheKey, statsResponseGinH(payload), 2*time.Minute)
		writeByFormat(c, payload, format)
		return
	} else {
		log.Debug().Err(err).Str("chat", chat).Msg("fast stats unavailable, falling back to message scan")
	}
	msgs, err := s.db.GetMessages(start, end, chat, "", "", 0, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	byType := map[string]int64{}
	topSenders := map[string]int64{}
	activeSenders := map[string]struct{}{}
	sentCount := 0
	receivedCount := 0
	activeDaysSet := map[string]struct{}{}
	var firstMessageTime int64
	var lastMessageTime int64
	byHour := make([]gin.H, 24)
	for i := 0; i < 24; i++ {
		byHour[i] = gin.H{"hour": i, "count": 0}
	}
	for _, m := range msgs {
		byType[formatMessageType(m.Type)]++
		if m.IsSelf {
			sentCount++
		} else {
			receivedCount++
		}
		dayKey := m.Time.Format("2006-01-02")
		activeDaysSet[dayKey] = struct{}{}
		ts := m.Time.Unix()
		if firstMessageTime == 0 || ts < firstMessageTime {
			firstMessageTime = ts
		}
		if ts > lastMessageTime {
			lastMessageTime = ts
		}
		if m.IsChatRoom {
			senderID := strings.TrimSpace(m.SenderID)
			if senderID == "" {
				senderID = strings.TrimSpace(m.Sender)
			}
			if senderID != "" {
				topSenders[senderID]++
				activeSenders[senderID] = struct{}{}
			}
		}
		h := m.Time.Hour()
		byHour[h]["count"] = byHour[h]["count"].(int) + 1
	}
	typeRows := make([]statsCountByType, 0, len(byType))
	for t, n := range byType {
		typeRows = append(typeRows, statsCountByType{Type: t, Count: n})
	}
	sort.Slice(typeRows, func(i, j int) bool { return typeRows[i].Count > typeRows[j].Count })
	username := chat
	display := chat
	chatType := "private"
	if len(msgs) > 0 {
		username = msgs[0].Talker
		chatType = classifyChatType(username)
		if chatType == "group" {
			if room, _ := s.db.GetChatRoom(username); room != nil {
				if name := strings.TrimSpace(room.DisplayName()); name != "" {
					display = name
				}
			}
		} else {
			if contact, _ := s.db.GetContact(username); contact != nil {
				if name := strings.TrimSpace(contact.DisplayName()); name != "" {
					display = name
				}
			}
		}
		if display == chat && msgs[0].TalkerName != "" {
			display = msgs[0].TalkerName
		}
	}
	activeSenderIDs := make([]string, 0, len(activeSenders))
	for senderID := range activeSenders {
		activeSenderIDs = append(activeSenderIDs, senderID)
	}
	sort.Strings(activeSenderIDs)
	senderStats := make([]wcdbapi.MessageSenderStat, 0, len(topSenders))
	for senderID, count := range topSenders {
		senderStats = append(senderStats, wcdbapi.MessageSenderStat{Sender: senderID, Count: count})
	}
	sort.Slice(senderStats, func(i, j int) bool {
		if senderStats[i].Count == senderStats[j].Count {
			return senderStats[i].Sender < senderStats[j].Sender
		}
		return senderStats[i].Count > senderStats[j].Count
	})
	senderRows := buildStatsSenderRows(senderStats, s.statsSenderDisplayResolver(username))
	if len(senderRows) > 10 {
		senderRows = senderRows[:10]
	}
	queryRangeLabel := "全部时间"
	if !strings.EqualFold(rawTime, "all") {
		switch {
		case sinceUnix > 0 && untilUnix > 0:
			queryRangeLabel = fmt.Sprintf("%s - %s", time.Unix(sinceUnix, 0).Format("2006-01-02 15:04"), time.Unix(untilUnix, 0).Format("2006-01-02 15:04"))
		case sinceUnix > 0:
			queryRangeLabel = fmt.Sprintf("自 %s 起", time.Unix(sinceUnix, 0).Format("2006-01-02 15:04"))
		case untilUnix > 0:
			queryRangeLabel = fmt.Sprintf("截至 %s", time.Unix(untilUnix, 0).Format("2006-01-02 15:04"))
		}
	}
	hourRows := make([]statsCountByHour, 0, len(byHour))
	for _, item := range byHour {
		hourRows = append(hourRows, statsCountByHour{
			Hour:  int(toInt64(item["hour"])),
			Count: int(toInt64(item["count"])),
		})
	}
	payload := statsResponse{
		Chat:             display,
		UserName:         username,
		IsGroup:          chatType == "group",
		ChatType:         chatType,
		Total:            len(msgs),
		SentCount:        sentCount,
		ReceivedCount:    receivedCount,
		ActiveSenders:    len(activeSenders),
		ActiveSenderIDs:  activeSenderIDs,
		ActiveDays:       len(activeDaysSet),
		FirstMessageTime: firstMessageTime,
		LastMessageTime:  lastMessageTime,
		QuerySince:       sinceUnix,
		QueryUntil:       untilUnix,
		QueryRangeLabel:  queryRangeLabel,
		ByType:           typeRows,
		TopSenders:       senderRows,
		ByHour:           hourRows,
	}
	writeByFormat(c, payload, format)
}

func (s *Service) buildStatsResponseFromAggregate(chat, rawTime string, sinceUnix, untilUnix int64, agg *wcdbapi.MessageStats) statsResponse {
	if agg == nil {
		agg = &wcdbapi.MessageStats{ByType: map[int64]int64{}}
	}
	username := chat
	display := chat
	chatType := classifyChatType(username)
	if chatType == "group" {
		if room, _ := s.db.GetChatRoom(username); room != nil {
			if name := strings.TrimSpace(room.DisplayName()); name != "" {
				display = name
			}
		}
	} else {
		if contact, _ := s.db.GetContact(username); contact != nil {
			if name := strings.TrimSpace(contact.DisplayName()); name != "" {
				display = name
			}
		}
	}
	typeRows := make([]statsCountByType, 0, len(agg.ByType))
	for t, n := range agg.ByType {
		typeRows = append(typeRows, statsCountByType{Type: formatMessageType(t), Count: n})
	}
	sort.Slice(typeRows, func(i, j int) bool { return typeRows[i].Count > typeRows[j].Count })
	senderRows := buildStatsSenderRows(agg.TopSenders, s.statsSenderDisplayResolver(username))
	hourRows := make([]statsCountByHour, 0, 24)
	for i := 0; i < 24; i++ {
		hourRows = append(hourRows, statsCountByHour{Hour: i, Count: int(agg.ByHour[i])})
	}
	return statsResponse{
		Chat:             display,
		UserName:         username,
		IsGroup:          chatType == "group",
		ChatType:         chatType,
		Total:            int(agg.Total),
		SentCount:        int(agg.SentCount),
		ReceivedCount:    int(agg.ReceivedCount),
		ActiveSenders:    int(agg.ActiveSenders),
		ActiveSenderIDs:  append([]string{}, agg.ActiveSenderIDs...),
		ActiveDays:       int(agg.ActiveDays),
		FirstMessageTime: agg.FirstMessageTime,
		LastMessageTime:  agg.LastMessageTime,
		QuerySince:       sinceUnix,
		QueryUntil:       untilUnix,
		QueryRangeLabel:  statsQueryRangeLabel(rawTime, sinceUnix, untilUnix),
		ByType:           typeRows,
		TopSenders:       senderRows,
		ByHour:           hourRows,
	}
}

func (s *Service) resolveStatsChat(chat string) string {
	chat = strings.TrimSpace(chat)
	if chat == "" || s == nil || s.db == nil {
		return chat
	}
	return resolveStatsChatIdentifier(chat,
		func(key string) (string, bool) {
			room, err := s.db.GetChatRoom(key)
			if err != nil || room == nil || strings.TrimSpace(room.Name) == "" {
				return "", false
			}
			return strings.TrimSpace(room.Name), true
		},
		func(key string) (string, bool) {
			contact, err := s.db.GetContact(key)
			if err != nil || contact == nil || strings.TrimSpace(contact.UserName) == "" {
				return "", false
			}
			return strings.TrimSpace(contact.UserName), true
		},
	)
}

func resolveStatsChatIdentifier(chat string, lookupRoom func(string) (string, bool), lookupContact func(string) (string, bool)) string {
	chat = strings.TrimSpace(chat)
	if chat == "" {
		return ""
	}
	if lookupRoom != nil {
		if username, ok := lookupRoom(chat); ok && strings.TrimSpace(username) != "" {
			return strings.TrimSpace(username)
		}
	}
	if lookupContact != nil {
		if username, ok := lookupContact(chat); ok && strings.TrimSpace(username) != "" {
			return strings.TrimSpace(username)
		}
	}
	return chat
}

func (s *Service) statsSenderDisplayResolver(chat string) func(string) string {
	var roomUsers map[string]string
	if room, _ := s.db.GetChatRoom(chat); room != nil {
		roomUsers = room.User2DisplayName
	}
	return func(senderID string) string {
		senderID = strings.TrimSpace(senderID)
		if senderID == "" {
			return ""
		}
		if roomUsers != nil {
			if display := strings.TrimSpace(roomUsers[senderID]); display != "" {
				return display
			}
		}
		if contact, _ := s.db.GetContact(senderID); contact != nil {
			if display := strings.TrimSpace(contact.DisplayName()); display != "" {
				return display
			}
		}
		return ""
	}
}

func buildStatsSenderRows(raw []wcdbapi.MessageSenderStat, displayName func(string) string) []statsCountBySender {
	rows := make([]statsCountBySender, 0, len(raw))
	for _, item := range raw {
		senderID := strings.TrimSpace(item.Sender)
		if senderID == "" {
			continue
		}
		sender := senderID
		if displayName != nil {
			if display := strings.TrimSpace(displayName(senderID)); display != "" {
				sender = display
			}
		}
		rows = append(rows, statsCountBySender{
			Sender:   sender,
			SenderID: senderID,
			Count:    item.Count,
		})
	}
	return rows
}

func statsQueryRangeLabel(rawTime string, sinceUnix, untilUnix int64) string {
	queryRangeLabel := "全部时间"
	if !strings.EqualFold(rawTime, "all") {
		switch {
		case sinceUnix > 0 && untilUnix > 0:
			queryRangeLabel = fmt.Sprintf("%s - %s", time.Unix(sinceUnix, 0).Format("2006-01-02 15:04"), time.Unix(untilUnix, 0).Format("2006-01-02 15:04"))
		case sinceUnix > 0:
			queryRangeLabel = fmt.Sprintf("自 %s 起", time.Unix(sinceUnix, 0).Format("2006-01-02 15:04"))
		case untilUnix > 0:
			queryRangeLabel = fmt.Sprintf("截至 %s", time.Unix(untilUnix, 0).Format("2006-01-02 15:04"))
		}
	}
	return queryRangeLabel
}

func statsResponseGinH(payload statsResponse) gin.H {
	raw, err := json.Marshal(payload)
	if err != nil {
		return gin.H{}
	}
	var out gin.H
	if err := json.Unmarshal(raw, &out); err != nil {
		return gin.H{}
	}
	return out
}

func (s *Service) handleFavoritesCompat(c *gin.Context) {
	format := c.Query("format")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if limit <= 0 {
		limit = 50
	}
	favType, _ := strconv.ParseInt(strings.TrimSpace(c.Query("fav_type")), 10, 64)
	queryKw := strings.TrimSpace(c.Query("query"))

	file, err := s.findDBFile("favorite", "favorite.db")
	if err != nil {
		errors.Err(c, err)
		return
	}
	rows, err := s.db.ExecuteSQL("favorite", file, fmt.Sprintf("SELECT * FROM fav_db_item ORDER BY rowid DESC LIMIT %d", limit*4))
	if err != nil {
		errors.Err(c, err)
		return
	}
	items := make([]gin.H, 0, limit)
	for _, r := range rows {
		ft := toInt64(r["type"])
		if favType != 0 && ft != favType {
			continue
		}
		content := toString(r["content"])
		if queryKw != "" && !strings.Contains(strings.ToLower(content), strings.ToLower(queryKw)) {
			continue
		}
		ts := toInt64(r["update_time"])
		if ts > 9_999_999_999 {
			ts /= 1000
		}
		typeName := map[int64]string{1: "文本", 2: "图片", 5: "文章", 19: "名片", 20: "视频"}[ft]
		if typeName == "" {
			typeName = "其他"
		}
		preview := content
		if len([]rune(preview)) > 100 {
			preview = string([]rune(preview)[:100]) + "..."
		}
		items = append(items, gin.H{
			"id":        toInt64(r["local_id"]),
			"type":      typeName,
			"type_num":  ft,
			"time":      time.Unix(ts, 0).Format("2006-01-02 15:04"),
			"timestamp": ts,
			"preview":   preview,
			"from":      toString(r["fromusr"]),
			"chat":      toString(r["realchatname"]),
		})
		if len(items) >= limit {
			break
		}
	}
	writeByFormat(c, gin.H{"count": len(items), "items": items}, format)
}

func (s *Service) handleSNSNotificationsCompat(c *gin.Context) {
	format := c.Query("format")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if limit <= 0 {
		limit = 50
	}
	start, end, hasRange, err := parseSinceUntil(c.Query("time"), c.Query("since"), c.Query("until"))
	if err != nil {
		errors.Err(c, err)
		return
	}
	includeRead := strings.EqualFold(c.DefaultQuery("include_read", "false"), "true")
	file, err := s.findDBFile("sns", "sns.db")
	if err != nil {
		errors.Err(c, err)
		return
	}
	rows, err := s.db.ExecuteSQL("sns", file, fmt.Sprintf(`SELECT local_id, create_time, type, feed_id, from_username, from_nickname, content, is_unread
FROM SnsMessage_tmp3 ORDER BY create_time DESC LIMIT %d`, limit*4))
	if err != nil {
		errors.Err(c, err)
		return
	}
	out := make([]gin.H, 0, limit)
	for _, r := range rows {
		if !includeRead && toInt64(r["is_unread"]) == 0 {
			continue
		}
		ts := toInt64(r["create_time"])
		tm := time.Unix(ts, 0)
		if hasRange {
			if !start.IsZero() && tm.Before(start) {
				continue
			}
			if !end.IsZero() && tm.After(end) {
				continue
			}
		}
		content := toString(r["content"])
		kind := "comment"
		if strings.TrimSpace(content) == "" {
			kind = "like"
		}
		out = append(out, gin.H{
			"type":                 kind,
			"time":                 tm.Format("01-02 15:04"),
			"timestamp":            ts,
			"from_username":        toString(r["from_username"]),
			"from_nickname":        toString(r["from_nickname"]),
			"content":              content,
			"feed_id":              toInt64(r["feed_id"]),
			"feed_author":          "",
			"feed_author_username": "",
			"feed_preview":         "",
		})
		if len(out) >= limit {
			break
		}
	}
	writeByFormat(c, gin.H{"notifications": out, "total": len(out)}, format)
}

func extractXMLTagValue(xmlText, tag string) string {
	startTag := "<" + tag + ">"
	endTag := "</" + tag + ">"
	start := strings.Index(xmlText, startTag)
	if start < 0 {
		return ""
	}
	start += len(startTag)
	end := strings.Index(xmlText[start:], endTag)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(xmlText[start : start+end])
}

func (s *Service) handleSNSFeedCompat(c *gin.Context) {
	format := c.Query("format")
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 {
		limit = 20
	}
	user := strings.TrimSpace(c.Query("user"))
	start, end, hasRange, err := parseSinceUntil(c.Query("time"), c.Query("since"), c.Query("until"))
	if err != nil {
		errors.Err(c, err)
		return
	}
	rows, err := s.db.GetSNSTimeline("", limit*8, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	out := make([]gin.H, 0, limit)
	for _, r := range rows {
		tid := toInt64(r["tid"])
		content := toString(r["content"])
		post, parseErr := model.ParseSNSContent(content)
		if parseErr != nil || post == nil {
			post = &model.SNSPost{XMLContent: content}
		}
		author := toString(r["user_name"])
		if author == "" {
			author = extractXMLTagValue(content, "username")
		}
		desc := extractXMLTagValue(content, "contentDesc")
		if post.ContentDesc != "" {
			desc = post.ContentDesc
		}
		cts := toInt64(extractXMLTagValue(content, "createTime"))
		if post.CreateTime > 0 {
			cts = post.CreateTime
		}
		if cts == 0 {
			cts = tid / 1000000
		}
		tm := time.Unix(cts, 0)
		if hasRange {
			if !start.IsZero() && tm.Before(start) {
				continue
			}
			if !end.IsZero() && tm.After(end) {
				continue
			}
		}
		if user != "" && !strings.Contains(strings.ToLower(author), strings.ToLower(user)) {
			disp := author
			if contact, _ := s.db.GetContact(author); contact != nil {
				disp = contact.DisplayName()
			}
			if !strings.Contains(strings.ToLower(disp), strings.ToLower(user)) {
				continue
			}
		}
		out = append(out, gin.H{
			"id":           tid,
			"timestamp":    cts,
			"time":         tm.Format("2006-01-02 15:04"),
			"username":     author,
			"display":      author,
			"content":      desc,
			"raw_content":  content,
			"content_type": post.ContentType,
			"location":     post.Location,
			"media_list":   s.enrichSNSPostMedia(c, post),
			"article":      post.Article,
			"finder_feed":  post.FinderFeed,
		})
		if len(out) >= limit {
			break
		}
	}
	writeByFormat(c, gin.H{"count": len(out), "items": out}, format)
}

func (s *Service) handleSNSSearchCompat(c *gin.Context) {
	keyword := strings.TrimSpace(c.Query("keyword"))
	format := c.Query("format")
	if keyword == "" {
		errors.Err(c, errors.InvalidArg("keyword"))
		return
	}
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if limit <= 0 {
		limit = 20
	}
	user := strings.TrimSpace(c.Query("user"))
	start, end, hasRange, err := parseSinceUntil(c.Query("time"), c.Query("since"), c.Query("until"))
	if err != nil {
		errors.Err(c, err)
		return
	}
	rows, err := s.db.GetSNSTimeline("", limit*10, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	out := make([]gin.H, 0, limit)
	for _, r := range rows {
		tid := toInt64(r["tid"])
		content := toString(r["content"])
		post, parseErr := model.ParseSNSContent(content)
		if parseErr != nil || post == nil {
			post = &model.SNSPost{XMLContent: content}
		}
		desc := extractXMLTagValue(content, "contentDesc")
		if post.ContentDesc != "" {
			desc = post.ContentDesc
		}
		if !strings.Contains(strings.ToLower(desc), strings.ToLower(keyword)) {
			continue
		}
		author := toString(r["user_name"])
		if author == "" {
			author = extractXMLTagValue(content, "username")
		}
		cts := toInt64(extractXMLTagValue(content, "createTime"))
		if post.CreateTime > 0 {
			cts = post.CreateTime
		}
		if cts == 0 {
			cts = tid / 1000000
		}
		tm := time.Unix(cts, 0)
		if hasRange {
			if !start.IsZero() && tm.Before(start) {
				continue
			}
			if !end.IsZero() && tm.After(end) {
				continue
			}
		}
		if user != "" && !strings.Contains(strings.ToLower(author), strings.ToLower(user)) {
			continue
		}
		out = append(out, gin.H{
			"id":           tid,
			"timestamp":    cts,
			"time":         tm.Format("2006-01-02 15:04"),
			"username":     author,
			"content":      desc,
			"raw_content":  content,
			"content_type": post.ContentType,
			"location":     post.Location,
			"media_list":   s.enrichSNSPostMedia(c, post),
			"article":      post.Article,
			"finder_feed":  post.FinderFeed,
		})
		if len(out) >= limit {
			break
		}
	}
	writeByFormat(c, gin.H{"count": len(out), "items": out}, format)
}

func (s *Service) handleContactsCompat(c *gin.Context) {
	q := struct {
		Query    string `form:"query"`
		Limit    int    `form:"limit"`
		Offset   int    `form:"offset"`
		IsFriend string `form:"is_friend"`
		Format   string `form:"format"`
	}{}
	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}
	if q.Limit <= 0 {
		q.Limit = 500
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	isFriendFilter, err := parseOptionalBool(q.IsFriend)
	if err != nil {
		errors.Err(c, errors.InvalidArg("is_friend"))
		return
	}
	list, err := s.db.GetContacts(q.Query, 0, 0)
	if err != nil {
		errors.Err(c, err)
		return
	}
	out := buildContactCompatRows(list.Items, isFriendFilter)
	out = paginateRows(out, q.Limit, q.Offset)
	writeByFormat(c, gin.H{"count": len(out), "contacts": out}, q.Format)
}

func (s *Service) handleChatRoomsCompat(c *gin.Context) {
	q := struct {
		Query  string `form:"query"`
		Limit  int    `form:"limit"`
		Offset int    `form:"offset"`
		Format string `form:"format"`
	}{}
	if err := c.BindQuery(&q); err != nil {
		errors.Err(c, err)
		return
	}
	if q.Limit <= 0 {
		q.Limit = 500
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	list, err := s.db.GetChatRooms(q.Query, q.Limit, q.Offset)
	if err != nil {
		errors.Err(c, err)
		return
	}
	out := buildChatRoomCompatRows(list.Items)
	writeByFormat(c, gin.H{"count": len(out), "chatrooms": out}, q.Format)
}

func buildContactCompatRows(items []*model.Contact, isFriendFilter *bool) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, ct := range items {
		if ct == nil {
			continue
		}
		username := strings.TrimSpace(ct.UserName)
		if username == "" || strings.HasSuffix(strings.ToLower(username), "@chatroom") {
			continue
		}
		if isFriendFilter != nil && ct.IsFriend != *isFriendFilter {
			continue
		}
		display := ct.DisplayName()
		if display == "" {
			display = username
		}
		out = append(out, gin.H{
			"username":  username,
			"alias":     ct.Alias,
			"remark":    ct.Remark,
			"nickname":  ct.NickName,
			"display":   display,
			"is_friend": ct.IsFriend,
		})
	}
	return out
}

func buildChatRoomCompatRows(items []*model.ChatRoom) []gin.H {
	out := make([]gin.H, 0, len(items))
	for _, room := range items {
		if room == nil {
			continue
		}
		username := strings.TrimSpace(room.Name)
		if username == "" {
			continue
		}
		display := room.DisplayName()
		if display == "" {
			display = username
		}
		out = append(out, gin.H{
			"name":       username,
			"username":   username,
			"remark":     room.Remark,
			"nickname":   room.NickName,
			"display":    display,
			"owner":      room.Owner,
			"user_count": len(room.Users),
		})
	}
	return out
}

func (s *Service) handleMedia(c *gin.Context, _type string) {
	key := strings.TrimPrefix(c.Param("key"), "/")
	if key == "" {
		errors.Err(c, errors.InvalidArg(key))
		return
	}

	keys := util.Str2List(key, ",")
	if len(keys) == 0 {
		errors.Err(c, errors.InvalidArg(key))
		return
	}

	var _err error
	for _, k := range keys {
		if strings.Contains(k, "/") {
			if absolutePath, err := s.findPath(_type, k); err == nil {
				if _type == "image" {
					s.handleImageFile(c, filepath.Join(s.conf.GetDataDir(), absolutePath))
					return
				}
				c.Redirect(http.StatusFound, "/data/"+absolutePath)
				return
			}
		}
		media, err := s.db.GetMedia(_type, k)
		if err != nil {
			// Fallback 1: try to find path from md5->path cache
			if cachedPath := s.getMD5FromCache(k); cachedPath != "" {
				// Try to find the actual file with different suffixes
				if absolutePath := s.tryFindFileWithSuffixes(_type, cachedPath); absolutePath != "" {
					if _type == "image" {
						s.handleImageFile(c, absolutePath)
						return
					}
					relativePath, relErr := s.relativeDataPath(absolutePath)
					if relErr == nil {
						c.Redirect(http.StatusFound, "/data/"+relativePath)
						return
					}
					return
				}
			}

			// Fallback 2: try to find file by md5 in msg/attach directory
			if _type == "image" && !strings.Contains(k, "/") {
				// Build md5->path map from recent messages on demand if cache is cold.
				if cachedPath := s.resolveImagePathFromRecentMessages(k); cachedPath != "" {
					if absolutePath := s.tryFindFileWithSuffixes("image", cachedPath); absolutePath != "" {
						s.handleImageFile(c, absolutePath)
						return
					}
				}
				if foundPath := s.findImageByMD5(k); foundPath != "" {
					// Process the found image file
					s.handleImageFile(c, foundPath)
					return
				}
			}

			_err = err
			continue
		}
		if c.Query("info") != "" {
			c.JSON(http.StatusOK, media)
			return
		}
		switch media.Type {
		case "voice":
			s.HandleVoice(c, media.Data)
			return
		case "image":
			s.handleImageFile(c, filepath.Join(s.conf.GetDataDir(), media.Path))
			return
		default:
			// For other types, keep the old redirect logic
			c.Redirect(http.StatusFound, "/data/"+media.Path)
			return
		}
	}

	if _err != nil {
		errors.Err(c, _err)
		return
	}
}

func (s *Service) findPath(_type string, key string) (string, error) {
	absolutePath, relativePath, err := s.safeDataPath(key)
	if err != nil {
		return "", errors.ErrMediaNotFound
	}
	if _, err := os.Stat(absolutePath); err == nil {
		return relativePath, nil
	}
	switch _type {
	case "image":
		for _, suffix := range imageDATSuffixesByPriority() {
			candidate := absolutePath + suffix
			if _, err := os.Stat(candidate); err == nil {
				if rel, relErr := s.relativeDataPath(candidate); relErr == nil {
					return rel, nil
				}
			}
		}
	case "video":
		for _, suffix := range []string{".mp4", "_thumb.jpg"} {
			candidate := absolutePath + suffix
			if _, err := os.Stat(candidate); err == nil {
				if rel, relErr := s.relativeDataPath(candidate); relErr == nil {
					return rel, nil
				}
			}
		}
	}
	return "", errors.ErrMediaNotFound
}

type imageDATFileCandidate struct {
	path  string
	tier  int
	size  int64
	mtime int64
}

func imageDATSuffixTier(name string) int {
	lower := strings.ToLower(strings.TrimSpace(name))
	base := strings.TrimSuffix(lower, ".dat")
	switch {
	case strings.HasSuffix(base, "_h"), strings.HasSuffix(base, ".h"), strings.HasSuffix(base, "_hd"), strings.HasSuffix(base, ".hd"):
		return 4
	case strings.HasSuffix(base, "_b"), strings.HasSuffix(base, ".b"):
		return 3
	case strings.HasSuffix(base, "_t"), strings.HasSuffix(base, ".t"), strings.HasSuffix(base, "_thumb"), strings.HasSuffix(base, ".thumb"):
		return 1
	case strings.HasSuffix(lower, ".dat"):
		return 2
	default:
		return 0
	}
}

func imageDATSuffixesByPriority() []string {
	// WeFlow order: H/HD -> B -> base -> T/thumb
	return []string{
		"_h.dat", ".h.dat", "_hd.dat", ".hd.dat",
		"_b.dat", ".b.dat",
		".dat",
		"_t.dat", ".t.dat", "_thumb.dat", ".thumb.dat",
	}
}

func collectImageDATCandidates(dataDir, basePath string) []string {
	fullBase := filepath.Join(dataDir, basePath)
	out := make([]string, 0, 16)
	seen := map[string]struct{}{}
	add := func(path string) {
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		if _, err := os.Stat(path); err != nil {
			return
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	add(fullBase)
	for _, suffix := range imageDATSuffixesByPriority() {
		add(fullBase + suffix)
	}
	return out
}

func isImageHardlinkCandidateName(fileName, baseMD5 string) bool {
	lower := strings.ToLower(strings.TrimSpace(fileName))
	baseMD5 = strings.ToLower(strings.TrimSpace(baseMD5))
	if !strings.HasSuffix(lower, ".dat") || baseMD5 == "" {
		return false
	}
	base := strings.TrimSuffix(lower, ".dat")
	if base == baseMD5 {
		return true
	}
	if strings.HasPrefix(base, baseMD5+"_") || strings.HasPrefix(base, baseMD5+".") {
		return true
	}
	if len(base) == len(baseMD5)+1 && strings.HasPrefix(base, baseMD5) {
		return true
	}
	return false
}

func pickBetterImageDATCandidate(cur, next *imageDATFileCandidate) *imageDATFileCandidate {
	if cur == nil {
		return next
	}
	if next == nil {
		return cur
	}
	if next.tier > cur.tier {
		return next
	}
	if next.tier < cur.tier {
		return cur
	}
	if next.size > cur.size {
		return next
	}
	if next.size < cur.size {
		return cur
	}
	if next.mtime > cur.mtime {
		return next
	}
	if next.mtime < cur.mtime {
		return cur
	}
	if next.path < cur.path {
		return next
	}
	return cur
}

func buildImageDATCandidate(path string, info os.FileInfo) *imageDATFileCandidate {
	tier := imageDATSuffixTier(filepath.Base(path))
	if tier <= 0 {
		return nil
	}
	return &imageDATFileCandidate{
		path:  path,
		tier:  tier,
		size:  info.Size(),
		mtime: info.ModTime().Unix(),
	}
}

func imageSessionMonthRootFromPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(path))
	parts := strings.Split(cleaned, "/")
	for i := 0; i+3 < len(parts); i++ {
		if strings.EqualFold(parts[i], "msg") && strings.EqualFold(parts[i+1], "attach") {
			if strings.TrimSpace(parts[i+2]) == "" || strings.TrimSpace(parts[i+3]) == "" {
				continue
			}
			return filepath.FromSlash(strings.Join(parts[:i+4], "/"))
		}
	}
	return ""
}

func (s *Service) imageSessionMonthRoots(token string) []string {
	token = strings.ToLower(strings.TrimSpace(token))
	dataDir := s.conf.GetDataDir()
	dedup := make(map[string]struct{})
	matched := make([]string, 0, 16)
	all := make([]string, 0, 32)

	s.md5PathMu.RLock()
	defer s.md5PathMu.RUnlock()
	for _, p := range s.md5PathCache {
		if strings.TrimSpace(p) == "" {
			continue
		}
		absPath := p
		if !filepath.IsAbs(absPath) {
			absPath = filepath.Join(dataDir, p)
		}
		root := imageSessionMonthRootFromPath(absPath)
		if root == "" {
			continue
		}
		if _, ok := dedup[root]; ok {
			continue
		}
		dedup[root] = struct{}{}
		all = append(all, root)

		if token == "" {
			matched = append(matched, root)
			continue
		}
		lowerPath := strings.ToLower(filepath.ToSlash(p))
		lowerBase := strings.ToLower(filepath.Base(p))
		if strings.Contains(lowerPath, token) || strings.Contains(lowerBase, token) {
			matched = append(matched, root)
		}
	}
	if len(matched) > 0 {
		return matched
	}
	return all
}

// findImageByMD5 searches encrypted image DAT in msg/attach directory.
// Key can be md5, dat basename, or numeric file token.
func (s *Service) findImageByMD5(md5 string) string {
	token := strings.ToLower(strings.TrimSpace(md5))
	if token == "" {
		return ""
	}
	roots := s.imageSessionMonthRoots(token)
	if len(roots) == 0 {
		return ""
	}

	var best *imageDATFileCandidate

	for _, root := range roots {
		if _, err := os.Stat(root); err != nil {
			continue
		}
		// Walk only session-month scoped directories to match WeFlow candidate selection.
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil {
				if os.IsPermission(err) {
					return filepath.SkipDir
				}
				return nil
			}
			if info.IsDir() {
				return nil
			}
			baseName := strings.ToLower(filepath.Base(path))
			if !isImageHardlinkCandidateName(baseName, token) {
				return nil
			}
			candidate := buildImageDATCandidate(path, info)
			if candidate == nil {
				return nil
			}
			best = pickBetterImageDATCandidate(best, candidate)
			return nil
		})
	}
	if best != nil {
		return best.path
	}

	return ""
}

// getMD5FromCache retrieves path from md5->path cache
func (s *Service) getMD5FromCache(md5 string) string {
	s.md5PathMu.RLock()
	defer s.md5PathMu.RUnlock()

	if path, ok := s.md5PathCache[md5]; ok {
		log.Debug().Str("md5", md5).Str("path", path).Msg("Cache hit for md5")
		return path
	}

	log.Debug().Str("md5", md5).Msg("Cache miss for md5")
	return ""
}

func (s *Service) resolveImagePathFromRecentMessages(md5 string) string {
	md5 = strings.ToLower(strings.TrimSpace(md5))
	if md5 == "" {
		return ""
	}
	if p := s.getMD5FromCache(md5); p != "" {
		return p
	}

	sessions, err := s.db.GetSessions("", 80, 0)
	if err != nil || sessions == nil || len(sessions.Items) == 0 {
		return ""
	}
	for _, sess := range sessions.Items {
		talker := strings.TrimSpace(sess.UserName)
		if talker == "" {
			continue
		}
		msgs, err := s.db.GetMessages(time.Time{}, time.Time{}, talker, "", "", 200, 0)
		if err != nil || len(msgs) == 0 {
			continue
		}
		s.populateMD5PathCache(msgs)

		for _, msg := range msgs {
			if msg == nil || msg.Type != model.MessageTypeImage || msg.Contents == nil {
				continue
			}
			md5Val := strings.ToLower(strings.TrimSpace(fmt.Sprint(msg.Contents["md5"])))
			if md5Val != md5 {
				continue
			}
			pathVal := strings.TrimSpace(fmt.Sprint(msg.Contents["path"]))
			if pathVal != "" {
				s.md5PathMu.Lock()
				s.md5PathCache[md5] = pathVal
				s.md5PathMu.Unlock()
				return pathVal
			}
		}
	}
	return ""
}

// tryFindFileWithSuffixes tries to find media files from cached basePath.
func (s *Service) tryFindFileWithSuffixes(mediaType, basePath string) string {
	dataDir := s.conf.GetDataDir()

	switch mediaType {
	case "image":
		var best *imageDATFileCandidate
		for _, testPath := range collectImageDATCandidates(dataDir, basePath) {
			info, err := os.Stat(testPath)
			if err == nil {
				if candidate := buildImageDATCandidate(testPath, info); candidate != nil {
					best = pickBetterImageDATCandidate(best, candidate)
				}
			}
		}
		if best != nil {
			log.Debug().Str("path", best.path).Msg("Found best image file with suffix")
			return best.path
		}
	case "video":
		for _, suffix := range []string{".mp4", ".mov", ".m4v", "_thumb.jpg"} {
			testPath := filepath.Join(dataDir, basePath+suffix)
			if _, err := os.Stat(testPath); err == nil {
				log.Debug().Str("path", testPath).Str("media_type", mediaType).Msg("Found file with suffix")
				return testPath
			}
		}
	case "file":
		// file fallback relies on exact cached path or DB-provided path.
	}

	// Try without any suffix (might already have extension)
	testPath := filepath.Join(dataDir, basePath)
	if _, err := os.Stat(testPath); err == nil {
		log.Debug().Str("path", testPath).Msg("Found file without suffix")
		return testPath
	}

	log.Debug().Str("basePath", basePath).Msg("File not found with any suffix")
	return ""
}

// populateMD5PathCache populates the md5->path cache from messages
func (s *Service) populateMD5PathCache(messages []*model.Message) {
	s.md5PathMu.Lock()
	defer s.md5PathMu.Unlock()

	for _, msg := range messages {
		if msg.Contents == nil {
			continue
		}

		// Only cache for image, video, and file types
		if msg.Type != model.MessageTypeImage &&
			msg.Type != model.MessageTypeVideo &&
			msg.Type != model.MessageTypeVoice {
			continue
		}

		// Get md5 from contents
		md5Value, md5Ok := msg.Contents["md5"].(string)
		if !md5Ok || md5Value == "" {
			continue
		}

		// Get path from contents
		pathValue, pathOk := msg.Contents["path"].(string)
		if pathOk && pathValue != "" {
			s.md5PathCache[md5Value] = pathValue
			log.Debug().Str("md5", md5Value).Str("path", pathValue).Msg("Cached md5->path mapping")
		}
	}
}

// handleImageFile processes an image file, handling decryption if it's a .dat file or file without extension
func (s *Service) handleImageFile(c *gin.Context, absolutePath string) {
	// Check if the file needs decryption (either .dat extension or no extension)
	needsDecryption := strings.HasSuffix(strings.ToLower(absolutePath), ".dat") ||
		filepath.Ext(absolutePath) == ""

	// If it doesn't need decryption, redirect to the data handler
	if !needsDecryption {
		relativePath, err := s.relativeDataPath(absolutePath)
		if err != nil {
			errors.Err(c, errors.ErrMediaNotFound)
			return
		}
		c.Redirect(http.StatusFound, "/data/"+relativePath)
		return
	}

	// Determine the base path for converted files
	var outputPath string
	if filepath.Ext(absolutePath) == "" {
		// No extension, use the path as is
		outputPath = absolutePath
	} else {
		// Has .dat extension, remove it
		outputPath = strings.TrimSuffix(absolutePath, filepath.Ext(absolutePath))
	}

	var newRelativePath string
	relativePathBase, relErr := s.relativeDataPath(outputPath)
	if relErr != nil {
		errors.Err(c, errors.ErrMediaNotFound)
		return
	}

	// Check if a converted file already exists
	for _, ext := range []string{".jpg", ".png", ".gif", ".jpeg", ".bmp"} {
		if _, err := os.Stat(outputPath + ext); err == nil {
			newRelativePath = relativePathBase + ext
			break
		}
	}

	// If a converted file is found, redirect to it immediately
	if newRelativePath != "" {
		c.Redirect(http.StatusFound, "/data/"+newRelativePath)
		return
	}

	// Try to decrypt and convert the file
	b, err := os.ReadFile(absolutePath)
	if err != nil {
		// If file doesn't exist or can't be read, fallback to redirect
		relativePath, relErr := s.relativeDataPath(absolutePath)
		if relErr != nil {
			errors.Err(c, errors.ErrMediaNotFound)
			return
		}
		c.Redirect(http.StatusFound, "/data/"+relativePath)
		return
	}

	out, ext, err := dat2img.Dat2Image(b)
	if err != nil {
		// If decryption fails, fallback to serving the file as-is
		relativePath, relErr := s.relativeDataPath(absolutePath)
		if relErr != nil {
			errors.Err(c, errors.ErrMediaNotFound)
			return
		}
		c.Redirect(http.StatusFound, "/data/"+relativePath)
		return
	}

	// Save the decrypted file
	s.saveDecryptedFile(absolutePath, out, ext)

	// Build the new relative path and redirect
	newRelativePath = relativePathBase + "." + ext
	c.Redirect(http.StatusFound, "/data/"+newRelativePath)
}

func (s *Service) handleMediaData(c *gin.Context) {
	rawPath := strings.TrimPrefix(c.Param("path"), "/")
	absolutePath, _, err := s.safeDataPath(rawPath)
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{
			"error": "Forbidden",
		})
		return
	}

	if _, err := os.Stat(absolutePath); os.IsNotExist(err) {
		c.JSON(http.StatusNotFound, gin.H{
			"error": "File not found",
		})
		return
	}

	ext := strings.ToLower(filepath.Ext(absolutePath))
	switch {
	case ext == ".dat", ext == "":
		// Try to decrypt .dat files or files without extension
		s.HandleDatFile(c, absolutePath)
	default:
		// 直接返回文件
		c.File(absolutePath)
	}

}

func (s *Service) safeDataPath(input string) (absolutePath, relativePath string, err error) {
	base := filepath.Clean(s.conf.GetDataDir())
	if base == "" || base == "." {
		return "", "", errors.ErrMediaNotFound
	}

	cleaned := filepath.Clean(strings.TrimPrefix(input, "/"))
	if cleaned == "." || cleaned == "" {
		return "", "", errors.ErrMediaNotFound
	}

	absolutePath = filepath.Join(base, cleaned)
	relativePath, err = filepath.Rel(base, absolutePath)
	if err != nil {
		return "", "", errors.ErrMediaNotFound
	}
	if relativePath == ".." || strings.HasPrefix(relativePath, ".."+string(filepath.Separator)) {
		return "", "", errors.ErrMediaNotFound
	}
	return absolutePath, filepath.ToSlash(relativePath), nil
}

func (s *Service) relativeDataPath(absolutePath string) (string, error) {
	base := filepath.Clean(s.conf.GetDataDir())
	if base == "" || base == "." {
		return "", errors.ErrMediaNotFound
	}
	cleaned := filepath.Clean(absolutePath)
	relativePath, err := filepath.Rel(base, cleaned)
	if err != nil {
		return "", errors.ErrMediaNotFound
	}
	if relativePath == ".." || strings.HasPrefix(relativePath, ".."+string(filepath.Separator)) {
		return "", errors.ErrMediaNotFound
	}
	return filepath.ToSlash(relativePath), nil
}

func (s *Service) HandleDatFile(c *gin.Context, path string) {

	b, err := os.ReadFile(path)
	if err != nil {
		errors.Err(c, err)
		return
	}
	out, ext, err := dat2img.Dat2Image(b)
	if err != nil {
		// WeFlow-style auto self-heal:
		// on AES padding mismatch, refresh ImgKey from current WeChat process once and retry.
		if s.shouldRetryImageDecryptAfterKeyRefresh(err) {
			if refreshedKey, refreshErr := s.tryRefreshImageKeyFromWeChat(); refreshErr == nil && refreshedKey != "" {
				if out2, ext2, err2 := dat2img.Dat2Image(b); err2 == nil {
					out, ext, err = out2, ext2, nil
				} else {
					err = err2
				}
			}
		}
	}
	if err != nil {
		// If decryption fails, check if this is a file without extension
		// If so, try to return it as-is
		if filepath.Ext(path) == "" {
			// Try to detect the file type and return appropriately
			http.DetectContentType(b)
			c.Data(http.StatusOK, http.DetectContentType(b), b)
			return
		}

		// For .dat files that fail to decrypt, return error
		c.JSON(http.StatusInternalServerError, gin.H{
			"error":  "Failed to parse .dat file",
			"reason": err.Error(),
			"path":   path,
		})
		return
	}

	// Save decrypted file to local disk
	if s.conf.GetSaveDecryptedMedia() {
		s.saveDecryptedFile(path, out, ext)
	}

	switch ext {
	case "jpg", "jpeg":
		c.Data(http.StatusOK, "image/jpeg", out)
	case "png":
		c.Data(http.StatusOK, "image/png", out)
	case "gif":
		c.Data(http.StatusOK, "image/gif", out)
	case "bmp":
		c.Data(http.StatusOK, "image/bmp", out)
	case "mp4":
		c.Data(http.StatusOK, "video/mp4", out)
	default:
		c.Data(http.StatusOK, "image/jpg", out)
		// c.File(path)
	}
}

func (s *Service) shouldRetryImageDecryptAfterKeyRefresh(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "aes decryption failed") ||
		strings.Contains(msg, "pkcs7 padding") ||
		strings.Contains(msg, "invalid padding")
}

func (s *Service) tryRefreshImageKeyFromWeChat() (string, error) {
	s.imgKeyRefreshMu.Lock()
	if time.Since(s.lastImgKeyRefresh) < 10*time.Second {
		s.imgKeyRefreshMu.Unlock()
		return "", nil
	}
	s.lastImgKeyRefresh = time.Now()
	s.imgKeyRefreshMu.Unlock()

	ws := chatwechat.NewService(s.conf)
	instances, err := ws.GetWeChatInstancesWithError()
	if err != nil || len(instances) == 0 {
		return "", fmt.Errorf("wechat instance unavailable: %w", err)
	}

	target := instances[0]
	dataDir := filepath.Clean(s.conf.GetDataDir())
	for _, ins := range instances {
		insDir := strings.TrimSpace(ins.DataDir)
		if insDir == "" {
			continue
		}
		cleanInsDir := filepath.Clean(insDir)
		if strings.Contains(dataDir, cleanInsDir) || strings.Contains(cleanInsDir, dataDir) {
			target = ins
			break
		}
	}

	imgKey, err := ws.GetImageKey(target)
	if err != nil {
		return "", err
	}
	imgKey = strings.TrimSpace(imgKey)
	if imgKey == "" {
		return "", nil
	}

	dat2img.SetAesKey(imgKey)
	if s.conf.GetDataDir() != "" {
		go dat2img.ScanAndSetXorKey(s.conf.GetDataDir())
	}
	log.Info().Str("img_key", imgKey).Msg("refreshed image key for media decryption retry")
	return imgKey, nil
}

func (s *Service) HandleVoice(c *gin.Context, data []byte) {
	out, err := silk.Silk2MP3(data)
	if err != nil {
		c.Data(http.StatusOK, "audio/silk", data)
		return
	}
	c.Data(http.StatusOK, "audio/mp3", out)
}

// saveDecryptedFile saves the decrypted media file to local disk
func (s *Service) saveDecryptedFile(datPath string, data []byte, ext string) {
	// Generate target file path: replace .dat with actual extension
	outputPath := strings.TrimSuffix(datPath, filepath.Ext(datPath)) + "." + ext

	// Check if file already exists to avoid duplicate writes
	if _, err := os.Stat(outputPath); err == nil {
		return
	}

	// Write file
	if err := os.WriteFile(outputPath, data, 0644); err != nil {
		log.Error().
			Err(err).
			Str("dat_path", datPath).
			Str("output_path", outputPath).
			Msg("Failed to save decrypted file")
		return
	}

	log.Debug().
		Str("dat_path", datPath).
		Str("output_path", outputPath).
		Str("format", ext).
		Int("size", len(data)).
		Msg("Decrypted file saved successfully")
}

func (s *Service) handleClearCache(c *gin.Context) {
	dataDir := s.conf.GetDataDir()
	if dataDir == "" {
		errors.Err(c, fmt.Errorf("data directory not configured"))
		return
	}

	deletedCount := 0

	err := filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil // Skip directories
		}

		ext := strings.ToLower(filepath.Ext(path))
		// List of generated extensions
		generatedExts := map[string]struct{}{
			".jpg": {}, ".jpeg": {}, ".png": {}, ".gif": {}, ".bmp": {}, ".mp4": {},
		}

		if _, isGenerated := generatedExts[ext]; isGenerated {
			baseName := strings.TrimSuffix(path, ext)
			// Check for corresponding .dat file. Keep suffix order aligned with media selection.
			datSuffixes := []string{"_h.dat", ".dat", "_t.dat"}
			for _, datSuffix := range datSuffixes {
				datPath := baseName + datSuffix
				if _, statErr := os.Stat(datPath); statErr == nil {
					// Found a corresponding .dat file, so this is a cached file.
					if removeErr := os.Remove(path); removeErr == nil {
						deletedCount++
					} else {
						log.Warn().Err(removeErr).Str("path", path).Msg("Failed to remove cached file")
					}
					// Once we find a .dat pair and delete, no need to check other suffixes
					return nil
				}
			}
		}
		return nil
	})

	if err != nil {
		errors.Err(c, fmt.Errorf("failed to walk data directory: %w", err))
		return
	}

	log.Info().Int("count", deletedCount).Msg("Cleared decrypted file cache")
	c.JSON(http.StatusOK, gin.H{
		"message":      "Cache cleared successfully",
		"deletedCount": deletedCount,
	})
}

func (s *Service) handleGetDBs(c *gin.Context) {
	dbs, err := s.db.GetDecryptedDBs()
	if err != nil {
		errors.Err(c, err)
		return
	}
	c.JSON(http.StatusOK, dbs)
}

func (s *Service) handleSearchAllDBs(c *gin.Context) {
	keyword := strings.TrimSpace(c.Query("keyword"))
	if keyword == "" {
		errors.Err(c, errors.InvalidArg("keyword"))
		return
	}

	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	deep := strings.EqualFold(strings.TrimSpace(c.DefaultQuery("mode", "quick")), "deep")

	items, err := s.db.SearchAll(keyword, limit, deep)
	if err != nil {
		errors.Err(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"keyword": keyword,
		"mode":    map[bool]string{true: "deep", false: "quick"}[deep],
		"total":   len(items),
		"items":   items,
	})
}

func (s *Service) handleGetDBTables(c *gin.Context) {
	group := c.Query("group")
	file := c.Query("file")

	if group == "" || file == "" {
		errors.Err(c, errors.InvalidArg("group or file"))
		return
	}

	tables, err := s.db.GetTables(group, file)
	if err != nil {
		errors.Err(c, err)
		return
	}
	c.JSON(http.StatusOK, tables)
}

func (s *Service) handleGetDBTableData(c *gin.Context) {
	group := c.Query("group")
	file := c.Query("file")
	table := c.Query("table")
	keyword := c.Query("keyword")
	limitStr := c.DefaultQuery("limit", "20")
	offsetStr := c.DefaultQuery("offset", "0")
	format := strings.ToLower(c.Query("format"))

	if group == "" || file == "" || table == "" {
		errors.Err(c, errors.InvalidArg("group, file or table"))
		return
	}

	limit := 20
	offset := 0
	fmt.Sscanf(limitStr, "%d", &limit)
	fmt.Sscanf(offsetStr, "%d", &offset)

	// If exporting, fetch all matching rows (ignore pagination if user wants all? or respect pagination?)
	// Usually export means "export all matching".
	if format == "csv" || format == "xlsx" || format == "excel" {
		limit = -1 // No limit
		offset = 0
	}

	data, err := s.db.GetTableData(group, file, table, limit, offset, keyword)
	if err != nil {
		errors.Err(c, err)
		return
	}

	if format == "csv" || format == "xlsx" || format == "excel" {
		s.exportData(c, data, format, table)
		return
	}

	c.JSON(http.StatusOK, data)
}

func (s *Service) handleExecuteSQL(c *gin.Context) {
	group := c.Query("group")
	file := c.Query("file")
	query := c.Query("sql")
	format := strings.ToLower(c.Query("format"))

	if group == "" || file == "" || query == "" {
		errors.Err(c, errors.InvalidArg("group, file or sql"))
		return
	}

	data, err := s.db.ExecuteSQL(group, file, query)
	if err != nil {
		errors.Err(c, err)
		return
	}

	if format == "csv" || format == "xlsx" || format == "excel" {
		s.exportData(c, data, format, "query_result")
		return
	}

	c.JSON(http.StatusOK, data)
}

func (s *Service) exportData(c *gin.Context, data []map[string]interface{}, format string, filename string) {
	if len(data) == 0 {
		c.String(http.StatusOK, "")
		return
	}

	// Extract headers
	var headers []string
	for k := range data[0] {
		headers = append(headers, k)
	}
	// Sort headers for consistency
	// sort.Strings(headers) // We need sort package

	if format == "csv" {
		c.Writer.Header().Set("Content-Type", "text/csv; charset=utf-8")
		c.Writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.csv", filename))
		c.Writer.Header().Set("Cache-Control", "no-cache")
		c.Writer.Flush()

		w := csv.NewWriter(c.Writer)
		w.Write(headers)
		for _, row := range data {
			var record []string
			for _, h := range headers {
				val := row[h]
				if val == nil {
					record = append(record, "")
				} else {
					record = append(record, fmt.Sprintf("%v", val))
				}
			}
			w.Write(record)
		}
		w.Flush()
	} else {
		// Excel
		f := excelize.NewFile()
		defer func() {
			if err := f.Close(); err != nil {
				log.Error().Err(err).Msg("Failed to close excel file")
			}
		}()

		sheet := "Sheet1"
		index, _ := f.NewSheet(sheet)

		// Write headers
		for i, h := range headers {
			cell, _ := excelize.CoordinatesToCellName(i+1, 1)
			f.SetCellValue(sheet, cell, h)
		}

		// Write data
		for r, row := range data {
			for cIdx, h := range headers {
				val := row[h]
				cell, _ := excelize.CoordinatesToCellName(cIdx+1, r+2)
				f.SetCellValue(sheet, cell, val)
			}
		}

		f.SetActiveSheet(index)
		c.Writer.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
		c.Writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.xlsx", filename))
		if err := f.Write(c.Writer); err != nil {
			log.Error().Err(err).Msg("Failed to write excel file")
		}
	}
}
