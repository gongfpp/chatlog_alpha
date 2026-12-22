package database

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/chatlog/messagehook"
	"github.com/sjzar/chatlog/internal/model"
	"github.com/sjzar/chatlog/internal/wechatdb"
	"github.com/sjzar/chatlog/internal/wechatdb/wcdbapi"
)

const (
	StateInit = iota
	StateDecrypting
	StateReady
	StateError
)

type Service struct {
	State      int
	StateMsg   string
	conf       Config
	db         *wechatdb.DB
	hookSvc    *messagehook.Service
	hookCancel context.CancelFunc
	notifierMu sync.RWMutex
	notifier   func(messagehook.Event)

	queryRecorderMu sync.Mutex
	queryRecorder   *queryRecorder
}

type Config interface {
	GetWorkDir() string
	GetDataDir() string
	GetHTTPAddr() string
	GetDataKey() string
	GetPlatform() string
	GetVersion() int
	GetMessageHook() *conf.MessageHook
	GetSemanticConfig() *conf.SemanticConfig
	GetWalEnabled() bool
}

func NewService(conf Config) *Service {
	return &Service{
		conf:          conf,
		queryRecorder: newQueryRecorder(defaultQuerySlowThreshold, defaultQueryRecordLimit),
	}
}

func (s *Service) Start() error {
	dbPath := s.conf.GetWorkDir()
	platform := s.conf.GetPlatform()
	version := s.conf.GetVersion()
	if (platform == "darwin" || platform == "windows") && version == 4 {
		// v4 使用内置 wcdb_api 兼容查询链路，直接面向原始 db_storage。
		dbPath = s.conf.GetDataDir()
	}
	db, err := wechatdb.New(dbPath, platform, version, s.conf.GetWalEnabled(), s.conf.GetDataKey())
	if err != nil {
		return err
	}
	s.SetReady()
	s.db = db
	s.initMessageHook()
	return nil
}

func (s *Service) Stop() error {
	if s.db != nil {
		s.db.Close()
	}
	s.SetInit()
	s.db = nil
	if s.hookCancel != nil {
		s.hookCancel()
		s.hookCancel = nil
	}
	s.hookSvc = nil
	return nil
}

func (s *Service) SetInit() {
	s.State = StateInit
}

func (s *Service) SetDecrypting() {
	s.State = StateDecrypting
}

func (s *Service) SetReady() {
	s.State = StateReady
}

func (s *Service) SetError(msg string) {
	s.State = StateError
	s.StateMsg = msg
}

func (s *Service) GetDB() *wechatdb.DB {
	return s.db
}

func (s *Service) GetMessages(start, end time.Time, talker string, sender string, keyword string, limit, offset int) ([]*model.Message, error) {
	started := time.Now()
	messages, err := s.db.GetMessages(start, end, talker, sender, keyword, limit, offset)
	s.recordDatabaseRead(started, QueryObservation{
		Operation:       "GetMessages",
		Talker:          talker,
		TalkerCount:     countCSV(talker),
		Sender:          sender,
		Keyword:         keyword,
		WindowStart:     formatObservationTime(start),
		WindowEnd:       formatObservationTime(end),
		Limit:           limit,
		Offset:          offset,
		Rows:            len(messages),
		ScannedMessages: int64(len(messages)),
	}, err)
	return messages, err
}

func (s *Service) GetMessageStats(start, end time.Time, talker string) (*wcdbapi.MessageStats, error) {
	started := time.Now()
	if s == nil || s.db == nil {
		err := fmt.Errorf("database not ready")
		s.recordDatabaseRead(started, QueryObservation{Operation: "GetMessageStats", Talker: talker, TalkerCount: countCSV(talker), WindowStart: formatObservationTime(start), WindowEnd: formatObservationTime(end)}, err)
		return nil, err
	}
	stats, err := s.db.GetMessageStats(start, end, talker)
	scanned := int64(0)
	rows := 0
	if stats != nil {
		scanned = stats.Total
		rows = 1
	}
	s.recordDatabaseRead(started, QueryObservation{
		Operation:       "GetMessageStats",
		Talker:          talker,
		TalkerCount:     countCSV(talker),
		WindowStart:     formatObservationTime(start),
		WindowEnd:       formatObservationTime(end),
		Rows:            rows,
		ScannedMessages: scanned,
	}, err)
	return stats, err
}

