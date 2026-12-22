package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/database"
	"github.com/sjzar/chatlog/internal/model"
	"github.com/sjzar/chatlog/internal/wechatdb/wcdbapi"
)

type routeTestConfig struct {
	semantic  conf.SemanticConfig
	workDir   string
	dataDir   string
	digestCfg *conf.DigestConfig
}

func (c *routeTestConfig) GetHTTPAddr() string                     { return "" }
func (c *routeTestConfig) GetDataDir() string                      { return c.dataDir }
func (c *routeTestConfig) GetSaveDecryptedMedia() bool             { return false }
func (c *routeTestConfig) GetDataKey() string                      { return "" }
func (c *routeTestConfig) GetWorkDir() string                      { return c.workDir }
func (c *routeTestConfig) GetPlatform() string                     { return "" }
func (c *routeTestConfig) GetVersion() int                         { return 0 }
func (c *routeTestConfig) GetWalEnabled() bool                     { return false }
func (c *routeTestConfig) GetAutoDecryptDebounce() int             { return 0 }
func (c *routeTestConfig) GetMessageHook() *conf.MessageHook       { return &conf.MessageHook{} }
func (c *routeTestConfig) SetHookKeywords(keywords string)         {}
func (c *routeTestConfig) SetHookNotifyMode(mode string)           {}
func (c *routeTestConfig) SetHookPostURL(url string)               {}
func (c *routeTestConfig) SetHookBeforeCount(n int)                {}
func (c *routeTestConfig) SetHookAfterCount(n int)                 {}
func (c *routeTestConfig) SetHookForwardAll(enabled bool)          {}
func (c *routeTestConfig) SetHookForwardContacts(raw string)       {}
func (c *routeTestConfig) SetHookForwardChatRooms(raw string)      {}
func (c *routeTestConfig) SetHookMentionEnabled(enabled bool)      {}
func (c *routeTestConfig) SetHookMentionPattern(raw string)        {}
func (c *routeTestConfig) SetHookWatchedSenders(raw string)        {}
func (c *routeTestConfig) SetHookUrgencyKeywords(raw string)       {}
func (c *routeTestConfig) SetHookUrgencyRegex(raw string)          {}
func (c *routeTestConfig) GetSemanticConfig() *conf.SemanticConfig { return &c.semantic }
func (c *routeTestConfig) SetSemanticConfig(cfg conf.SemanticConfig) {
	c.semantic = cfg
}
func (c *routeTestConfig) GetDigestConfig() conf.DigestConfig {
	if c.digestCfg != nil {
		return conf.NormalizeDigestConfig(*c.digestCfg)
	}
	return conf.DefaultDigestConfig()
}
func (c *routeTestConfig) SetDigestConfig(cfg conf.DigestConfig) {
	normalized := conf.NormalizeDigestConfig(cfg)
	c.digestCfg = &normalized
}

func TestSemanticOllamaHealthRouteReportsUnavailableManager(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{semantic: conf.SemanticConfig{OllamaBaseURL: "http://127.0.0.1:11434"}},
		router: router,
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/semantic/ollama/health?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusBadRequest, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if body["ok"] != false || body["error"] == "" {
		t.Fatalf("body = %#v, want ok=false with error", body)
	}
}

