package http

import "github.com/sjzar/chatlog/internal/chatlog/conf"

type semanticModelPreset struct {
	ID                    string  `json:"id"`
	Label                 string  `json:"label"`
	Description           string  `json:"description"`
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
	EnableLLMChunk        bool    `json:"enable_llm_chunk"`
	SummaryUseLLMTopics   bool    `json:"summary_use_llm_topics"`
	SummaryTimeoutSeconds int     `json:"summary_timeout_seconds"`
	IndexWorkers          int     `json:"index_workers"`
	ScopeTopGroups        int     `json:"scope_top_groups"`
	RecallK               int     `json:"recall_k"`
	TopN                  int     `json:"top_n"`
	SimilarityThreshold   float64 `json:"similarity_threshold"`
}

func semanticModelPresets() []semanticModelPreset {
	return []semanticModelPreset{
		{
			ID:                    "low_local",
			Label:                 "低配电脑",
			Description:           "本地小模型摘要，关闭重排，降低显存和内存压力。",
			EmbeddingProvider:     conf.ProviderOllama,
			RerankProvider:        conf.ProviderOllama,
			ChatProvider:          conf.ProviderOllama,
			EmbeddingModel:        "qwen3-embedding:4b",
			RerankModel:           "",
			ChatModel:             "qwen3:0.6b",
			ChatMaxTokens:         2048,
			ChatTemperature:       0.3,
			EmbeddingDimension:    conf.OllamaQwen3Embedding4BDim,
			EnableRerank:          false,
			EnableLLMChunk:        false,
			SummaryUseLLMTopics:   false,
			SummaryTimeoutSeconds: 45,
			IndexWorkers:          1,
			ScopeTopGroups:        30,
			RecallK:               40,
			TopN:                  8,
			SimilarityThreshold:   0.55,
		},
		{
			ID:                    "balanced_local",
			Label:                 "平衡",
			Description:           "本地 embedding 加小模型摘要，适合日常搜索和首页摘要。",
			EmbeddingProvider:     conf.ProviderOllama,
			RerankProvider:        conf.ProviderOllama,
			ChatProvider:          conf.ProviderOllama,
			EmbeddingModel:        conf.DefaultOllamaEmbedding,
			RerankModel:           "",
			ChatModel:             "qwen3:0.6b",
			ChatMaxTokens:         conf.DefaultSemanticMaxTokens,
			ChatTemperature:       conf.DefaultSemanticTemp,
			EmbeddingDimension:    conf.DefaultOllamaEmbeddingDim,
			EnableRerank:          false,
			EnableLLMChunk:        false,
			SummaryUseLLMTopics:   false,
			SummaryTimeoutSeconds: conf.DefaultSemanticSummaryTimeoutSeconds,
			IndexWorkers:          conf.DefaultSemanticWorkers,
			ScopeTopGroups:        conf.DefaultSemanticScopeTopGroups,
			RecallK:               conf.DefaultSemanticRecallK,
			TopN:                  conf.DefaultSemanticTopN,
			SimilarityThreshold:   conf.DefaultSemanticThreshold,
		},
		{
			ID:                    "high_quality_local",
			Label:                 "高质量本地",
			Description:           "qwen3:8b 承担问答和摘要，开启更高质量的 LLM 主题处理。",
			EmbeddingProvider:     conf.ProviderOllama,
			RerankProvider:        conf.ProviderOllama,
			ChatProvider:          conf.ProviderOllama,
			EmbeddingModel:        conf.DefaultOllamaEmbedding,
			RerankModel:           "",
			ChatModel:             conf.DefaultOllamaChat,
			ChatMaxTokens:         8192,
			ChatTemperature:       0.25,
			EmbeddingDimension:    conf.DefaultOllamaEmbeddingDim,
			EnableRerank:          false,
			EnableLLMChunk:        true,
			SummaryUseLLMTopics:   true,
			SummaryTimeoutSeconds: 90,
			IndexWorkers:          conf.DefaultSemanticWorkers,
			ScopeTopGroups:        100,
			RecallK:               120,
			TopN:                  30,
			SimilarityThreshold:   0.5,
		},
		{
			ID:                    "cloud_hybrid",
			Label:                 "云端模式",
			Description:           "本地 embedding，云端 GLM Chat 负责问答和摘要。",
			EmbeddingProvider:     conf.ProviderOllama,
			RerankProvider:        conf.ProviderGLM,
			ChatProvider:          conf.ProviderGLM,
			EmbeddingModel:        conf.DefaultOllamaEmbedding,
			RerankModel:           conf.DefaultGLMRerank,
			ChatModel:             conf.DefaultGLMChat,
			ChatThinking:          false,
			ChatMaxTokens:         8192,
			ChatTemperature:       0.3,
			EmbeddingDimension:    conf.DefaultOllamaEmbeddingDim,
			EnableRerank:          false,
			EnableLLMChunk:        true,
			SummaryUseLLMTopics:   true,
			SummaryTimeoutSeconds: 90,
			IndexWorkers:          conf.DefaultSemanticWorkers,
			ScopeTopGroups:        100,
			RecallK:               120,
			TopN:                  30,
			SimilarityThreshold:   0.5,
		},
	}
}
