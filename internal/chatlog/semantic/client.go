package semantic

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
)

const (
	maxEmbeddingBatch       = 64
	maxEmbeddingInputTokens = 3072
	maxRerankTotalChars     = 30000 // GLM rerank limits query+documents to 32k chars
	maxRerankDocs           = 80    // cap docs sent to reranker
	maxOllamaRerankDocs     = 20    // local generation-based rerank is much slower than hosted rerank APIs
	maxRerankDocChars       = 400   // per-doc char ceiling for reranker
	modelHTTPClientTimeout  = 5 * time.Minute
)

var ollamaScheduler = &ollamaModelScheduler{}

type ollamaModelScheduler struct {
	mu          sync.Mutex
	client      *Client
	base        string
	model       string
	phase       string
	lastTouched time.Time
	nextID      int64
	active      *ollamaQueueRequest
	queue       []*ollamaQueueRequest
}

type ollamaQueueRequest struct {
	id         int64
	base       string
	model      string
	phase      string
	priority   int
	enqueuedAt time.Time
	ready      chan struct{}
}

func (s *ollamaModelScheduler) Begin(ctx context.Context, c *Client, base, model, phase string) func() {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	model = strings.TrimSpace(model)
	phase = strings.TrimSpace(phase)
	if phase == "" {
		phase = "unknown"
	}
	req := &ollamaQueueRequest{
		base:       base,
		model:      model,
		phase:      phase,
		priority:   ollamaPhasePriority(phase),
		enqueuedAt: time.Now(),
		ready:      make(chan struct{}),
	}
	s.mu.Lock()
	s.nextID++
	req.id = s.nextID
	s.queue = append(s.queue, req)
	s.scheduleLocked()
	s.mu.Unlock()
	select {
	case <-req.ready:
	case <-ctx.Done():
		s.mu.Lock()
		s.removeQueuedLocked(req)
		if s.active == req {
			s.active = nil
			s.scheduleLocked()
		}
		s.mu.Unlock()
		return func() {}
	}
	s.mu.Lock()
	if s.client != nil && s.model != "" && (s.base != base || s.model != model) {
		s.client.unloadOllamaModel(ctx, s.base, s.model)
	}
	s.client = c
	s.base = base
	s.model = model
	s.phase = phase
	s.lastTouched = time.Now()
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.lastTouched = time.Now()
		if s.active == req {
			s.active = nil
		}
		s.scheduleLocked()
	}
}

func (s *ollamaModelScheduler) scheduleLocked() {
	if s.active != nil || len(s.queue) == 0 {
		return
	}
	bestIdx := 0
	for i := 1; i < len(s.queue); i++ {
		if s.queue[i].priority < s.queue[bestIdx].priority {
			bestIdx = i
			continue
		}
		if s.queue[i].priority == s.queue[bestIdx].priority && s.queue[i].id < s.queue[bestIdx].id {
			bestIdx = i
		}
	}
	req := s.queue[bestIdx]
	s.queue = append(s.queue[:bestIdx], s.queue[bestIdx+1:]...)
	s.active = req
	close(req.ready)
}

func (s *ollamaModelScheduler) removeQueuedLocked(req *ollamaQueueRequest) {
	for i, item := range s.queue {
		if item == req {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			return
		}
	}
}

func ollamaPhasePriority(phase string) int {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "qa", "chat":
		return 10
	case "summary":
		return 20
	case "rerank":
		return 30
	case "embedding":
		return 40
	default:
		return 50
	}
}

func OllamaQueueStatus() OllamaQueueSnapshot {
	return ollamaScheduler.Snapshot()
}

func (s *ollamaModelScheduler) Snapshot() OllamaQueueSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	out := OllamaQueueSnapshot{
		ActivePhase: s.phase,
		ActiveModel: s.model,
		ActiveBase:  s.base,
		QueueLength: len(s.queue),
	}
	out.Queue = make([]OllamaQueueItem, 0, len(s.queue))
	for _, req := range s.queue {
		if req == nil {
			continue
		}
		out.Queue = append(out.Queue, OllamaQueueItem{
			Phase:      req.phase,
			Model:      req.model,
			Priority:   req.priority,
			QueuedMs:   now.Sub(req.enqueuedAt).Milliseconds(),
			EnqueuedAt: req.enqueuedAt.Format(time.RFC3339),
		})
	}
	return out
}

