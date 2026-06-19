package semantic

import (
	"sort"
	"strings"

	"github.com/sjzar/chatlog/internal/model"
	"github.com/sjzar/chatlog/internal/wechatdb/wcdbapi"
)

func IsGroupTalker(talker string) bool {
	return strings.HasSuffix(strings.TrimSpace(talker), "@chatroom")
}

func GroupTalkersFromSessions(sessions []*model.Session) []string {
	out := make([]string, 0, len(sessions))
	seen := map[string]struct{}{}
	for _, sess := range sessions {
		if sess == nil {
			continue
		}
		talker := strings.TrimSpace(sess.UserName)
		if !IsGroupTalker(talker) {
			continue
		}
		if _, ok := seen[talker]; ok {
			continue
		}
		seen[talker] = struct{}{}
		out = append(out, talker)
	}
	return out
}

func SelectTopGroupTalkers(sessions []*model.Session, stats map[string]*wcdbapi.MessageStats, limit int) []string {
	if limit <= 0 {
		return nil
	}
	type rankedTalker struct {
		talker string
		total  int64
		order  int
	}
	items := make([]rankedTalker, 0, len(sessions))
	seen := map[string]struct{}{}
	for order, sess := range sessions {
		if sess == nil {
			continue
		}
		talker := strings.TrimSpace(sess.UserName)
		if !IsGroupTalker(talker) {
			continue
		}
		if _, ok := seen[talker]; ok {
			continue
		}
		seen[talker] = struct{}{}
		var total int64
		if st := stats[talker]; st != nil {
			total = st.Total
		}
		items = append(items, rankedTalker{talker: talker, total: total, order: order})
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].total == items[j].total {
			return items[i].order < items[j].order
		}
		return items[i].total > items[j].total
	})
	if len(items) > limit {
		items = items[:limit]
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		out = append(out, item.talker)
	}
	return out
}
