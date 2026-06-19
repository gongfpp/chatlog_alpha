package wcdbapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	_ "github.com/mattn/go-sqlite3"
	"github.com/sjzar/chatlog/internal/wechat/decrypt"
)

type cacheEntry struct {
	srcMTime int64
	walMTime int64
	keyHex   string
	outPath  string
}

type decryptCall struct {
	done    chan struct{}
	outPath string
	err     error
}

// Client is a built-in wcdb_api compatible query client.
// It provides the core open/query methods in-process (no external dylib).
type Client struct {
	dataDir  string
	dataKey  string
	cacheDir string
	allKeys  map[string]string // normalized rel db path -> enc key

	mu       sync.Mutex
	cache    map[string]cacheEntry // rel db path -> decrypted cache entry
	inflight map[string]*decryptCall
}

func (c *Client) DataDir() string { return c.dataDir }

func NewClient(dataDir, dataKey string) (*Client, error) {
	dataDir = strings.TrimSpace(dataDir)
	dataKey = strings.TrimSpace(dataKey)
	if dataDir == "" {
		return nil, fmt.Errorf("data dir is empty")
	}
	if dataKey != "" && len(dataKey) != 64 {
		return nil, fmt.Errorf("invalid data key length: %d", len(dataKey))
	}
	normalizedDir, err := normalizeDataDir(dataDir)
	if err != nil {
		return nil, err
	}
	cacheDir, err := resolveCacheDir()
	if err != nil {
		return nil, err
	}
	allKeys := loadAllKeysMap(normalizedDir)
	return &Client{
		dataDir:  normalizedDir,
		dataKey:  dataKey,
		cacheDir: cacheDir,
		allKeys:  allKeys,
		cache:    make(map[string]cacheEntry),
		inflight: make(map[string]*decryptCall),
	}, nil
}

func normalizeDataDir(dataDir string) (string, error) {
	clean := filepath.Clean(dataDir)
	abs, err := filepath.Abs(clean)
	if err == nil {
		clean = abs
	}
	if base := strings.ToLower(filepath.Base(clean)); base == "db_storage" {
		if isDir(clean) {
			return clean, nil
		}
		return "", fmt.Errorf("db_storage dir not found: %s", clean)
	}

	// account root form: .../xwechat_files/wxid_xxx
	dbStorage := filepath.Join(clean, "db_storage")
	if isDir(dbStorage) {
		return dbStorage, nil
	}
	// already db root form (contains session/contact/message dirs)
	if hasAnyDir(clean, []string{"session", "contact", "message", "media", "sns"}) {
		return clean, nil
	}
	return "", fmt.Errorf("invalid data dir: %s (need db_storage or account root containing db_storage)", clean)
}

func resolveCacheDir() (string, error) {
	candidates := make([]string, 0, 2)
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		candidates = append(candidates, filepath.Join(home, ".chatlog", "wcdb_cache"))
	}
	candidates = append(candidates, filepath.Join(os.TempDir(), "chatlog_wcdb_cache"))

	var lastErr error
	for _, dir := range candidates {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			lastErr = err
			continue
		}
		probe := filepath.Join(dir, ".write_test")
		if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
			lastErr = err
			continue
		}
		_ = os.Remove(probe)
		return dir, nil
	}
	if lastErr != nil {
		return "", fmt.Errorf("failed to init wcdb cache dir: %w", lastErr)
	}
	return "", fmt.Errorf("failed to init wcdb cache dir")
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func hasAnyDir(base string, names []string) bool {
	for _, n := range names {
		st, err := os.Stat(filepath.Join(base, n))
		if err == nil && st.IsDir() {
			return true
		}
	}
	return false
}

func (c *Client) OpenAccount(path, key string) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("invalid open_account arguments")
	}
	key = strings.TrimSpace(key)
	if key == "" {
		resolved, err := c.resolveDataKey(path)
		if err != nil {
			return err
		}
		key = resolved
	}
	if len(key) != 64 {
		return fmt.Errorf("invalid open_account key length: %d", len(key))
	}
	return nil
}

