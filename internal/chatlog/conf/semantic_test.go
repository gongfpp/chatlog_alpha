package conf

import "testing"

func TestNormalizeSemanticConfigAcceptsCustomChatProvider(t *testing.T) {
	cfg := NormalizeSemanticConfig(SemanticConfig{
		ChatProvider:      ProviderCustom,
		CustomChatBaseURL: "https://gateway.example.com/v1",
		CustomChatAPIKey:  "secret",
		ChatModel:         "custom-model",
	})

	if cfg.ChatProvider != ProviderCustom {
		t.Fatalf("ChatProvider = %q, want %q", cfg.ChatProvider, ProviderCustom)
	}
	if cfg.CustomChatBaseURL != "https://gateway.example.com/v1" {
		t.Fatalf("CustomChatBaseURL = %q", cfg.CustomChatBaseURL)
	}
	if cfg.CustomChatAPIKey != "secret" {
		t.Fatalf("CustomChatAPIKey = %q", cfg.CustomChatAPIKey)
	}
	if cfg.ChatModel != "custom-model" {
		t.Fatalf("ChatModel = %q", cfg.ChatModel)
	}
}

func TestSemanticChatReadySupportsCustomProvider(t *testing.T) {
	cfg := SemanticConfig{
		ChatProvider:      ProviderCustom,
		CustomChatBaseURL: "https://gateway.example.com/v1",
		CustomChatAPIKey:  "secret",
		ChatModel:         "custom-model",
	}

	if !SemanticChatReady(cfg) {
		t.Fatal("SemanticChatReady = false, want true")
	}
}

func TestSemanticChatReadyAllowsCustomProviderWithoutAPIKey(t *testing.T) {
	cfg := SemanticConfig{
		ChatProvider:      ProviderCustom,
		CustomChatBaseURL: "http://127.0.0.1:1234/v1",
		ChatModel:         "local-model",
	}

	if !SemanticChatReady(cfg) {
		t.Fatal("SemanticChatReady = false, want true for local OpenAI-compatible gateway")
	}
}

func TestServerConfigSetSemanticConfigPreservesRerankDisabled(t *testing.T) {
	var cfg ServerConfig

	cfg.SetSemanticConfig(SemanticConfig{
		EmbeddingProvider:  ProviderOllama,
		EmbeddingModel:     DefaultOllamaEmbedding,
		EmbeddingDimension: DefaultOllamaEmbeddingDim,
		RerankProvider:     ProviderOllama,
		RerankModel:        "missing-reranker",
		ChatProvider:       ProviderOllama,
		ChatModel:          DefaultOllamaChat,
		EnableRerank:       false,
	})

	got := cfg.GetSemanticConfig()
	if got.EnableRerank {
		t.Fatal("EnableRerank = true, want false")
	}
	if SemanticRerankReady(*got) {
		t.Fatal("SemanticRerankReady = true, want false")
	}
}

func TestNormalizeSemanticConfigDoesNotAutoEnableOllamaRerankModel(t *testing.T) {
	cfg := NormalizeSemanticConfig(SemanticConfig{
		RerankProvider: ProviderOllama,
		EnableRerank:   true,
	})

	if cfg.RerankModel != "" {
		t.Fatalf("RerankModel = %q, want empty so local rerank stays explicit", cfg.RerankModel)
	}
	if SemanticRerankReady(cfg) {
		t.Fatal("SemanticRerankReady = true, want false without explicit local rerank model")
	}
}

func TestNormalizeSemanticConfigDefaultsScopeTopGroups(t *testing.T) {
	cfg := NormalizeSemanticConfig(SemanticConfig{})

	if cfg.ScopeTopGroups != DefaultSemanticScopeTopGroups {
		t.Fatalf("ScopeTopGroups = %d, want %d", cfg.ScopeTopGroups, DefaultSemanticScopeTopGroups)
	}
}

func TestNormalizeSemanticConfigDefaultsSummaryControls(t *testing.T) {
	cfg := NormalizeSemanticConfig(SemanticConfig{})

	if cfg.SummaryTimeoutSeconds != DefaultSemanticSummaryTimeoutSeconds {
		t.Fatalf("SummaryTimeoutSeconds = %d, want %d", cfg.SummaryTimeoutSeconds, DefaultSemanticSummaryTimeoutSeconds)
	}
	if cfg.SummaryUseLLMTopics {
		t.Fatal("SummaryUseLLMTopics = true, want false by default")
	}
}

func TestNormalizeSemanticConfigBoundsSummaryTimeout(t *testing.T) {
	cfg := NormalizeSemanticConfig(SemanticConfig{SummaryTimeoutSeconds: 1})
	if cfg.SummaryTimeoutSeconds != 5 {
		t.Fatalf("low SummaryTimeoutSeconds = %d, want 5", cfg.SummaryTimeoutSeconds)
	}

	cfg = NormalizeSemanticConfig(SemanticConfig{SummaryTimeoutSeconds: 999})
	if cfg.SummaryTimeoutSeconds != 120 {
		t.Fatalf("high SummaryTimeoutSeconds = %d, want 120", cfg.SummaryTimeoutSeconds)
	}
}
