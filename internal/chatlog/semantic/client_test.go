package semantic

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
)

func TestChatUsesCustomOpenAICompatibleProvider(t *testing.T) {
	var gotPath string
	var gotAuth string
	var gotModel string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		var payload struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotModel = payload.Model
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "ok"}},
			},
		})
	}))
	defer ts.Close()

	c := NewClient()
	answer, err := c.Chat(context.Background(), conf.SemanticConfig{
		ChatProvider:      conf.ProviderCustom,
		CustomChatAPIKey:  "custom-key",
		CustomChatBaseURL: ts.URL,
		ChatModel:         "custom-chat-model",
		ChatMaxTokens:     128,
		ChatTemperature:   0.2,
	}, []ChatMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if answer != "ok" {
		t.Fatalf("answer = %q, want ok", answer)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", gotPath)
	}
	if gotAuth != "Bearer custom-key" {
		t.Fatalf("Authorization = %q, want Bearer custom-key", gotAuth)
	}
	if gotModel != "custom-chat-model" {
		t.Fatalf("model = %q, want custom-chat-model", gotModel)
	}
}

func TestChatAllowsCustomProviderWithoutAPIKey(t *testing.T) {
	var gotAuth string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "ok"}},
			},
		})
	}))
	defer ts.Close()

	c := NewClient()
	answer, err := c.Chat(context.Background(), conf.SemanticConfig{
		ChatProvider:      conf.ProviderCustom,
		CustomChatBaseURL: ts.URL,
		ChatModel:         "local-model",
		ChatMaxTokens:     128,
		ChatTemperature:   0.2,
	}, []ChatMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if answer != "ok" {
		t.Fatalf("answer = %q, want ok", answer)
	}
	if gotAuth != "" {
		t.Fatalf("Authorization = %q, want empty", gotAuth)
	}
}

func TestTestCapabilityChatUsesChatOnly(t *testing.T) {
	var requestCount int
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "ok"}},
			},
		})
	}))
	defer ts.Close()

	c := NewClient()
	err := c.TestCapability(context.Background(), conf.SemanticConfig{
		ChatProvider:      conf.ProviderCustom,
		CustomChatBaseURL: ts.URL,
		ChatModel:         "local-model",
		ChatMaxTokens:     128,
		ChatTemperature:   0.2,
	}, "chat")
	if err != nil {
		t.Fatalf("TestCapability chat returned error: %v", err)
	}
	if requestCount != 1 {
		t.Fatalf("requestCount = %d, want 1", requestCount)
	}
	if gotPath != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", gotPath)
	}
}

func TestTestCapabilitySummaryUsesChatOnly(t *testing.T) {
	var gotMessages []ChatMessage
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotMessages = payload.Messages
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": "summary ok"}},
			},
		})
	}))
	defer ts.Close()

	c := NewClient()
	err := c.TestCapability(context.Background(), conf.SemanticConfig{
		ChatProvider:      conf.ProviderCustom,
		CustomChatBaseURL: ts.URL,
		ChatModel:         "local-model",
		ChatMaxTokens:     128,
		ChatTemperature:   0.2,
	}, "summary")
	if err != nil {
		t.Fatalf("TestCapability summary returned error: %v", err)
	}
	if len(gotMessages) == 0 {
		t.Fatal("summary diagnostic sent no messages")
	}
	if !strings.Contains(gotMessages[len(gotMessages)-1].Content, "summary") {
		t.Fatalf("summary diagnostic prompt = %q, want summary marker", gotMessages[len(gotMessages)-1].Content)
	}
}