func (c *Client) ListMessageDBs() ([]string, error) {
	msgDir := filepath.Join(c.dataDir, "message")
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	re := regexp.MustCompile(`^message_([0-9]?[0-9])?\.db$`)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if re.MatchString(strings.ToLower(e.Name())) {
			p := filepath.Join(msgDir, e.Name())
			if c.CanQueryDB(p) {
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

func (c *Client) ListMessageFTSDBs() []string {
	out := make([]string, 0, 2)
	seen := map[string]struct{}{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		p = filepath.Clean(p)
		if _, ok := seen[p]; ok {
			return
		}
		if !strings.Contains(strings.ToLower(filepath.Base(p)), "message_fts") {
			return
		}
		if !c.CanQueryDB(p) {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	for _, p := range c.ListAllKeyDBs() {
		add(p)
	}
	msgDir := filepath.Join(c.dataDir, "message")
	entries, _ := os.ReadDir(msgDir)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if strings.HasSuffix(name, ".db") && strings.Contains(name, "message_fts") {
			add(filepath.Join(msgDir, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

func (c *Client) ListMediaDBs() ([]string, error) {
	out := make([]string, 0, 8)
	// Prefer current WeChat v4 layout: db_storage/hardlink/hardlink.db.
	for _, p := range []string{
		filepath.Join(c.dataDir, "hardlink", "hardlink.db"),
		filepath.Join(c.dataDir, "media", "hardlink.db"), // backward-compatible fallback
	} {
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}

	re := regexp.MustCompile(`^media_([0-9]?[0-9])?\.db$`)
	for _, dir := range []string{
		filepath.Join(c.dataDir, "message"),
		filepath.Join(c.dataDir, "media"), // backward-compatible fallback
	} {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			if re.MatchString(strings.ToLower(e.Name())) {
				p := filepath.Join(dir, e.Name())
				if c.CanQueryDB(p) {
					out = append(out, p)
				}
			}
		}
	}

	uniq := make([]string, 0, len(out))
	seen := map[string]struct{}{}
	for _, p := range out {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		uniq = append(uniq, p)
	}
	return uniq, nil
}

func (c *Client) Query(kind, path, query string) ([]map[string]interface{}, error) {
	dbPath, err := c.resolveDBPath(kind, path)
	if err != nil {
		return nil, err
	}
	decPath, err := c.ensureDecrypted(dbPath)
	if err != nil {
		return nil, err
	}
	return queryRows(decPath, query)
}

func (c *Client) CanQueryDB(dbPath string) bool {
	p := strings.TrimSpace(dbPath)
	if p == "" {
		return false
	}
	if _, err := os.Stat(p); err != nil {
		return false
	}
	if ok, err := isReadableSQLite(p); err == nil && ok {
		return true
	}
	_, err := c.resolveDataKey(p)
	return err == nil
}

func (c *Client) ListAllKeyDBs() []string {
	if len(c.allKeys) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(c.allKeys))
	out := make([]string, 0, len(c.allKeys))
	for rel := range c.allKeys {
		p := strings.TrimSpace(rel)
		if p == "" {
			continue
		}
		var abs string
		if filepath.IsAbs(p) {
			abs = filepath.Clean(p)
		} else {
			relPath := strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(p), "\\", "/"), "db_storage/")
			abs = filepath.Join(c.dataDir, filepath.FromSlash(relPath))
		}
		if _, err := os.Stat(abs); err != nil {
			continue
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		out = append(out, abs)
	}
	sort.Strings(out)
	return out
}

func (c *Client) GetSessions() ([]map[string]interface{}, error) {
	sql := `
SELECT username, summary, last_timestamp, last_msg_sender, last_sender_display_name, last_msg_type, last_msg_sub_type
FROM SessionTable
WHERE last_timestamp > 0
ORDER BY last_timestamp DESC
`
	return c.Query("session", "", sql)
}

func (c *Client) GetMessages(username string, limit, offset int) ([]map[string]interface{}, error) {
	return c.GetMessagesInRange(username, 0, 0, limit, offset)
}

type MessageSenderStat struct {
	Sender string
	Count  int64
}

type MessageStats struct {
	Total            int64
	SentCount        int64
	ReceivedCount    int64
	ActiveSenders    int64
	ActiveSenderIDs  []string
	ActiveDays       int64
	FirstMessageTime int64
	LastMessageTime  int64
	ByType           map[int64]int64
	ByHour           [24]int64
	TopSenders       []MessageSenderStat
}

type DailyMessageCount struct {
	Date  string
	Count int64
}

type messageStatsAccumulator struct {
	stats        *MessageStats
	activeDays   map[string]struct{}
	senderCounts map[string]int64
}

func (c *Client) GetMessageStatsInRange(username string, since, until int64) (*MessageStats, error) {
	if username == "" {
		return nil, fmt.Errorf("username is empty")
	}
	statsByTalker, err := c.GetMessageStatsForTalkersInRange([]string{username}, since, until)
	if err != nil {
		return nil, err
	}
	if stats, ok := statsByTalker[username]; ok {
		return stats, nil
	}
	return newMessageStatsAccumulator().stats, nil
}

func (c *Client) GetMessageStatsForTalkersInRange(usernames []string, since, until int64) (map[string]*MessageStats, error) {
	targets := messageStatsTargets(usernames)
	if len(targets) == 0 {
		return nil, fmt.Errorf("username is empty")
	}
	msgDBs, err := c.ListMessageDBs()
	listErr := err

	accs := make(map[string]*messageStatsAccumulator, len(targets))
	tableToTalker := make(map[string]string, len(targets))
	for _, target := range targets {
		accs[target.username] = newMessageStatsAccumulator()
		tableToTalker[target.tableName] = target.username
	}

	if listErr == nil {
		for _, dbPath := range msgDBs {
			decPath, err := c.ensureDecrypted(dbPath)
			if err != nil {
				continue
			}
			existingTables, err := existingMessageStatsTables(decPath, targets)
			if err != nil || len(existingTables) == 0 {
				continue
			}
			for _, tableName := range existingTables {
				talker := tableToTalker[tableName]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				if err := c.addMessageStatsFromTable(decPath, tableName, talker, since, until, acc); err != nil {
					continue
				}
			}
		}
	}

	ftsDBs := c.ListMessageFTSDBs()
	for _, dbPath := range ftsDBs {
		decPath, err := c.ensureDecrypted(dbPath)
		if err != nil {
			continue
		}
		batchTargets := make([]messageStatsTarget, 0, len(targets))
		for _, target := range targets {
			acc := accs[target.username]
			if acc == nil || acc.stats.Total > 0 {
				continue
			}
			if strings.HasSuffix(target.username, "@chatroom") {
				batchTargets = append(batchTargets, target)
			}
		}
		batchOK := false
		if len(batchTargets) > 0 {
			if err := c.addMessageStatsFromFTSBatch(decPath, batchTargets, since, until, accs); err == nil {
				batchOK = true
			}
		}
		for _, target := range targets {
			acc := accs[target.username]
			if acc == nil || acc.stats.Total > 0 {
				continue
			}
			if batchOK && strings.HasSuffix(target.username, "@chatroom") {
				continue
			}
			_ = c.addMessageStatsFromFTS(decPath, target.username, since, until, acc)
		}
	}
	if listErr != nil && len(ftsDBs) == 0 {
		return nil, listErr
	}
	if len(msgDBs) == 0 && len(ftsDBs) == 0 {
		return nil, fmt.Errorf("message db not found")
	}

	out := make(map[string]*MessageStats, len(accs))
	for talker, acc := range accs {
		out[talker] = finalizeMessageStats(acc)
	}
	return out, nil
}

func (c *Client) GetDailyMessageCountsForTalkersInRange(usernames []string, since, until int64) ([]DailyMessageCount, error) {
	targets := messageStatsTargets(usernames)
	if len(targets) == 0 {
		return nil, fmt.Errorf("username is empty")
	}
	counts := map[string]int64{}
	msgDBs, err := c.ListMessageDBs()
	listErr := err

	tableToTalker := make(map[string]string, len(targets))
	for _, target := range targets {
		tableToTalker[target.tableName] = target.username
	}
	if listErr == nil {
		for _, dbPath := range msgDBs {
			decPath, err := c.ensureDecrypted(dbPath)
			if err != nil {
				continue
			}
			existingTables, err := existingMessageStatsTables(decPath, targets)
			if err != nil || len(existingTables) == 0 {
				continue
			}
			for _, tableName := range existingTables {
				if tableToTalker[tableName] == "" {
					continue
				}
				_ = addDailyMessageCountsFromTable(decPath, tableName, since, until, counts)
			}
		}
	}

	ftsDBs := c.ListMessageFTSDBs()
	for _, dbPath := range ftsDBs {
		decPath, err := c.ensureDecrypted(dbPath)
		if err != nil {
			continue
		}
		_ = addDailyMessageCountsFromFTSBatch(decPath, targets, since, until, counts)
	}
	if listErr != nil && len(ftsDBs) == 0 {
		return nil, listErr
	}
	if len(msgDBs) == 0 && len(ftsDBs) == 0 {
		return nil, fmt.Errorf("message db not found")
	}
	return dailyMessageCountsFromMap(counts), nil
}

type messageStatsTarget struct {
	username  string
	tableName string
}

func messageStatsTargets(usernames []string) []messageStatsTarget {
	out := make([]messageStatsTarget, 0, len(usernames))
	seen := map[string]struct{}{}
	for _, username := range usernames {
		username = strings.TrimSpace(username)
		if username == "" {
			continue
		}
		if _, ok := seen[username]; ok {
			continue
		}
		seen[username] = struct{}{}
		sum := md5.Sum([]byte(username))
		out = append(out, messageStatsTarget{
			username:  username,
			tableName: "Msg_" + hex.EncodeToString(sum[:]),
		})
	}
	return out
}

func existingMessageStatsTables(dbPath string, targets []messageStatsTarget) ([]string, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(targets))
	for _, target := range targets {
		names = append(names, sqlStringLiteral(target.tableName))
	}
	rows, err := queryRows(dbPath, fmt.Sprintf(
		"SELECT name FROM sqlite_master WHERE type='table' AND name IN (%s)",
		strings.Join(names, ","),
	))
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		if name := strings.TrimSpace(toString(row["name"])); name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}

func newMessageStatsAccumulator() *messageStatsAccumulator {
	return &messageStatsAccumulator{
		stats:        &MessageStats{ByType: map[int64]int64{}},
		activeDays:   map[string]struct{}{},
		senderCounts: map[string]int64{},
	}
}

func (c *Client) addMessageStatsFromTable(decPath, tableName, username string, since, until int64, acc *messageStatsAccumulator) error {
	maxTS, err := tableMaxCreateTime(decPath, tableName)
	if err != nil {
		return err
	}
	if since > 0 && maxTS > 0 && maxTS < since {
		return nil
	}

	isGroup := strings.HasSuffix(username, "@chatroom")
	selfExpr := "m.status = 2"
	if !isGroup {
		selfExpr = "(m.status = 2 OR COALESCE(n.user_name, '') <> " + sqlStringLiteral(username) + ")"
	}
	whereSQL := messageStatsWhereSQL(since, until)
	fromSQL := fmt.Sprintf("FROM [%s] m LEFT JOIN Name2Id n ON m.real_sender_id = n.rowid %s", tableName, whereSQL)
	rows, err := queryRows(decPath, fmt.Sprintf(`
SELECT
	COUNT(*) AS total,
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0) AS sent_count,
	COALESCE(SUM(CASE WHEN NOT (%s) THEN 1 ELSE 0 END), 0) AS received_count,
	COALESCE(MIN(m.create_time), 0) AS first_message_time,
	COALESCE(MAX(m.create_time), 0) AS last_message_time
%s
`, selfExpr, selfExpr, fromSQL))
	if err != nil || len(rows) == 0 {
		return err
	}
	total := toInt64(rows[0]["total"])
	acc.stats.Total += total
	acc.stats.SentCount += toInt64(rows[0]["sent_count"])
	acc.stats.ReceivedCount += toInt64(rows[0]["received_count"])
	first := toInt64(rows[0]["first_message_time"])
	last := toInt64(rows[0]["last_message_time"])
	if first > 0 && (acc.stats.FirstMessageTime == 0 || first < acc.stats.FirstMessageTime) {
		acc.stats.FirstMessageTime = first
	}
	if last > acc.stats.LastMessageTime {
		acc.stats.LastMessageTime = last
	}
	if total == 0 {
		return nil
	}

	typeRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT m.local_type AS local_type, COUNT(*) AS count
%s
GROUP BY m.local_type
`, fromSQL))
	if err == nil {
		for _, row := range typeRows {
			acc.stats.ByType[toInt64(row["local_type"])] += toInt64(row["count"])
		}
	}

	hourRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT CAST(strftime('%%H', m.create_time, 'unixepoch', 'localtime') AS INTEGER) AS hour, COUNT(*) AS count
%s
GROUP BY hour
`, fromSQL))
	if err == nil {
		for _, row := range hourRows {
			h := toInt64(row["hour"])
			if h >= 0 && h < 24 {
				acc.stats.ByHour[h] += toInt64(row["count"])
			}
		}
	}

	dayRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT date(m.create_time, 'unixepoch', 'localtime') AS day
%s
GROUP BY day
`, fromSQL))
	if err == nil {
		for _, row := range dayRows {
			if day := strings.TrimSpace(toString(row["day"])); day != "" {
				acc.activeDays[day] = struct{}{}
			}
		}
	}

	if isGroup {
		senderRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT COALESCE(n.user_name, '') AS sender, COUNT(*) AS count
%s
GROUP BY sender
`, fromSQL))
		if err == nil {
			for _, row := range senderRows {
				sender := strings.TrimSpace(toString(row["sender"]))
				if sender == "" {
					continue
				}
				acc.senderCounts[sender] += toInt64(row["count"])
			}
		}
	}
	return nil
}

