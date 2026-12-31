package tablet

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sse"
)

const streamWait = 5 * time.Second

type streamFixture struct {
	*env
	hub   *sse.Hub
	srv   *httptest.Server
	token string
}

// newStream logs Budi in on DT-101 and serves the tablet stream; the session check runs every seenEvery.
func newStream(t *testing.T, seenEvery time.Duration) *streamFixture {
	t.Helper()
	return newStreamBeat(t, seenEvery, time.Hour)
}

func newStreamBeat(t *testing.T, seenEvery, beatEvery time.Duration) *streamFixture {
	t.Helper()
	e := newEnv(t, noon)
	ctx := context.WithoutCancel(t.Context())
	clear := func() { e.rdb.Del(ctx, realtime.KeyLiveSnapshot) }
	clear()
	t.Cleanup(clear)
	f := &streamFixture{env: e, token: e.login(t, dt101, budi).Token}
	f.hub = sse.NewHub(e.rdb, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(f.hub.Close)
	h := NewStreamHandler(e.rdb, e.store, f.hub)
	h.seenEvery, h.beatEvery = seenEvery, beatEvery
	mux := http.NewServeMux()
	RegisterStream(mux, h)
	f.srv = httptest.NewServer(httpx.Wrap(mux))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *streamFixture) open(t *testing.T, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.srv.URL+"/api/tablet/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// tabletClient is one open stream; lines gets every non-empty line, probe events left out.
type tabletClient struct {
	lines  chan string
	probed atomic.Bool
	body   io.Closer
}

func (f *streamFixture) connect(t *testing.T) *tabletClient {
	t.Helper()
	resp := f.open(t, map[string]string{"Cookie": auth.CookieTablet + "=" + f.token})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream %d %s", resp.StatusCode, b)
	}
	c := &tabletClient{lines: make(chan string, 256), body: resp.Body}
	go func() {
		defer close(c.lines)
		r := bufio.NewReader(resp.Body)
		for {
			s, err := r.ReadString('\n')
			switch s = strings.TrimSuffix(s, "\n"); {
			case strings.Contains(s, `"type":"probe"`):
				c.probed.Store(true)
			case s != "":
				c.lines <- s
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

func (c *tabletClient) next(t *testing.T) string {
	t.Helper()
	select {
	case s, ok := <-c.lines:
		if !ok {
			t.Fatal("stream ended")
		}
		return s
	case <-time.After(streamWait):
		t.Fatal("no line in time")
	}
	return ""
}

// ended waits until the stream is closed by the server.
func (c *tabletClient) ended(t *testing.T) {
	t.Helper()
	deadline := time.After(streamWait)
	for {
		select {
		case _, ok := <-c.lines:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("stream still open")
		}
	}
}

// ready publishes probes on the unit's own channel (always forwarded) until the client got one.
func (f *streamFixture) ready(t *testing.T, c *tabletClient) {
	t.Helper()
	deadline := time.Now().Add(streamWait)
	for !c.probed.Load() {
		if time.Now().After(deadline) {
			t.Fatal("stream listener not ready")
		}
		f.publish(t, realtime.ChannelUIUnit(dt101), `{"type":"probe"}`)
		time.Sleep(20 * time.Millisecond)
	}
}

// unsubscribed waits until the hub has no listener left (the stream let go of its subscription).
func (f *streamFixture) unsubscribed(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(streamWait)
	for f.hub.Listeners() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("hub still has %d listener(s)", f.hub.Listeners())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *streamFixture) publish(t *testing.T, channel, payload string) {
	t.Helper()
	if err := f.rdb.Publish(t.Context(), channel, payload).Err(); err != nil {
		t.Fatal(err)
	}
}

// collect publishes the end marker on the own channel and returns the data lines before it.
func (f *streamFixture) collect(t *testing.T, c *tabletClient) []string {
	t.Helper()
	f.publish(t, realtime.ChannelUIUnit(dt101), `{"type":"end"}`)
	var out []string
	for {
		s := c.next(t)
		if s == `data: {"type":"end"}` {
			return out
		}
		out = append(out, strings.TrimPrefix(s, "data: "))
	}
}

func TestTabletStreamSessionStillActive(t *testing.T) {
	// route.test.ts "sesi masih aktif: tiap menit diperbarui, stream tetap jalan"
	if tabletSeenEvery != time.Minute {
		t.Fatalf("tabletSeenEvery = %s, want 1m", tabletSeenEvery)
	}
	f := newStream(t, 30*time.Millisecond)
	c := f.connect(t)
	if got := c.next(t); got != "retry: 3000" {
		t.Fatalf("first line %q", got)
	}
	c.next(t) // clock
	f.ready(t, c)
	key := realtime.KeyTabletSeen(1)
	f.rdb.Del(t.Context(), key)
	deadline := time.Now().Add(streamWait)
	for f.rdb.Exists(t.Context(), key).Val() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("tablet:seen not touched by the session check")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := f.collect(t, c); len(got) != 0 { // still streaming
		t.Fatalf("events %q", got)
	}
}

func TestTabletStreamSessionClosedEndsStream(t *testing.T) {
	// route.test.ts "sesi sudah ditutup: stream ditutup dan langganan dilepas"
	f := newStream(t, 30*time.Millisecond)
	c := f.connect(t)
	c.next(t) // retry
	c.next(t) // clock (newEnv sets sim:clock)
	f.ready(t, c)
	exec(t, f.pool, `UPDATE operator_session SET logout_at = now() WHERE id = 1`)
	c.ended(t)
	f.unsubscribed(t)
	f.rdb.Del(t.Context(), realtime.KeyTabletSeen(1)) // after the end: a check that began before the UPDATE may still touch it
	time.Sleep(100 * time.Millisecond)                // a few more check periods: the check stopped with the stream
	if f.rdb.Exists(t.Context(), realtime.KeyTabletSeen(1)).Val() != 0 {
		t.Error("tablet:seen touched for a closed session")
	}
	// reconnecting now gets the 401
	resp := f.open(t, map[string]string{"Cookie": auth.CookieTablet + "=" + f.token})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("reconnect %d", resp.StatusCode)
	}
}

// A login past its longest time ends the stream like a closed session.
func TestTabletStreamPastLoginLimit(t *testing.T) {
	f := newStream(t, 30*time.Millisecond)
	c := f.connect(t)
	f.ready(t, c)
	f.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", "2026-11-09T00:00:00.000Z")
	c.ended(t)
	f.unsubscribed(t)
}

// So does a site that is switched off. Switched off before the first check, because the site list is kept for 10 s.
func TestTabletStreamSiteOff(t *testing.T) {
	f := newStream(t, 30*time.Millisecond)
	if _, err := migratetest.Core(t, f.pool).Exec(t.Context(), `UPDATE site SET is_active = false`); err != nil {
		t.Fatal(err)
	}
	f.connect(t).ended(t)
	f.unsubscribed(t)
}

// The heartbeat carries the server time, and without a simulator clock the first clock event does too.
func TestTabletStreamServerTime(t *testing.T) {
	if tabletHeartbeat != 5*time.Second {
		t.Fatalf("tabletHeartbeat = %s, want 5s", tabletHeartbeat)
	}
	f := newStreamBeat(t, time.Hour, 50*time.Millisecond)
	f.rdb.Del(t.Context(), realtime.KeySimClock)
	exec(t, f.pool, `UPDATE operator_session SET shift_date = (now() AT TIME ZONE 'Asia/Makassar')::date`)
	c := f.connect(t)
	c.next(t) // retry
	read := func(format string) {
		t.Helper()
		line, stamp := c.next(t), ""
		if _, err := fmt.Sscanf(line, strings.Replace(format, "@", "%24s", 1), &stamp); err != nil {
			t.Fatalf("got %s, want %s: %v", line, format, err)
		}
		if at := ts(stamp); time.Since(at).Abs() > time.Minute || line != strings.Replace(format, "@", stamp, 1) {
			t.Errorf("got %s, want %s", line, format)
		}
	}
	read(`data: {"type":"clock","data":{"simTime":"@","speed":1,"paused":false}}`)
	read(`data: {"type":"heartbeat","data":{"at":"@"}}`)
	read(`data: {"type":"heartbeat","data":{"at":"@"}}`)
}

// The tablet closing the connection ends the stream and drops its hub listener (the old cleanup on abort).
func TestTabletStreamClientLeavesUnsubscribes(t *testing.T) {
	f := newStream(t, time.Hour)
	c := f.connect(t)
	c.next(t) // retry
	c.next(t) // clock (newEnv sets sim:clock)
	f.ready(t, c)
	if n := f.hub.Listeners(); n != 1 {
		t.Fatalf("listeners while connected = %d, want 1", n)
	}
	_ = c.body.Close()
	f.unsubscribed(t)
}

func TestTabletStreamSiteChangedRoad(t *testing.T) {
	// route.test.ts "kind road diteruskan, kind geofence tidak"; timezone is gone since 6842886c
	f := newStream(t, time.Hour)
	c := f.connect(t)
	c.next(t) // retry
	c.next(t) // clock (newEnv sets sim:clock)
	f.ready(t, c)
	for _, ev := range []string{
		`{"type":"site_changed","data":{"kind":"geofence"}}`,
		`{"type":"site_changed","data":{"kind":"road"}}`,
		`{"type":"site_changed","data":{"kind":"timezone"}}`,
		`{"type":"site_changed"}`,
		`{"type":"site_changed","data":{"kind":"access"}}`,
	} {
		f.publish(t, realtime.ChannelUIEvents, ev)
	}
	got := strings.Join(f.collect(t, c), "\n")
	want := `{"type":"site_changed","data":{"kind":"road"}}`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestStreamForwardsBasemapOverlay(t *testing.T) {
	// 2d514bd: basemap and overlay reach the tablet (it fetches /api/tablet/map again); basemap_status does not
	f := newStream(t, time.Hour)
	c := f.connect(t)
	c.next(t) // retry
	c.next(t) // clock (newEnv sets sim:clock)
	f.ready(t, c)
	for _, ev := range []string{
		`{"type":"site_changed","data":{"kind":"basemap_status","id":"BM-0001"}}`,
		`{"type":"site_changed","data":{"kind":"basemap"}}`,
		`{"type":"site_changed","data":{"kind":"overlay","id":"OV-0001"}}`,
		`{"type":"site_changed","data":{"kind":"cutover"}}`,
	} {
		f.publish(t, realtime.ChannelUIEvents, ev)
	}
	got := strings.Join(f.collect(t, c), "\n")
	want := `{"type":"site_changed","data":{"kind":"basemap"}}` + "\n" +
		`{"type":"site_changed","data":{"kind":"overlay","id":"OV-0001"}}` + "\n" +
		`{"type":"site_changed","data":{"kind":"cutover"}}`
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

// The snapshot carries kpi null, the clock follows; own channel events go out raw, other units' do not; units are
// picked by sse.NewTabletUnits with the own position from the snapshot; clock events are forwarded, other ui:events
// are not.
func TestTabletStreamUnitsFilter(t *testing.T) {
	f := newStream(t, time.Hour)
	ctx := t.Context()
	f.rdb.Set(ctx, realtime.KeyLiveSnapshot, `[{"id":"DT-101","lat":-0.62,"lon":116.85}, {"id":"DT-102","lat":-0.6,"lon":116.9}]`, 0)
	f.rdb.HSet(ctx, realtime.KeySimClock, "speed", "2", "paused", "1")
	c := f.connect(t)
	for _, want := range []string{
		"retry: 3000",
		`data: {"type":"snapshot","data":{"units":[{"id":"DT-101","lat":-0.62,"lon":116.85},{"id":"DT-102","lat":-0.6,"lon":116.9}],"kpi":null}}`,
		`data: {"type":"clock","data":{"simTime":"` + noon + `","speed":2,"paused":true}}`,
	} {
		if got := c.next(t); got != want {
			t.Fatalf("got %s\nwant %s", got, want)
		}
	}
	f.ready(t, c)
	near := `{"id":"DT-105","lat":-0.621,"lon":116.85}`
	far := `{"id":"DT-102","lat":-0.6,"lon":116.91}`
	for _, p := range [][2]string{
		{realtime.ChannelUIUnit(dt101), `{"type":"message", "data":{"id":1}}`},
		{realtime.ChannelUIUnit(dt102), `{"type":"message","data":{"id":2}}`},
		{realtime.ChannelUIEvents, `{"type":"units","data":[` + far + `]}`},  // 1st event: all
		{realtime.ChannelUIEvents, `{"type":"units","data":[` + far + `]}`},  // far only: held
		{realtime.ChannelUIEvents, `{"type":"units","data":[` + near + `]}`}, // near the snapshot position: sent
		{realtime.ChannelUIEvents, `{"type":"clock","data":{"simTime":"x"}}`},
		{realtime.ChannelUIEvents, `{"type":"kpi","data":{}}`},
		{realtime.ChannelUIEvents, `{"type":"message","data":{"id":3}}`},
	} {
		f.publish(t, p[0], p[1])
	}
	got := strings.Join(f.collect(t, c), "\n")
	want := strings.Join([]string{
		`{"type":"message", "data":{"id":1}}`,
		`{"type":"units","data":[` + far + `]}`,
		`{"type":"units","data":[` + near + `]}`,
		`{"type":"clock","data":{"simTime":"x"}}`,
	}, "\n")
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestTabletStreamUnauthorizedJSON(t *testing.T) {
	f := newStream(t, time.Hour)
	const id = "Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."
	en := i18n.Tr(i18n.WithLocale(t.Context(), i18n.LocaleEN), id)
	if en == id {
		t.Fatal("no English text")
	}
	for name, c := range map[string]struct {
		hdr  map[string]string
		text string
	}{
		"no session":     {nil, id},
		"english cookie": {map[string]string{"Cookie": "fms_lang=en"}, en}, // the route runs inside handle() since 6c092b59
		"bad bearer":     {map[string]string{"Authorization": "Bearer nope"}, id},
	} {
		resp := f.open(t, c.hdr)
		b, _ := io.ReadAll(resp.Body)
		want := `{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"` + c.text + `"}}`
		if resp.StatusCode != http.StatusUnauthorized || strings.TrimSpace(string(b)) != want ||
			resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s %s", name, resp.StatusCode, resp.Header.Get("Content-Type"), b)
		}
	}
	// the Bearer token works like the cookie (D-P4-4)
	if resp := f.open(t, map[string]string{"Authorization": "Bearer " + f.token}); resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer stream %d", resp.StatusCode)
	}
}