func (s *ollamaModelScheduler) Release(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.client == nil || s.model == "" {
		s.client = nil
		s.base = ""
		s.model = ""
		s.phase = ""
		s.lastTouched = time.Time{}
		s.active = nil
		s.queue = nil
		return
	}
	s.client.unloadOllamaModel(ctx, s.base, s.model)
	s.client = nil
	s.base = ""
	s.model = ""
	s.phase = ""
	s.lastTouched = time.Time{}
	s.active = nil
	s.queue = nil
}

type Client struct {
	httpClient *http.Client
}

type OllamaHealthReport struct {
	Online              bool                 `json:"online"`
	BaseURL             string               `json:"base_url"`
	ChatModel           string               `json:"chat_model"`
	EmbeddingModel      string               `json:"embedding_model"`
	RerankModel         string               `json:"rerank_model"`
	Models              []OllamaModelInfo    `json:"models"`
	MissingModels       []string             `json:"missing_models"`
	RunningModels       []OllamaRunningModel `json:"running_models"`
	RunningModelBytes   int64                `json:"running_model_bytes"`
	RunningVRAMBytes    int64                `json:"running_vram_bytes"`
	ResourcePressure    string               `json:"resource_pressure"`
	ThinkFalseSupported bool                 `json:"think_false_supported"`
	SummaryProbeMS      int64                `json:"summary_probe_ms"`
	SummaryProbeText    string               `json:"summary_probe_text"`
	Queue               OllamaQueueSnapshot  `json:"queue"`
	Error               string               `json:"error,omitempty"`
	Warnings            []string             `json:"warnings,omitempty"`
}

