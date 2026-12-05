package live

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/sse"
)

// Event fields the stream decides on (S:ui-events.ts).
const (
	typeSiteChanged = "site_changed"
	kindAccess      = "access"
)

// Handler serves /api/stream. Safe for concurrent use.
type Handler struct {
	store *auth.Store
	hub   *sse.Hub
	rdb   redis.Cmdable
}

// NewHandler builds the stream handler.
func NewHandler(store *auth.Store, hub *sse.Hub, rdb redis.Cmdable) *Handler {
	return &Handler{store: store, hub: hub, rdb: rdb}
}

// RegisterRoutes adds GET /api/stream on the plain mux (SSE, not Huma; the old route ran outside handle()).
func RegisterRoutes(mux *http.ServeMux, h *Handler) {
	mux.HandleFunc("GET /api/stream", h.Stream)
}

// Stream is the GET of A:app/api/stream/route.ts: the session and the access map are checked before the stream
// opens (an error is the JSON error), then the snapshot, the clock and every ui:events event the role may see.
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	// old bug copied: toErrorResponse ran outside handle()/runWithLocale, so the controller's texts are Indonesian
	ctx := i18n.WithLocale(r.Context(), i18n.LocaleID)
	user, err := h.store.CurrentUser(ctx, r)
	if err != nil {
		sse.WriteError(w, r, apperr.New(apperr.CodeInternal, apperr.InternalMessage, err))
		return
	}
	if user == nil {
		// no live session: old proxy.ts answered first, in the request language; a live session of an inactive
		// user reached the controller, whose text is Indonesian (ctx above)
		uid, err := h.store.SessionUserID(ctx, auth.RequestToken(r, auth.KindControl))
		if err != nil {
			sse.WriteError(w, r, apperr.New(apperr.CodeInternal, apperr.InternalMessage, err))
			return
		}
		if uid == "" {
			ctx = r.Context()
		}
		sse.WriteError(w, r, apperr.Unauthorized(ctx))
		return
	}
	m, err := h.store.Access().Get(ctx)
	if err != nil {
		sse.WriteError(w, r, apperr.New(apperr.CodeInternal, apperr.InternalMessage, err))
		return
	}
	r, stop := h.hub.Bind(r)
	defer stop()
	sse.Serve(w, r, func(s *sse.Stream) func() { //nolint:contextcheck // start uses r.Context(), the bound request context
		return h.start(r.Context(), s, user.Role, m)
	})
}

// start sends the snapshot and subscribes; it returns the unsubscribe.
func (h *Handler) start(ctx context.Context, s *sse.Stream, role string, m access.Map) func() {
	payloads, err := snapshot(ctx, h.rdb)
	if err != nil {
		slog.WarnContext(ctx, "snapshot awal gagal", "err", err)
	}
	for _, p := range payloads {
		s.Send(p)
	}
	var mu sync.Mutex
	return h.hub.Subscribe(func(ev sse.Event) {
		if ev.UnitID != "" { // control room only needs the common channel; unit channels are for the tablet
			return
		}
		var body struct {
			Data json.RawMessage `json:"data"`
		}
		_ = json.Unmarshal(ev.Raw, &body)
		var data struct {
			TargetRoles []string `json:"targetRoles"`
			Kind        string   `json:"kind"`
		}
		_ = json.Unmarshal(body.Data, &data) // wrong types leave the field empty, like an undefined read
		if bytes.Equal(bytes.TrimSpace(ev.Raw), []byte("null")) {
			return // old `ev.type` on null threw and the listener skipped it
		}
		if ev.Type == typeSiteChanged {
			if d := bytes.TrimSpace(body.Data); len(d) == 0 || bytes.Equal(d, []byte("null")) {
				return // `ev.data.kind` threw
			}
			if data.Kind == kindAccess {
				// reloaded in the background like the old `void getRoleAccess().then(...)`; this event still uses the old map
				go func() {
					nm, err := h.store.Access().Get(ctx)
					if err != nil {
						slog.WarnContext(ctx, "hak akses SSE gagal dimuat ulang", "err", err)
						return
					}
					mu.Lock()
					m = nm
					mu.Unlock()
				}()
			}
		}
		mu.Lock()
		cur := m
		mu.Unlock()
		if access.FilterForRole(ev.Type, data.TargetRoles, role, cur) {
			s.Send(ev.Raw)
		}
	})
}
