package http

import (
	"strings"
	"testing"
)

func TestStaticIndexRendersCacheGovernanceTaskDetails(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"task.type === 'cache_governance'",
		"memory_stats_count",
		"memory_summary_count",
		"persistent.summary_count",
		"persistent.size_bytes",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing cache governance task detail token %q", want)
		}
	}
}

func TestStaticIndexRendersCacheGovernancePanel(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		`id="cache-governance-panel"`,
		`id="cache-governance-status"`,
		"loadCacheGovernanceStatus",
		"clearManagedCache",
		"/api/v1/cache/status?format=json",
		"/api/v1/cache/manage/clear?format=json",
		"memory_stats",
		"persistent_summary",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing cache governance panel token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterActionDetails(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		`id="task-center-action-output"`,
		"renderTaskCenterActionResult",
		"taskCenterGenericDetailHtml",
		"database_observability",
		"error_count",
		"slow_count",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center action/detail token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterFilters(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterStatusFilter",
		"taskCenterStatusSummary",
		"taskCenterFilterHtml",
		"filterTaskCenterTasks",
		"setTaskCenterFilter",
		"data-task-filter",
		"task-center-filter",
		"当前筛选暂无任务",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center filter token %q", want)
		}
	}
}

func TestStaticIndexUsesNormalizedTaskCenterStatus(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterTaskStatusKey",
		"taskCenterTaskNeedsAttention",
		"task.status_key",
		"task.needs_attention",
		"filter === 'attention' && taskCenterTaskNeedsAttention(task)",
		"taskCenterTaskStatusKey(task)",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing normalized task center status token %q", want)
		}
	}
}

func TestStaticIndexUsesTaskCenterAPISummary(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterApiSummary",
		"data && data.summary",
		"taskCenterApiSummary(data && data.summary, tasks)",
		"apiSummary && typeof apiSummary === 'object'",
		"apiSummary.attention",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center API summary token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterAutoRefresh(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		`id="task-center-auto-refresh"`,
		`id="task-center-auto-refresh-state"`,
		"taskCenterAutoRefreshEnabled",
		"taskCenterAutoRefreshTimer",
		"taskCenterAutoRefreshIntervalMS",
		"toggleTaskCenterAutoRefresh",
		"startTaskCenterAutoRefresh",
		"stopTaskCenterAutoRefresh",
		"renderTaskCenterAutoRefreshState",
		"setInterval(() => loadTaskCenter(false), taskCenterAutoRefreshIntervalMS)",
		"clearInterval(taskCenterAutoRefreshTimer)",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center auto refresh token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterTiming(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterTimingHtml",
		"formatTaskCenterDuration",
		"taskCenterElapsedSeconds",
		"estimated_seconds_left",
		"processing_rate_per_minute",
		"duration_ms",
		"开始时间",
		"已运行",
		"预计剩余",
		"处理速度",
		"耗时",
		"Date.parse",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center timing token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterQueueSummary(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterQueueHtml",
		"taskCenterQueueMetrics",
		"details.counts",
		"queued",
		"pending",
		"processing",
		"running",
		"failed",
		"队列:",
		"待处理",
		"处理中",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center queue summary token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterDiagnostics(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterDiagnostics",
		"taskCenterDiagnosticsHtml",
		"taskCenterFailureReason",
		`id="task-center-diagnostics"`,
		"诊断摘要",
		"失败原因",
		"details.last_failed",
		"details.last_error",
		"details.slow_count",
		"details.error_count",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center diagnostics token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterItemFailureReason(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterItemFailureHtml",
		"taskCenterItemFailureHtml(t)",
		"taskCenterFailureReason(task)",
		"task.failure_reason",
		"replace(/^失败原因",
		"失败原因:",
		"details.last_failed",
		"details.last_error",
		"details.persistent_error",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center item failure token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterPrimaryAction(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterPrimaryActionHtml",
		"task.primary_action",
		"建议操作",
		"primary.label",
		"primary.type",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center primary action token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterGroups(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterGroupMeta",
		"taskCenterGroupTasks",
		"taskCenterGroupedHtml",
		"taskCenterGroupActionHtml",
		"runTaskCenterGroupAction",
		"data-task-group",
		"group.actions",
		"task.group",
		"task.group_label",
		"target_tab",
		"AI 任务",
		"缓存任务",
		"数据库观测",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center group token %q", want)
		}
	}
}

func TestStaticIndexRendersTaskCenterGroupSummary(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterGroupSummaryHtml",
		"taskCenterStatusSummary(group.tasks",
		"summary.attention",
		"summary.running",
		"summary.failed",
		"summary.ready",
		"需关注",
		"运行中",
		"失败/暂停",
		"正常",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center group summary token %q", want)
		}
	}
}

func TestStaticIndexRendersDashboardSummaryFailureDetails(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"details.last_failed",
		"最近失败",
		"last_failed.message",
		"last_failed.job_id",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing dashboard summary failure token %q", want)
		}
	}
}

func TestStaticIndexRendersSemanticAndGraphTaskDetails(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"task.type === 'semantic_index'",
		"failed_talkers",
		"current_talker",
		"paused_mode",
		"task.type === 'temporal_graph'",
		"processing",
		"last_error",
		"enqueue_running",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing semantic/graph task detail token %q", want)
		}
	}
}