type OllamaModelInfo struct {
	Name       string `json:"name"`
	Size       int64  `json:"size,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

type OllamaRunningModel struct {
	Name      string `json:"name"`
	Size      int64  `json:"size,omitempty"`
	SizeVRAM  int64  `json:"size_vram,omitempty"`
	Processor string `json:"processor,omitempty"`
}

type OllamaQueueSnapshot struct {
	ActivePhase string            `json:"active_phase"`
	ActiveModel string            `json:"active_model"`
	ActiveBase  string            `json:"active_base"`
	Queue       []OllamaQueueItem `json:"queue"`
	QueueLength int               `json:"queue_length"`
}

type OllamaQueueItem struct {
	Phase      string `json:"phase"`
	Model      string `json:"model"`
	Priority   int    `json:"priority"`
	QueuedMs   int64  `json:"queued_ms"`
	EnqueuedAt string `json:"enqueued_at"`
}

func NewClient() *Client {
	return &Client{
		httpClient: &http.Client{Timeout: modelHTTPClientTimeout},
	}
}

func (c *Client) Test(ctx context.Context, cfg conf.SemanticConfig) error {
	cfg = conf.NormalizeSemanticConfig(cfg)
	if err := c.TestCapability(ctx, cfg, "embedding"); err != nil {
		return err
	}
	if cfg.EnableRerank {
		if err := c.TestCapability(ctx, cfg, "rerank"); err != nil {
			ollamaScheduler.Release(context.Background())
			return err
		}
	}
	if conf.SemanticChatReady(cfg) {
		err := c.TestCapability(ctx, cfg, "chat")
		ollamaScheduler.Release(context.Background())
		return err
	}
	ollamaScheduler.Release(context.Background())
	return nil
}

func (c *Client) TestCapability(ctx context.Context, cfg conf.SemanticConfig, target string) error {
	cfg = conf.NormalizeSemanticConfig(cfg)
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "embedding":
		_, err := c.Embed(ctx, cfg, []string{"连通性测试"})
		return err
	case "rerank":
		if !conf.SemanticRerankReady(cfg) {
			return fmt.Errorf("rerank model is not configured")
		}
		_, err := c.Rerank(ctx, cfg, "连通性测试", []string{"连接正常", "无关内容"}, 1)
		return err
	case "chat":
		if !conf.SemanticChatReady(cfg) {
			return fmt.Errorf("chat model is not configured")
		}
		_, err := c.Chat(ctx, cfg, []ChatMessage{
			{Role: "user", Content: "请用一句话回复：连接正常。"},
		})
		return err
	case "summary":
		if !conf.SemanticChatReady(cfg) {
			return fmt.Errorf("chat model is not configured")
		}
		_, err := c.Chat(ctx, cfg, []ChatMessage{
			{Role: "system", Content: "You are a local chat summary diagnostics assistant."},
			{Role: "user", Content: "summary diagnostic: summarize this sample in one short sentence. sample={\"messages\":[\"连接正常\"]}"},
		})
		return err
	default:
		return fmt.Errorf("unknown semantic test target: %s", target)
	}
}

func (c *Client) OllamaHealth(ctx context.Context, cfg conf.SemanticConfig) OllamaHealthReport {
	cfg = conf.NormalizeSemanticConfig(cfg)
	base := strings.TrimRight(strings.TrimSpace(cfg.OllamaBaseURL), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	report := OllamaHealthReport{
		BaseURL:        base,
		ChatModel:      strings.TrimSpace(cfg.ChatModel),
		EmbeddingModel: strings.TrimSpace(cfg.EmbeddingModel),
		RerankModel:    strings.TrimSpace(cfg.RerankModel),
		Queue:          OllamaQueueStatus(),
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	var tags struct {
		Models []struct {
			Name       string `json:"name"`
			Size       int64  `json:"size"`
			ModifiedAt string `json:"modified_at"`
		} `json:"models"`
	}
	if err := c.doJSONGet(ctx, base+"/api/tags", &tags); err != nil {
		report.Error = err.Error()
		return report
	}
	report.Online = true
	available := map[string]struct{}{}
	for _, model := range tags.Models {
		name := strings.TrimSpace(model.Name)
		if name == "" {
			continue
		}
		available[name] = struct{}{}
		report.Models = append(report.Models, OllamaModelInfo{
			Name:       name,
			Size:       model.Size,
			ModifiedAt: model.ModifiedAt,
		})
	}
	for _, model := range requiredOllamaModels(cfg) {
		if _, ok := available[model]; !ok {
			report.MissingModels = append(report.MissingModels, model)
		}
	}

	var ps struct {
		Models []struct {
			Name      string `json:"name"`
			Size      int64  `json:"size"`
			SizeVRAM  int64  `json:"size_vram"`
			Processor string `json:"processor"`
		} `json:"models"`
	}
	if err := c.doJSONGet(ctx, base+"/api/ps", &ps); err != nil {
		report.Warnings = append(report.Warnings, "ollama ps failed: "+err.Error())
	} else {
		for _, model := range ps.Models {
			if strings.TrimSpace(model.Name) == "" {
				continue
			}
			report.RunningModels = append(report.RunningModels, OllamaRunningModel{
				Name:      strings.TrimSpace(model.Name),
				Size:      model.Size,
				SizeVRAM:  model.SizeVRAM,
				Processor: model.Processor,
			})
			report.RunningModelBytes += model.Size
			report.RunningVRAMBytes += model.SizeVRAM
		}
		report.ResourcePressure = classifyOllamaResourcePressure(report.RunningModelBytes, report.RunningVRAMBytes, len(report.RunningModels))
	}

	if cfg.ChatProvider == conf.ProviderOllama && strings.TrimSpace(cfg.ChatModel) != "" {
		start := time.Now()
		probeCfg := cfg
		probeCfg.ChatThinking = false
		if probeCfg.ChatMaxTokens <= 0 || probeCfg.ChatMaxTokens > 64 {
			probeCfg.ChatMaxTokens = 64
		}
		answer, err := c.ChatPhase(ctx, probeCfg, []ChatMessage{{Role: "user", Content: "Reply with one short sentence: local AI health check is OK."}}, "diagnostic")
		report.SummaryProbeMS = time.Since(start).Milliseconds()
		if report.SummaryProbeMS <= 0 {
			report.SummaryProbeMS = 1
		}
		if err != nil {
			report.Warnings = append(report.Warnings, "think=false probe failed: "+err.Error())
		} else {
			report.ThinkFalseSupported = true
			report.SummaryProbeText = strings.TrimSpace(answer)
		}
	}
	report.Queue = OllamaQueueStatus()
	return report
}

func classifyOllamaResourcePressure(modelBytes, vramBytes int64, runningCount int) string {
	if runningCount <= 0 {
		return "idle"
	}
	size := modelBytes
	if vramBytes > size {
		size = vramBytes
	}
	switch {
	case runningCount >= 3 || size >= 12<<30:
		return "high"
	case runningCount >= 2 || size >= 6<<30:
		return "medium"
	default:
		return "low"
	}
}

func requiredOllamaModels(cfg conf.SemanticConfig) []string {
	seen := map[string]struct{}{}
	out := []string{}
	add := func(model string) {
		model = strings.TrimSpace(model)
		if model == "" {
			return
		}
		if _, ok := seen[model]; ok {
			return
		}
		seen[model] = struct{}{}
		out = append(out, model)
	}
	if cfg.EmbeddingProvider == conf.ProviderOllama {
		add(cfg.EmbeddingModel)
	}
	if cfg.RerankProvider == conf.ProviderOllama && cfg.EnableRerank {
		add(cfg.RerankModel)
	}
	if cfg.ChatProvider == conf.ProviderOllama {
		add(cfg.ChatModel)
	}
	return out
}

func (c *Client) Embed(ctx context.Context, cfg conf.SemanticConfig, inputs []string) ([][]float64, error) {
	cfg = conf.NormalizeSemanticConfig(cfg)
	inputs = sanitizeInputs(inputs)
	if len(inputs) == 0 {
		return nil, nil
	}
	if cfg.EmbeddingProvider == conf.ProviderOllama {
		return c.embedOllama(ctx, cfg, inputs)
	}
	out := make([][]float64, 0, len(inputs))
	for i := 0; i < len(inputs); i += maxEmbeddingBatch {
		end := i + maxEmbeddingBatch
		if end > len(inputs) {
			end = len(inputs)
		}
		vecs, err := c.embedBatch(ctx, cfg, inputs[i:end])
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func (c *Client) embedBatch(ctx context.Context, cfg conf.SemanticConfig, inputs []string) ([][]float64, error) {
	cfg = conf.NormalizeSemanticConfig(cfg)
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = conf.DefaultGLMBaseURL
	}
	payload := map[string]any{
		"model": cfg.EmbeddingModel,
		"input": inputs,
	}
	if cfg.EmbeddingDimension > 0 {
		payload["dimensions"] = cfg.EmbeddingDimension
	}
	var resp struct {
		Data []struct {
			Embedding []float64 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Error map[string]any `json:"error"`
	}
	if err := c.doJSON(ctx, cfg.APIKey, base+"/embeddings", payload, &resp); err != nil {
		return nil, err
	}
	if len(resp.Error) > 0 {
		return nil, fmt.Errorf("embedding error: %v", resp.Error)
	}
	out := make([][]float64, len(inputs))
	for _, item := range resp.Data {
		if item.Index >= 0 && item.Index < len(out) {
			out[item.Index] = item.Embedding
		}
	}
	for i := range out {
		if len(out[i]) == 0 {
			return nil, fmt.Errorf("embedding missing vector at index %d", i)
		}
	}
	return out, nil
}

func (c *Client) embedOllama(ctx context.Context, cfg conf.SemanticConfig, inputs []string) ([][]float64, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.OllamaBaseURL), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	done := ollamaScheduler.Begin(ctx, c, base, cfg.EmbeddingModel, "embedding")
	defer done()
	out := make([][]float64, 0, len(inputs))
	for i := 0; i < len(inputs); i += maxEmbeddingBatch {
		end := i + maxEmbeddingBatch
		if end > len(inputs) {
			end = len(inputs)
		}
		payload := map[string]any{
			"model":      cfg.EmbeddingModel,
			"input":      inputs[i:end],
			"keep_alive": "30s",
		}
		var resp struct {
			Embeddings [][]float64 `json:"embeddings"`
			Embedding  []float64   `json:"embedding"`
			Error      string      `json:"error"`
			Data       []struct {
				Embedding []float64 `json:"embedding"`
				Index     int       `json:"index"`
			} `json:"data"`
		}
		if err := c.doJSONNoAuth(ctx, base+"/api/embed", payload, &resp); err != nil {
			return nil, err
		}
		if resp.Error != "" {
			return nil, fmt.Errorf("ollama embedding error: %s", resp.Error)
		}
		vecs, err := normalizeEmbeddingResponse(resp.Embeddings, resp.Embedding, resp.Data, len(inputs[i:end]))
		if err != nil {
			return nil, err
		}
		out = append(out, vecs...)
	}
	return out, nil
}

func normalizeEmbeddingResponse(embeddings [][]float64, embedding []float64, data []struct {
	Embedding []float64 `json:"embedding"`
	Index     int       `json:"index"`
}, count int) ([][]float64, error) {
	if len(embeddings) == count {
		return embeddings, nil
	}
	if count == 1 && len(embedding) > 0 {
		return [][]float64{embedding}, nil
	}
	if len(data) > 0 {
		out := make([][]float64, count)
		for _, item := range data {
			if item.Index >= 0 && item.Index < len(out) {
				out[item.Index] = item.Embedding
			}
		}
		for i := range out {
			if len(out[i]) == 0 {
				return nil, fmt.Errorf("ollama embedding missing vector at index %d", i)
			}
		}
		return out, nil
	}
	return nil, fmt.Errorf("ollama embedding returned %d vectors for %d inputs", len(embeddings), count)
}

type RerankItem struct {
	Index int
	Score float64
}

func (c *Client) Rerank(ctx context.Context, cfg conf.SemanticConfig, query string, docs []string, topN int) ([]RerankItem, error) {
	cfg = conf.NormalizeSemanticConfig(cfg)
	query = strings.TrimSpace(query)
	docs = sanitizeInputs(docs)
	if query == "" || len(docs) == 0 {
		return nil, nil
	}
	if cfg.RerankProvider == conf.ProviderOllama {
		return c.rerankOllama(ctx, cfg, query, docs, topN)
	}
	// Enforce GLM's 32k-char limit on query+documents by capping doc count,
	// truncating each doc, and ensuring the total fits the budget.
	if len(docs) > maxRerankDocs {
		docs = docs[:maxRerankDocs]
		if topN > maxRerankDocs {
			topN = maxRerankDocs
		}
	}
	queryChars := len([]rune(query))
	perDocBudget := (maxRerankTotalChars - queryChars) / len(docs)
	if perDocBudget < 80 {
		perDocBudget = 80
	}
	if perDocBudget > maxRerankDocChars {
		perDocBudget = maxRerankDocChars
	}
	for i := range docs {
		runes := []rune(docs[i])
		if len(runes) > perDocBudget {
			docs[i] = string(runes[:perDocBudget])
		}
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = conf.DefaultGLMBaseURL
	}
	if topN <= 0 || topN > len(docs) {
		topN = len(docs)
	}
	payload := map[string]any{
		"model":            cfg.RerankModel,
		"query":            query,
		"documents":        docs,
		"top_n":            topN,
		"return_documents": false,
	}
	var resp struct {
		Results []struct {
			Index          int     `json:"index"`
			RelevanceScore float64 `json:"relevance_score"`
		} `json:"results"`
		Error map[string]any `json:"error"`
	}
	if err := c.doJSON(ctx, cfg.APIKey, base+"/rerank", payload, &resp); err != nil {
		return nil, err
	}
	if len(resp.Error) > 0 {
		return nil, fmt.Errorf("rerank error: %v", resp.Error)
	}
	out := make([]RerankItem, 0, len(resp.Results))
	for _, item := range resp.Results {
		out = append(out, RerankItem{
			Index: item.Index,
			Score: item.RelevanceScore,
		})
	}
	return out, nil
}

func (c *Client) rerankOllama(ctx context.Context, cfg conf.SemanticConfig, query string, docs []string, topN int) ([]RerankItem, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.OllamaBaseURL), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	done := ollamaScheduler.Begin(ctx, c, base, cfg.RerankModel, "rerank")
	defer done()
	if len(docs) > maxOllamaRerankDocs {
		docs = docs[:maxOllamaRerankDocs]
	}
	if topN <= 0 || topN > len(docs) {
		topN = len(docs)
	}
	type scored struct {
		Index int
		Score float64
	}
	scoredItems := make([]scored, 0, len(docs))
	for i, doc := range docs {
		score, err := c.ollamaRerankScore(ctx, cfg, base, query, doc)
		if err != nil {
			return nil, err
		}
		scoredItems = append(scoredItems, scored{Index: i, Score: score})
	}
	sort.SliceStable(scoredItems, func(i, j int) bool {
		return scoredItems[i].Score > scoredItems[j].Score
	})
	out := make([]RerankItem, 0, topN)
	for i := 0; i < topN && i < len(scoredItems); i++ {
		out = append(out, RerankItem{Index: scoredItems[i].Index, Score: scoredItems[i].Score})
	}
	return out, nil
}

func (c *Client) ollamaRerankScore(ctx context.Context, cfg conf.SemanticConfig, base, query, doc string) (float64, error) {
	if len([]rune(doc)) > maxRerankDocChars {
		doc = string([]rune(doc)[:maxRerankDocChars])
	}
	prompt := fmt.Sprintf(`Task: judge whether a chat message is relevant to the search query.
Output JSON only: one object with key "score".
Scoring rule:
- score 1.0 when the document talks about the same topic as the query.
- score 0.0 when the document is about a different topic.
- use values between 0.0 and 1.0 for partial matches.
Important: Do not invert the score. Relevant means high score.

Search query:
%s

Chat document:
%s

JSON:`, query, doc)
	payload := map[string]any{
		"model":      cfg.RerankModel,
		"prompt":     prompt,
		"stream":     false,
		"format":     "json",
		"think":      false,
		"keep_alive": "30s",
		"options": map[string]any{
			"temperature": 0,
			"num_predict": 32,
		},
	}
	var resp struct {
		Response string `json:"response"`
		Error    string `json:"error"`
	}
	if err := c.doJSONNoAuth(ctx, base+"/api/generate", payload, &resp); err != nil {
		return 0, err
	}
	if resp.Error != "" {
		return 0, fmt.Errorf("ollama rerank error: %s", resp.Error)
	}
	score, ok := parseRerankScore(resp.Response)
	if !ok {
		return 0, fmt.Errorf("ollama rerank returned non-score response: %s", trimSnippet([]byte(resp.Response), 120))
	}
	return score, nil
}

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (c *Client) Chat(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage) (string, error) {
	return c.ChatPhase(ctx, cfg, messages, "chat")
}

func (c *Client) ChatPhase(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage, phase string) (string, error) {
	cfg = conf.NormalizeSemanticConfig(cfg)
	clean := make([]ChatMessage, 0, len(messages))
	for _, msg := range messages {
		role := strings.TrimSpace(msg.Role)
		content := strings.TrimSpace(msg.Content)
		if role == "" || content == "" {
			continue
		}
		clean = append(clean, ChatMessage{Role: role, Content: content})
	}
	if len(clean) == 0 {
		return "", nil
	}
	if cfg.ChatProvider == conf.ProviderOllama {
		return c.chatOllamaPhase(ctx, cfg, clean, phase)
	}
	if cfg.ChatProvider == conf.ProviderDeepSeek {
		return c.chatOpenAICompatible(ctx, cfg.DeepSeekAPIKey, cfg.DeepSeekBaseURL, cfg.ChatModel, clean, cfg.ChatThinking, cfg.ChatMaxTokens, cfg.ChatTemperature, true, false)
	}
	if cfg.ChatProvider == conf.ProviderCustom {
		return c.chatOpenAICompatible(ctx, cfg.CustomChatAPIKey, cfg.CustomChatBaseURL, cfg.ChatModel, clean, false, cfg.ChatMaxTokens, cfg.ChatTemperature, false, true)
	}
	if !conf.SemanticChatReady(cfg) {
		return "", fmt.Errorf("chat model is not configured")
	}
	return c.chatOpenAICompatible(ctx, cfg.APIKey, cfg.BaseURL, cfg.ChatModel, clean, cfg.ChatThinking, cfg.ChatMaxTokens, cfg.ChatTemperature, true, false)
}

func (c *Client) chatOpenAICompatible(ctx context.Context, apiKey, baseURL, model string, messages []ChatMessage, thinking bool, maxTokens int, temperature float64, includeThinking bool, allowEmptyAPIKey bool) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = conf.DefaultGLMBaseURL
	}
	if !allowEmptyAPIKey && strings.TrimSpace(apiKey) == "" {
		return "", fmt.Errorf("model api key is empty")
	}
	thinkingType := "disabled"
	if thinking {
		thinkingType = "enabled"
	}
	payload := map[string]any{
		"model":       model,
		"messages":    messages,
		"max_tokens":  maxTokens,
		"temperature": temperature,
	}
	if includeThinking {
		payload["thinking"] = map[string]any{"type": thinkingType}
	}
	var resp struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error map[string]any `json:"error"`
	}
	if err := c.doJSONRequest(ctx, apiKey, base+"/chat/completions", payload, &resp); err != nil {
		return "", err
	}
	if len(resp.Error) > 0 {
		return "", fmt.Errorf("chat error: %v", resp.Error)
	}
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("chat returned empty choices")
	}
	answer := strings.TrimSpace(resp.Choices[0].Message.Content)
	if answer == "" {
		return "", fmt.Errorf("chat returned empty content")
	}
	return answer, nil
}

func (c *Client) chatOllama(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage) (string, error) {
	return c.chatOllamaPhase(ctx, cfg, messages, "chat")
}

func (c *Client) chatOllamaPhase(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage, phase string) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.OllamaBaseURL), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	done := ollamaScheduler.Begin(ctx, c, base, cfg.ChatModel, phase)
	defer done()
	payload := map[string]any{
		"model":      cfg.ChatModel,
		"messages":   messages,
		"stream":     false,
		"think":      cfg.ChatThinking,
		"keep_alive": "30s",
		"options": map[string]any{
			"temperature": cfg.ChatTemperature,
			"num_predict": cfg.ChatMaxTokens,
		},
	}
	var resp struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Response string `json:"response"`
		Error    string `json:"error"`
	}
	if err := c.doJSONNoAuth(ctx, base+"/api/chat", payload, &resp); err != nil {
		return "", err
	}
	if resp.Error != "" {
		return "", fmt.Errorf("ollama chat error: %s", resp.Error)
	}
	answer := strings.TrimSpace(resp.Message.Content)
	if answer == "" {
		answer = strings.TrimSpace(resp.Response)
	}
	if answer == "" {
		return "", fmt.Errorf("ollama chat returned empty content")
	}
	return answer, nil
}

func (c *Client) ChatStream(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage, onDelta func(string) error) error {
	return c.ChatStreamPhase(ctx, cfg, messages, onDelta, "chat")
}

func (c *Client) ChatStreamPhase(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage, onDelta func(string) error, phase string) error {
	cfg = conf.NormalizeSemanticConfig(cfg)
	clean := make([]ChatMessage, 0, len(messages))
	for _, msg := range messages {
		role := strings.TrimSpace(msg.Role)
		content := strings.TrimSpace(msg.Content)
		if role == "" || content == "" {
			continue
		}
		clean = append(clean, ChatMessage{Role: role, Content: content})
	}
	if len(clean) == 0 {
		return nil
	}
	if cfg.ChatProvider == conf.ProviderOllama {
		return c.chatOllamaStreamPhase(ctx, cfg, clean, onDelta, phase)
	}
	if !conf.SemanticChatReady(cfg) {
		return fmt.Errorf("chat model is not configured")
	}
	apiKey := cfg.APIKey
	base := cfg.BaseURL
	if cfg.ChatProvider == conf.ProviderDeepSeek {
		apiKey = cfg.DeepSeekAPIKey
		base = cfg.DeepSeekBaseURL
	}
	if cfg.ChatProvider == conf.ProviderCustom {
		apiKey = cfg.CustomChatAPIKey
		base = cfg.CustomChatBaseURL
	}
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		base = conf.DefaultGLMBaseURL
	}
	thinkingType := "disabled"
	if cfg.ChatThinking {
		thinkingType = "enabled"
	}
	payload := map[string]any{
		"model":       cfg.ChatModel,
		"messages":    clean,
		"stream":      true,
		"max_tokens":  cfg.ChatMaxTokens,
		"temperature": cfg.ChatTemperature,
	}
	if cfg.ChatProvider != conf.ProviderCustom {
		payload["thinking"] = map[string]any{"type": thinkingType}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		return fmt.Errorf("chat http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		delta, err := parseChatStreamDelta([]byte(data))
		if err != nil {
			return err
		}
		if delta == "" {
			continue
		}
		if onDelta != nil {
			if err := onDelta(delta); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (c *Client) chatOllamaStreamPhase(ctx context.Context, cfg conf.SemanticConfig, messages []ChatMessage, onDelta func(string) error, phase string) error {
	base := strings.TrimRight(strings.TrimSpace(cfg.OllamaBaseURL), "/")
	if base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	done := ollamaScheduler.Begin(ctx, c, base, cfg.ChatModel, phase)
	defer done()
	payload := map[string]any{
		"model":      cfg.ChatModel,
		"messages":   messages,
		"stream":     true,
		"think":      cfg.ChatThinking,
		"keep_alive": "30s",
		"options": map[string]any{
			"temperature": cfg.ChatTemperature,
			"num_predict": cfg.ChatMaxTokens,
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
		return fmt.Errorf("chat http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		delta, done, err := parseOllamaChatStreamDelta([]byte(line))
		if err != nil {
			return err
		}
		if delta != "" && onDelta != nil {
			if err := onDelta(delta); err != nil {
				return err
			}
		}
		if done {
			break
		}
	}
	return scanner.Err()
}

func parseOllamaChatStreamDelta(raw []byte) (string, bool, error) {
	var payload struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Response string `json:"response"`
		Done     bool   `json:"done"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", false, fmt.Errorf("decode ollama stream failed: %w; response_snippet=%q", err, trimSnippet(raw, 260))
	}
	if strings.TrimSpace(payload.Error) != "" {
		return "", payload.Done, fmt.Errorf("ollama chat stream error: %s", strings.TrimSpace(payload.Error))
	}
	delta := payload.Message.Content
	if delta == "" {
		delta = payload.Response
	}
	return delta, payload.Done, nil
}