func TestChatOllamaSendsThinkFlag(t *testing.T) {
	var gotThink *bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Fatalf("path = %q, want /api/chat", r.URL.Path)
		}
		var payload struct {
			Think *bool `json:"think"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		gotThink = payload.Think
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]any{"content": "ok"},
		})
	}))
	defer ts.Close()

	c := NewClient()
	answer, err := c.Chat(context.Background(), conf.SemanticConfig{
		ChatProvider:    conf.ProviderOllama,
		OllamaBaseURL:   ts.URL,
		ChatModel:       "qwen3:8b",
		ChatThinking:    false,
		ChatMaxTokens:   128,
		ChatTemperature: 0.2,
	}, []ChatMessage{{Role: "user", Content: "hello"}})
	if err != nil {
		t.Fatalf("Chat returned error: %v", err)
	}
	if answer != "ok" {
		t.Fatalf("answer = %q, want ok", answer)
	}
	if gotThink == nil {
		t.Fatal("ollama chat payload omitted think flag")
	}
	if *gotThink {
		t.Fatal("ollama chat payload think = true, want false")
	}
}

func TestChatStreamOllamaEmitsDeltasAndSendsThinkFalse(t *testing.T) {
	var gotStream *bool
	var gotThink *bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Fatalf("path = %q, want /api/chat", r.URL.Path)
		}
		var payload struct {
			Stream *bool `json:"stream"`
			Think  *bool `json:"think"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode chat payload: %v", err)
		}
		gotStream = payload.Stream
		gotThink = payload.Think
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write([]byte(`{"message":{"content":"alpha "},"done":false}` + "\n"))
		_, _ = w.Write([]byte(`{"message":{"content":"beta"},"done":false}` + "\n"))
		_, _ = w.Write([]byte(`{"done":true}` + "\n"))
	}))
	defer ts.Close()

	c := NewClient()
	var chunks []string
	err := c.ChatStreamPhase(context.Background(), conf.SemanticConfig{
		ChatProvider:    conf.ProviderOllama,
		OllamaBaseURL:   ts.URL,
		ChatModel:       "qwen3:8b",
		ChatThinking:    false,
		ChatMaxTokens:   128,
		ChatTemperature: 0.2,
	}, []ChatMessage{{Role: "user", Content: "hello"}}, func(delta string) error {
		chunks = append(chunks, delta)
		return nil
	}, "summary")
	if err != nil {
		t.Fatalf("ChatStreamPhase returned error: %v", err)
	}
	if gotStream == nil || !*gotStream {
		t.Fatalf("stream = %#v, want true", gotStream)
	}
	if gotThink == nil || *gotThink {
		t.Fatalf("think = %#v, want false", gotThink)
	}
	if strings.Join(chunks, "") != "alpha beta" {
		t.Fatalf("chunks = %#v, want alpha beta", chunks)
	}
}

func TestOllamaSchedulerPrioritizesInteractiveWork(t *testing.T) {
	s := &ollamaModelScheduler{}
	client := NewClient()

	releaseActive := s.Begin(context.Background(), client, "http://ollama.local", "same-model", "embedding")
	defer releaseActive()

	var mu sync.Mutex
	order := []string{}
	start := make(chan struct{})
	done := make(chan struct{}, 2)
	runQueued := func(phase string) {
		go func() {
			<-start
			release := s.Begin(context.Background(), client, "http://ollama.local", "same-model", phase)
			mu.Lock()
			order = append(order, phase)
			mu.Unlock()
			release()
			done <- struct{}{}
		}()
	}
	runQueued("embedding")
	runQueued("summary")
	close(start)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		queued := len(s.queue)
		s.mu.Unlock()
		if queued == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	releaseActive()
	releaseActive = func() {}

	<-done
	<-done
	if len(order) != 2 {
		t.Fatalf("order = %#v, want 2 queued phases", order)
	}
	if order[0] != "summary" || order[1] != "embedding" {
		t.Fatalf("order = %#v, want summary before embedding", order)
	}
}

func TestOllamaHealthReportsModelsAndThinkFalseProbe(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "qwen3:8b", "size": 123},
					{"name": "qwen3-embedding:4b", "size": 456},
				},
			})
		case "/api/ps":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"name": "qwen3:8b", "size": 4096, "size_vram": 789, "processor": "gpu"},
				},
			})
		case "/api/chat":
			var payload struct {
				Think *bool `json:"think"`
			}
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				t.Fatalf("decode chat payload: %v", err)
			}
			if payload.Think == nil || *payload.Think {
				t.Fatalf("think = %#v, want false", payload.Think)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"message": map[string]any{"content": "ok"},
			})
		default:
			t.Fatalf("unexpected path %q", r.URL.Path)
		}
	}))
	defer ts.Close()

	c := NewClient()
	report := c.OllamaHealth(context.Background(), conf.SemanticConfig{
		OllamaBaseURL:      ts.URL,
		ChatProvider:       conf.ProviderOllama,
		EmbeddingProvider:  conf.ProviderOllama,
		RerankProvider:     conf.ProviderOllama,
		ChatModel:          "qwen3:8b",
		EmbeddingModel:     "qwen3-embedding:4b",
		RerankModel:        "missing-rerank",
		EnableRerank:       true,
		ChatMaxTokens:      128,
		ChatTemperature:    0.2,
		EmbeddingDimension: 2560,
	})
	if !report.Online {
		t.Fatalf("Online = false, error=%q", report.Error)
	}
	if !report.ThinkFalseSupported {
		t.Fatal("ThinkFalseSupported = false, want true")
	}
	if len(report.MissingModels) != 1 || report.MissingModels[0] != "missing-rerank" {
		t.Fatalf("MissingModels = %#v, want missing-rerank", report.MissingModels)
	}
	if report.SummaryProbeMS <= 0 {
		t.Fatalf("SummaryProbeMS = %d, want > 0", report.SummaryProbeMS)
	}
	if len(report.RunningModels) != 1 || report.RunningModels[0].Name != "qwen3:8b" {
		t.Fatalf("RunningModels = %#v", report.RunningModels)
	}
	if report.RunningModelBytes != 4096 || report.RunningVRAMBytes != 789 {
		t.Fatalf("running bytes = %d/%d, want 4096/789", report.RunningModelBytes, report.RunningVRAMBytes)
	}
	if report.ResourcePressure != "low" {
		t.Fatalf("ResourcePressure = %q, want low", report.ResourcePressure)
	}
}