func (c *Client) addMessageStatsFromFTS(decPath, username string, since, until int64, acc *messageStatsAccumulator) error {
	sessionID, ok, err := messageFTSSessionID(decPath, username)
	if err != nil || !ok {
		return err
	}
	sources, err := messageFTSSources(decPath)
	if err != nil {
		return err
	}
	isGroup := strings.HasSuffix(username, "@chatroom")
	selfExpr := "0"
	if !isGroup {
		selfExpr = "(COALESCE(n.username, '') <> " + sqlStringLiteral(username) + ")"
	}
	for _, source := range sources {
		createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
		whereSQL := messageFTSWhereSQL(source, sessionID, since, until)
		fromSQL := fmt.Sprintf("FROM [%s] f LEFT JOIN name2id n ON %s = n.rowid %s", source.tableName, source.senderIDExpr, whereSQL)
		rows, err := queryRows(decPath, fmt.Sprintf(`
SELECT
	COUNT(*) AS total,
	COALESCE(SUM(CASE WHEN %s THEN 1 ELSE 0 END), 0) AS sent_count,
	COALESCE(SUM(CASE WHEN NOT (%s) THEN 1 ELSE 0 END), 0) AS received_count,
	COALESCE(MIN(%s), 0) AS first_message_time,
	COALESCE(MAX(%s), 0) AS last_message_time
%s
`, selfExpr, selfExpr, createTimeExpr, createTimeExpr, fromSQL))
		if err != nil || len(rows) == 0 {
			continue
		}
		total := toInt64(rows[0]["total"])
		acc.stats.Total += total
		acc.stats.SentCount += toInt64(rows[0]["sent_count"])
		acc.stats.ReceivedCount += toInt64(rows[0]["received_count"])
		first := toInt64(rows[0]["first_message_time"])
		last := toInt64(rows[0]["last_message_time"])
		if first > 0 && (acc.stats.FirstMessageTime == 0 || first < acc.stats.FirstMessageTime) {
			acc.stats.FirstMessageTime = first
		}
		if last > acc.stats.LastMessageTime {
			acc.stats.LastMessageTime = last
		}
		if total == 0 {
			continue
		}

		typeRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT %s AS local_type, COUNT(*) AS count
%s
GROUP BY local_type
`, source.localTypeExpr, fromSQL))
		if err == nil {
			for _, row := range typeRows {
				acc.stats.ByType[toInt64(row["local_type"])] += toInt64(row["count"])
			}
		}

		hourRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT CAST(strftime('%%H', %s, 'unixepoch', 'localtime') AS INTEGER) AS hour, COUNT(*) AS count
%s
GROUP BY hour
`, createTimeExpr, fromSQL))
		if err == nil {
			for _, row := range hourRows {
				h := toInt64(row["hour"])
				if h >= 0 && h < 24 {
					acc.stats.ByHour[h] += toInt64(row["count"])
				}
			}
		}

		dayRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT date(%s, 'unixepoch', 'localtime') AS day
