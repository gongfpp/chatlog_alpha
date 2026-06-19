package semantic

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/sjzar/chatlog/internal/chatlog/conf"
	"github.com/sjzar/chatlog/internal/model"
	"github.com/sjzar/chatlog/internal/wechatdb"
	"github.com/sjzar/chatlog/internal/wechatdb/wcdbapi"
)

func TestShouldRecordIncrementalErrorSuppressesPauseCancellation(t *testing.T) {
	if shouldRecordIncrementalError(true, context.Canceled) {
		t.Fatal("pause cancellation should not be recorded as an incremental error")
	}
	if !shouldRecordIncrementalError(false, context.Canceled) {
		t.Fatal("non-paused cancellation should still be recorded")
	}
	if !shouldRecordIncrementalError(true, errors.New("model failed")) {
		t.Fatal("real errors should still be recorded while paused")
	}
}

func TestSummarizeOllamaUsesSummarySafeGenerationOptions(t *testing.T) {
	var got struct {
		Think   *bool `json:"think"`
		Options struct {
			NumPredict int `json:"num_predict"`
		} `json:"options"`
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat" {
			t.Fatalf("path = %q, want /api/chat", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"message": map[string]any{"content": "summary ok"},
		})
	}))
	defer ts.Close()

	m := &Manager{
		conf: managerTestConfigProvider{semantic: conf.SemanticConfig{
			Enabled:         true,
			ChatProvider:    conf.ProviderOllama,
			OllamaBaseURL:   ts.URL,
			ChatModel:       "qwen3:8b",
			ChatThinking:    true,
			ChatMaxTokens:   4096,
			ChatTemperature: 0.3,
		}},
		client: NewClient(),
	}
	answer, err := m.Summarize(context.Background(), "title", `{"messages":["hello"]}`)
	if err != nil {
		t.Fatalf("Summarize returned error: %v", err)
	}
	if answer != "summary ok" {
		t.Fatalf("answer = %q, want summary ok", answer)
	}
	if got.Think == nil {
		t.Fatal("summary ollama payload omitted think flag")
	}
	if *got.Think {
		t.Fatal("summary ollama payload think = true, want false")
	}
	if got.Options.NumPredict <= 0 || got.Options.NumPredict > 768 {
		t.Fatalf("summary num_predict = %d, want capped <= 768", got.Options.NumPredict)
	}
}

func TestSelectTopGroupTalkersOrdersByMessageVolumeAndLimits(t *testing.T) {
	sessions := []*model.Session{
		{UserName: "friend"},
		{UserName: "room-low@chatroom"},
		{UserName: "room-high@chatroom"},
		{UserName: "room-zero@chatroom"},
		{UserName: "room-mid@chatroom"},
	}
	stats := map[string]*wcdbapi.MessageStats{
		"friend":             {Total: 999},
		"room-low@chatroom":  {Total: 5},
		"room-high@chatroom": {Total: 20},
		"room-zero@chatroom": {Total: 0},
		"room-mid@chatroom":  {Total: 10},
	}

	got := SelectTopGroupTalkers(sessions, stats, 2)
	want := []string{"room-high@chatroom", "room-mid@chatroom"}
	if len(got) != len(want) {
		t.Fatalf("SelectTopGroupTalkers len = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SelectTopGroupTalkers[%d] = %q, want %q; all=%#v", i, got[i], want[i], got)
		}
	}
}

func TestCollectEntityRecordsScopesChatroomsAndMembers(t *testing.T) {
	m := &Manager{db: entityScopeDBSource{
		contacts: []*model.Contact{{UserName: "wxid_contact", NickName: "Contact"}},
		rooms: []*model.ChatRoom{
			{
				Name:     "room-a@chatroom",
				NickName: "Room A",
				Users:    []model.ChatRoomUser{{UserName: "wxid_a", DisplayName: "Alice"}},
				User2DisplayName: map[string]string{
					"wxid_a": "Alice",
				},
			},
			{
				Name:     "room-b@chatroom",
				NickName: "Room B",
				Users:    []model.ChatRoomUser{{UserName: "wxid_b", DisplayName: "Bob"}},
				User2DisplayName: map[string]string{
					"wxid_b": "Bob",
				},
			},
		},
	}}

	records, err := m.collectEntityRecords([]string{"room-a@chatroom"})
	if err != nil {
		t.Fatalf("collectEntityRecords returned error: %v", err)
	}
	if !hasEntityRecord(records, "contact", "wxid_contact", "") {
		t.Fatalf("contact entity missing: %#v", records)
	}
	if !hasEntityRecord(records, "chatroom", "room-a@chatroom", "") {
		t.Fatalf("scoped room entity missing: %#v", records)
	}
	if !hasEntityRecord(records, "room_member", "wxid_a", "room-a@chatroom") {
		t.Fatalf("scoped room member missing: %#v", records)
	}
	if hasEntityRecord(records, "chatroom", "room-b@chatroom", "") {
		t.Fatalf("out-of-scope room entity included: %#v", records)
	}
	if hasEntityRecord(records, "room_member", "wxid_b", "room-b@chatroom") {
		t.Fatalf("out-of-scope room member included: %#v", records)
	}
}

func hasEntityRecord(records []entityRecord, kind, username, scope string) bool {
	for _, rec := range records {
		if rec.Kind == kind && rec.Username == username && rec.ScopeTalker == scope {
			return true
		}
	}
	return false
}

type entityScopeDBSource struct {
	contacts []*model.Contact
	rooms    []*model.ChatRoom
}

type managerTestConfigProvider struct {
	semantic conf.SemanticConfig
}

func (p managerTestConfigProvider) GetWorkDir() string { return "" }

func (p managerTestConfigProvider) GetSemanticConfig() *conf.SemanticConfig {
	cfg := p.semantic
	return &cfg
}

func (f entityScopeDBSource) GetSessions(key string, limit, offset int) (*wechatdb.GetSessionsResp, error) {
	return &wechatdb.GetSessionsResp{}, nil
}

func (f entityScopeDBSource) GetContacts(key string, limit, offset int) (*wechatdb.GetContactsResp, error) {
	return &wechatdb.GetContactsResp{Items: f.contacts}, nil
}

func (f entityScopeDBSource) GetChatRooms(key string, limit, offset int) (*wechatdb.GetChatRoomsResp, error) {
	return &wechatdb.GetChatRoomsResp{Items: f.rooms}, nil
}

func (f entityScopeDBSource) GetMessages(start, end time.Time, talker string, sender string, keyword string, limit, offset int) ([]*model.Message, error) {
	return nil, nil
}

func (f entityScopeDBSource) GetContact(key string) (*model.Contact, error) {
	return nil, nil
}

func (f entityScopeDBSource) GetChatRoom(key string) (*model.ChatRoom, error) {
	return nil, nil
}
