package wcdb

import (
	"testing"
	"time"

	"github.com/sjzar/chatlog/internal/model"
)

func TestSortSessionsStableUsesUsernameTieBreaker(t *testing.T) {
	ts := time.Unix(1780000000, 0)
	items := []*model.Session{
		{UserName: "z_room@chatroom", NOrder: int(ts.Unix()), NTime: ts},
		{UserName: "a_room@chatroom", NOrder: int(ts.Unix()), NTime: ts},
		{UserName: "middle@chatroom", NOrder: int(ts.Add(-time.Hour).Unix()), NTime: ts.Add(-time.Hour)},
	}

	sortSessionsStable(items)

	got := []string{items[0].UserName, items[1].UserName, items[2].UserName}
	want := []string{"a_room@chatroom", "z_room@chatroom", "middle@chatroom"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sorted usernames = %#v, want %#v", got, want)
		}
	}
}