%s
GROUP BY day
`, createTimeExpr, fromSQL))
		if err == nil {
			for _, row := range dayRows {
				if day := strings.TrimSpace(toString(row["day"])); day != "" {
					acc.activeDays[day] = struct{}{}
				}
			}
		}

		if isGroup {
			senderRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT COALESCE(n.username, '') AS sender, COUNT(*) AS count
%s
GROUP BY sender
`, fromSQL))
			if err == nil {
				for _, row := range senderRows {
					sender := strings.TrimSpace(toString(row["sender"]))
					if sender == "" {
						continue
					}
					acc.senderCounts[sender] += toInt64(row["count"])
				}
			}
		}
	}
	return nil
}

func (c *Client) addMessageStatsFromFTSBatch(decPath string, targets []messageStatsTarget, since, until int64, accs map[string]*messageStatsAccumulator) error {
	if len(targets) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(targets))
	nameLiterals := make([]string, 0, len(targets))
	for _, target := range targets {
		username := strings.TrimSpace(target.username)
		if username == "" || !strings.HasSuffix(username, "@chatroom") || accs[username] == nil {
			continue
		}
		if _, ok := wanted[username]; ok {
			continue
		}
		wanted[username] = struct{}{}
		nameLiterals = append(nameLiterals, sqlStringLiteral(username))
	}
	if len(nameLiterals) == 0 {
		return nil
	}

	sessionRows, err := queryRows(decPath, fmt.Sprintf(
		"SELECT rowid AS id, username FROM name2id WHERE username IN (%s)",
		strings.Join(nameLiterals, ","),
	))
	if err != nil {
		return err
	}
	sessionToTalker := make(map[int64]string, len(sessionRows))
	sessionIDs := make([]int64, 0, len(sessionRows))
	for _, row := range sessionRows {
		id := toInt64(row["id"])
		username := strings.TrimSpace(toString(row["username"]))
		if id <= 0 || username == "" {
			continue
		}
		if _, ok := wanted[username]; !ok {
			continue
		}
		if _, ok := sessionToTalker[id]; !ok {
			sessionIDs = append(sessionIDs, id)
		}
		sessionToTalker[id] = username
	}
	if len(sessionIDs) == 0 {
		return nil
	}
	sort.Slice(sessionIDs, func(i, j int) bool { return sessionIDs[i] < sessionIDs[j] })

	sources, err := messageFTSSources(decPath)
	if err != nil {
		return err
	}
	for _, source := range sources {
		createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
		whereSQL := messageFTSBatchWhereSQL(source, sessionIDs, since, until)
		rows, err := queryRows(decPath, fmt.Sprintf(`
SELECT
	%s AS session_id,
	COUNT(*) AS total,
	COALESCE(MIN(%s), 0) AS first_message_time,
	COALESCE(MAX(%s), 0) AS last_message_time
FROM [%s] f
%s
GROUP BY session_id
`, source.sessionIDExpr, createTimeExpr, createTimeExpr, source.tableName, whereSQL))
		if err == nil {
			for _, row := range rows {
				talker := sessionToTalker[toInt64(row["session_id"])]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				total := toInt64(row["total"])
				acc.stats.Total += total
				acc.stats.ReceivedCount += total
				first := toInt64(row["first_message_time"])
				last := toInt64(row["last_message_time"])
				if first > 0 && (acc.stats.FirstMessageTime == 0 || first < acc.stats.FirstMessageTime) {
					acc.stats.FirstMessageTime = first
				}
				if last > acc.stats.LastMessageTime {
					acc.stats.LastMessageTime = last
				}
			}
		}

		typeRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT %s AS session_id, %s AS local_type, COUNT(*) AS count
FROM [%s] f
%s
GROUP BY session_id, local_type
`, source.sessionIDExpr, source.localTypeExpr, source.tableName, whereSQL))
		if err == nil {
			for _, row := range typeRows {
				talker := sessionToTalker[toInt64(row["session_id"])]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				acc.stats.ByType[toInt64(row["local_type"])] += toInt64(row["count"])
			}
		}

		hourRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT %s AS session_id, CAST(strftime('%%H', %s, 'unixepoch', 'localtime') AS INTEGER) AS hour, COUNT(*) AS count
FROM [%s] f
%s
GROUP BY session_id, hour
`, source.sessionIDExpr, createTimeExpr, source.tableName, whereSQL))
		if err == nil {
			for _, row := range hourRows {
				talker := sessionToTalker[toInt64(row["session_id"])]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				h := toInt64(row["hour"])
				if h >= 0 && h < 24 {
					acc.stats.ByHour[h] += toInt64(row["count"])
				}
			}
		}

		dayRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT %s AS session_id, date(%s, 'unixepoch', 'localtime') AS day
FROM [%s] f
%s
GROUP BY session_id, day
`, source.sessionIDExpr, createTimeExpr, source.tableName, whereSQL))
		if err == nil {
			for _, row := range dayRows {
				talker := sessionToTalker[toInt64(row["session_id"])]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				if day := strings.TrimSpace(toString(row["day"])); day != "" {
					acc.activeDays[day] = struct{}{}
				}
			}
		}

		senderRows, err := queryRows(decPath, fmt.Sprintf(`
SELECT %s AS session_id, COALESCE(n.username, '') AS sender, COUNT(*) AS count
FROM [%s] f LEFT JOIN name2id n ON %s = n.rowid
%s
GROUP BY session_id, sender
`, source.sessionIDExpr, source.tableName, source.senderIDExpr, whereSQL))
		if err == nil {
			for _, row := range senderRows {
				talker := sessionToTalker[toInt64(row["session_id"])]
				acc := accs[talker]
				if acc == nil {
					continue
				}
				sender := strings.TrimSpace(toString(row["sender"]))
				if sender == "" {
					continue
				}
				acc.senderCounts[sender] += toInt64(row["count"])
			}
		}
	}
	return nil
}

func addDailyMessageCountsFromTable(decPath, tableName string, since, until int64, counts map[string]int64) error {
	whereSQL := messageStatsWhereSQL(since, until)
	rows, err := queryRows(decPath, fmt.Sprintf(`