func TestStaticIndexUsesTaskCenterActionMetadata(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"action.confirm",
		"action.refresh_after",
		"action.danger",
		"action.body",
		"'Content-Type': 'application/json'",
		"JSON.stringify(action.body)",
		"runTaskCenterAction(action)",
		"loadTaskCenter(true)",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center action metadata token %q", want)
		}
	}
}

func TestStaticIndexPreventsDuplicateTaskCenterActions(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterRunningActions",
		"taskCenterActionKey",
		"taskCenterActionButtonHtml",
		"data-task-action-key",
		"taskCenterRunningActions.has(actionKey)",
		"taskCenterRunningActions.add(actionKey)",
		"taskCenterRunningActions.delete(actionKey)",
		"任务操作正在执行",
		"aria-busy=\"true\"",
		"disabled",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center duplicate action guard token %q", want)
		}
	}
}

func TestStaticIndexSummarizesTaskCenterActionResults(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterActionSummary",
		"action.type === 'clear'",
		"action.type === 'retry'",
		"payload.result.deleted",
		"payload.accepted",
		"payload.error || payload.message",
		"action.label || action.method",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center action summary token %q", want)
		}
	}
}

func TestStaticIndexSummarizesTaskCenterViewResults(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterViewSummary",
		"action.type === 'view'",
		"payload.observability",
		"payload.status",
		"slow_count",
		"progress_pct",
		"entity_count",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center view summary token %q", want)
		}
	}
}

func TestStaticIndexPersistsTaskCenterActionHistory(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"taskCenterActionHistoryStorageKey",
		"loadTaskCenterActionHistory",
		"saveTaskCenterActionHistory",
		"recordTaskCenterActionHistory",
		"renderTaskCenterActionHistory",
		"clearTaskCenterActionHistory",
		`id="task-center-action-history"`,
		"任务操作记录",
		"localStorage.setItem(taskCenterActionHistoryStorageKey",
		"localStorage.getItem(taskCenterActionHistoryStorageKey",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing task center action history token %q", want)
		}
	}
}

func TestStaticIndexRendersSemanticModelPresets(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		`id="semantic-model-presets"`,
		"renderSemanticModelPresets",
		"applySemanticModelPreset",
		"model_presets",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing semantic model preset token %q", want)
		}
	}
}

func TestStaticIndexRendersOllamaResourcePressure(t *testing.T) {
	page, err := EFS.ReadFile("static/index.htm")
	if err != nil {
		t.Fatalf("read embedded index.htm: %v", err)
	}

	html := string(page)
	for _, want := range []string{
		"running_vram_bytes",
		"running_model_bytes",
		"resource_pressure",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("index.htm missing Ollama resource pressure token %q", want)
		}
	}
}
