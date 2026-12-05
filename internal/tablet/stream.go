package tablet

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/live"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sse"
)

const (
	// tabletSeenEvery: a tablet that stays connected counts as active; its session is checked and touched every
	// minute (TABLET_SEEN_EVERY_MS).
	tabletSeenEvery = time.Minute
	// streamRedisTimeout bounds the snapshot reads of the stream setup.
	streamRedisTimeout = 5 * time.Second
)

// Event fields the tablet stream decides on (S:ui-events.ts).
const (
	evUnits       = "units"
	evClock       = "clock"
	evSiteChanged = "site_changed"
)

// siteKinds are the site_changed kinds the tablet needs: road (the map fetches /api/tablet/roads again) and timezone
// (the clock is drawn again).
var siteKinds = []string{"road", "timezone"}

// StreamHandler serves GET /api/tablet/stream (A:app/api/tablet/stream/route.ts). Safe for concurrent use.
type StreamHandler struct {
	pool      *pgxpool.Pool
	rdb       redis.Cmdable
	store     *auth.Store
	hub       *sse.Hub
	seenEvery time.Duration
}

// NewStreamHandler builds the tablet stream handler.
func NewStreamHandler(pool *pgxpool.Pool, rdb redis.Cmdable, store *auth.Store, hub *sse.Hub) *StreamHandler {
	return &StreamHandler{pool: pool, rdb: rdb, store: store, hub: hub, seenEvery: tabletSeenEvery}
}

// RegisterStream adds GET /api/tablet/stream on the plain mux (SSE, not Huma; the old route ran outside handle()).
func RegisterStream(mux *http.ServeMux, h *StreamHandler) {
	mux.HandleFunc("GET /api/tablet/stream", h.Stream)
}

// Stream checks the tablet session before the stream opens (an error is the JSON error), then sends the snapshot,
// the clock, and the events of the unit: its own channel, positions (sse.NewTabletUnits), the clock and the road and
// timezone changes.
func (h *StreamHandler) Stream(w http.ResponseWriter, r *http.Request) {
	// old bug copied: toErrorResponse ran outside handle()/runWithLocale, so the 401 text is always Indonesian
	ctx := i18n.WithLocale(r.Context(), i18n.LocaleID)
	t, err := h.store.CurrentTablet(ctx, r)
	if err != nil {
		writeStreamErr(w, r, apperr.New(apperr.CodeInternal, apperr.InternalMessage, err))
		return
	}
	if t == nil {
		writeStreamErr(w, r, auth.TabletLoginRequired(ctx))
		return
	}
	r, stop := h.hub.Bind(r)
	defer stop()
	sse.Serve(w, r, func(s *sse.Stream) func() { //nolint:contextcheck // start uses r.Context(), the bound request context
		return h.start(r.Context(), s, *t)
	})
}

// snapshotEvent is `{ type: 'snapshot', data: { units: snapUnits, kpi: null } }` (route.ts:30).
type snapshotEvent struct {
	Type string       `json:"type"`
	Data snapshotData `json:"data"`
}

type snapshotData struct {
	Units json.RawMessage `json:"units"`
	KPI   *string         `json:"kpi"` // always null for the tablet
}

// start sends the snapshot and the clock, starts the session check and subscribes; it returns the cleanup. A Redis
// error or a broken snapshot ends the stream without a subscription (the old async start rejected).
func (h *StreamHandler) start(ctx context.Context, s *sse.Stream, t auth.TabletSession) func() {
	own, err := h.snapshot(ctx, s, t.UnitID)
	if err != nil {
		slog.WarnContext(ctx, "snapshot tablet gagal", "unit", t.UnitID, "err", err)
		s.Close()
		return func() {}
	}
	done := make(chan struct{})
	go h.watchSession(ctx, s, t.SessionID, done)
	pick := sse.NewTabletUnits(t.UnitID, own) // the hub calls listeners from one goroutine, so pick needs no lock
	unsubscribe := h.hub.Subscribe(func(ev sse.Event) {
		switch {
		case ev.UnitID == t.UnitID:
			s.Send(ev.Raw)
		case ev.UnitID != "":
		case ev.Type == evUnits:
			units, err := sse.ParseUnits(ev.Raw)
			if err != nil {
				return // old pickUnits threw on a broken event and the hub skipped the listener
			}
			if out := pick(units); out != nil {
				s.Send(sse.EncodeUnits(out))
			}
		case ev.Type == evClock:
			s.Send(ev.Raw)
		case ev.Type == evSiteChanged && slices.Contains(siteKinds, siteKind(ev.Raw)):
			s.Send(ev.Raw)
		}
	})
	return func() {
		close(done)
		unsubscribe()
	}
}