func TestSemanticConfigGetIncludesModelPresets(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/semantic/config?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		ModelPresets []map[string]any `json:"model_presets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if len(body.ModelPresets) != 4 {
		t.Fatalf("len(model_presets) = %d, want 4: %#v", len(body.ModelPresets), body.ModelPresets)
	}
	presets := map[string]map[string]any{}
	for _, preset := range body.ModelPresets {
		presets[asString(preset["id"])] = preset
	}
	low := presets["low_local"]
	if low == nil {
		t.Fatalf("model_presets missing low_local: %#v", presets)
	}
	if asString(low["chat_provider"]) != conf.ProviderOllama || asString(low["chat_model"]) != "qwen3:0.6b" || low["enable_rerank"] != false {
		t.Fatalf("low_local preset = %#v, want ollama qwen3:0.6b with rerank disabled", low)
	}
	cloud := presets["cloud_hybrid"]
	if cloud == nil {
		t.Fatalf("model_presets missing cloud_hybrid: %#v", presets)
	}
	if asString(cloud["embedding_provider"]) != conf.ProviderOllama || asString(cloud["chat_provider"]) != conf.ProviderGLM {
		t.Fatalf("cloud_hybrid preset = %#v, want local embedding and GLM chat", cloud)
	}
}

func TestDashboardSummaryJobStreamEmitsCompletedSnapshot(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	now := time.Now()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		summaryJobs: map[string]*dashboardSummaryJob{
			"job-1": {
				ID:          "job-1",
				Status:      dashboardSummaryStatusCompleted,
				BasePayload: gin.H{"count": 3},
				Summary:     "streamed summary",
				CreatedAt:   now,
				UpdatedAt:   now,
				FinishedAt:  now,
			},
		},
		summaryJobsByCacheKey: map[string]string{},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard/summary/jobs/job-1/stream", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: snapshot") || !strings.Contains(body, "streamed summary") {
		t.Fatalf("stream body = %q, want snapshot with summary", body)
	}
}

func TestTaskCenterStatusIncludesCoreTaskTypes(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	now := time.Now()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		statsCache: map[string]statsCacheEntry{
			"overview:today": {Payload: gin.H{"ok": true}, ExpiresAt: now.Add(time.Minute)},
		},
		summaryCache: map[string]dashboardSummaryCacheEntry{
			"summary-key": {Summary: "cached summary", CachedAt: now},
		},
		summaryJobs: map[string]*dashboardSummaryJob{
			"job-1": {
				ID:          "job-1",
				Status:      dashboardSummaryStatusRunning,
				BasePayload: gin.H{"count": 3, "window_label": "today"},
				Summary:     "partial",
				CreatedAt:   now.Add(-time.Minute),
				UpdatedAt:   now,
				StartedAt:   now.Add(-30 * time.Second),
				Diagnostics: gin.H{"model": "ollama/qwen3:8b"},
			},
		},
		summaryJobsByCacheKey:   map[string]string{"summary-key": "job-1"},
		dashboardComparisonJobs: map[string]struct{}{"overview:prev": {}},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	types := map[string]bool{}
	for _, item := range body.Tasks {
		types[asString(item["type"])] = true
	}
	for _, want := range []string{"semantic_index", "temporal_graph", "dashboard_summary", "analytics_cache", "cache_governance", "comparison_cache", "database_observability"} {
		if !types[want] {
			t.Fatalf("task types = %#v, want %s", types, want)
		}
	}
}

func TestTaskCenterItemExposesFailureReason(t *testing.T) {
	cases := []struct {
		name    string
		errText string
		details any
		want    string
	}{
		{
			name:    "direct error",
			errText: "semantic manager unavailable",
			want:    "semantic manager unavailable",
		},
		{
			name:    "last error",
			details: gin.H{"last_error": "graph extraction failed"},
			want:    "graph extraction failed",
		},
		{
			name:    "last failed summary job",
			details: gin.H{"last_failed": gin.H{"message": "local summary timed out"}},
			want:    "local summary timed out",
		},
		{
			name:    "persistent cache error",
			details: gin.H{"persistent_error": "analytics cache locked"},
			want:    "analytics cache locked",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := taskCenterItem("task", "dashboard_summary", "Task", "failed", 0, "", tc.errText, "2026-06-19T00:00:00Z", tc.details, nil)
			if got := asString(item["failure_reason"]); got != tc.want {
				t.Fatalf("failure_reason = %q, want %q; item=%#v", got, tc.want, item)
			}
		})
	}
}

func TestTaskCenterItemExposesPrimaryAction(t *testing.T) {
	actions := []gin.H{
		taskCenterAction("查看状态", "GET", "/api/v1/example/status?format=json", "view", false, false, false),
		taskCenterAction("重建", "POST", "/api/v1/example/rebuild?format=json", "retry", true, false, true),
		taskCenterAction("清理", "POST", "/api/v1/example/clear?format=json", "clear", true, true, true),
	}
	item := taskCenterItem("task", "semantic_index", "Task", "failed", 0, "", "failed", "2026-06-19T00:00:00Z", nil, actions)
	primary, ok := item["primary_action"].(gin.H)
	if !ok {
		t.Fatalf("primary_action = %#v, want gin.H", item["primary_action"])
	}
	if got := asString(primary["type"]); got != "retry" {
		t.Fatalf("primary_action.type = %q, want retry; primary=%#v", got, primary)
	}
	if got := asString(primary["label"]); got != "重建" {
		t.Fatalf("primary_action.label = %q, want 重建; primary=%#v", got, primary)
	}

	viewOnly := taskCenterItem("task", "database_observability", "Task", "ready", 0, "", "", "2026-06-19T00:00:00Z", nil, []gin.H{
		taskCenterAction("查看观测详情", "GET", "/api/v1/db/observability?format=json", "view", false, false, false),
		taskCenterAction("清理观测记录", "POST", "/api/v1/db/observability/clear?format=json", "clear", true, false, true),
	})
	primary, ok = viewOnly["primary_action"].(gin.H)
	if !ok || asString(primary["type"]) != "view" {
		t.Fatalf("view primary_action = %#v, want view", viewOnly["primary_action"])
	}
}

func TestTaskCenterItemExposesNormalizedStatus(t *testing.T) {
	cases := []struct {
		status string
		key    string
		need   bool
	}{
		{status: "running", key: "running", need: true},
		{status: "queued", key: "running", need: true},
		{status: "failed", key: "failed", need: true},
		{status: "paused", key: "failed", need: true},
		{status: "ready", key: "ready", need: false},
		{status: "completed", key: "ready", need: false},
		{status: "unavailable", key: "unavailable", need: true},
		{status: "stale", key: "attention", need: true},
	}

	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			item := taskCenterItem("task", "semantic_index", "Task", tc.status, 0, "", "", "2026-06-19T00:00:00Z", nil, nil)
			if got := asString(item["status_key"]); got != tc.key {
				t.Fatalf("status_key = %q, want %q; item=%#v", got, tc.key, item)
			}
			if got, _ := item["needs_attention"].(bool); got != tc.need {
				t.Fatalf("needs_attention = %v, want %v; item=%#v", got, tc.need, item)
			}
		})
	}
}

func TestTaskCenterStatusIncludesStatusSummary(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	now := time.Now()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		summaryJobs: map[string]*dashboardSummaryJob{
			"job-1": {
				ID:        "job-1",
				Status:    dashboardSummaryStatusRunning,
				CreatedAt: now.Add(-time.Minute),
				UpdatedAt: now,
				StartedAt: now.Add(-30 * time.Second),
			},
		},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Tasks   []map[string]any `json:"tasks"`
		Summary map[string]any   `json:"summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if body.Summary == nil {
		t.Fatalf("summary missing from response; body=%s", rec.Body.String())
	}

	expected := map[string]int{"all": len(body.Tasks)}
	for _, task := range body.Tasks {
		key := asString(task["status_key"])
		if key == "" {
			key = taskCenterGroupStatusKey(asString(task["status"]))
		}
		expected[key]++
		if need, ok := task["needs_attention"].(bool); (ok && need) || (!ok && key != "ready") {
			expected["attention"]++
		}
	}
	for _, key := range []string{"all", "attention", "running", "failed", "ready", "unavailable"} {
		if got := int(asFloat64(body.Summary[key])); got != expected[key] {
			t.Fatalf("summary[%s] = %d, want %d; summary=%#v tasks=%#v", key, got, expected[key], body.Summary, body.Tasks)
		}
	}
}