SELECT date(m.create_time, 'unixepoch', 'localtime') AS day, COUNT(*) AS count
FROM [%s] m
%s
GROUP BY day
`, tableName, whereSQL))
	if err != nil {
		return err
	}
	for _, row := range rows {
		day := strings.TrimSpace(toString(row["day"]))
		if day == "" {
			continue
		}
		counts[day] += toInt64(row["count"])
	}
	return nil
}

func addDailyMessageCountsFromFTSBatch(decPath string, targets []messageStatsTarget, since, until int64, counts map[string]int64) error {
	if len(targets) == 0 {
		return nil
	}
	nameLiterals := make([]string, 0, len(targets))
	seen := map[string]struct{}{}
	for _, target := range targets {
		username := strings.TrimSpace(target.username)
		if username == "" {
			continue
		}
		if _, ok := seen[username]; ok {
			continue
		}
		seen[username] = struct{}{}
		nameLiterals = append(nameLiterals, sqlStringLiteral(username))
	}
	if len(nameLiterals) == 0 {
		return nil
	}
	sessionRows, err := queryRows(decPath, fmt.Sprintf(
		"SELECT rowid AS id FROM name2id WHERE username IN (%s)",
		strings.Join(nameLiterals, ","),
	))
	if err != nil {
		return err
	}
	sessionIDs := make([]int64, 0, len(sessionRows))
	for _, row := range sessionRows {
		if id := toInt64(row["id"]); id > 0 {
			sessionIDs = append(sessionIDs, id)
		}
	}
	if len(sessionIDs) == 0 {
		return nil
	}
	sort.Slice(sessionIDs, func(i, j int) bool { return sessionIDs[i] < sessionIDs[j] })
	sources, err := messageFTSSources(decPath)
	if err != nil {
		return err
	}
	for _, source := range sources {
		createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
		whereSQL := messageFTSBatchWhereSQL(source, sessionIDs, since, until)
		rows, err := queryRows(decPath, fmt.Sprintf(`
SELECT date(%s, 'unixepoch', 'localtime') AS day, COUNT(*) AS count
FROM [%s] f
%s
GROUP BY day
`, createTimeExpr, source.tableName, whereSQL))
		if err != nil {
			continue
		}
		for _, row := range rows {
			day := strings.TrimSpace(toString(row["day"]))
			if day == "" {
				continue
			}
			counts[day] += toInt64(row["count"])
		}
	}
	return nil
}

func dailyMessageCountsFromMap(counts map[string]int64) []DailyMessageCount {
	out := make([]DailyMessageCount, 0, len(counts))
	for day, count := range counts {
		if strings.TrimSpace(day) == "" || count == 0 {
			continue
		}
		out = append(out, DailyMessageCount{Date: day, Count: count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out
}

func finalizeMessageStats(acc *messageStatsAccumulator) *MessageStats {
	if acc == nil {
		return newMessageStatsAccumulator().stats
	}
	stats := acc.stats
	stats.ActiveDays = int64(len(acc.activeDays))
	stats.ActiveSenders = int64(len(acc.senderCounts))
	stats.ActiveSenderIDs = make([]string, 0, len(acc.senderCounts))
	for sender := range acc.senderCounts {
		stats.ActiveSenderIDs = append(stats.ActiveSenderIDs, sender)
	}
	sort.Strings(stats.ActiveSenderIDs)
	stats.TopSenders = make([]MessageSenderStat, 0, len(acc.senderCounts))
	for sender, count := range acc.senderCounts {
		stats.TopSenders = append(stats.TopSenders, MessageSenderStat{Sender: sender, Count: count})
	}
	sort.Slice(stats.TopSenders, func(i, j int) bool {
		if stats.TopSenders[i].Count == stats.TopSenders[j].Count {
			return stats.TopSenders[i].Sender < stats.TopSenders[j].Sender
		}
		return stats.TopSenders[i].Count > stats.TopSenders[j].Count
	})
	if len(stats.TopSenders) > 10 {
		stats.TopSenders = stats.TopSenders[:10]
	}
	return stats
}

func messageStatsWhereSQL(since, until int64) string {
	var where []string
	if since > 0 {
		where = append(where, fmt.Sprintf("m.create_time >= %d", since))
	}
	if until > 0 {
		where = append(where, fmt.Sprintf("m.create_time <= %d", until))
	}
	if len(where) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(where, " AND ")
}

func sqlStringLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

type messageFTSSource struct {
	tableName      string
	contentExpr    string
	localIDExpr    string
	sortSeqExpr    string
	localTypeExpr  string
	sessionIDExpr  string
	senderIDExpr   string
	createTimeExpr string
}

var (
	messageFTSVirtualTableNameRe = regexp.MustCompile(`^message_fts_v4_(\d+)$`)
	messageFTSContentTableNameRe = regexp.MustCompile(`^message_fts_v4_(\d+)_content$`)
)

func messageFTSSources(decPath string) ([]messageFTSSource, error) {
	rows, err := queryRows(decPath, "SELECT name FROM sqlite_master WHERE type='table' AND name LIKE 'message_fts_v4_%'")
	if err != nil {
		return nil, err
	}
	virtualTables := map[string]string{}
	contentTables := map[string]string{}
	for _, row := range rows {
		name := strings.TrimSpace(toString(row["name"]))
		if m := messageFTSContentTableNameRe.FindStringSubmatch(name); len(m) == 2 {
			contentTables[m[1]] = name
			continue
		}
		if m := messageFTSVirtualTableNameRe.FindStringSubmatch(name); len(m) == 2 {
			virtualTables[m[1]] = name
		}
	}

	ids := make([]string, 0, len(virtualTables)+len(contentTables))
	seen := map[string]struct{}{}
	for id := range contentTables {
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for id := range virtualTables {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]messageFTSSource, 0, len(ids))
	for _, id := range ids {
		if tableName := contentTables[id]; tableName != "" {
			out = append(out, messageFTSSource{
				tableName:      tableName,
				contentExpr:    "f.c0",
				localIDExpr:    "f.c1",
				sortSeqExpr:    "f.c2",
				localTypeExpr:  "f.c3",
				sessionIDExpr:  "f.c4",
				senderIDExpr:   "f.c5",
				createTimeExpr: "f.c6",
			})
			continue
		}
		if tableName := virtualTables[id]; tableName != "" {
			out = append(out, messageFTSSource{
				tableName:      tableName,
				contentExpr:    "f.acontent",
				localIDExpr:    "f.message_local_id",
				sortSeqExpr:    "f.sort_seq",
				localTypeExpr:  "f.local_type",
				sessionIDExpr:  "f.session_id",
				senderIDExpr:   "f.sender_id",
				createTimeExpr: "f.create_time",
			})
		}
	}
	return out, nil
}

func messageFTSSessionID(decPath, username string) (int64, bool, error) {
	rows, err := queryRows(decPath, "SELECT rowid AS id FROM name2id WHERE username = "+sqlStringLiteral(username)+" LIMIT 1")
	if err != nil {
		return 0, false, err
	}
	if len(rows) == 0 {
		return 0, false, nil
	}
	id := toInt64(rows[0]["id"])
	return id, id > 0, nil
}

func messageFTSCreateTimeSQL(expr string) string {
	return fmt.Sprintf("CASE WHEN %s > 9999999999 THEN CAST(%s / 1000 AS INTEGER) ELSE %s END", expr, expr, expr)
}

func messageFTSWhereSQL(source messageFTSSource, sessionID, since, until int64) string {
	createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
	where := []string{fmt.Sprintf("%s = %d", source.sessionIDExpr, sessionID)}
	if since > 0 {
		where = append(where, fmt.Sprintf("%s >= %d", createTimeExpr, since))
	}
	if until > 0 {
		where = append(where, fmt.Sprintf("%s <= %d", createTimeExpr, until))
	}
	return "WHERE " + strings.Join(where, " AND ")
}

func messageFTSBatchWhereSQL(source messageFTSSource, sessionIDs []int64, since, until int64) string {
	createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
	idLiterals := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if id > 0 {
			idLiterals = append(idLiterals, strconv.FormatInt(id, 10))
		}
	}
	if len(idLiterals) == 0 {
		return "WHERE 1 = 0"
	}
	where := []string{fmt.Sprintf("%s IN (%s)", source.sessionIDExpr, strings.Join(idLiterals, ","))}
	if since > 0 {
		where = append(where, fmt.Sprintf("%s >= %d", createTimeExpr, since))
	}
	if until > 0 {
		where = append(where, fmt.Sprintf("%s <= %d", createTimeExpr, until))
	}
	return "WHERE " + strings.Join(where, " AND ")
}

func (c *Client) GetMessagesInRange(username string, since, until int64, limit, offset int) ([]map[string]interface{}, error) {
	if username == "" {
		return nil, fmt.Errorf("username is empty")
	}
	_talkerMd5Bytes := md5.Sum([]byte(username))
	talkerMd5 := hex.EncodeToString(_talkerMd5Bytes[:])
	tableName := "Msg_" + talkerMd5

	msgDBs, err := c.ListMessageDBs()
	listErr := err

	type dbCandidate struct {
		decPath string
		maxTS   int64
	}
	candidates := make([]dbCandidate, 0, len(msgDBs))
	if listErr == nil {
		for _, dbPath := range msgDBs {
			decPath, err := c.ensureDecrypted(dbPath)
			if err != nil {
				continue
			}
			exists, err := tableExists(decPath, tableName)
			if err != nil {
				continue
			}
			if !exists {
				continue
			}
			maxTS, err := tableMaxCreateTime(decPath, tableName)
			if err != nil {
				continue
			}
			candidates = append(candidates, dbCandidate{decPath: decPath, maxTS: maxTS})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].maxTS > candidates[j].maxTS
	})

	perDBLimit := 0
	if limit > 0 {
		perDBLimit = limit + offset
		if perDBLimit <= 0 {
			perDBLimit = 5000
		}
		if perDBLimit > 50000 {
			perDBLimit = 50000
		}
	}

	var out []map[string]interface{}
	for _, item := range candidates {
		var where []string
		if since > 0 {
			where = append(where, fmt.Sprintf("m.create_time >= %d", since))
		}
		if until > 0 {
			where = append(where, fmt.Sprintf("m.create_time <= %d", until))
		}
		whereSQL := ""
		if len(where) > 0 {
			whereSQL = "WHERE " + strings.Join(where, " AND ")
		}

		sql := fmt.Sprintf(`
