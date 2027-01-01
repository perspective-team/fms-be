package live

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/sse"
)

// Event fields the stream decides on (S:ui-events.ts).
const (
	typeSiteChanged = "site_changed"
	kindAccess      = "access"
)

const (
	// recheckEvery is SSE_RECHECK_MS: how often an open stream reads the access of its account again.
	recheckEvery = 30 * time.Second
	// maxMissed is SSE_MAX_MISSED: after this many checks in a row without an answer the stream is closed.
	maxMissed = 10
)

// Handler serves /api/stream. Safe for concurrent use.
type Handler struct {
	store   *auth.Store
	hub     *sse.Hub
	rdb     redis.Cmdable
	recheck time.Duration // recheckEvery; tests shorten it
}

// NewHandler builds the stream handler.
func NewHandler(store *auth.Store, hub *sse.Hub, rdb redis.Cmdable) *Handler {
	return &Handler{store: store, hub: hub, rdb: rdb, recheck: recheckEvery}
}

// RegisterRoutes adds GET /api/stream on the plain mux (SSE, not Huma; the old route ran outside handle()).
func RegisterRoutes(mux *http.ServeMux, h *Handler) {
	mux.HandleFunc("GET /api/stream", h.Stream)
}

// Stream is the GET of A:app/api/stream/route.ts: the session and the access map are checked before the stream
// opens (an error is the JSON error), then the snapshot, the clock and every ui:events event the role may see.
func (h *Handler) Stream(w http.ResponseWriter, r *http.Request) {
	user, err := h.store.CurrentUser(r.Context(), r)
	if err != nil {
		sse.WriteError(w, r, auth.AsError(r.Context(), err))
		return
	}
	m, err := h.store.Access().Get(r.Context())
	if err != nil {
		sse.WriteError(w, r, auth.AsError(r.Context(), err))
		return
	}
	token := auth.RequestToken(r, auth.KindControl)
	r, stop := h.hub.Bind(r)
	defer stop()
	sse.Serve(w, r, func(s *sse.Stream) func() { //nolint:contextcheck // start uses r.Context(), the bound request context
		return h.start(r.Context(), s, token, &viewer{user: *user, access: m})
	})
}

// viewer is who an open stream sends to. Both parts change while it is open.
type viewer struct {
	mu     sync.Mutex
	user   auth.ControlUser
	access access.Map
}

func (v *viewer) get() (auth.ControlUser, access.Map) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.user, v.access
}

func (v *viewer) setAccess(m access.Map) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.access = m
}

// setUser reports whether the role changed.
func (v *viewer) setUser(u auth.ControlUser) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	changed := u.Role != v.user.Role || u.BaseRole != v.user.BaseRole
	v.user = u
	return changed
}

// watch closes the stream when the account may no longer open the site. A new role counts from the next event on, and only
// this browser is told to load its menu again.
func (h *Handler) watch(ctx context.Context, s *sse.Stream, token string, v *viewer) {
	tick := time.NewTicker(h.recheck)
	defer tick.Stop()
	for missed := 0; ; {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if missed >= maxMissed {
			slog.WarnContext(ctx, "akses SSE terlalu lama tidak bisa dicek, stream ditutup", "missed", missed)
			s.Close()
			return
		}
		u, err := h.store.Recheck(ctx, token)
		if err != nil {
			missed++
			slog.WarnContext(ctx, "akses SSE gagal dicek ulang", "err", err)
			continue
		}
		missed = 0
		if u == nil {
			s.Close()
			return
		}
		if v.setUser(*u) {
			s.Send([]byte(`{"type":"` + typeSiteChanged + `","data":{"kind":"` + kindAccess + `"}}`))
		}
	}
}

// start sends the snapshot and subscribes; it returns the unsubscribe.
func (h *Handler) start(ctx context.Context, s *sse.Stream, token string, v *viewer) func() {
	if u, m := v.get(); hasRole(m, u.Role) { // a deleted role gets no positions
		payloads, err := snapshot(ctx, h.rdb)
		if err != nil {
			slog.WarnContext(ctx, "snapshot awal gagal", "err", err)
		}
		for _, p := range payloads {
			s.Send(p)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	go h.watch(ctx, s, token, v)
	unsubscribe := h.subscribe(ctx, s, v)
	return func() {
		cancel()
		unsubscribe()
	}
}

func hasRole(m access.Map, role string) bool {
	_, ok := m[role]
	return ok
}

func (h *Handler) subscribe(ctx context.Context, s *sse.Stream, v *viewer) func() {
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
					v.setAccess(nm)
				}()
			}
		}
		u, m := v.get()
		if access.FilterForRole(ev.Type, data.TargetRoles, u.Role, u.BaseRole, m) {
			s.Send(ev.Raw)
		}
	})
}
