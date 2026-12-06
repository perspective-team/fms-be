package chat

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// RegisterRoutes adds the control room chat routes. The old controllers called requireAccess('chat') first, then
// conversationIdSchema.parse on the path id, then parseJson on the body (sendController): so the id is checked in a
// middleware after the access check and before Huma reads the body.
func RegisterRoutes(api huma.API, h *Handler, store *auth.Store) {
	tags := []string{"chat"}
	// the key the old controllers passed to requireAccess (chat.controller.ts:8, 13, 18, 24, 29)
	requireChat := auth.RequireAccess(store, access.KeyChat)
	op := func(id, method, path, summary string, status int, mw ...func(huma.Context, func(huma.Context))) huma.Operation {
		return huma.Operation{
			OperationID: id, Method: method, Path: path, Summary: summary, Tags: tags, DefaultStatus: status,
			Middlewares: append(huma.Middlewares{requireChat}, mw...),
		}
	}
	get, post := http.MethodGet, http.MethodPost
	huma.Register(api, op("conversations-list", get, "/api/conversations", "Conversations of the control room", 0), h.Conversations)
	huma.Register(api, op("conversation-messages", get, "/api/conversations/{id}/messages", "Latest 100 messages of a conversation, oldest first", 0, validConversationID), h.Messages)
	huma.Register(api, op("conversation-send", post, "/api/conversations/{id}/messages", "Send a message to one unit", http.StatusCreated, validConversationID), h.Send)
	huma.Register(api, op("conversation-read", post, "/api/conversations/{id}/read", "Mark the operator's messages read", 0, validConversationID), h.Read)
	huma.Register(api, op("broadcast-send", post, "/api/broadcast", "Send a message to all units or one fleet", http.StatusCreated), h.Broadcast)
}

// validConversationID is `conversationIdSchema.parse(decodeURIComponent(rawId))`: a zod error with the custom text and
// no path, so VALIDATION "Data yang dikirim tidak valid: Percakapan tidak dikenal.". Go has decoded the path already.
func validConversationID(ctx huma.Context, next func(huma.Context)) {
	if ValidConversationID(ctx.Param("id")) {
		next(ctx)
		return
	}
	c := ctx.Context()
	e := apperr.New(apperr.CodeValidation,
		i18n.Tr(c, "Data yang dikirim tidak valid{0}: {1}.", "", i18n.Tr(c, "Percakapan tidak dikenal")), nil)
	b, _ := e.MarshalJSON() // only strings, cannot fail; not json.Marshal, which would HTML-escape again
	ctx.SetHeader("Content-Type", "application/json")
	ctx.SetStatus(e.GetStatus())
	_, _ = ctx.BodyWriter().Write(b)
}