func TestTaskCenterCoreTasksExposeUsefulActions(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:                    &routeTestConfig{},
		router:                  router,
		dashboardComparisonJobs: map[string]struct{}{"overview:prev": {}},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	tasks := map[string]map[string]any{}
	for _, item := range body.Tasks {
		tasks[asString(item["type"])] = item
	}
	for _, typ := range []string{"semantic_index", "temporal_graph", "dashboard_summary", "cache_governance", "comparison_cache", "database_observability"} {
		item := tasks[typ]
		if item == nil {
			t.Fatalf("task type %s missing in %#v", typ, tasks)
		}
		actions, ok := item["actions"].([]any)
		if !ok || len(actions) == 0 {
			t.Fatalf("task %s actions = %#v, want at least one action", typ, item["actions"])
		}
		for _, raw := range actions {
			action, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("task %s action = %#v, want object", typ, raw)
			}
			if asString(action["label"]) == "" || asString(action["method"]) == "" || asString(action["url"]) == "" {
				t.Fatalf("task %s action missing label/method/url: %#v", typ, action)
			}
		}
	}
}

func TestTaskCenterCoreTasksExposeGroups(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	tasks := map[string]map[string]any{}
	for _, item := range body.Tasks {
		tasks[asString(item["type"])] = item
	}
	for typ, wantGroup := range map[string]string{
		"semantic_index":         "ai",
		"temporal_graph":         "ai",
		"dashboard_summary":      "ai",
		"analytics_cache":        "cache",
		"cache_governance":       "cache",
		"comparison_cache":       "cache",
		"database_observability": "observability",
	} {
		item := tasks[typ]
		if item == nil {
			t.Fatalf("task type %s missing in %#v", typ, tasks)
		}
		if got := asString(item["group"]); got != wantGroup {
			t.Fatalf("task %s group = %q, want %q; item=%#v", typ, got, wantGroup, item)
		}
		if asString(item["group_label"]) == "" {
			t.Fatalf("task %s group_label is empty; item=%#v", typ, item)
		}
	}
}

