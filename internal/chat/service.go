package chat

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

const (
	// txTimeout bounds the insert transaction.
	txTimeout = 10 * time.Second
	// publishTimeout bounds the UI event publish.
	publishTimeout = 5 * time.Second
	// uiMessage is the UI event type of chat events.
	uiMessage = "message"
	// readKind is the kind of the "messages were read" event.
	readKind = "read"
)

// Service sends and reads the messages of the tablet side.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewService returns a Service on the pool and Redis.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb}
}

// SendFromOperator stores a message from the operator of unitID in the unit's conversation (sendFromOperator,
// chat.service.ts:58). Only a new message is published (ui:events, then ui:unit:<id>, same bytes); the same clientId again
// returns the stored message and publishes nothing. The caller has applied the "no free text while moving" rule.
func (s *Service) SendFromOperator(ctx context.Context, unitID, operatorID string, in SendInput) (MessageDTO, error) {
	convID := UnitConversationPrefix + unitID
	known, err := conversationExists(ctx, s.pool, convID)
	if err != nil {
		return MessageDTO{}, err
	}
	if !known {
		return MessageDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Percakapan unit"))
	}
	msg, created, err := s.insert(ctx, newMessage{
		ConversationID: convID, SenderKind: KindOperator, SenderUnitID: &unitID, OperatorID: &operatorID,
		Body: in.Body, QuickCode: in.QuickCode, At: siteclock.Now(ctx, s.rdb), ClientID: in.ClientID,
	})
	if err != nil {
		return MessageDTO{}, err
	}
	if created {
		s.publish(ctx, realtime.Event{Type: uiMessage, Data: msg}, unitID)
	}
	return msg, nil
}

func (s *Service) insert(ctx context.Context, m newMessage) (MessageDTO, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	var (
		msg     MessageDTO
		created bool
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		msg, created, err = insertMessage(ctx, tx, m)
		return err
	})
	if err != nil {
		return MessageDTO{}, false, err
	}
	return msg, created, nil
}

// Read marks the messages of the other side read and tells the sender (read, chat.service.ts:96): reader is KindOperator
// (the tablet) or KindDispatcher. Only when something changed it publishes the `read` event, to ui:events and, for a unit
// conversation, ui:unit:<id>.
func (s *Service) Read(ctx context.Context, convID, reader string) (ReadResult, error) {
	at := siteclock.Now(ctx, s.rdb)
	from := KindDispatcher
	if reader == KindDispatcher {
		from = KindOperator
	}
	ids, err := markRead(ctx, s.pool, convID, from, at)
	if err != nil {
		return ReadResult{}, err
	}
	if len(ids) > 0 {
		unitID, isUnit := strings.CutPrefix(convID, UnitConversationPrefix)
		if !isUnit { // a broadcast conversation has no unit channel
			unitID = ""
		}
		s.publish(ctx, realtime.Event{Type: uiMessage, Data: readEvent{
			Kind: readKind, ConversationID: convID, IDs: ids, ReadAt: jsjson.Time(at), Reader: reader,
		}}, unitID)
	}
	return ReadResult{Read: len(ids)}, nil
}

// ListMessages returns the latest limit messages of a conversation, oldest first (an empty conversation gives []).
func (s *Service) ListMessages(ctx context.Context, convID string, limit int) ([]MessageDTO, error) {
	return listMessages(ctx, s.pool, convID, limit)
}

// publish sends a UI event. The old code sent it in a Redis pipeline whose failures never reached the caller (ioredis
// resolves a pipeline with per-command errors), so a failed publish after the message was saved is only logged.
func (s *Service) publish(ctx context.Context, ev realtime.Event, unitID string) {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	if err := realtime.Publish(ctx, s.rdb, ev, unitID); err != nil {
		slog.WarnContext(ctx, "chat: ui event not published", "err", err)
	}
}
