package main

import (
	"os"

	"github.com/sjzar/chatlog/internal/chatlog"
)

func main() {
	dataDir := os.Getenv("CHATLOG_DATA_DIR")
	dataKey := os.Getenv("CHATLOG_DATA_KEY")
	workDir := os.Getenv("CHATLOG_WORK_DIR")
	addr := os.Getenv("CHATLOG_HTTP_ADDR")
	if addr == "" {
		addr = "127.0.0.1:5030"
	}

	m := chatlog.New()
	if err := m.CommandHTTPServer("", map[string]any{
		"platform":  "darwin",
		"version":   4,
		"data_dir":  dataDir,
		"data_key":  dataKey,
		"work_dir":  workDir,
		"http_addr": addr,
	}); err != nil {
		panic(err)
	}
}