func (s *Service) GetMessageStatsForTalkers(start, end time.Time, talkers []string) (map[string]*wcdbapi.MessageStats, error) {
	started := time.Now()
	if s == nil || s.db == nil {
		err := fmt.Errorf("database not ready")
		s.recordDatabaseRead(started, QueryObservation{Operation: "GetMessageStatsForTalkers", TalkerCount: len(talkers), WindowStart: formatObservationTime(start), WindowEnd: formatObservationTime(end)}, err)
		return nil, err
	}
	stats, err := s.db.GetMessageStatsForTalkers(start, end, talkers)
	scanned := int64(0)
	for _, item := range stats {
		if item != nil {
			scanned += item.Total
		}
	}
	s.recordDatabaseRead(started, QueryObservation{
		Operation:       "GetMessageStatsForTalkers",
		TalkerCount:     len(talkers),
		WindowStart:     formatObservationTime(start),
		WindowEnd:       formatObservationTime(end),
		Rows:            len(stats),
		ScannedMessages: scanned,
	}, err)
	return stats, err
}

func (s *Service) GetDailyMessageCountsForTalkers(start, end time.Time, talkers []string) ([]wcdbapi.DailyMessageCount, error) {
	started := time.Now()
	if s == nil || s.db == nil {
		err := fmt.Errorf("database not ready")
		s.recordDatabaseRead(started, QueryObservation{Operation: "GetDailyMessageCountsForTalkers", TalkerCount: len(talkers), WindowStart: formatObservationTime(start), WindowEnd: formatObservationTime(end)}, err)
		return nil, err
	}
	counts, err := s.db.GetDailyMessageCountsForTalkers(start, end, talkers)
	scanned := int64(0)
	for _, item := range counts {
		scanned += item.Count
	}
	s.recordDatabaseRead(started, QueryObservation{
		Operation:       "GetDailyMessageCountsForTalkers",
		TalkerCount:     len(talkers),
		WindowStart:     formatObservationTime(start),
		WindowEnd:       formatObservationTime(end),
		Rows:            len(counts),
		ScannedMessages: scanned,
	}, err)
	return counts, err
}

