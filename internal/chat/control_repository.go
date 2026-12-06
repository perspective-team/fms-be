package chat

import (
	"context"
	"fmt"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// allTarget is the broadcast target of every unit with a tablet (the id of `broadcast:all`).
const allTarget = "all"

// listConversations is listConversations (chat.repository.ts:38).
func listConversations(ctx context.Context, db dbgen.DBTX) ([]ConversationDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).ChatConversationList(ctx)
	if err != nil {
		return nil, fmt.Errorf("chat: list conversations: %w", err)
	}
	out := make([]ConversationDTO, 0, len(rows))
	for _, r := range rows {
		d := ConversationDTO{
			ID: r.ID, Kind: r.Kind, UnitID: r.UnitID, FleetID: r.FleetID, Title: r.Title,
			LastBody: r.LastBody, LastSenderKind: r.LastSenderKind, Unread: int(r.Unread),
		}
		if r.LastMessageAt != nil {
			t := jsjson.Time(*r.LastMessageAt)
			d.LastMessageAt = &t
		}
		out = append(out, d)
	}
	return out, nil
}

// broadcastTargets is broadcastTargets (chat.repository.ts:134): the units a broadcast reaches, in the order the
// database returns them (the old queries have no ORDER BY).
func broadcastTargets(ctx context.Context, db dbgen.DBTX, target string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	var (
		ids []string
		err error
	)
	if target == allTarget {
		ids, err = q.ChatBroadcastTargetsAll(ctx)
	} else {
		ids, err = q.ChatBroadcastTargetsFleet(ctx, &target)
	}
	if err != nil {
		return nil, fmt.Errorf("chat: broadcast targets %s: %w", target, err)
	}
	return ids, nil
}