func parseChatStreamDelta(raw []byte) (string, error) {
	var payload struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"delta"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("decode glm stream failed: %w; response_snippet=%q", err, trimSnippet(raw, 260))
	}
	if len(payload.Error) > 0 {
		return "", fmt.Errorf("glm chat stream error: %v", payload.Error)
	}
	if len(payload.Choices) == 0 {
		return "", nil
	}
	if payload.Choices[0].Delta.Content != "" {
		return payload.Choices[0].Delta.Content, nil
	}
	return payload.Choices[0].Message.Content, nil
}

func (c *Client) doJSON(ctx context.Context, apiKey, url string, reqBody any, out any) error {
	if strings.TrimSpace(apiKey) == "" {
		return fmt.Errorf("model api key is empty")
	}
	return c.doJSONRequest(ctx, apiKey, url, reqBody, out)
}

func (c *Client) doJSONNoAuth(ctx context.Context, url string, reqBody any, out any) error {
	return c.doJSONRequest(ctx, "", url, reqBody, out)
}

func (c *Client) unloadOllamaModel(ctx context.Context, base, model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	if base = strings.TrimRight(strings.TrimSpace(base), "/"); base == "" {
		base = conf.DefaultOllamaBaseURL
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payload := map[string]any{
		"model":      model,
		"prompt":     "",
		"stream":     false,
		"keep_alive": 0,
	}
	var out map[string]any
	if err := c.doJSONNoAuth(ctx, base+"/api/generate", payload, &out); err == nil {
		return
	}
	embedPayload := map[string]any{
		"model":      model,
		"input":      "",
		"keep_alive": 0,
	}
	_ = c.doJSONNoAuth(ctx, base+"/api/embed", embedPayload, &out)
}

func (c *Client) doJSONRequest(ctx context.Context, apiKey, url string, reqBody any, out any) error {
	body, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) // utf-8 BOM guard
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("model http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		// Some upstream gateways occasionally return malformed numeric literals like "0. 123".
		// Repair this specific pattern and retry once.
		if strings.Contains(err.Error(), "after decimal point in numeric literal") {
			if fixed := fixBrokenJSONNumbers(raw); len(fixed) > 0 && !bytes.Equal(fixed, raw) {
				if err2 := json.Unmarshal(fixed, out); err2 == nil {
					return nil
				}
			}
		}
		return fmt.Errorf("decode model response failed: %w; response_snippet=%q", err, trimSnippet(raw, 260))
	}
	return nil
}