func TestTaskCenterStatusIncludesGroupSummaries(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Groups []map[string]any `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	groups := map[string]map[string]any{}
	for _, item := range body.Groups {
		groups[asString(item["id"])] = item
	}
	for _, tc := range []struct {
		id       string
		label    string
		minCount int
	}{
		{"ai", "AI 任务", 3},
		{"cache", "缓存任务", 3},
		{"observability", "数据库观测", 1},
	} {
		group := groups[tc.id]
		if group == nil {
			t.Fatalf("group %s missing in %#v", tc.id, groups)
		}
		if got := asString(group["label"]); got != tc.label {
			t.Fatalf("group %s label = %q, want %q; group=%#v", tc.id, got, tc.label, group)
		}
		if got := int(asFloat64(group["count"])); got < tc.minCount {
			t.Fatalf("group %s count = %d, want at least %d; group=%#v", tc.id, got, tc.minCount, group)
		}
		actions, ok := group["actions"].([]any)
		if !ok || len(actions) == 0 {
			t.Fatalf("group %s actions = %#v, want actions", tc.id, group["actions"])
		}
	}
	if action := findGroupAction(t, groups, "ai", "nav"); asString(action["target_tab"]) != "settings" {
		t.Fatalf("ai nav target_tab = %#v, want settings; action=%#v", action["target_tab"], action)
	}
	if action := findGroupAction(t, groups, "cache", "nav"); asString(action["target_tab"]) != "settings" {
		t.Fatalf("cache nav target_tab = %#v, want settings; action=%#v", action["target_tab"], action)
	}
	if action := findGroupAction(t, groups, "observability", "view"); asString(action["url"]) != "/api/v1/db/observability?format=json" {
		t.Fatalf("observability view url = %#v, want db observability; action=%#v", action["url"], action)
	}
}

func TestTaskCenterActionsExposeExecutionMetadata(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, http.StatusOK, rec.Body.String())
	}
	var body struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	tasks := map[string]map[string]any{}
	for _, item := range body.Tasks {
		tasks[asString(item["type"])] = item
	}
	for _, tc := range []struct {
		taskType  string
		url       string
		confirm   bool
		danger    bool
		refresh   bool
		actionTyp string
		bodyReset bool
	}{
		{"semantic_index", "/api/v1/semantic/index/rebuild?format=json", true, false, true, "retry", false},
		{"semantic_index", "/api/v1/semantic/index/clear?format=json", true, true, true, "clear", false},
		{"temporal_graph", "/api/v1/graph/rebuild?format=json", true, false, true, "retry", false},
		{"temporal_graph", "/api/v1/graph/rebuild?format=json", true, true, true, "clear", true},
		{"dashboard_summary", "/api/v1/dashboard/summary/jobs?format=json&refresh=1", false, false, true, "retry", false},
		{"dashboard_summary", "/api/v1/dashboard/summary/jobs/clear?format=json", true, false, true, "clear", false},
		{"cache_governance", "/api/v1/cache/manage/clear?format=json&scope=memory_summary", true, true, true, "clear", false},
		{"analytics_cache", "/api/v1/cache/clear?format=json", true, true, true, "clear", false},
		{"comparison_cache", "/api/v1/cache/comparison/jobs/clear?format=json", true, true, true, "clear", false},
		{"database_observability", "/api/v1/db/observability/clear?format=json", true, false, true, "clear", false},
	} {
		action := findTaskActionByURLAndType(t, tasks, tc.taskType, tc.url, tc.actionTyp)
		if got := asBool(action["confirm"]); got != tc.confirm {
			t.Fatalf("%s action %s confirm = %v, want %v; action=%#v", tc.taskType, tc.url, got, tc.confirm, action)
		}
		if got := asBool(action["danger"]); got != tc.danger {
			t.Fatalf("%s action %s danger = %v, want %v; action=%#v", tc.taskType, tc.url, got, tc.danger, action)
		}
		if got := asBool(action["refresh_after"]); got != tc.refresh {
			t.Fatalf("%s action %s refresh_after = %v, want %v; action=%#v", tc.taskType, tc.url, got, tc.refresh, action)
		}
		if got := asString(action["type"]); got != tc.actionTyp {
			t.Fatalf("%s action %s type = %q, want %q; action=%#v", tc.taskType, tc.url, got, tc.actionTyp, action)
		}
		if tc.bodyReset {
			body, ok := action["body"].(map[string]any)
			if !ok || body["reset"] != true {
				t.Fatalf("%s action %s body = %#v, want reset=true; action=%#v", tc.taskType, tc.url, action["body"], action)
			}
		}
	}
}

func TestDatabaseObservabilityClearRoute(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	cfg := &routeTestConfig{}
	s := &Service{
		conf:   cfg,
		router: router,
		db:     database.NewService(cfg),
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/db/observability/clear?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK     bool `json:"ok"`
		Result struct {
			Scope   string `json:"scope"`
			Deleted int    `json:"deleted"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if !body.OK || body.Result.Scope != "database_observability" {
		t.Fatalf("body = %#v, want database_observability clear result", body)
	}
}

func TestDashboardSummaryJobsClearRoutePreservesInFlight(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	now := time.Now()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		summaryJobs: map[string]*dashboardSummaryJob{
			"queued-job": {
				ID:        "queued-job",
				Status:    dashboardSummaryStatusQueued,
				CacheKey:  "queued-cache",
				UpdatedAt: now,
			},
			"running-job": {
				ID:        "running-job",
				Status:    dashboardSummaryStatusRunning,
				CacheKey:  "running-cache",
				UpdatedAt: now,
			},
			"failed-job": {
				ID:        "failed-job",
				Status:    dashboardSummaryStatusFailed,
				CacheKey:  "failed-cache",
				UpdatedAt: now,
			},
			"done-job": {
				ID:        "done-job",
				Status:    dashboardSummaryStatusCompleted,
				CacheKey:  "done-cache",
				UpdatedAt: now,
			},
			"cached-job": {
				ID:        "cached-job",
				Status:    dashboardSummaryStatusCached,
				CacheKey:  "cached-cache",
				UpdatedAt: now,
			},
		},
		summaryJobsByCacheKey: map[string]string{
			"queued-cache":  "queued-job",
			"running-cache": "running-job",
			"failed-cache":  "failed-job",
		},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/dashboard/summary/jobs/clear?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK     bool `json:"ok"`
		Result struct {
			Scope   string `json:"scope"`
			Deleted int    `json:"deleted"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if !body.OK || body.Result.Scope != "dashboard_summary_jobs" || body.Result.Deleted != 3 {
		t.Fatalf("body = %#v, want deleted dashboard_summary_jobs=3", body)
	}
	if _, ok := s.summaryJobs["queued-job"]; !ok {
		t.Fatalf("queued job was removed")
	}
	if _, ok := s.summaryJobs["running-job"]; !ok {
		t.Fatalf("running job was removed")
	}
	for _, id := range []string{"failed-job", "done-job", "cached-job"} {
		if _, ok := s.summaryJobs[id]; ok {
			t.Fatalf("%s still exists after clear", id)
		}
	}
	if got := s.summaryJobsByCacheKey["running-cache"]; got != "running-job" {
		t.Fatalf("running cache mapping = %q, want running-job", got)
	}
	if _, ok := s.summaryJobsByCacheKey["failed-cache"]; ok {
		t.Fatalf("failed cache mapping still exists after clear")
	}
}

func TestDashboardComparisonJobsClearRoute(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		dashboardComparisonJobs: map[string]struct{}{
			"overview:prev":  {},
			"overview:prev2": {},
		},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/cache/comparison/jobs/clear?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK     bool `json:"ok"`
		Result struct {
			Scope   string `json:"scope"`
			Deleted int    `json:"deleted"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v; raw=%s", err, rec.Body.String())
	}
	if !body.OK || body.Result.Scope != "comparison_jobs" || body.Result.Deleted != 2 {
		t.Fatalf("body = %#v, want deleted comparison_jobs=2", body)
	}
	if len(s.dashboardComparisonJobs) != 0 {
		t.Fatalf("dashboardComparisonJobs len = %d, want 0", len(s.dashboardComparisonJobs))
	}
}

