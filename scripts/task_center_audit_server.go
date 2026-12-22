package main

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/database"
	chathttp "github.com/sjzar/chatlog/internal/chatlog/http"
)

type auditConfig struct {
	addr     string
	workDir  string
	dataDir  string
	semantic conf.SemanticConfig
}

func main() {
	cfg := newAuditConfig()
	db := database.NewService(cfg)
	svc := chathttp.NewService(cfg, db)
	_, _ = db.GetSessions("", 1, 0)
	defer func() {
		if err := svc.Stop(); err != nil {
			log.Printf("stop audit server: %v", err)
		}
	}()
	log.Printf("task center audit server listening on http://%s", cfg.GetHTTPAddr())
	if err := svc.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

func newAuditConfig() *auditConfig {
	addr := strings.TrimSpace(os.Getenv("TASK_CENTER_AUDIT_ADDR"))
	if addr == "" {
		addr = "127.0.0.1:5030"
	}
	workDir := strings.TrimSpace(os.Getenv("TASK_CENTER_AUDIT_WORKDIR"))
	if workDir == "" {
		workDir = filepath.Join(os.TempDir(), "chatlog-task-center-audit", "work")
	}
	dataDir := strings.TrimSpace(os.Getenv("TASK_CENTER_AUDIT_DATADIR"))
	if dataDir == "" {
		dataDir = filepath.Join(os.TempDir(), "chatlog-task-center-audit", "data")
	}
	_ = os.MkdirAll(workDir, 0o755)
	_ = os.MkdirAll(dataDir, 0o755)
	return &auditConfig{
		addr:    addr,
		workDir: workDir,
		dataDir: dataDir,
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
}

func (c *auditConfig) GetHTTPAddr() string                     { return c.addr }
func (c *auditConfig) GetDataDir() string                      { return c.dataDir }
func (c *auditConfig) GetSaveDecryptedMedia() bool             { return false }
func (c *auditConfig) GetDataKey() string                      { return "" }
func (c *auditConfig) GetWorkDir() string                      { return c.workDir }
func (c *auditConfig) GetPlatform() string                     { return "" }
func (c *auditConfig) GetVersion() int                         { return 0 }
func (c *auditConfig) GetWalEnabled() bool                     { return false }
func (c *auditConfig) GetAutoDecryptDebounce() int             { return 0 }
func (c *auditConfig) GetMessageHook() *conf.MessageHook       { return &conf.MessageHook{} }
func (c *auditConfig) SetHookKeywords(keywords string)         {}
func (c *auditConfig) SetHookNotifyMode(mode string)           {}
func (c *auditConfig) SetHookPostURL(url string)               {}
func (c *auditConfig) SetHookBeforeCount(n int)                {}
func (c *auditConfig) SetHookAfterCount(n int)                 {}
func (c *auditConfig) SetHookForwardAll(enabled bool)          {}
func (c *auditConfig) SetHookForwardContacts(raw string)       {}
func (c *auditConfig) SetHookForwardChatRooms(raw string)      {}
func (c *auditConfig) SetHookMentionEnabled(enabled bool)      {}
func (c *auditConfig) SetHookMentionPattern(raw string)        {}
func (c *auditConfig) SetHookWatchedSenders(raw string)        {}
func (c *auditConfig) SetHookUrgencyKeywords(raw string)       {}
func (c *auditConfig) SetHookUrgencyRegex(raw string)          {}
func (c *auditConfig) GetSemanticConfig() *conf.SemanticConfig { return &c.semantic }
func (c *auditConfig) SetSemanticConfig(cfg conf.SemanticConfig) {
	c.semantic = cfg
}
func (c *auditConfig) GetDigestConfig() conf.DigestConfig { return conf.DefaultDigestConfig() }
func (c *auditConfig) SetDigestConfig(cfg conf.DigestConfig) {}