func (c *Client) doJSONGet(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) // utf-8 BOM guard
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("model http %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode model response failed: %w; response_snippet=%q", err, trimSnippet(raw, 260))
	}
	return nil
}

func sanitizeInputs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		out = append(out, truncateApproxTokens(item, maxEmbeddingInputTokens))
	}
	return out
}

func truncateApproxTokens(s string, maxTokens int) string {
	if maxTokens <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxTokens {
		return s
	}
	return string(runes[:maxTokens])
}

var brokenNumRe = regexp.MustCompile(`([0-9])\.\s+([0-9])`)

func fixBrokenJSONNumbers(in []byte) []byte {
	// Best-effort repair only; keeps behavior unchanged for valid JSON.
	s := string(in)
	for i := 0; i < 8; i++ {
		next := brokenNumRe.ReplaceAllString(s, `$1.$2`)
		if next == s {
			break
		}
		s = next
	}
	return []byte(s)
}

func trimSnippet(in []byte, n int) string {
	s := strings.TrimSpace(string(in))
	if n <= 0 || len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "..."
}

var plainRerankScoreRe = regexp.MustCompile(`(?i)^\s*(?:score\s*[:=]\s*)?([-+]?(?:\d+(?:\.\d*)?|\.\d+))\s*$`)

func parseRerankScore(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	var jsonNumber float64
	if err := json.Unmarshal([]byte(s), &jsonNumber); err == nil {
		return validateRerankScore(jsonNumber)
	}
	var jsonObject struct {
		Score *float64 `json:"score"`
	}
	if err := json.Unmarshal([]byte(s), &jsonObject); err == nil {
		if jsonObject.Score == nil {
			return 0, false
		}
		return validateRerankScore(*jsonObject.Score)
	}
	m := plainRerankScoreRe.FindStringSubmatch(s)
	if len(m) != 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	return validateRerankScore(v)
}

func validateRerankScore(v float64) (float64, bool) {
	if v < 0 || v > 1 {
		return 0, false
	}
	return v, true
}
