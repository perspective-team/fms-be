package chat

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// newMessage is the argument of insertMessage (chat.repository.ts:84).
type newMessage struct {
	ConversationID string
	SenderKind     string
	SenderUserID   *string
	SenderUnitID   *string
	OperatorID     *string
	Body           string
	QuickCode      *string
	At             time.Time
	ClientID       *string
}

func conversationExists(ctx context.Context, db dbgen.DBTX, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	_, err := dbgen.New(db).ChatConversationExists(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("chat: conversation %s: %w", id, err)
	}
	return true, nil
}

// insertMessage stores a message and returns it with created = true. A client id that is already stored in the
// conversation returns the stored message with created = false and changes nothing (insertMessage, chat.repository.ts:81).
// db is a transaction: the message and last_message_at go together.
func insertMessage(ctx context.Context, db dbgen.DBTX, m newMessage) (MessageDTO, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	meta, err := jsjson.Marshal(struct {
		OperatorID *string `json:"operatorId"`
	}{m.OperatorID})
	if err != nil {
		return MessageDTO{}, false, fmt.Errorf("chat: meta: %w", err)
	}
	id, err := q.ChatInsertMessage(ctx, dbgen.ChatInsertMessageParams{
		ConversationID: m.ConversationID, SenderKind: m.SenderKind, SenderUserID: m.SenderUserID, SenderUnitID: m.SenderUnitID,
		Body: m.Body, QuickCode: m.QuickCode, CreatedAt: m.At, Meta: meta, ClientID: m.ClientID,
	})
	created := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return MessageDTO{}, false, fmt.Errorf("chat: insert message: %w", err)
	}
	var row dbgen.ChatMessageByIDRow
	if created {
		if err := q.ChatTouchConversation(ctx, dbgen.ChatTouchConversationParams{At: m.At, ID: m.ConversationID}); err != nil {
			return MessageDTO{}, false, fmt.Errorf("chat: touch conversation: %w", err)
		}
		row, err = q.ChatMessageByID(ctx, id)
	} else {
		var byClient dbgen.ChatMessageByClientIDRow
		byClient, err = q.ChatMessageByClientID(ctx, dbgen.ChatMessageByClientIDParams{ConversationID: m.ConversationID, ClientID: m.ClientID})
		row = dbgen.ChatMessageByIDRow(byClient)
	}
	if err != nil { // also "no row": the old code threw 'Pesan gagal disimpan'
		return MessageDTO{}, false, fmt.Errorf("chat: message not saved: %w", err)
	}
	return toDTO(row), created, nil
}

func messageSent(ctx context.Context, db dbgen.DBTX, conversationID, clientID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	sent, err := dbgen.New(db).ChatMessageSent(ctx, dbgen.ChatMessageSentParams{ConversationID: conversationID, ClientID: clientID})
	if err != nil {
		return false, fmt.Errorf("chat: message sent: %w", err)
	}
	return sent, nil
}

// listMessages returns the latest `limit` messages of a conversation, oldest first.
func listMessages(ctx context.Context, db dbgen.DBTX, conversationID string, limit int) ([]MessageDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).ChatListMessages(ctx, dbgen.ChatListMessagesParams{
		ConversationID: conversationID,
		RowLimit:       int32(min(max(limit, 0), math.MaxInt32)), //nolint:gosec // G115: clamped to the int32 range
	})
	if err != nil {
		return nil, fmt.Errorf("chat: list %s: %w", conversationID, err)
	}
	out := make([]MessageDTO, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDTO(dbgen.ChatMessageByIDRow(r)))
	}
	slices.Reverse(out)
	return out, nil
}

// markRead sets read_at on the unread messages of the other side and returns their ids.
func markRead(ctx context.Context, db dbgen.DBTX, conversationID, fromKind string, at time.Time) ([]int64, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ids, err := dbgen.New(db).ChatMarkRead(ctx, dbgen.ChatMarkReadParams{At: at, ConversationID: conversationID, FromKind: fromKind})
	if err != nil {
		return nil, fmt.Errorf("chat: mark read %s: %w", conversationID, err)
	}
	return ids, nil
}

// toDTO is toDto: the sender name is `coalesce(u.full_name, o.full_name)`.
func toDTO(r dbgen.ChatMessageByIDRow) MessageDTO {
	name := r.UserName
	if name == nil {
		name = r.OperatorName
	}
	d := MessageDTO{
		ID: r.ID, ConversationID: r.ConversationID, SenderKind: r.SenderKind, SenderUserID: r.SenderUserID,
		SenderUnitID: r.SenderUnitID, SenderName: name, Body: r.Body, QuickCode: r.QuickCode,
		CreatedAt: jsjson.Time(r.CreatedAt),
	}
	if r.ReadAt != nil {
		t := jsjson.Time(*r.ReadAt)
		d.ReadAt = &t
	}
	return d
}
