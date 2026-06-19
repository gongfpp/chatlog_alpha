package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/database"
)

type taskCenterAuditHarness struct {
	service *Service
	config  *routeTestConfig
}

type taskCenterAuditPayload struct {
	Tasks  []map[string]any `json:"tasks"`
	Groups []map[string]any `json:"groups"`
}

type taskCenterAuditAction struct {
	Scope    string
	TaskType string
	GroupID  string
	Action   map[string]any
}

func TestTaskCenterFinalAuditActionsHaveRegisteredRoutes(t *testing.T) {
	h := newTaskCenterAuditHarness(t, false)
	payload := loadTaskCenterAuditPayload(t, h.service.router)
	actions := collectTaskCenterAuditActions(t, payload)
	routes := registeredAuditRoutes(h.service.router)

	if len(actions) == 0 {
		t.Fatal("task center exposed no actions")
	}
	for _, item := range actions {
		action := item.Action
		if asString(action["target_tab"]) != "" {
			if asString(action["type"]) != "nav" {
				t.Fatalf("%s nav action type = %q, want nav; action=%#v", item.Scope, asString(action["type"]), action)
			}
			continue
		}
		method := strings.ToUpper(asString(action["method"]))
		path := taskCenterAuditActionPath(t, action)
		if method == "" || path == "" || asString(action["label"]) == "" || asString(action["type"]) == "" {
			t.Fatalf("%s action missing executable metadata: %#v", item.Scope, action)
		}
		if !routes[method][path] {
			t.Fatalf("%s action route %s %s is not registered; action=%#v routes=%#v", item.Scope, method, path, action, routes[method])
		}
		assertTaskCenterAuditActionSemantics(t, item)
	}
}

func TestTaskCenterFinalAuditCoreTaskStatusAndActionRoutes(t *testing.T) {
	h := newTaskCenterAuditHarness(t, false)
	payload := loadTaskCenterAuditPayload(t, h.service.router)
	seen := map[string]map[string]any{}
	for _, task := range payload.Tasks {
		typ := asString(task["type"])
		seen[typ] = task
		if asString(task["status"]) == "" {
			t.Fatalf("task %s missing status: %#v", typ, task)
		}
		if asString(task["status_key"]) == "" {
			t.Fatalf("task %s missing status_key: %#v", typ, task)
		}
		if _, ok := task["failure_reason"]; !ok {
			t.Fatalf("task %s missing failure_reason field: %#v", typ, task)
		}
		if _, ok := task["primary_action"].(map[string]any); !ok {
			t.Fatalf("task %s missing primary_action object: %#v", typ, task["primary_action"])
		}
	}
	for _, want := range []string{
		"semantic_index",
		"temporal_graph",
		"dashboard_summary",
		"analytics_cache",
		"cache_governance",
		"comparison_cache",
		"database_observability",
	} {
		if seen[want] == nil {
			t.Fatalf("task type %s missing from task center; seen=%#v", want, seen)
		}
	}

	for _, item := range collectTaskCenterAuditActions(t, payload) {
		action := item.Action
		if asString(action["target_tab"]) != "" {
			continue
		}
		fresh := newTaskCenterAuditHarness(t, false)
		rec := executeTaskCenterAuditAction(t, fresh.service.router, action)
		if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed || rec.Code == http.StatusInternalServerError {
			t.Fatalf("%s action %s %s returned %d; body=%s action=%#v",
				item.Scope,
				strings.ToUpper(asString(action["method"])),
				asString(action["url"]),
				rec.Code,
				rec.Body.String(),
				action,
			)
		}
	}
}