SELECT m.local_id, m.sort_seq, m.server_id, m.local_type, n.user_name, m.create_time, m.message_content, m.packed_info_data, m.status
FROM [%s] m
LEFT JOIN Name2Id n ON m.real_sender_id = n.rowid
%s
ORDER BY m.create_time DESC
`, tableName, whereSQL)
		if perDBLimit > 0 {
			sql += fmt.Sprintf("LIMIT %d OFFSET 0\n", perDBLimit)
		}
		rows, err := queryRows(item.decPath, sql)
		if err != nil {
			continue
		}
		out = append(out, rows...)
	}
	if len(out) == 0 {
		ftsRows, err := c.getMessagesFromFTSInRange(username, since, until, perDBLimit, 0)
		if err == nil {
			out = append(out, ftsRows...)
		}
	}
	if listErr != nil && len(out) == 0 && len(c.ListMessageFTSDBs()) == 0 {
		return nil, listErr
	}
	if len(msgDBs) == 0 && len(out) == 0 && len(c.ListMessageFTSDBs()) == 0 {
		return nil, fmt.Errorf("message db not found")
	}

	sort.Slice(out, func(i, j int) bool {
		ti := toInt64(out[i]["create_time"])
		tj := toInt64(out[j]["create_time"])
		if ti == tj {
			return toInt64(out[i]["sort_seq"]) > toInt64(out[j]["sort_seq"])
		}
		return ti > tj
	})

	if offset > 0 {
		if offset >= len(out) {
			return []map[string]interface{}{}, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	sort.Slice(out, func(i, j int) bool {
		ti := toInt64(out[i]["create_time"])
		tj := toInt64(out[j]["create_time"])
		if ti == tj {
			return toInt64(out[i]["sort_seq"]) < toInt64(out[j]["sort_seq"])
		}
		return ti < tj
	})
	return out, nil
}

func (c *Client) getMessagesFromFTSInRange(username string, since, until int64, limit, offset int) ([]map[string]interface{}, error) {
	ftsDBs := c.ListMessageFTSDBs()
	if len(ftsDBs) == 0 {
		return nil, fmt.Errorf("message fts db not found")
	}
	perDBLimit := 0
	if limit > 0 {
		perDBLimit = limit + offset
		if perDBLimit <= 0 {
			perDBLimit = 5000
		}
		if perDBLimit > 50000 {
			perDBLimit = 50000
		}
	}
	var out []map[string]interface{}
	for _, dbPath := range ftsDBs {
		decPath, err := c.ensureDecrypted(dbPath)
		if err != nil {
			continue
		}
		sessionID, ok, err := messageFTSSessionID(decPath, username)
		if err != nil || !ok {
			continue
		}
		sources, err := messageFTSSources(decPath)
		if err != nil {
			continue
		}
		for _, source := range sources {
			createTimeExpr := messageFTSCreateTimeSQL(source.createTimeExpr)
			whereSQL := messageFTSWhereSQL(source, sessionID, since, until)
			sql := fmt.Sprintf(`
SELECT
	%s AS local_id,
	%s AS sort_seq,
	0 AS server_id,
	%s AS local_type,
	COALESCE(n.username, '') AS user_name,
	%s AS create_time,
	%s AS message_content,
	NULL AS packed_info_data,
	4 AS status
