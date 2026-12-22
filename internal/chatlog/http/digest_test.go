package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/sjzar/chatlog/internal/chatlog/digest"
	"github.com/sjzar/chatlog/internal/chatlog/messagehook"
)

func TestDigestConfigGetReturnsDefaults(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/digest/config", nil)
	s.router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["enabled"] != true {
		t.Fatalf("expected enabled=true by default, body=%v", body)
	}
	if v, ok := body["interval_seconds"].(float64); !ok || int(v) != 900 {
		t.Fatalf("expected interval_seconds=900, body=%v", body)
	}
}

func TestDigestConfigSetPersists(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	body := strings.NewReader(`{"enabled":true,"interval_seconds":60,"msg_threshold":5,"min_importance":"urgent"}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/digest/config", body)
	req.Header.Set("Content-Type", "application/json")
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	cfg := s.conf.GetDigestConfig()
	if cfg.IntervalSec != 60 {
		t.Fatalf("expected interval=60 after set, got %d", cfg.IntervalSec)
	}
	if cfg.MsgLimit != 5 {
		t.Fatalf("expected msg_threshold=5, got %d", cfg.MsgLimit)
	}
}

func TestDigestConfigSetRejectsBadImportance(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	body := strings.NewReader(`{"min_importance":"nope"}`)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/digest/config", body)
	req.Header.Set("Content-Type", "application/json")
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad min_importance, got %d body=%s", w.Code, w.Body.String())
	}
}

func TestDigestListEmptyReturnsEmptyArray(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/digests?limit=10", nil)
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["total"].(float64) != 0 {
		t.Fatalf("expected total=0, body=%v", body)
	}
}

func TestDigestGenerateNoPendingReturnsReason(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/digests/generate", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if reason, _ := body["reason"].(string); reason != "no pending events" {
		t.Fatalf("expected reason='no pending events', got %v", body)
	}
}

func TestDigestGenerateWithEventsCreatesSummary(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	now := time.Now().Format("2006-01-02 15:04:05")
	s.digest.AddEvents(digest.Event{
		CreatedAt: now, TriggerTime: now, TriggerContent: "紧急事项，请立即处理",
		Importance: 3, ImportanceLabel: "urgent",
		MatchedRules: []digest.RuleHit{{Rule: "urgency_keyword", Label: "紧急", Level: 3}},
	})
	s.digest.AddEvents(digest.Event{
		CreatedAt: now, TriggerTime: now, TriggerContent: "明天上线对齐一下方案",
		Importance: 2, ImportanceLabel: "important",
		MatchedRules: []digest.RuleHit{{Rule: "keyword", Label: "上线", Level: 2}},
	})
	s.digest.AddEvents(digest.Event{
		CreatedAt: now, TriggerTime: now, TriggerContent: "请跟进一下评审进度",
		Importance: 2, ImportanceLabel: "important",
		MatchedRules: []digest.RuleHit{{Rule: "keyword", Label: "评审", Level: 2}},
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/digests/generate", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	digestObj, ok := body["digest"].(map[string]any)
	if !ok {
		t.Fatalf("expected digest object, body=%v", body)
	}
	if ev, _ := digestObj["event_count"].(float64); int(ev) != 3 {
		t.Fatalf("expected 3 events, got %v", digestObj["event_count"])
	}
	todos, _ := digestObj["todos"].([]any)
	if len(todos) == 0 {
		t.Fatalf("expected at least one todo, got %v", digestObj["todos"])
	}
	// 事件应在生成后被清空
	if s.digest.PendingCount() != 0 {
		t.Fatalf("expected pending to be cleared, got %d", s.digest.PendingCount())
	}
}

func TestDigestStatusReflectsEnabledDefaults(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/digest/status", nil)
	s.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["enabled"] != true {
		t.Fatalf("expected enabled=true, body=%v", body)
	}
	if body["pending"].(float64) != 0 {
		t.Fatalf("expected pending=0, body=%v", body)
	}
	if _, ok := body["digests_file"].(string); !ok {
		t.Fatalf("expected digests_file to be string, body=%v", body)
	}
}

// TestFeedDigestEventWiresHookToDigest 验证 pushMessageHookEvent 会把事件喂给 digest。
func TestFeedDigestEventWiresHookToDigest(t *testing.T) {
	gin.SetMode(gin.ReleaseMode)
	s := newTestServiceForDigest(t)

	now := time.Now().Format("2006-01-02 15:04:05")
	evt := messagehook.Event{
		CreatedAt: now, TriggerTime: now, TriggerContent: "紧急",
		Importance: 3, ImportanceLabel: "urgent",
		MatchedRules: []messagehook.MatchedRule{{Rule: "urgency_keyword", Label: "紧急", Level: 3}},
	}
	s.pushMessageHookEvent(evt)
	if s.digest.PendingCount() != 1 {
		t.Fatalf("expected pending=1 after hook event, got %d", s.digest.PendingCount())
	}
}

// ---- test helpers ----

func newTestServiceForDigest(t *testing.T) *Service {
	t.Helper()
	dataDir := t.TempDir()
	cfg := &routeTestConfig{dataDir: dataDir, workDir: dataDir}
	router := gin.New()
	s := &Service{
		conf:   cfg,
		router: router,
		digest: newDigestServiceForTest(cfg),
	}
	router.GET("/api/v1/digest/config", s.handleDigestConfigGet)
	router.POST("/api/v1/digest/config", s.handleDigestConfigSet)
	router.GET("/api/v1/digest/status", s.handleDigestStatus)
	router.GET("/api/v1/digests", s.handleDigestList)
	router.POST("/api/v1/digests/generate", s.handleDigestGenerate)
	return s
}

func newDigestServiceForTest(cfg Config) *digest.Service {
	return digest.New(cfg)
}