func (s *Service) GetMessage(talker string, seq int64) (*model.Message, error) {
	started := time.Now()
	msg, err := s.db.GetMessage(talker, seq)
	rows := 0
	if msg != nil {
		rows = 1
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetMessage", Talker: talker, TalkerCount: countCSV(talker), Rows: rows, ScannedMessages: int64(rows)}, err)
	return msg, err
}

func (s *Service) GetContacts(key string, limit, offset int) (*wechatdb.GetContactsResp, error) {
	started := time.Now()
	resp, err := s.db.GetContacts(key, limit, offset)
	rows := 0
	if resp != nil {
		rows = len(resp.Items)
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetContacts", Keyword: key, Limit: limit, Offset: offset, Rows: rows}, err)
	return resp, err
}

func (s *Service) GetContact(key string) (*model.Contact, error) {
	started := time.Now()
	contact, err := s.db.GetContact(key)
	rows := 0
	if contact != nil {
		rows = 1
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetContact", Keyword: key, Rows: rows}, err)
	return contact, err
}

func (s *Service) GetChatRooms(key string, limit, offset int) (*wechatdb.GetChatRoomsResp, error) {
	started := time.Now()
	resp, err := s.db.GetChatRooms(key, limit, offset)
	rows := 0
	if resp != nil {
		rows = len(resp.Items)
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetChatRooms", Keyword: key, Limit: limit, Offset: offset, Rows: rows}, err)
	return resp, err
}

func (s *Service) GetChatRoom(key string) (*model.ChatRoom, error) {
	started := time.Now()
	room, err := s.db.GetChatRoom(key)
	rows := 0
	if room != nil {
		rows = 1
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetChatRoom", Keyword: key, Rows: rows}, err)
	return room, err
}

// GetSession retrieves session information
func (s *Service) GetSessions(key string, limit, offset int) (*wechatdb.GetSessionsResp, error) {
	started := time.Now()
	if s == nil || s.db == nil {
		err := fmt.Errorf("database not ready")
		s.recordDatabaseRead(started, QueryObservation{Operation: "GetSessions", Keyword: key, Limit: limit, Offset: offset}, err)
		return nil, err
	}
	resp, err := s.db.GetSessions(key, limit, offset)
	rows := 0
	if resp != nil {
		rows = len(resp.Items)
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetSessions", Keyword: key, Limit: limit, Offset: offset, Rows: rows}, err)
	return resp, err
}

func (s *Service) GetMedia(_type string, key string) (*model.Media, error) {
	started := time.Now()
	media, err := s.db.GetMedia(_type, key)
	rows := 0
	if media != nil {
		rows = 1
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetMedia:" + _type, Keyword: key, Rows: rows}, err)
	return media, err
}

func (s *Service) GetDecryptedDBs() (map[string][]string, error) {
	if s.db == nil {
		return nil, nil
	}
	return s.db.GetDBs()
}

func (s *Service) GetTables(group, file string) ([]string, error) {
	started := time.Now()
	if s.db == nil {
		return nil, nil
	}
	tables, err := s.db.GetTables(group, file)
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetTables", Query: group + "/" + file, Rows: len(tables)}, err)
	return tables, err
}

func (s *Service) GetTableData(group, file, table string, limit, offset int, keyword string) ([]map[string]interface{}, error) {
	started := time.Now()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.GetTableData(group, file, table, limit, offset, keyword)
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetTableData", Query: group + "/" + file + "/" + table, Keyword: keyword, Limit: limit, Offset: offset, Rows: len(rows)}, err)
	return rows, err
}

func (s *Service) ExecuteSQL(group, file, query string) ([]map[string]interface{}, error) {
	started := time.Now()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.ExecuteSQL(group, file, query)
	s.recordDatabaseRead(started, QueryObservation{Operation: "ExecuteSQL", Query: query, Rows: len(rows)}, err)
	return rows, err
}

func (s *Service) SearchAll(keyword string, limit int, deep bool) ([]map[string]interface{}, error) {
	started := time.Now()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.SearchAll(keyword, limit, deep)
	op := "SearchAll"
	if deep {
		op = "SearchAllDeep"
	}
	s.recordDatabaseRead(started, QueryObservation{Operation: op, Keyword: keyword, Limit: limit, Rows: len(rows)}, err)
	return rows, err
}

func (s *Service) initMessageHook() error {
	if s.db == nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.hookCancel = cancel
	s.hookSvc = messagehook.New(s.conf, s.db, s.emitHookEvent)
	go s.hookSvc.Run(ctx)
	log.Info().Msg("message hook service started")
	return nil
}

// Close closes the database connection
func (s *Service) Close() {
	// Add cleanup code if needed
	s.db.Close()
	if s.hookCancel != nil {
		s.hookCancel()
		s.hookCancel = nil
	}
}

func (s *Service) SetMessageHookNotifier(fn func(messagehook.Event)) {
	s.notifierMu.Lock()
	defer s.notifierMu.Unlock()
	s.notifier = fn
}

// RefreshMessageHookClassifier 强制 messagehook 服务在下次扫描前重建重要性分类器。
// 配置变更（HTTP 接口）后应调用一次，以便新规则立即生效。
func (s *Service) RefreshMessageHookClassifier() {
	if s.hookSvc != nil {
		s.hookSvc.RefreshClassifier()
	}
}

func (s *Service) emitHookEvent(evt messagehook.Event) {
	s.notifierMu.RLock()
	defer s.notifierMu.RUnlock()
	if s.notifier != nil {
		s.notifier(evt)
	}
}

// GetSNSTimeline 获取朋友圈时间线数据
func (s *Service) GetSNSTimeline(username string, limit, offset int) ([]map[string]interface{}, error) {
	started := time.Now()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.GetSNSTimeline(username, limit, offset)
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetSNSTimeline", Talker: username, TalkerCount: countCSV(username), Limit: limit, Offset: offset, Rows: len(rows)}, err)
	return rows, err
}

// GetSNSCount 获取朋友圈数量统计
func (s *Service) GetSNSCount(username string) (int, error) {
	started := time.Now()
	if s.db == nil {
		return 0, nil
	}
	count, err := s.db.GetSNSCount(username)
	s.recordDatabaseRead(started, QueryObservation{Operation: "GetSNSCount", Talker: username, TalkerCount: countCSV(username), Rows: 1, ScannedMessages: int64(count)}, err)
	return count, err
}

func (s *Service) QueryObservability() QueryObservabilitySnapshot {
	if s == nil {
		return QueryObservabilitySnapshot{}
	}
	return s.ensureQueryRecorder().Snapshot()
}

func (s *Service) ClearQueryObservability() int {
	if s == nil {
		return 0
	}
	return s.ensureQueryRecorder().Reset()
}

func (s *Service) recordDatabaseRead(started time.Time, obs QueryObservation, err error) {
	if s == nil {
		return
	}
	s.ensureQueryRecorder().Record(started, obs, err)
}

func (s *Service) ensureQueryRecorder() *queryRecorder {
	s.queryRecorderMu.Lock()
	defer s.queryRecorderMu.Unlock()
	if s.queryRecorder == nil {
		s.queryRecorder = newQueryRecorder(defaultQuerySlowThreshold, defaultQueryRecordLimit)
	}
	return s.queryRecorder
}