func TestDashboardSummaryTaskCenterExposesLatestFailure(t *testing.T) {
	now := time.Now()
	s := &Service{
		summaryJobs: map[string]*dashboardSummaryJob{
			"failed-job": {
				ID:                  "failed-job",
				Status:              dashboardSummaryStatusFailed,
				SummaryError:        "context deadline exceeded",
				SummaryErrorKind:    "timeout",
				SummaryErrorMessage: "local summary timed out",
				CreatedAt:           now.Add(-2 * time.Minute),
				UpdatedAt:           now.Add(-time.Minute),
				FinishedAt:          now.Add(-time.Minute),
				Diagnostics:         gin.H{"model": "ollama/qwen3:8b"},
			},
		},
		summaryJobsByCacheKey: map[string]string{},
	}

	item := s.dashboardSummaryTaskCenterItem(now.Format(time.RFC3339))
	if asString(item["status"]) != "failed" {
		t.Fatalf("status = %#v, want failed", item["status"])
	}
	if !strings.Contains(asString(item["error"]), "local summary timed out") {
		t.Fatalf("error = %#v, want local summary timed out", item["error"])
	}
	details, ok := item["details"].(gin.H)
	if !ok {
		t.Fatalf("details = %#v, want gin.H", item["details"])
	}
	lastFailed, ok := details["last_failed"].(gin.H)
	if !ok {
		t.Fatalf("last_failed = %#v, want gin.H", details["last_failed"])
	}
	if asString(lastFailed["job_id"]) != "failed-job" || !strings.Contains(asString(lastFailed["message"]), "local summary timed out") {
		t.Fatalf("last_failed = %#v, want failed-job with timeout message", lastFailed)
	}
}