func TestTaskCenterFinalAuditDestructiveActionsRunInIsolation(t *testing.T) {
	h := newTaskCenterAuditHarness(t, true)
	seedTaskCenterAuditDestructiveState(t, h)
	payload := loadTaskCenterAuditPayload(t, h.service.router)

	executed := map[string]bool{}
	for _, item := range collectTaskCenterAuditActions(t, payload) {
		action := item.Action
		if asString(action["type"]) != "clear" {
			continue
		}
		rec := executeTaskCenterAuditAction(t, h.service.router, action)
		if rec.Code < 200 || rec.Code >= 300 {
			t.Fatalf("%s destructive action %s %s returned %d; body=%s action=%#v",
				item.Scope,
				asString(action["method"]),
				asString(action["url"]),
				rec.Code,
				rec.Body.String(),
				action,
			)
		}
		executed[asString(action["url"])+"|"+asString(action["type"])] = true
	}

	for _, want := range []string{
		"/api/v1/semantic/index/clear?format=json|clear",
		"/api/v1/graph/rebuild?format=json|clear",
		"/api/v1/dashboard/summary/jobs/clear?format=json|clear",
		"/api/v1/cache/clear?format=json|clear",
		"/api/v1/cache/manage/clear?format=json&scope=memory_stats|clear",
		"/api/v1/cache/manage/clear?format=json&scope=memory_summary|clear",
		"/api/v1/cache/manage/clear?format=json&scope=persistent_summary|clear",
		"/api/v1/cache/comparison/jobs/clear?format=json|clear",
		"/api/v1/db/observability/clear?format=json|clear",
	} {
		if !executed[want] {
			t.Fatalf("destructive action %s was not executed; executed=%#v", want, executed)
		}
	}
}

func newTaskCenterAuditHarness(t *testing.T, dbReady bool) taskCenterAuditHarness {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)
	cfg := &routeTestConfig{
		workDir: t.TempDir(),
		dataDir: t.TempDir(),
		semantic: conf.SemanticConfig{
			Enabled:            true,
			EmbeddingProvider:  conf.ProviderOllama,
			ChatProvider:       conf.ProviderOllama,
			OllamaBaseURL:      conf.DefaultOllamaBaseURL,
			EmbeddingModel:     conf.DefaultOllamaEmbedding,
			ChatModel:          conf.DefaultOllamaChat,
			EmbeddingDimension: conf.DefaultOllamaEmbeddingDim,
		},
	}
	db := database.NewService(cfg)
	if dbReady {
		db.SetReady()
	}
	s := NewService(cfg, db)
	t.Cleanup(func() {
		if s.semantic != nil {
			_ = s.semantic.Pause()
			_ = s.semantic.Close()
		}
		if s.graph != nil {
			_ = s.graph.Pause()
			_ = s.graph.Close()
		}
		if s.analyticsCache != nil {
			_ = s.analyticsCache.Close()
		}
		_ = db.Stop()
	})
	return taskCenterAuditHarness{service: s, config: cfg}
}

func loadTaskCenterAuditPayload(t *testing.T, router http.Handler) taskCenterAuditPayload {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?format=json", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("task center status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var payload taskCenterAuditPayload
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode task center payload: %v; raw=%s", err, rec.Body.String())
	}
	return payload
}

func collectTaskCenterAuditActions(t *testing.T, payload taskCenterAuditPayload) []taskCenterAuditAction {
	t.Helper()
	var out []taskCenterAuditAction
	for _, task := range payload.Tasks {
		typ := asString(task["type"])
		actions, ok := task["actions"].([]any)
		if !ok || len(actions) == 0 {
			t.Fatalf("task %s actions = %#v, want non-empty array", typ, task["actions"])
		}
		for _, raw := range actions {
			action, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("task %s action = %#v, want object", typ, raw)
			}
			out = append(out, taskCenterAuditAction{Scope: "task " + typ, TaskType: typ, Action: action})
		}
	}
	for _, group := range payload.Groups {
		id := asString(group["id"])
		actions, ok := group["actions"].([]any)
		if !ok || len(actions) == 0 {
			t.Fatalf("group %s actions = %#v, want non-empty array", id, group["actions"])
		}
		for _, raw := range actions {
			action, ok := raw.(map[string]any)
			if !ok {
				t.Fatalf("group %s action = %#v, want object", id, raw)
			}
			out = append(out, taskCenterAuditAction{Scope: "group " + id, GroupID: id, Action: action})
		}
	}
	return out
}

func registeredAuditRoutes(router *gin.Engine) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, route := range router.Routes() {
		if out[route.Method] == nil {
			out[route.Method] = map[string]bool{}
		}
		out[route.Method][route.Path] = true
	}
	return out
}

