package chat

// Control room handlers (M:chat/chat.controller.ts, R:conversations/**, R:broadcast/route.ts). Every route needs the
// `chat` access key; the tablet side of chat lives in internal/tablet.

import (
	"context"

	"github.com/perspective-team/fms-be/internal/auth"
)

// Handler serves the control room chat routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on svc.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// ConversationIDInput is the `{id}` of the routes of one conversation. routes.go checks it (validConversationID)
// before the body is read, so the handler gets a valid id.
type ConversationIDInput struct {
	ID string `path:"id" doc:"Conversation id: unit:<unit id>, broadcast:all or broadcast:<fleet id>."`
}

// ConversationsOutput is `ok(conversations())`.
type ConversationsOutput struct {
	Body struct {
		Data []ConversationDTO `json:"data"`
	}
}

// Conversations is GET /api/conversations.
func (h *Handler) Conversations(ctx context.Context, _ *struct{}) (*ConversationsOutput, error) {
	rows, err := h.svc.Conversations(ctx, auth.UserFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := &ConversationsOutput{}
	out.Body.Data = rows
	return out, nil
}

// MessagesOutput is `ok(messages(id))`.
type MessagesOutput struct {
	Body struct {
		Data []MessageDTO `json:"data"`
	}
}

// Messages is GET /api/conversations/{id}/messages.
func (h *Handler) Messages(ctx context.Context, in *ConversationIDInput) (*MessagesOutput, error) {
	rows, err := h.svc.Messages(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	out := &MessagesOutput{}
	out.Body.Data = rows
	return out, nil
}

// SendInputBody is POST /api/conversations/{id}/messages.
type SendInputBody struct {
	ConversationIDInput
	Body SendInput
}

// SendOutput is `ok(sendFromDispatcher(...), 201)`.
type SendOutput struct {
	Body struct {
		Data MessageDTO `json:"data"`
	}
}

// Send is POST /api/conversations/{id}/messages (201).
func (h *Handler) Send(ctx context.Context, in *SendInputBody) (*SendOutput, error) {
	m, err := h.svc.SendFromControl(ctx, in.ID, in.Body, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &SendOutput{}
	out.Body.Data = m
	return out, nil
}

// ReadOutput is `ok(read(id, 'dispatcher'))`.
type ReadOutput struct {
	Body struct {
		Data ReadResult `json:"data"`
	}
}

// Read is POST /api/conversations/{id}/read.
func (h *Handler) Read(ctx context.Context, in *ConversationIDInput) (*ReadOutput, error) {
	r, err := h.svc.Read(ctx, in.ID, KindDispatcher)
	if err != nil {
		return nil, err
	}
	out := &ReadOutput{}
	out.Body.Data = r
	return out, nil
}

// BroadcastBody is POST /api/broadcast.
type BroadcastBody struct{ Body BroadcastInput }

// BroadcastOutput is `ok(broadcast(...), 201)`.
type BroadcastOutput struct {
	Body struct {
		Data BroadcastDTO `json:"data"`
	}
}

// Broadcast is POST /api/broadcast (201).
func (h *Handler) Broadcast(ctx context.Context, in *BroadcastBody) (*BroadcastOutput, error) {
	r, err := h.svc.Broadcast(ctx, in.Body, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &BroadcastOutput{}
	out.Body.Data = r
	return out, nil
}
