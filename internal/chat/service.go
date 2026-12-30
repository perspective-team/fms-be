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
	"github.com/perspective-team/fms-be/internal/auth"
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
	// controlMessageLimit is the default `limit = 100` of listMessages, which the control room route uses.
	controlMessageLimit = 100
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
// returns the stored message and publishes nothing. The caller has applied the "no free text while moving" rule. A message
// that waited for the network (queuedAt) keeps the time the operator tapped.
func (s *Service) SendFromOperator(ctx context.Context, unitID, operatorID string, in SendInput, queuedAt *time.Time) (MessageDTO, error) {
	convID := UnitConversationPrefix + unitID
	known, err := conversationExists(ctx, s.pool, convID)
	if err != nil {
		return MessageDTO{}, err
	}
	if !known {
		return MessageDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Percakapan unit"))
	}
	at := siteclock.Now(ctx, s.rdb)
	if queuedAt != nil {
		at = *queuedAt
	}
	msg, created, err := s.insert(ctx, newMessage{
		ConversationID: convID, SenderKind: KindOperator, SenderUnitID: &unitID, OperatorID: &operatorID,
		Body: in.Body, QuickCode: in.QuickCode, At: at, ClientID: in.ClientID,
	})
	if err != nil {
		return MessageDTO{}, err
	}
	if created {
		s.publish(ctx, realtime.Event{Type: uiMessage, Data: msg}, unitID)
	}
	return msg, nil
}

// MessageSent reports whether the unit's conversation already has the message with this client id.
func (s *Service) MessageSent(ctx context.Context, unitID, clientID string) (bool, error) {
	return messageSent(ctx, s.pool, UnitConversationPrefix+unitID, clientID)
}

// SendFromControl stores a message from the dispatcher user `actor` in the conversation of one unit (sendFromDispatcher,
// chat.service.ts:37). A broadcast conversation is refused (400): those go through Broadcast. Only a new message is
// published, to ui:events and ui:unit:<id>.
func (s *Service) SendFromControl(ctx context.Context, convID string, in SendInput, actor string) (MessageDTO, error) {
	unitID, isUnit := strings.CutPrefix(convID, UnitConversationPrefix)
	if !isUnit {
		return MessageDTO{}, apperr.BadRequest(i18n.Tr(ctx, "Untuk semua unit atau satu fleet, pakai Broadcast."))
	}
	known, err := conversationExists(ctx, s.pool, convID)
	if err != nil {
		return MessageDTO{}, err
	}
	if !known {
		return MessageDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Percakapan"))
	}
	msg, created, err := s.insert(ctx, newMessage{
		ConversationID: convID, SenderKind: KindDispatcher, SenderUserID: &actor,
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

// Broadcast stores a message from `actor` in `broadcast:<target>` and sends it to every unit of the target (broadcast,
// chat.service.ts:81). The recipients are read before the insert, like the old code; a resend with the same clientId
// returns the stored message, the same recipient count, and publishes nothing.
func (s *Service) Broadcast(ctx context.Context, in BroadcastInput, actor string) (BroadcastDTO, error) {
	convID := "broadcast:" + in.TargetID
	known, err := conversationExists(ctx, s.pool, convID)
	if err != nil {
		return BroadcastDTO{}, err
	}
	if !known {
		return BroadcastDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Kanal broadcast"))
	}
	targets, err := broadcastTargets(ctx, s.pool, in.TargetID)
	if err != nil {
		return BroadcastDTO{}, err
	}
	msg, created, err := s.insert(ctx, newMessage{
		ConversationID: convID, SenderKind: KindDispatcher, SenderUserID: &actor,
		Body: in.Body, QuickCode: in.QuickCode, At: siteclock.Now(ctx, s.rdb), ClientID: in.ClientID,
	})
	if err != nil {
		return BroadcastDTO{}, err
	}
	if created {
		s.publish(ctx, realtime.Event{Type: uiMessage, Data: msg}, targets...)
	}
	return BroadcastDTO{Message: msg, Recipients: len(targets)}, nil
}

// Conversations lists every conversation for the control room: broadcast channels first, then the latest message
// (conversations, chat.service.ts:28). Everyone with the chat access key sees all of them: the old query took no user,
// so the parameter is only part of the signature Task 27 calls.
func (s *Service) Conversations(ctx context.Context, _ auth.ControlUser) ([]ConversationDTO, error) {
	return listConversations(ctx, s.pool)
}

// Messages returns the latest 100 messages of a conversation, oldest first; an unknown conversation is 404
// (messages, chat.service.ts:32).
func (s *Service) Messages(ctx context.Context, convID string) ([]MessageDTO, error) {
	known, err := conversationExists(ctx, s.pool, convID)
	if err != nil {
		return nil, err
	}
	if !known {
		return nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Percakapan"))
	}
	return listMessages(ctx, s.pool, convID, controlMessageLimit)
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
		var unitIDs []string // a broadcast conversation has no unit channel
		if unitID, isUnit := strings.CutPrefix(convID, UnitConversationPrefix); isUnit {
			unitIDs = []string{unitID}
		}
		s.publish(ctx, realtime.Event{Type: uiMessage, Data: readEvent{
			Kind: readKind, ConversationID: convID, IDs: ids, ReadAt: jsjson.Time(at), Reader: reader,
		}}, unitIDs...)
	}
	return ReadResult{Read: len(ids)}, nil
}

// ListMessages returns the latest limit messages of a conversation, oldest first (an empty conversation gives []).
func (s *Service) ListMessages(ctx context.Context, convID string, limit int) ([]MessageDTO, error) {
	return listMessages(ctx, s.pool, convID, limit)
}

// publish sends a UI event to ui:events and then to ui:unit:<id> of every unit, in one pipeline with the same payload
// bytes (publishMessage, chat.service.ts:17). The old code ignored per-command failures of the pipeline (ioredis
// resolves it with per-command errors), so a failed publish after the message was saved is only logged.
func (s *Service) publish(ctx context.Context, ev realtime.Event, unitIDs ...string) {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	payload, err := jsjson.Marshal(ev)
	if err == nil {
		pipe := s.rdb.Pipeline()
		pipe.Publish(ctx, realtime.ChannelUIEvents, payload)
		for _, id := range unitIDs {
			pipe.Publish(ctx, realtime.ChannelUIUnit(id), payload)
		}
		_, err = pipe.Exec(ctx)
	}
	if err != nil {
		slog.WarnContext(ctx, "chat: ui event not published", "err", err)
	}
}
