// Package sse is the SSE side of the UI: one Redis subscriber per process fanned out to many
// streams (S:server/realtime/hub.ts), a bounded SSE writer (sse.ts) and the tablet unit picker
// (tablet-units.ts).
package sse

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

// Event is one UI event from Redis. Raw is the exact bytes received (the old hub forwards `raw`
// unchanged). UnitID is empty for ui:events and the unit id for ui:unit:{id}.
type Event struct {
	Type   string
	Raw    []byte
	UnitID string
}

type listener struct {
	id int
	fn func(ev Event)
}

// Hub is the single ui:events SUBSCRIBE plus ui:unit:* PSUBSCRIBE of this process, started on
// the first Subscribe. Listeners run on the Redis reader goroutine, so they must not block
// (Stream.Send never does).
type Hub struct {
	rdb  *redis.Client
	site string
	log  *slog.Logger

	ctx    context.Context //nolint:containedctx // lifetime of the hub, ended by Close
	cancel context.CancelFunc

	mu        sync.Mutex
	ps        *redis.PubSub
	loopDone  chan struct{}
	listeners []listener
	nextID    int
	closed    bool
}

// NewHub returns the hub of one site ("": channels without a site prefix, for tests) that connects to Redis on the first Subscribe.
func NewHub(rdb *redis.Client, siteID string, log *slog.Logger) *Hub {
	ctx, cancel := context.WithCancel(context.Background())
	return &Hub{rdb: rdb, site: siteID, log: log, ctx: ctx, cancel: cancel}
}

// Subscribe adds a listener and returns its unsubscribe. After Close it does nothing.
func (h *Hub) Subscribe(fn func(ev Event)) (unsubscribe func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return func() {}
	}
	h.ensure()
	h.nextID++
	id := h.nextID
	h.listeners = append(h.listeners, listener{id: id, fn: fn})
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.listeners = removeListener(h.listeners, id) // a new slice: a dispatch in flight keeps its own
	}
}

// Listeners is the number of subscribed listeners; tests use it to see that a stream unsubscribed.
func (h *Hub) Listeners() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.listeners)
}

func removeListener(ls []listener, id int) []listener {
	out := make([]listener, 0, len(ls))
	for _, l := range ls {
		if l.id != id {
			out = append(out, l)
		}
	}
	return out
}

// ensure starts the subscriber once. h.mu is held.
func (h *Hub) ensure() {
	if h.ps != nil {
		return
	}
	ps := h.rdb.Subscribe(h.ctx, h.channel(realtime.ChannelUIEvents))
	if err := ps.PSubscribe(h.ctx, h.channel(realtime.ChannelUIUnit("*"))); err != nil {
		h.log.Error("subscribe ui:unit:* failed", "err", err)
	}
	h.ps = ps
	h.loopDone = make(chan struct{})
	go h.loop(ps, h.loopDone)
}

func (h *Hub) channel(name string) string {
	if h.site == "" {
		return name
	}
	return realtime.SiteChannel(h.site, name)
}

func (h *Hub) loop(ps *redis.PubSub, done chan struct{}) {
	defer close(done)
	unitPrefix := h.channel(realtime.ChannelUIUnit(""))
	for msg := range ps.Channel() {
		unitID := ""
		if msg.Pattern != "" {
			unitID = strings.TrimPrefix(msg.Channel, unitPrefix)
		}
		h.dispatch([]byte(msg.Payload), unitID)
	}
}

// dispatch drops unparsable JSON, then calls every listener; a panicking one is logged and skipped.
func (h *Hub) dispatch(raw []byte, unitID string) {
	if !json.Valid(raw) {
		return
	}
	var head struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(raw, &head) // valid JSON that is not an object keeps Type empty, like ev.type undefined
	ev := Event{Type: head.Type, Raw: raw, UnitID: unitID}
	h.mu.Lock()
	ls := h.listeners
	h.mu.Unlock()
	for _, l := range ls {
		h.call(l.fn, ev)
	}
}

func (h *Hub) call(fn func(Event), ev Event) {
	defer func() {
		if r := recover(); r != nil {
			h.log.Warn("sse listener panicked", "panic", r)
		}
	}()
	fn(ev)
}

// Bind returns r whose context also ends when the hub closes, so an open stream ends at shutdown
// while other requests finish normally. Call stop when the handler returns.
func (h *Hub) Bind(r *http.Request) (*http.Request, func()) {
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(h.ctx, cancel) //nolint:contextcheck // h.ctx is the hub's own lifetime, not a request context
	return r.WithContext(ctx), func() {
		stop()
		cancel()
	}
}

// Close ends the Redis subscription and the hub context (streams bound with Bind end) and waits
// for the reader to stop. Safe to call twice.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	h.listeners = nil
	ps, done := h.ps, h.loopDone
	h.mu.Unlock()
	h.cancel()
	if ps != nil {
		_ = ps.Close()
		<-done
	}
}
