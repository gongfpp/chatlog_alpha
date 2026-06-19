package wcdbapi

import (
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestOpenAccountUsesAllKeysWhenDataKeyEmpty(t *testing.T) {
	accountDir := t.TempDir()
	sessionDir := filepath.Join(accountDir, "db_storage", "session")
	if err := os.MkdirAll(sessionDir, 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	sessionDB := filepath.Join(sessionDir, "session.db")
	if err := os.WriteFile(sessionDB, []byte("stub"), 0o644); err != nil {
		t.Fatalf("WriteFile(session.db) error = %v", err)
	}

	key := strings.Repeat("a", 64)
	allKeys := `{"session/session.db":{"enc_key":"` + key + `"}}`
	if err := os.WriteFile(filepath.Join(accountDir, "all_keys.json"), []byte(allKeys), 0o600); err != nil {
		t.Fatalf("WriteFile(all_keys.json) error = %v", err)
	}

	client, err := NewClient(accountDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	if err := client.OpenAccount(sessionDB, ""); err != nil {
		t.Fatalf("OpenAccount() error = %v", err)
	}
}

func TestGetMessageStatsInRangeAggregatesMessageTables(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}

	dbPath := filepath.Join(messageDir, "message_0.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chat := "12345@chatroom"
	table := "Msg_" + md5Hex(chat)
	schema := `
CREATE TABLE Name2Id(user_name TEXT);
INSERT INTO Name2Id(rowid, user_name) VALUES (1, 'alice'), (2, 'bob');
CREATE TABLE ` + quoteIdent(table) + `(
	local_id INTEGER PRIMARY KEY AUTOINCREMENT,
	server_id INTEGER,
	local_type INTEGER,
	sort_seq INTEGER,
	real_sender_id INTEGER,
	create_time INTEGER,
	status INTEGER,
	message_content TEXT,
	packed_info_data BLOB
);
INSERT INTO ` + quoteIdent(table) + `(server_id, local_type, sort_seq, real_sender_id, create_time, status, message_content)
VALUES
	(10, 1, 1001, 1, 1700000000, 4, 'alice:
hello'),
	(11, 3, 1002, 2, 1700003600, 2, 'bob:
photo'),
	(12, 1, 1003, 1, 1700090000, 4, 'alice:
next day');
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	stats, err := client.GetMessageStatsInRange(chat, 1699999900, 1700007200)
	if err != nil {
		t.Fatalf("GetMessageStatsInRange() error = %v", err)
	}
	if stats.Total != 2 {
		t.Fatalf("Total = %d, want 2", stats.Total)
	}
	if stats.SentCount != 1 || stats.ReceivedCount != 1 {
		t.Fatalf("sent/received = %d/%d, want 1/1", stats.SentCount, stats.ReceivedCount)
	}
	if stats.ActiveDays != 1 {
		t.Fatalf("ActiveDays = %d, want 1", stats.ActiveDays)
	}
	if stats.ActiveSenders != 2 {
		t.Fatalf("ActiveSenders = %d, want 2", stats.ActiveSenders)
	}
	if len(stats.ActiveSenderIDs) != 2 || stats.ActiveSenderIDs[0] != "alice" || stats.ActiveSenderIDs[1] != "bob" {
		t.Fatalf("ActiveSenderIDs = %#v, want alice and bob", stats.ActiveSenderIDs)
	}
	if stats.FirstMessageTime != 1700000000 || stats.LastMessageTime != 1700003600 {
		t.Fatalf("first/last = %d/%d, want 1700000000/1700003600", stats.FirstMessageTime, stats.LastMessageTime)
	}
	if got := stats.ByType[1]; got != 1 {
		t.Fatalf("ByType[1] = %d, want 1", got)
	}
	if got := stats.ByType[3]; got != 1 {
		t.Fatalf("ByType[3] = %d, want 1", got)
	}
	var hourTotal int64
	for _, n := range stats.ByHour {
		hourTotal += n
	}
	if hourTotal != 2 {
		t.Fatalf("sum(ByHour) = %d, want 2", hourTotal)
	}
	if len(stats.TopSenders) != 2 || stats.TopSenders[0].Sender != "alice" || stats.TopSenders[0].Count != 1 {
		t.Fatalf("TopSenders = %#v, want alice and bob counts", stats.TopSenders)
	}
}

func TestGetMessageStatsForTalkersInRangeAggregatesMultipleTalkers(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}

	dbPath := filepath.Join(messageDir, "message_0.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chatA := "room-a@chatroom"
	chatB := "room-b@chatroom"
	tableA := "Msg_" + md5Hex(chatA)
	tableB := "Msg_" + md5Hex(chatB)
	schema := `
CREATE TABLE Name2Id(user_name TEXT);
INSERT INTO Name2Id(rowid, user_name) VALUES (1, 'alice'), (2, 'bob'), (3, 'carol');
CREATE TABLE ` + quoteIdent(tableA) + `(
	local_id INTEGER PRIMARY KEY AUTOINCREMENT,
	server_id INTEGER,
	local_type INTEGER,
	sort_seq INTEGER,
	real_sender_id INTEGER,
	create_time INTEGER,
	status INTEGER,
	message_content TEXT,
	packed_info_data BLOB
);
CREATE TABLE ` + quoteIdent(tableB) + `(
	local_id INTEGER PRIMARY KEY AUTOINCREMENT,
	server_id INTEGER,
	local_type INTEGER,
	sort_seq INTEGER,
	real_sender_id INTEGER,
	create_time INTEGER,
	status INTEGER,
	message_content TEXT,
	packed_info_data BLOB
);
INSERT INTO ` + quoteIdent(tableA) + `(server_id, local_type, sort_seq, real_sender_id, create_time, status, message_content)
VALUES
	(10, 1, 1001, 1, 1700000000, 4, 'alice:
hello'),
	(11, 1, 1002, 2, 1700000100, 2, 'bob:
sent');
INSERT INTO ` + quoteIdent(tableB) + `(server_id, local_type, sort_seq, real_sender_id, create_time, status, message_content)
VALUES
	(20, 3, 2001, 3, 1700000200, 4, 'carol:
photo'),
	(21, 1, 2002, 1, 1700090000, 4, 'alice:
next day');
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}

	statsByTalker, err := client.GetMessageStatsForTalkersInRange([]string{chatA, chatB, chatA, ""}, 1699999900, 1700007200)
	if err != nil {
		t.Fatalf("GetMessageStatsForTalkersInRange() error = %v", err)
	}
	if len(statsByTalker) != 2 {
		t.Fatalf("len(statsByTalker) = %d, want 2", len(statsByTalker))
	}
	if got := statsByTalker[chatA].Total; got != 2 {
		t.Fatalf("stats[%s].Total = %d, want 2", chatA, got)
	}
	if got := statsByTalker[chatB].Total; got != 1 {
		t.Fatalf("stats[%s].Total = %d, want 1", chatB, got)
	}
	if statsByTalker[chatA].ActiveSenders != 2 || statsByTalker[chatB].ActiveSenders != 1 {
		t.Fatalf("active senders = %d/%d, want 2/1", statsByTalker[chatA].ActiveSenders, statsByTalker[chatB].ActiveSenders)
	}
	if statsByTalker[chatB].ActiveSenderIDs[0] != "carol" {
		t.Fatalf("stats[%s].ActiveSenderIDs = %#v, want carol", chatB, statsByTalker[chatB].ActiveSenderIDs)
	}
}

func TestGetMessagesInRangeFallsBackToMessageFTSV4(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chat := "room-fts@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES (10, 'alice'), (20, 'bob'), (30, '` + chat + `');
CREATE TABLE message_fts_v4_0(
	acontent TEXT,
	message_local_id INTEGER,
	sort_seq INTEGER,
	local_type INTEGER,
	session_id INTEGER,
	sender_id INTEGER,
	create_time INTEGER
);
INSERT INTO message_fts_v4_0(acontent, message_local_id, sort_seq, local_type, session_id, sender_id, create_time)
VALUES
	('old message', 1, 1699990000000, 1, 30, 10, 1699990000),
	('first relevant message', 2, 1700000000000, 1, 30, 10, 1700000000),
	('second relevant message', 3, 1700000100000, 1, 30, 20, 1700000100);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	rows, err := client.GetMessagesInRange(chat, 1699999900, 1700000200, 10, 0)
	if err != nil {
		t.Fatalf("GetMessagesInRange() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %#v", len(rows), rows)
	}
	if got := toString(rows[0]["message_content"]); got != "first relevant message" {
		t.Fatalf("first message_content = %q", got)
	}
	if got := toString(rows[0]["user_name"]); got != "alice" {
		t.Fatalf("first user_name = %q, want alice", got)
	}
	if got := toInt64(rows[1]["local_id"]); got != 3 {
		t.Fatalf("second local_id = %d, want 3", got)
	}
}

func TestGetMessageStatsInRangeFallsBackToMessageFTSV4(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chat := "room-stats@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES (10, 'alice'), (20, 'bob'), (30, '` + chat + `');
CREATE TABLE message_fts_v4_0(
	acontent TEXT,
	message_local_id INTEGER,
	sort_seq INTEGER,
	local_type INTEGER,
	session_id INTEGER,
	sender_id INTEGER,
	create_time INTEGER
);
INSERT INTO message_fts_v4_0(acontent, message_local_id, sort_seq, local_type, session_id, sender_id, create_time)
VALUES
	('first', 2, 1700000000000, 1, 30, 10, 1700000000),
	('second', 3, 1700003600000, 3, 30, 20, 1700003600);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	stats, err := client.GetMessageStatsInRange(chat, 1699999900, 1700007200)
	if err != nil {
		t.Fatalf("GetMessageStatsInRange() error = %v", err)
	}
	if stats.Total != 2 {
		t.Fatalf("Total = %d, want 2", stats.Total)
	}
	if stats.ReceivedCount != 2 {
		t.Fatalf("ReceivedCount = %d, want 2", stats.ReceivedCount)
	}
	if stats.ActiveSenders != 2 {
		t.Fatalf("ActiveSenders = %d, want 2", stats.ActiveSenders)
	}
	if stats.ByType[1] != 1 || stats.ByType[3] != 1 {
		t.Fatalf("ByType = %#v, want type 1 and 3", stats.ByType)
	}
	if stats.FirstMessageTime != 1700000000 || stats.LastMessageTime != 1700003600 {
		t.Fatalf("first/last = %d/%d", stats.FirstMessageTime, stats.LastMessageTime)
	}
}

func TestGetMessagesInRangeFallsBackToMessageFTSContentTable(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chat := "room-shadow@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES (10, 'alice'), (20, 'bob'), (30, '` + chat + `');
CREATE TABLE message_fts_v4_0_content(
	id INTEGER PRIMARY KEY,
	c0,
	c1,
	c2,
	c3,
	c4,
	c5,
	c6
);
INSERT INTO message_fts_v4_0_content(id, c0, c1, c2, c3, c4, c5, c6)
VALUES
	(1, 'outside range', 1, 1699990000000, 1, 30, 10, 1699990000),
	(2, 'shadow first', 2, 1700000000000, 1, 30, 10, 1700000000),
	(3, 'shadow second', 3, 1700000100000, 1, 30, 20, 1700000100);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	rows, err := client.GetMessagesInRange(chat, 1699999900, 1700000200, 10, 0)
	if err != nil {
		t.Fatalf("GetMessagesInRange() error = %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2: %#v", len(rows), rows)
	}
	if got := toString(rows[0]["message_content"]); got != "shadow first" {
		t.Fatalf("first message_content = %q", got)
	}
	if got := toString(rows[0]["user_name"]); got != "alice" {
		t.Fatalf("first user_name = %q, want alice", got)
	}
	if got := toInt64(rows[1]["local_id"]); got != 3 {
		t.Fatalf("second local_id = %d, want 3", got)
	}
}

func TestGetMessageStatsInRangeFallsBackToMessageFTSContentTable(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chat := "room-shadow-stats@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES (10, 'alice'), (20, 'bob'), (30, '` + chat + `');
CREATE TABLE message_fts_v4_0_content(
	id INTEGER PRIMARY KEY,
	c0,
	c1,
	c2,
	c3,
	c4,
	c5,
	c6
);
INSERT INTO message_fts_v4_0_content(id, c0, c1, c2, c3, c4, c5, c6)
VALUES
	(2, 'shadow first', 2, 1700000000000, 1, 30, 10, 1700000000),
	(3, 'shadow second', 3, 1700003600000, 3, 30, 20, 1700003600);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	stats, err := client.GetMessageStatsInRange(chat, 1699999900, 1700007200)
	if err != nil {
		t.Fatalf("GetMessageStatsInRange() error = %v", err)
	}
	if stats.Total != 2 {
		t.Fatalf("Total = %d, want 2", stats.Total)
	}
	if stats.ReceivedCount != 2 {
		t.Fatalf("ReceivedCount = %d, want 2", stats.ReceivedCount)
	}
	if stats.ActiveSenders != 2 {
		t.Fatalf("ActiveSenders = %d, want 2", stats.ActiveSenders)
	}
	if stats.ByType[1] != 1 || stats.ByType[3] != 1 {
		t.Fatalf("ByType = %#v, want type 1 and 3", stats.ByType)
	}
	if stats.FirstMessageTime != 1700000000 || stats.LastMessageTime != 1700003600 {
		t.Fatalf("first/last = %d/%d", stats.FirstMessageTime, stats.LastMessageTime)
	}
}

func TestAddMessageStatsFromFTSBatchAggregatesContentTableTalkers(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chatA := "room-batch-a@chatroom"
	chatB := "room-batch-b@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES
	(10, 'alice'),
	(20, 'bob'),
	(21, 'carol'),
	(30, '` + chatA + `'),
	(31, '` + chatB + `');
CREATE TABLE message_fts_v4_0_content(
	id INTEGER PRIMARY KEY,
	c0,
	c1,
	c2,
	c3,
	c4,
	c5,
	c6
);
INSERT INTO message_fts_v4_0_content(id, c0, c1, c2, c3, c4, c5, c6)
VALUES
	(1, 'outside range', 1, 1699990000000, 1, 30, 10, 1699990000),
	(2, 'a first', 2, 1700000000000, 1, 30, 10, 1700000000),
	(3, 'a second', 3, 1700003600000, 3, 30, 20, 1700003600),
	(4, 'b first', 4, 1700007200000, 1, 31, 21, 1700007200);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	targets := messageStatsTargets([]string{chatA, chatB})
	accs := map[string]*messageStatsAccumulator{
		chatA: newMessageStatsAccumulator(),
		chatB: newMessageStatsAccumulator(),
	}
	if err := client.addMessageStatsFromFTSBatch(dbPath, targets, 1699999900, 1700007200, accs); err != nil {
		t.Fatalf("addMessageStatsFromFTSBatch() error = %v", err)
	}

	statsA := finalizeMessageStats(accs[chatA])
	statsB := finalizeMessageStats(accs[chatB])
	if statsA.Total != 2 || statsB.Total != 1 {
		t.Fatalf("totals = %d/%d, want 2/1", statsA.Total, statsB.Total)
	}
	if statsA.ByType[1] != 1 || statsA.ByType[3] != 1 || statsB.ByType[1] != 1 {
		t.Fatalf("ByType A=%#v B=%#v, want A type 1+3 and B type 1", statsA.ByType, statsB.ByType)
	}
	hourA1 := int64(time.Unix(1700000000, 0).Local().Hour())
	hourA2 := int64(time.Unix(1700003600, 0).Local().Hour())
	hourB := int64(time.Unix(1700007200, 0).Local().Hour())
	if statsA.ByHour[hourA1] != 1 || statsA.ByHour[hourA2] != 1 || statsB.ByHour[hourB] != 1 {
		t.Fatalf("ByHour A=%#v B=%#v, want split local hours", statsA.ByHour, statsB.ByHour)
	}
	if statsA.ActiveSenders != 2 || statsB.ActiveSenders != 1 {
		t.Fatalf("ActiveSenders = %d/%d, want 2/1", statsA.ActiveSenders, statsB.ActiveSenders)
	}
	if statsA.FirstMessageTime != 1700000000 || statsA.LastMessageTime != 1700003600 {
		t.Fatalf("A first/last = %d/%d", statsA.FirstMessageTime, statsA.LastMessageTime)
	}
}

func TestGetDailyMessageCountsForTalkersInRangeAggregatesFTSContentTable(t *testing.T) {
	dataDir := t.TempDir()
	messageDir := filepath.Join(dataDir, "message")
	if err := os.MkdirAll(messageDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(messageDir) error = %v", err)
	}
	dbPath := filepath.Join(messageDir, "message_fts.db")
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		t.Fatalf("sql.Open() error = %v", err)
	}
	defer db.Close()

	chatA := "room-trend-a@chatroom"
	chatB := "room-trend-b@chatroom"
	schema := `
CREATE TABLE name2id(username TEXT PRIMARY KEY);
INSERT INTO name2id(rowid, username) VALUES
	(10, 'alice'),
	(20, 'bob'),
	(30, '` + chatA + `'),
	(31, '` + chatB + `');
CREATE TABLE message_fts_v4_0_content(
	id INTEGER PRIMARY KEY,
	c0,
	c1,
	c2,
	c3,
	c4,
	c5,
	c6
);
INSERT INTO message_fts_v4_0_content(id, c0, c1, c2, c3, c4, c5, c6)
VALUES
	(1, 'old', 1, 1699910000000, 1, 30, 10, 1699910000),
	(2, 'a first', 2, 1700000000000, 1, 30, 10, 1700000000),
	(3, 'a second', 3, 1700003600000, 1, 30, 20, 1700003600),
	(4, 'b next', 4, 1700090000000, 1, 31, 10, 1700090000);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("db.Exec(schema) error = %v", err)
	}

	client, err := NewClient(dataDir, "")
	if err != nil {
		t.Fatalf("NewClient() error = %v", err)
	}
	counts, err := client.GetDailyMessageCountsForTalkersInRange([]string{chatA, chatB}, 1699999900, 1700100000)
	if err != nil {
		t.Fatalf("GetDailyMessageCountsForTalkersInRange() error = %v", err)
	}
	byDate := map[string]int64{}
	for _, item := range counts {
		byDate[item.Date] = item.Count
	}
	dayA := time.Unix(1700000000, 0).Local().Format("2006-01-02")
	dayB := time.Unix(1700090000, 0).Local().Format("2006-01-02")
	if byDate[dayA] != 2 {
		t.Fatalf("count for %s = %d, want 2; all=%#v", dayA, byDate[dayA], counts)
	}
	if byDate[dayB] != 1 {
		t.Fatalf("count for %s = %d, want 1; all=%#v", dayB, byDate[dayB], counts)
	}
}

func TestRunDecryptionOnceSharesSameKey(t *testing.T) {
	client := &Client{}
	const workers = 5
	start := make(chan struct{})
	release := make(chan struct{})
	var calls int32
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			got, err := client.runDecryptionOnce("message/message_0.db", func() (string, error) {
				atomic.AddInt32(&calls, 1)
				<-release
				return "cached.db", nil
			})
			if err != nil {
				errs <- err
				return
			}
			if got != "cached.db" {
				errs <- &testError{msg: "unexpected path: " + got}
			}
		}()
	}

	close(start)
	waitForCount(t, &calls, 1)
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("decrypt calls before release = %d, want 1", got)
	}
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("worker error = %v", err)
		}
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("decrypt calls = %d, want 1", got)
	}
}

func TestRunDecryptionOnceAllowsDifferentKeysConcurrently(t *testing.T) {
	client := &Client{}
	startedA := make(chan struct{})
	startedB := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup

	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = client.runDecryptionOnce("message/message_0.db", func() (string, error) {
			close(startedA)
			<-release
			return "a.db", nil
		})
	}()
	go func() {
		defer wg.Done()
		_, _ = client.runDecryptionOnce("message/message_1.db", func() (string, error) {
			close(startedB)
			<-release
			return "b.db", nil
		})
	}()

	waitForClosed(t, startedA, "first decrypt did not start")
	waitForClosed(t, startedB, "second decrypt did not start concurrently")
	close(release)
	wg.Wait()
}

type testError struct {
	msg string
}

func (e *testError) Error() string { return e.msg }

func waitForCount(t *testing.T, n *int32, want int32) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if atomic.LoadInt32(n) >= want {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("count = %d, want at least %d", atomic.LoadInt32(n), want)
		case <-tick.C:
		}
	}
}

func waitForClosed(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

func md5Hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