// snapshot sends the snapshot (only when live:snapshot is set) and the clock (when sim:clock has a simTime) and
// returns the own unit of the snapshot, nil when it is not there.
func (h *StreamHandler) snapshot(ctx context.Context, s *sse.Stream, unitID string) (*sse.UnitLite, error) {
	ctx, cancel := context.WithTimeout(ctx, streamRedisTimeout)
	defer cancel()
	pipe := h.rdb.Pipeline()
	snapCmd := pipe.Get(ctx, realtime.KeyLiveSnapshot)
	clockCmd := pipe.HGetAll(ctx, realtime.KeySimClock)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	snap := snapCmd.Val() // "" when missing: no snapshot, `snapUnits` is []
	var units []sse.UnitLite
	if snap != "" {
		if err := json.Unmarshal([]byte(snap), &units); err != nil {
			return nil, err
		}
		b, err := jsjson.Marshal(snapshotEvent{Type: "snapshot", Data: snapshotData{Units: json.RawMessage(snap)}})
		if err != nil {
			return nil, err
		}
		s.Send(b)
	}
	clock, err := live.ClockEvent(clockCmd.Val())
	if err != nil {
		return nil, err
	}
	if clock != nil {
		s.Send(clock)
	}
	if i := slices.IndexFunc(units, func(u sse.UnitLite) bool { return u.ID == unitID }); i >= 0 {
		return &units[i], nil
	}
	return nil, nil //nolint:nilnil // the own unit is not in the snapshot (old undefined)
}

// watchSession is the old `seen` interval: while the session is open the tablet is recorded as seen, once it is closed
// (Shift end, another login, timeout) the stream ends and the tablet gets the 401 when it reconnects. Errors are
// ignored like the old `.catch(() => {})`.
func (h *StreamHandler) watchSession(ctx context.Context, s *sse.Stream, sessionID int64, done <-chan struct{}) {
	tick := time.NewTicker(h.seenEvery)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		case <-tick.C:
			ok, err := sessionActive(ctx, h.pool, sessionID)
			switch {
			case err != nil:
			case !ok:
				s.Close()
			default:
				_ = h.store.TouchTablet(ctx, sessionID)
			}
		}
	}
}

// siteKind is `ev.data.kind` of a site_changed event ("" when missing; the old listener threw on missing data, which
// sent nothing as well).
func siteKind(raw []byte) string {
	var ev struct {
		Data struct {
			Kind string `json:"kind"`
		} `json:"data"`
	}
	_ = json.Unmarshal(raw, &ev)
	return ev.Data.Kind
}

// writeStreamErr writes the error contract before the stream starts, logging 5xx causes like httpx does.
func writeStreamErr(w http.ResponseWriter, r *http.Request, e *apperr.Error) {
	if e.GetStatus() >= http.StatusInternalServerError {
		slog.ErrorContext(r.Context(), "server error", "request_id", httpx.RequestIDFrom(r.Context()),
			"method", r.Method, "path", r.URL.Path, "err", e.Err)
	}
	b, _ := e.MarshalJSON() // only strings, cannot fail
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.GetStatus())
	_, _ = w.Write(b) //nolint:gosec // G705: our own JSON error body, served as application/json
}
