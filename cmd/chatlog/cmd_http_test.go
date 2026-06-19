package chatlog

import "testing"

func TestResolveEndpointIncludesRecentAPIs(t *testing.T) {
	cases := map[string]string{
		"dashboard_overview":   "/api/v1/dashboard/overview",
		"dashboard_trend":      "/api/v1/dashboard/trend",
		"semantic_config_get":  "/api/v1/semantic/config",
		"semantic_index_pause": "/api/v1/semantic/index/pause",
		"graph_status":         "/api/v1/graph/status",
		"hook_hermes_weixin":   "/api/v1/hook/hermes/weixin",
		"db_observability":     "/api/v1/db/observability",
		"cache_status":         "/api/v1/cache/status",
		"cache_manage_clear":   "/api/v1/cache/manage/clear",
	}
	for name, wantPath := range cases {
		t.Run(name, func(t *testing.T) {
			ep, ok := resolveEndpoint(name)
			if !ok {
				t.Fatalf("resolveEndpoint(%q) not found", name)
			}
			if ep.Path != wantPath {
				t.Fatalf("resolveEndpoint(%q).Path = %q, want %q", name, ep.Path, wantPath)
			}
		})
	}
}