func taskCenterAuditActionPath(t *testing.T, action map[string]any) string {
	t.Helper()
	raw := asString(action["url"])
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse action url %q: %v", raw, err)
	}
	return parsed.Path
}

func assertTaskCenterAuditActionSemantics(t *testing.T, item taskCenterAuditAction) {
	t.Helper()
	action := item.Action
	typ := asString(action["type"])
	switch typ {
	case "view", "refresh":
		if asBool(action["confirm"]) || asBool(action["danger"]) || asBool(action["refresh_after"]) {
			t.Fatalf("%s %s action should be passive; action=%#v", item.Scope, typ, action)
		}
	case "retry", "control":
		if asBool(action["danger"]) || !asBool(action["refresh_after"]) {
			t.Fatalf("%s %s action should be non-dangerous and refresh after execution; action=%#v", item.Scope, typ, action)
		}
	case "clear":
		if strings.ToUpper(asString(action["method"])) != http.MethodPost {
			t.Fatalf("%s clear action method = %q, want POST; action=%#v", item.Scope, asString(action["method"]), action)
		}
		if !asBool(action["confirm"]) || !asBool(action["refresh_after"]) {
			t.Fatalf("%s clear action must confirm and refresh after execution; action=%#v", item.Scope, action)
		}
		if taskCenterAuditClearDeletesData(action) && !asBool(action["danger"]) {
			t.Fatalf("%s destructive clear action must be danger=true; action=%#v", item.Scope, action)
		}
	case "nav":
		if asString(action["target_tab"]) == "" {
			t.Fatalf("%s nav action missing target_tab; action=%#v", item.Scope, action)
		}
	default:
		t.Fatalf("%s action has unknown type %q; action=%#v", item.Scope, typ, action)
	}
}

func taskCenterAuditClearDeletesData(action map[string]any) bool {
	rawURL := asString(action["url"])
	if strings.Contains(rawURL, "/dashboard/summary/jobs/clear") || strings.Contains(rawURL, "/db/observability/clear") {
		return false
	}
	return true
}

func executeTaskCenterAuditAction(t *testing.T, router http.Handler, action map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	method := strings.ToUpper(asString(action["method"]))
	rawURL := asString(action["url"])
	var body *bytes.Reader
	if rawBody, ok := action["body"].(map[string]any); ok && len(rawBody) > 0 {
		encoded, err := json.Marshal(rawBody)
		if err != nil {
			t.Fatalf("encode action body for %s %s: %v", method, rawURL, err)
		}
		body = bytes.NewReader(encoded)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, rawURL, body)
	if body.Len() > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func seedTaskCenterAuditDestructiveState(t *testing.T, h taskCenterAuditHarness) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(h.config.dataDir, "media.dat"), []byte("source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.config.dataDir, "media.jpg"), []byte("generated"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.service.statsCacheMu.Lock()
	h.service.statsCache["overview:today"] = statsCacheEntry{Payload: gin.H{"ok": true}, ExpiresAt: time.Now().Add(time.Minute)}
	h.service.statsCacheMu.Unlock()
	h.service.setDashboardSummaryCache("summary-key", "cached summary")
	if h.service.analyticsCache != nil {
		h.service.analyticsCache.setDashboardSummary("persistent-summary", gin.H{"summary": "persistent"}, "qwen3:8b", "v1", time.Hour)
	}
	h.service.summaryJobsMu.Lock()
	now := time.Now()
	h.service.summaryJobs["failed-job"] = &dashboardSummaryJob{
		ID:        "failed-job",
		CacheKey:  "failed-cache",
		Status:    dashboardSummaryStatusFailed,
		UpdatedAt: now,
	}
	h.service.summaryJobsByCacheKey["failed-cache"] = "failed-job"
	h.service.summaryJobsMu.Unlock()
	h.service.dashboardComparisonJobsMu.Lock()
	h.service.dashboardComparisonJobs["overview:prev"] = struct{}{}
	h.service.dashboardComparisonJobsMu.Unlock()
	_ = h.service.db.ClearQueryObservability()
	_, _ = h.service.db.GetSessions("", 1, 0)
}

func (a taskCenterAuditAction) String() string {
	return fmt.Sprintf("%s %s", asString(a.Action["method"]), asString(a.Action["url"]))
}
