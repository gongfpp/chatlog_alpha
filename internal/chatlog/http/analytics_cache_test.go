package http

import (
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestAnalyticsCacheDashboardSummarySetGetAndExpire(t *testing.T) {
	cache, err := newAnalyticsCacheInDir(t.TempDir())
	if err != nil {
		t.Fatalf("newAnalyticsCacheInDir returned error: %v", err)
	}
	defer cache.Close()

	payload := gin.H{
		"status":  "completed",
		"summary": "summary ok",
		"diagnostics": gin.H{
			"model": "qwen3:8b",
		},
	}
	cache.setDashboardSummary("summary-key", payload, "qwen3:8b", "v1", time.Hour)

	got, ok := cache.getDashboardSummary("summary-key")
	if !ok {
		t.Fatal("getDashboardSummary returned ok=false, want true")
	}
	if got["summary"] != "summary ok" {
		t.Fatalf("summary = %#v, want summary ok", got["summary"])
	}

	cache.setDashboardSummary("expired-key", gin.H{"summary": "old"}, "qwen3:8b", "v1", time.Hour)
	if _, err := cache.db.Exec("UPDATE dashboard_summary_cache SET expires_at = ? WHERE cache_key = ?", time.Now().Add(-time.Second).Unix(), "expired-key"); err != nil {
		t.Fatalf("expire cache row: %v", err)
	}
	if _, ok := cache.getDashboardSummary("expired-key"); ok {
		t.Fatal("expired dashboard summary cache returned ok=true")
	}
}

func TestAnalyticsCacheStatusAndClearSummaryByModel(t *testing.T) {
	cache, err := newAnalyticsCacheInDir(t.TempDir())
	if err != nil {
		t.Fatalf("newAnalyticsCacheInDir returned error: %v", err)
	}
	defer cache.Close()

	cache.setOverview("overview-key", gin.H{"ok": true}, time.Hour)
	cache.setDashboardSummary("summary-qwen", gin.H{"summary": "qwen"}, "qwen3:8b", "v1", time.Hour)
	cache.setDashboardSummary("summary-glm", gin.H{"summary": "glm"}, "glm-5.1", "v1", time.Hour)

	status := cache.status()
	if status.Path == "" || status.SizeBytes <= 0 {
		t.Fatalf("status path/size = %q/%d, want populated", status.Path, status.SizeBytes)
	}
	if status.OverviewCount != 1 || status.SummaryCount != 2 {
		t.Fatalf("overview/summary count = %d/%d, want 1/2", status.OverviewCount, status.SummaryCount)
	}
	if status.SummaryByModel["qwen3:8b"] != 1 || status.SummaryByModel["glm-5.1"] != 1 {
		t.Fatalf("SummaryByModel = %#v, want one row per model", status.SummaryByModel)
	}

	deleted, err := cache.clear(analyticsCacheClearOptions{Scope: "persistent_summary", Model: "qwen3:8b"})
	if err != nil {
		t.Fatalf("clear by model returned error: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	if _, ok := cache.getDashboardSummary("summary-qwen"); ok {
		t.Fatal("summary-qwen still cached after model clear")
	}
	if _, ok := cache.getDashboardSummary("summary-glm"); !ok {
		t.Fatal("summary-glm was removed by qwen-only clear")
	}
}