FROM [%s] f
LEFT JOIN name2id n ON %s = n.rowid
%s
ORDER BY create_time DESC, sort_seq DESC
`, source.localIDExpr, source.sortSeqExpr, source.localTypeExpr, createTimeExpr, source.contentExpr, source.tableName, source.senderIDExpr, whereSQL)
			if perDBLimit > 0 {
				sql += fmt.Sprintf("LIMIT %d OFFSET 0\n", perDBLimit)
			}
			rows, err := queryRows(decPath, sql)
			if err != nil {
				continue
			}
			out = append(out, rows...)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti := toInt64(out[i]["create_time"])
		tj := toInt64(out[j]["create_time"])
		if ti == tj {
			return toInt64(out[i]["sort_seq"]) > toInt64(out[j]["sort_seq"])
		}
		return ti > tj
	})
	if offset > 0 {
		if offset >= len(out) {
			return []map[string]interface{}{}, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func tableExists(dbPath, tableName string) (bool, error) {
	rows, err := queryRows(dbPath, fmt.Sprintf(
		"SELECT 1 AS ok FROM sqlite_master WHERE type='table' AND name='%s' LIMIT 1",
		strings.ReplaceAll(tableName, "'", "''"),
	))
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func tableMaxCreateTime(dbPath, tableName string) (int64, error) {
	rows, err := queryRows(dbPath, fmt.Sprintf("SELECT MAX(create_time) AS max_ts FROM [%s]", tableName))
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	return toInt64(rows[0]["max_ts"]), nil
}

func (c *Client) resolveDBPath(kind, path string) (string, error) {
	if strings.TrimSpace(path) != "" {
		p := strings.TrimSpace(path)
		if !filepath.IsAbs(p) {
			p = strings.TrimPrefix(strings.ReplaceAll(filepath.Clean(p), "\\", "/"), "db_storage/")
			p = filepath.Join(c.dataDir, p)
		}
		return p, nil
	}
	switch strings.ToLower(kind) {
	case "session":
		return filepath.Join(c.dataDir, "session", "session.db"), nil
	case "contact", "chatroom":
		return filepath.Join(c.dataDir, "contact", "contact.db"), nil
	case "sns":
		return filepath.Join(c.dataDir, "sns", "sns.db"), nil
	case "media", "voice":
		if strings.ToLower(kind) == "voice" {
			re := regexp.MustCompile(`^media_([0-9]?[0-9])?\.db$`)
			for _, dir := range []string{
				filepath.Join(c.dataDir, "message"),
				filepath.Join(c.dataDir, "media"), // backward-compatible fallback
			} {
				entries, _ := os.ReadDir(dir)
				for _, e := range entries {
					if e.IsDir() {
						continue
					}
					if re.MatchString(strings.ToLower(e.Name())) {
						p := filepath.Join(dir, e.Name())
						if _, err := os.Stat(p); err == nil {
							return p, nil
						}
					}
				}
			}
			return "", fmt.Errorf("voice db not found")
		}
		// media(hardlink) database
		for _, p := range []string{
			filepath.Join(c.dataDir, "hardlink", "hardlink.db"),
			filepath.Join(c.dataDir, "media", "hardlink.db"), // backward-compatible fallback
		} {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		return "", fmt.Errorf("hardlink db not found")
	default:
		return "", fmt.Errorf("unsupported db kind: %s", kind)
	}
}

func (c *Client) ensureDecrypted(src string) (string, error) {
	st, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if plain, err := isReadableSQLite(src); err == nil && plain {
		return src, nil
	}
	src = filepath.Clean(src)
	rel, err := filepath.Rel(c.dataDir, src)
	if err != nil {
		rel = filepath.Base(src)
	}
	rel = normalizeKeyPath(rel)
	useKey, err := c.resolveDataKey(src)
	if err != nil {
		return "", err
	}
	walPath := src + "-wal"
	walMTime := fileMTimeNS(walPath)
	srcMTime := st.ModTime().UnixNano()

	if outPath, ok := c.cachedDecryptedPath(rel, srcMTime, walMTime, useKey); ok {
		return outPath, nil
	}

	return c.runDecryptionOnce(rel, func() (string, error) {
		if outPath, ok := c.cachedDecryptedPath(rel, srcMTime, walMTime, useKey); ok {
			return outPath, nil
		}
		return c.decryptToCache(src, rel, useKey, srcMTime, walMTime)
	})
}

func (c *Client) cachedDecryptedPath(rel string, srcMTime, walMTime int64, useKey string) (string, bool) {
	c.mu.Lock()
	entry, ok := c.cache[rel]
	c.mu.Unlock()
	if ok && entry.srcMTime == srcMTime && entry.walMTime == walMTime && entry.keyHex == useKey {
		if _, err := os.Stat(entry.outPath); err == nil {
			return entry.outPath, true
		}
	}
	return "", false
}

func (c *Client) rememberDecryptedPath(rel string, entry cacheEntry) {
	c.mu.Lock()
	c.cache[rel] = entry
	c.mu.Unlock()
}

func (c *Client) runDecryptionOnce(key string, fn func() (string, error)) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return fn()
	}
	c.mu.Lock()
	if c.inflight == nil {
		c.inflight = make(map[string]*decryptCall)
	}
	if call := c.inflight[key]; call != nil {
		done := call.done
		c.mu.Unlock()
		<-done
		return call.outPath, call.err
	}
	call := &decryptCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	call.outPath, call.err = fn()

	c.mu.Lock()
	delete(c.inflight, key)
	close(call.done)
	c.mu.Unlock()
	return call.outPath, call.err
}

func (c *Client) decryptToCache(src, rel, useKey string, srcMTime, walMTime int64) (string, error) {
	// decrypt to temp cache file
	hexID := fmt.Sprintf("%x", md5.Sum([]byte(rel)))
	outPath := filepath.Join(c.cacheDir, hexID+".db")
	tmpPath := outPath + ".tmp"
	walPath := src + "-wal"

	f, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}
	decryptor, err := decrypt.NewDecryptor(runtime.GOOS, 4)
	if err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := decryptor.Decrypt(context.Background(), src, useKey, f); err != nil {
		f.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if walMTime > 0 {
		keyBytes, err := decodeHexKey(useKey)
		if err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
		if err := applyWAL(walPath, tmpPath, keyBytes); err != nil {
			_ = os.Remove(tmpPath)
			return "", err
		}
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}

	c.rememberDecryptedPath(rel, cacheEntry{srcMTime: srcMTime, walMTime: walMTime, keyHex: useKey, outPath: outPath})
	return outPath, nil
}

func (c *Client) resolveDataKey(src string) (string, error) {
	if len(c.allKeys) == 0 {
		return "", fmt.Errorf("all_keys.json not found for encrypted db: %s", src)
	}
	if rel, ok := relPathFromDataDir(c.dataDir, src); ok {
		candidates := []string{
			normalizeKeyPath(rel),
			normalizeKeyPath(strings.TrimPrefix(rel, "db_storage/")),
		}
		for _, p := range candidates {
			if key, ok := c.allKeys[p]; ok && len(key) == 64 {
				return key, nil
			}
		}
	}
	return "", fmt.Errorf("all_keys.json missing key for db: %s", src)
}

func loadAllKeysMap(dataDir string) map[string]string {
	paths := []string{
		filepath.Join(dataDir, "all_keys.json"),
	}
	if strings.EqualFold(filepath.Base(filepath.Clean(dataDir)), "db_storage") {
		paths = append([]string{filepath.Join(filepath.Dir(filepath.Clean(dataDir)), "all_keys.json")}, paths...)
	}
	var raw []byte
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err == nil {
			raw = b
			break
		}
	}
	if len(raw) == 0 {
		return nil
	}
	obj := map[string]any{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		key := ""
		switch t := v.(type) {
		case string:
			key = t
		case map[string]any:
			if vv, ok := t["enc_key"].(string); ok {
				key = vv
			}
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if len(key) != 64 {
			continue
		}
		out[normalizeKeyPath(k)] = key
	}
	return out
}

func relPathFromDataDir(dataDir, dbFile string) (string, bool) {
	rel, err := filepath.Rel(dataDir, dbFile)
	if err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel), true
	}
	dbDir := dataDir
	if !strings.EqualFold(filepath.Base(filepath.Clean(dataDir)), "db_storage") {
		dbDir = filepath.Join(dataDir, "db_storage")
	}
	rel, err = filepath.Rel(dbDir, dbFile)
	if err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel), true
	}
	return "", false
}

func normalizeKeyPath(p string) string {
	return strings.TrimPrefix(strings.ToLower(strings.ReplaceAll(filepath.ToSlash(filepath.Clean(p)), "\\", "/")), "./")
}

func isPlainSQLite(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()

	head := make([]byte, 16)
	n, err := io.ReadFull(f, head)
	if err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return false, nil
		}
		return false, err
	}
	if n < 16 {
		return false, nil
	}
	return string(head) == "SQLite format 3\x00", nil
}

func queryRows(dbPath, query string) ([]map[string]interface{}, error) {
	dsn := fmt.Sprintf("file:%s?mode=ro&_query_only=1", dbPath)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	rows, err := db.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	raw := make([]interface{}, len(cols))
	dest := make([]interface{}, len(cols))
	for i := range raw {
		dest[i] = &raw[i]
	}

	out := make([]map[string]interface{}, 0)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		m := make(map[string]interface{}, len(cols))
		for i, c := range cols {
			v := raw[i]
			switch t := v.(type) {
			case []byte:
				cp := make([]byte, len(t))
				copy(cp, t)
				m[c] = cp
			default:
				m[c] = t
			}
		}
		out = append(out, m)
	}
	return out, nil
}

func toInt64(v interface{}) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case string:
		n := int64(0)
		fmt.Sscan(strings.TrimSpace(t), &n)
		return n
	default:
		return 0
	}
}

func toString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	default:
		return fmt.Sprint(v)
	}
}

func isReadableSQLite(path string) (bool, error) {
	plain, err := isPlainSQLite(path)
	if err != nil || !plain {
		return false, err
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_query_only=1", path)
	db, err := sql.Open("sqlite3", dsn)
	if err != nil {
		return false, err
	}
	defer db.Close()
	row := db.QueryRow(`SELECT name FROM sqlite_master LIMIT 1`)
	var name string
	if err := row.Scan(&name); err != nil {
		// sqlite_master 为空时也视为可读
		if strings.Contains(strings.ToLower(err.Error()), "no rows") {
			return true, nil
		}
		return false, err
	}
	return true, nil
}

func fileMTimeNS(path string) int64 {
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return st.ModTime().UnixNano()
}

func decodeHexKey(hexKey string) ([]byte, error) {
	b, err := hex.DecodeString(strings.TrimSpace(hexKey))
	if err != nil {
		return nil, err
	}
	if len(b) != 32 {
		return nil, fmt.Errorf("invalid key length: %d", len(b))
	}
	return b, nil
}

const (
	walHeaderSize = 32
	walFrameHdr   = 24
	pageSize      = 4096
	reserveSize   = 80
	saltSize      = 16
)

func applyWAL(walPath, outPath string, encKey []byte) error {
	data, err := os.ReadFile(walPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(data) <= walHeaderSize {
		return nil
	}
	s1 := binary.BigEndian.Uint32(data[16:20])
	s2 := binary.BigEndian.Uint32(data[20:24])
	frameSize := walFrameHdr + pageSize
	frames := data[walHeaderSize:]

	dbf, err := os.OpenFile(outPath, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer dbf.Close()

	for pos := 0; pos+frameSize <= len(frames); pos += frameSize {
		fh := frames[pos : pos+walFrameHdr]
		pg := binary.BigEndian.Uint32(fh[0:4])
		if pg == 0 || pg > 1_000_000 {
			continue
		}
		fs1 := binary.BigEndian.Uint32(fh[8:12])
		fs2 := binary.BigEndian.Uint32(fh[12:16])
		if fs1 != s1 || fs2 != s2 {
			continue
		}
		pageBuf := frames[pos+walFrameHdr : pos+frameSize]
		dec, err := decryptWALPage(encKey, pageBuf, pg)
		if err != nil {
			return err
		}
		off := int64(pg-1) * int64(pageSize)
		if _, err := dbf.WriteAt(dec, off); err != nil {
			return err
		}
	}
	return nil
}

func decryptWALPage(key []byte, pageData []byte, pgno uint32) ([]byte, error) {
	// wx-cli 行为：WAL 中第一页按普通页路径解密（不走 salt/header 特殊逻辑）
	if pgno == 1 {
		pgno = 2
	}
	return decryptPageRaw(key, pageData, int(pgno))
}

func decryptPageRaw(key []byte, pageData []byte, pgno int) ([]byte, error) {
	if len(pageData) < pageSize || len(key) != 32 {
		return nil, fmt.Errorf("invalid page or key")
	}
	ivOffset := pageSize - reserveSize
	iv := pageData[ivOffset : ivOffset+16]
	out := make([]byte, pageSize)

	if pgno == 1 {
		enc := pageData[saltSize : pageSize-reserveSize]
		dec, err := aesCBCDecryptRaw(key, iv, enc)
		if err != nil {
			return nil, err
		}
		copy(out[:16], []byte("SQLite format 3\x00"))
		copy(out[16:pageSize-reserveSize], dec)
		return out, nil
	}
	enc := pageData[:pageSize-reserveSize]
	dec, err := aesCBCDecryptRaw(key, iv, enc)
	if err != nil {
		return nil, err
	}
	copy(out[:pageSize-reserveSize], dec)
	return out, nil
}

func aesCBCDecryptRaw(key, iv, data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%16 != 0 {
		return nil, fmt.Errorf("invalid cipher length: %d", len(data))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(data))
	copy(out, data)
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, out)
	return out, nil
}
