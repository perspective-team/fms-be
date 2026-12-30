package sse

import (
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

type collector struct {
	mu  sync.Mutex
	got []Event
}

func (c *collector) add(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, ev)
}

func (c *collector) events() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.got...)
}

func newTestHub(t *testing.T, rdb *redis.Client) *Hub {
	t.Helper()
	h := NewHub(rdb, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(h.Close)
	return h
}

// subscribed waits until the server holds the hub's SUBSCRIBE and PSUBSCRIBE.
func subscribed(t *testing.T, rdb *redis.Client) {
	t.Helper()
	waitFor(t, "redis subscriptions", func() bool {
		sub, err := rdb.PubSubNumSub(t.Context(), realtime.ChannelUIEvents).Result()
		pat, err2 := rdb.PubSubNumPat(t.Context()).Result()
		return err == nil && err2 == nil && sub[realtime.ChannelUIEvents] >= 1 && pat >= 1
	})
}

func publish(t *testing.T, rdb *redis.Client, channel, payload string) {
	t.Helper()
	if err := rdb.Publish(t.Context(), channel, payload).Err(); err != nil {
		t.Fatal(err)
	}
}

func TestHubFanOutUiEvents(t *testing.T) {
	rdb := testenv.Redis(t)
	h := newTestHub(t, rdb)
	var a, b collector
	unsubA := h.Subscribe(a.add)
	h.Subscribe(b.add)
	subscribed(t, rdb)

	publish(t, rdb, realtime.ChannelUIEvents, `not json`)
	// not what JSON.stringify would write: Raw must still be these exact bytes
	const raw = `{"type":"clock", "data":{"speed":1.0}}`
	publish(t, rdb, realtime.ChannelUIEvents, raw)
	waitFor(t, "both listeners", func() bool { return len(a.events()) == 1 && len(b.events()) == 1 })
	for _, c := range []*collector{&a, &b} {
		ev := c.events()[0]
		if ev.Type != "clock" || string(ev.Raw) != raw || ev.UnitID != "" {
			t.Fatalf("event %+v", ev)
		}
	}

	unsubA()
	publish(t, rdb, realtime.ChannelUIEvents, `{"type":"kpi","data":{}}`)
	waitFor(t, "b gets the second", func() bool { return len(b.events()) == 2 })
	if n := len(a.events()); n != 1 {
		t.Fatalf("unsubscribed listener got %d events", n)
	}
}

func TestHubFanOutUnitChannel(t *testing.T) {
	rdb := testenv.Redis(t)
	h := newTestHub(t, rdb)
	var c collector
	h.Subscribe(c.add)
	subscribed(t, rdb)

	publish(t, rdb, realtime.ChannelUIUnit("DT-101"), `{"type":"message","data":{"id":1}}`)
	publish(t, rdb, realtime.ChannelUIEvents, `{"type":"units","data":[]}`)
	waitFor(t, "two events", func() bool { return len(c.events()) == 2 })
	got := c.events()
	if got[0].UnitID != "DT-101" || got[0].Type != "message" || string(got[0].Raw) != `{"type":"message","data":{"id":1}}` {
		t.Fatalf("unit event %+v", got[0])
	}
	if got[1].UnitID != "" || got[1].Type != "units" {
		t.Fatalf("broadcast event %+v", got[1])
	}
}

func TestHubPanickingListenerSkipped(t *testing.T) {
	rdb := testenv.Redis(t)
	h := newTestHub(t, rdb)
	var c collector
	h.Subscribe(func(Event) { panic("boom") })
	h.Subscribe(c.add)
	subscribed(t, rdb)
	publish(t, rdb, realtime.ChannelUIEvents, `{"type":"a"}`)
	publish(t, rdb, realtime.ChannelUIEvents, `{"type":"b"}`)
	waitFor(t, "events after the panic", func() bool { return len(c.events()) == 2 })
}

func TestHubCloseEndsSubscriptionAndIsIdempotent(t *testing.T) {
	rdb := testenv.Redis(t)
	h := NewHub(rdb, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	var c collector
	h.Subscribe(c.add)
	subscribed(t, rdb)
	h.Close()
	h.Close()
	waitFor(t, "unsubscribed", func() bool {
		sub, err := rdb.PubSubNumSub(t.Context(), realtime.ChannelUIEvents).Result()
		return err == nil && sub[realtime.ChannelUIEvents] == 0
	})
	h.Subscribe(c.add)() // after Close: a no-op
	publish(t, rdb, realtime.ChannelUIEvents, `{"type":"late"}`)
	time.Sleep(50 * time.Millisecond)
	if n := len(c.events()); n != 0 {
		t.Fatalf("got %d events after Close", n)
	}
}