func TestCacheStatusAndManageClearRoutes(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	now := time.Now()
	s := &Service{
		conf:   &routeTestConfig{},
		router: router,
		statsCache: map[string]statsCacheEntry{
			"overview:today": {Payload: gin.H{"ok": true}, ExpiresAt: now.Add(time.Minute)},
		},
		summaryCache: map[string]dashboardSummaryCacheEntry{
			"summary-key": {Summary: "cached summary", CachedAt: now},
		},
	}
	s.initBaseRouter()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/cache/status?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status code = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		OK     bool `json:"ok"`
		Status struct {
			MemoryStatsCount   int `json:"memory_stats_count"`
			MemorySummaryCount int `json:"memory_summary_count"`
		} `json:"status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode status body: %v; raw=%s", err, rec.Body.String())
	}
	if !body.OK || body.Status.MemoryStatsCount != 1 || body.Status.MemorySummaryCount != 1 {
		t.Fatalf("cache status = %#v, want both memory caches counted", body)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/cache/manage/clear?format=json&scope=memory_stats", nil)
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status code = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(s.statsCache) != 0 || len(s.summaryCache) != 1 {
		t.Fatalf("cache lengths after memory_stats clear = %d/%d, want 0/1", len(s.statsCache), len(s.summaryCache))
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}

func asFloat64(v any) float64 {
	n, _ := v.(float64)
	return n
}

func findTaskAction(t *testing.T, tasks map[string]map[string]any, taskType, url string) map[string]any {
	t.Helper()
	item := tasks[taskType]
	if item == nil {
		t.Fatalf("task type %s missing in %#v", taskType, tasks)
	}
	actions, ok := item["actions"].([]any)
	if !ok {
		t.Fatalf("task %s actions = %#v, want array", taskType, item["actions"])
	}
	for _, raw := range actions {
		action, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("task %s action = %#v, want object", taskType, raw)
		}
		if asString(action["url"]) == url {
			return action
		}
	}
	t.Fatalf("task %s missing action url %q in %#v", taskType, url, actions)
	return nil
}

func findTaskActionByURLAndType(t *testing.T, tasks map[string]map[string]any, taskType, url, actionType string) map[string]any {
	t.Helper()
	item := tasks[taskType]
	if item == nil {
		t.Fatalf("task type %s missing in %#v", taskType, tasks)
	}
	actions, ok := item["actions"].([]any)
	if !ok {
		t.Fatalf("task %s actions = %#v, want array", taskType, item["actions"])
	}
	for _, raw := range actions {
		action, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("task %s action = %#v, want object", taskType, raw)
		}
		if asString(action["url"]) == url && asString(action["type"]) == actionType {
			return action
		}
	}
	t.Fatalf("task %s missing action url %q with type %q in %#v", taskType, url, actionType, actions)
	return nil
}

func findGroupAction(t *testing.T, groups map[string]map[string]any, groupID, actionType string) map[string]any {
	t.Helper()
	group := groups[groupID]
	if group == nil {
		t.Fatalf("group %s missing in %#v", groupID, groups)
	}
	actions, ok := group["actions"].([]any)
	if !ok {
		t.Fatalf("group %s actions = %#v, want array", groupID, group["actions"])
	}
	for _, raw := range actions {
		action, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("group %s action = %#v, want object", groupID, raw)
		}
		if asString(action["type"]) == actionType {
			return action
		}
	}
	t.Fatalf("group %s missing action type %q in %#v", groupID, actionType, actions)
	return nil
}

func TestBuildContactCompatRowsExcludesChatRooms(t *testing.T) {
	rows := buildContactCompatRows([]*model.Contact{
		{UserName: "room-a@chatroom", NickName: "Room A", IsFriend: true},
		{UserName: "wxid_alice", Remark: "Alice", IsFriend: true},
	}, nil)

	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1: %#v", len(rows), rows)
	}
	if rows[0]["username"] != "wxid_alice" {
		t.Fatalf("rows[0].username = %#v, want wxid_alice", rows[0]["username"])
	}
}

func TestBuildChatRoomCompatRowsIncludesUsernameAlias(t *testing.T) {
	rows := buildChatRoomCompatRows([]*model.ChatRoom{
		{Name: "room-a@chatroom", NickName: "Room A"},
	})

	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if rows[0]["username"] != "room-a@chatroom" || rows[0]["name"] != "room-a@chatroom" {
		t.Fatalf("row = %#v, want both username and name", rows[0])
	}
}

func TestResolveStatsChatPrefersCanonicalChatRoomID(t *testing.T) {
	got := resolveStatsChatIdentifier("Project Group", func(key string) (string, bool) {
		if key == "Project Group" {
			return "room-project@chatroom", true
		}
		return "", false
	}, func(key string) (string, bool) {
		return "", false
	})

	if got != "room-project@chatroom" {
		t.Fatalf("resolveStatsChatIdentifier = %q, want room-project@chatroom", got)
	}
}

func TestDashboardSummaryErrorMessageTimeoutIsFriendly(t *testing.T) {
	err := assertAnError("Post \"http://127.0.0.1:11434/api/chat\": context deadline exceeded")

	if got := dashboardSummaryErrorKind(err); got != "timeout" {
		t.Fatalf("dashboardSummaryErrorKind = %q, want timeout", got)
	}

	msg := dashboardSummaryErrorMessage(err)
	if msg == "" {
		t.Fatal("dashboardSummaryErrorMessage returned empty message")
	}
	if strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "127.0.0.1") {
		t.Fatalf("dashboardSummaryErrorMessage leaked technical detail: %q", msg)
	}
	if !strings.Contains(msg, "超时") {
		t.Fatalf("dashboardSummaryErrorMessage = %q, want friendly timeout hint", msg)
	}
}

type assertAnError string

func (e assertAnError) Error() string { return string(e) }

func TestBuildStatsSenderRowsUsesDisplayNameAndKeepsSenderID(t *testing.T) {
	rows := buildStatsSenderRows([]wcdbapi.MessageSenderStat{
		{Sender: "wxid_abc", Count: 3},
		{Sender: "wxid_missing", Count: 2},
	}, func(senderID string) string {
		if senderID == "wxid_abc" {
			return "张三"
		}
		return ""
	})

	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(rows))
	}
	if rows[0].Sender != "张三" {
		t.Fatalf("rows[0].Sender = %q, want 张三", rows[0].Sender)
	}
	if rows[0].SenderID != "wxid_abc" {
		t.Fatalf("rows[0].SenderID = %q, want wxid_abc", rows[0].SenderID)
	}
	if rows[1].Sender != "wxid_missing" || rows[1].SenderID != "wxid_missing" {
		t.Fatalf("rows[1] = %#v, want fallback sender id", rows[1])
	}
}

func TestBuildDashboardOverviewSummaryDeduplicatesStableSenderIDs(t *testing.T) {
	summary := buildDashboardOverviewSummary([]statsResponse{
		{
			Total:           3,
			ActiveSenderIDs: []string{"wxid_a", "wxid_a", "wxid_b"},
		},
		{
			Total:           2,
			ActiveSenderIDs: []string{"wxid_a"},
		},
		{
			Total:           0,
			ActiveSenderIDs: []string{"wxid_c"},
		},
	})

	if summary.TotalMessages != 5 {
		t.Fatalf("TotalMessages = %d, want 5", summary.TotalMessages)
	}
	if summary.ActiveGroups != 2 {
		t.Fatalf("ActiveGroups = %d, want 2", summary.ActiveGroups)
	}
	if summary.ActiveSenders != 2 {
		t.Fatalf("ActiveSenders = %d, want 2", summary.ActiveSenders)
	}
	if len(summary.ActiveSenderIDs) != 2 || summary.ActiveSenderIDs[0] != "wxid_a" || summary.ActiveSenderIDs[1] != "wxid_b" {
		t.Fatalf("ActiveSenderIDs = %#v, want wxid_a and wxid_b", summary.ActiveSenderIDs)
	}
}

func TestTopDashboardGroupStatsSortsByMessageVolumeAndLimits(t *testing.T) {
	items := []statsResponse{
		{UserName: "room-low@chatroom", Total: 5},
		{UserName: "room-zero@chatroom", Total: 0},
		{UserName: "room-high@chatroom", Total: 20},
		{UserName: "room-mid@chatroom", Total: 10},
	}

	got := topDashboardGroupStats(items, 2)
	if len(got) != 2 {
		t.Fatalf("topDashboardGroupStats len = %d, want 2", len(got))
	}
	if got[0].UserName != "room-high@chatroom" || got[1].UserName != "room-mid@chatroom" {
		t.Fatalf("topDashboardGroupStats order = %#v", got)
	}
}

func TestParseSemanticWindowSupportsThreeDays(t *testing.T) {
	key, label, start, end := parseSemanticWindow("3d")
	if key != "3d" {
		t.Fatalf("key = %q, want 3d", key)
	}
	if label != "近3天" {
		t.Fatalf("label = %q, want 近3天", label)
	}
	if start.IsZero() || end.IsZero() {
		t.Fatalf("start/end must be set, got start=%v end=%v", start, end)
	}

	loc := time.Local
	now := time.Now()
	todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	wantStart := todayStart.AddDate(0, 0, -2)
	if !start.Equal(wantStart) {
		t.Fatalf("start = %v, want %v", start, wantStart)
	}
	if end.Before(start) {
		t.Fatalf("end = %v before start = %v", end, start)
	}
}

func TestDashboardComparisonWindowUsesPreviousMatchingPeriod(t *testing.T) {
	loc := time.Local
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, loc)
	end := time.Date(2026, 6, 3, 23, 59, 59, 0, loc)

	prevStart, prevEnd, ok := dashboardComparisonWindow(start, end)
	if !ok {
		t.Fatal("ok = false, want true")
	}
	wantStart := time.Date(2026, 5, 29, 0, 0, 0, 0, loc)
	wantEnd := start.Add(-time.Nanosecond)
	if !prevStart.Equal(wantStart) {
		t.Fatalf("prevStart = %v, want %v", prevStart, wantStart)
	}
	if !prevEnd.Equal(wantEnd) {
		t.Fatalf("prevEnd = %v, want %v", prevEnd, wantEnd)
	}
}

func TestBuildDashboardOverviewComparisonCalculatesDeltas(t *testing.T) {
	current := dashboardOverviewSummary{TotalMessages: 150, ActiveGroups: 6, ActiveSenders: 10}
	previous := dashboardOverviewSummary{TotalMessages: 100, ActiveGroups: 4, ActiveSenders: 8}

	cmp := buildDashboardOverviewComparison(current, previous, "近3天", "上个3天")
	if cmp.WindowLabel != "近3天" || cmp.BaselineLabel != "上个3天" {
		t.Fatalf("labels = %q/%q, want 近3天/上个3天", cmp.WindowLabel, cmp.BaselineLabel)
	}
	if cmp.TotalMessages.Current != 150 || cmp.TotalMessages.Previous != 100 || cmp.TotalMessages.Delta != 50 {
		t.Fatalf("total comparison = %#v", cmp.TotalMessages)
	}
	if cmp.TotalMessages.DeltaPct != 50 {
		t.Fatalf("total delta pct = %v, want 50", cmp.TotalMessages.DeltaPct)
	}
}

func TestBuildDashboardSummaryPreviewCountsParticipantsAndTopics(t *testing.T) {
	msgs := []*model.Message{
		{Time: time.Now(), SenderID: "wxid_a", SenderName: "Alice", Type: model.MessageTypeText, Content: "项目 发布 风险"},
		{Time: time.Now().Add(time.Minute), SenderID: "wxid_b", SenderName: "Bob", Type: model.MessageTypeText, Content: "项目 排期 风险"},
		{Time: time.Now().Add(2 * time.Minute), SenderID: "wxid_a", SenderName: "Alice", Type: model.MessageTypeText, Content: "项目 排期"},
	}

	preview := buildDashboardSummaryPreview(msgs, summarizeTopics(msgs, 5), 3)
	if preview.MessageCount != 3 {
		t.Fatalf("MessageCount = %d, want 3", preview.MessageCount)
	}
	if preview.ActiveSenders != 2 {
		t.Fatalf("ActiveSenders = %d, want 2", preview.ActiveSenders)
	}
	if len(preview.TopSenders) == 0 || preview.TopSenders[0]["sender"] != "Alice" {
		t.Fatalf("TopSenders = %#v, want Alice first", preview.TopSenders)
	}
	if len(preview.TopTopics) == 0 {
		t.Fatalf("TopTopics empty, want topics")
	}
}

func TestDashboardSummaryCacheKeyChangesWhenLatestMessageChanges(t *testing.T) {
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local)
	end := start.Add(24 * time.Hour)
	msgs := []*model.Message{
		{Time: start.Add(time.Hour), Seq: 1, Type: model.MessageTypeText, Content: "hello"},
	}
	key1 := dashboardSummaryCacheKey("room@chatroom", "3d", "balanced", start, end, msgs)
	msgs = append(msgs, &model.Message{Time: start.Add(2 * time.Hour), Seq: 2, Type: model.MessageTypeText, Content: "world"})
	key2 := dashboardSummaryCacheKey("room@chatroom", "3d", "balanced", start, end, msgs)
	if key1 == key2 {
		t.Fatalf("cache key did not change after latest message changed: %q", key1)
	}
}

func TestDashboardSummaryCacheKeyForConfigIncludesModelAndPromptVersion(t *testing.T) {
	start := time.Date(2026, 6, 1, 0, 0, 0, 0, time.Local)
	end := start.Add(24 * time.Hour)
	msgs := []*model.Message{
		{Time: start.Add(time.Hour), Seq: 1, Type: model.MessageTypeText, Content: "hello"},
	}
	cfgA := conf.SemanticConfig{ChatProvider: conf.ProviderOllama, ChatModel: "qwen3:8b", ChatMaxTokens: 4096}
	cfgB := conf.SemanticConfig{ChatProvider: conf.ProviderOllama, ChatModel: "qwen3:0.6b", ChatMaxTokens: 4096}

	keyA := dashboardSummaryCacheKeyForConfig("room@chatroom", "1d", "balanced", start, end, msgs, cfgA)
	keyB := dashboardSummaryCacheKeyForConfig("room@chatroom", "1d", "balanced", start, end, msgs, cfgB)
	if keyA == keyB {
		t.Fatalf("cache key did not change after chat model changed: %q", keyA)
	}

	msgs = append(msgs, &model.Message{Time: start.Add(2 * time.Hour), Seq: 2, Type: model.MessageTypeText, Content: "world"})
	keyC := dashboardSummaryCacheKeyForConfig("room@chatroom", "1d", "balanced", start, end, msgs, cfgA)
	if keyA == keyC {
		t.Fatalf("cache key did not change after latest message changed: %q", keyA)
	}
}

func TestRegisterDashboardSummaryJobDedupesRunningJob(t *testing.T) {
	s := &Service{
		summaryJobs:           map[string]*dashboardSummaryJob{},
		summaryJobsByCacheKey: map[string]string{},
	}
	now := time.Now()
	first := &dashboardSummaryJob{
		ID:        "job-1",
		CacheKey:  "cache-1",
		Status:    dashboardSummaryStatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}
	got, reused := s.registerDashboardSummaryJob(first)
	if reused {
		t.Fatal("first job reused = true, want false")
	}
	if got.ID != "job-1" {
		t.Fatalf("first job id = %q, want job-1", got.ID)
	}

	second := &dashboardSummaryJob{
		ID:        "job-2",
		CacheKey:  "cache-1",
		Status:    dashboardSummaryStatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}
	got, reused = s.registerDashboardSummaryJob(second)
	if !reused {
		t.Fatal("second job reused = false, want true")
	}
	if got.ID != "job-1" {
		t.Fatalf("deduped job id = %q, want job-1", got.ID)
	}
	if len(s.summaryJobs) != 1 {
		t.Fatalf("len(summaryJobs) = %d, want 1", len(s.summaryJobs))
	}
}

func TestDashboardSummaryOptionsDefaultToLocalTopics(t *testing.T) {
	opts := dashboardSummaryOptions(conf.SemanticConfig{})

	if opts.UseLLMTopics {
		t.Fatal("UseLLMTopics = true, want false by default")
	}
	wantTimeout := time.Duration(conf.DefaultSemanticSummaryTimeoutSeconds) * time.Second
	if opts.Timeout != wantTimeout {
		t.Fatalf("Timeout = %v, want %v", opts.Timeout, wantTimeout)
	}
}

func TestDashboardSummaryOptionsUsesConfiguredValues(t *testing.T) {
	opts := dashboardSummaryOptions(conf.SemanticConfig{
		SummaryUseLLMTopics:   true,
		SummaryTimeoutSeconds: 18,
	})

	if !opts.UseLLMTopics {
		t.Fatal("UseLLMTopics = false, want true")
	}
	if opts.Timeout != 18*time.Second {
		t.Fatalf("Timeout = %v, want 18s", opts.Timeout)
	}
}

func TestGraphRebuildTalkersIncludesBodyAndQueryScopes(t *testing.T) {
	got := graphRebuildTalkers(graphRebuildRequest{
		Chat:    "room-a@chatroom",
		Chats:   []string{"room-b@chatroom,room-c@chatroom"},
		Talkers: []string{"room-a@chatroom", "room-d@chatroom"},
	}, "room-e@chatroom", "room-f@chatroom, room-b@chatroom")

	want := []string{
		"room-a@chatroom",
		"room-b@chatroom",
		"room-c@chatroom",
		"room-d@chatroom",
		"room-e@chatroom",
		"room-f@chatroom",
	}
	if len(got) != len(want) {
		t.Fatalf("graphRebuildTalkers len = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("graphRebuildTalkers[%d] = %q, want %q; all=%#v", i, got[i], want[i], got)
		}
	}
}

func TestSemanticRebuildBoolQueryAcceptsCommonTruthyValues(t *testing.T) {
	for _, raw := range []string{"1", "true", "TRUE", " yes ", "on"} {
		if !semanticRebuildBoolQuery(raw) {
			t.Fatalf("semanticRebuildBoolQuery(%q) = false, want true", raw)
		}
	}
	for _, raw := range []string{"", "0", "false", "no", "off"} {
		if semanticRebuildBoolQuery(raw) {
			t.Fatalf("semanticRebuildBoolQuery(%q) = true, want false", raw)
		}
	}
}