func TestTestCapabilityRejectsUnknownTarget(t *testing.T) {
	c := NewClient()
	err := c.TestCapability(context.Background(), conf.SemanticConfig{}, "unknown")
	if err == nil {
		t.Fatal("TestCapability unknown target returned nil error")
	}
}

func TestRerankOllamaRejectsNonScoreGenerateOutput(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			t.Fatalf("path = %q, want /api/generate", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response": "5, 6, 7",
		})
	}))
	defer ts.Close()

	c := NewClient()
	_, err := c.Rerank(context.Background(), conf.SemanticConfig{
		RerankProvider: conf.ProviderOllama,
		RerankModel:    "local-score-model",
		OllamaBaseURL:  ts.URL,
		EnableRerank:   true,
	}, "query", []string{"document"}, 1)
	if err == nil {
		t.Fatal("Rerank accepted non-score generate output")
	}
	if !strings.Contains(err.Error(), "non-score response") {
		t.Fatalf("error = %q, want non-score response", err.Error())
	}
}

func TestRerankOllamaAcceptsSingleScoreGenerateOutput(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response": "0.73",
		})
	}))
	defer ts.Close()

	c := NewClient()
	items, err := c.Rerank(context.Background(), conf.SemanticConfig{
		RerankProvider: conf.ProviderOllama,
		RerankModel:    "local-score-model",
		OllamaBaseURL:  ts.URL,
		EnableRerank:   true,
	}, "query", []string{"document"}, 1)
	if err != nil {
		t.Fatalf("Rerank returned error: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("len(items) = %d, want 1", len(items))
	}
	if items[0].Score != 0.73 {
		t.Fatalf("score = %v, want 0.73", items[0].Score)
	}
}

func TestRerankOllamaRequestsJSONScoreWithNonInvertedPrompt(t *testing.T) {
	var payload struct {
		Format  string `json:"format"`
		Prompt  string `json:"prompt"`
		Options struct {
			NumPredict int `json:"num_predict"`
		} `json:"options"`
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"response": `{"score":0.91}`,
		})
	}))
	defer ts.Close()

	c := NewClient()
	_, err := c.Rerank(context.Background(), conf.SemanticConfig{
		RerankProvider: conf.ProviderOllama,
		RerankModel:    "local-score-model",
		OllamaBaseURL:  ts.URL,
		EnableRerank:   true,
	}, "project progress", []string{"project progress update"}, 1)
	if err != nil {
		t.Fatalf("Rerank returned error: %v", err)
	}
	if payload.Format != "json" {
		t.Fatalf("format = %q, want json", payload.Format)
	}
	if payload.Options.NumPredict < 32 {
		t.Fatalf("num_predict = %d, want at least 32", payload.Options.NumPredict)
	}
	if !strings.Contains(payload.Prompt, "Relevant means high score") {
		t.Fatalf("prompt = %q, want explicit non-inverted scoring rule", payload.Prompt)
	}
	if strings.Contains(payload.Prompt, `{"score": 0.0}`) {
		t.Fatalf("prompt contains concrete score example likely to be copied: %q", payload.Prompt)
	}
}

func TestParseRerankScore(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		want   float64
		wantOK bool
	}{
		{name: "plain decimal", raw: "0.42", want: 0.42, wantOK: true},
		{name: "json number", raw: "1", want: 1, wantOK: true},
		{name: "json score object", raw: `{"score":0.67}`, want: 0.67, wantOK: true},
		{name: "prefixed plain score", raw: "score: 0.51", want: 0.51, wantOK: true},
		{name: "multiple numbers rejected", raw: "5, 6, 7", wantOK: false},
		{name: "missing json score rejected", raw: `{}`, wantOK: false},
		{name: "negative rejected", raw: "-0.1", wantOK: false},
		{name: "over one rejected", raw: "1.2", wantOK: false},
		{name: "explanatory text rejected", raw: "the score is 0.5", wantOK: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseRerankScore(tt.raw)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if ok && got != tt.want {
				t.Fatalf("score = %v, want %v", got, tt.want)
			}
		})
	}
}
