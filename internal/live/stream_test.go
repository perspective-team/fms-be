package live

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sse"
)

const (
	waitFor          = 5 * time.Second
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
)

type fixture struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	store *auth.Store
	hub   *sse.Hub
	srv   *httptest.Server
	h     *Handler
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	if _, err := pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		('dispatcher', 'Rizky', 'dispatcher', 'x', true), ('safety', 'Dewi', 'safety', 'x', true),
		('manager', 'Budi', 'manager', 'x', false)`); err != nil {
		t.Fatal(err)
	}
	// safety sees only the live map, so dispatch and chat events are not for it
	if _, err := pool.Exec(t.Context(), `DELETE FROM test_role_access WHERE role_id = 'safety'`); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `INSERT INTO test_role_access (role_id, access_key) VALUES ('safety', 'live')`); err != nil {
		t.Fatal(err)
	}
	clear := func() {
		rdb.Del(context.WithoutCancel(t.Context()), realtime.KeyLiveSnapshot, realtime.KeyLiveKpiShift, realtime.KeySimClock, realtime.KeyAccessVersion)
	}
	clear()
	t.Cleanup(clear)
	f := &fixture{pool: pool, rdb: rdb, store: authtest.Store(t, pool, rdb)}
	f.hub = sse.NewHub(rdb, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(f.hub.Close)
	mux := http.NewServeMux()
	f.h = NewHandler(f.store, f.hub, rdb)
	RegisterRoutes(mux, f.h)
	f.srv = httptest.NewServer(httpx.Wrap(mux))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) token(t *testing.T, user string) string {
	t.Helper()
	tok, err := authtest.IssueControl(t.Context(), f.store, user)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// client is one open /api/stream; lines gets every non-empty line, probe events left out.
type client struct {
	resp   *http.Response
	lines  chan string
	probed atomic.Bool
}

func (f *fixture) open(t *testing.T, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.srv.URL+"/api/stream", nil)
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

func (f *fixture) connect(t *testing.T, user string) *client {
	t.Helper()
	resp := f.open(t, map[string]string{"Cookie": auth.CookieControl + "=" + f.token(t, user)})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("stream %d %s", resp.StatusCode, b)
	}
	c := &client{resp: resp, lines: make(chan string, 256)}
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

func (c *client) next(t *testing.T) string {
	t.Helper()
	select {
	case s, ok := <-c.lines:
		if !ok {
			t.Fatal("stream ended")
		}
		return s
	case <-time.After(waitFor):
		t.Fatal("no line in time")
	}
	return ""
}

// ready publishes probe events until every client got one, so its hub listener is in place (probes reach every
// role and are left out of lines, so late ones do not matter).
func (f *fixture) ready(t *testing.T, cs ...*client) {
	t.Helper()
	deadline := time.Now().Add(waitFor)
	for _, c := range cs {
		for !c.probed.Load() {
			if time.Now().After(deadline) {
				t.Fatal("stream listener not ready")
			}
			publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"probe"}`)
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func publish(t *testing.T, rdb *redis.Client, channel, payload string) {
	t.Helper()
	if err := rdb.Publish(t.Context(), channel, payload).Err(); err != nil {
		t.Fatal(err)
	}
}

// collect reads data lines until the end marker and returns them without the "data: " prefix.
func (c *client) collect(t *testing.T) []string {
	t.Helper()
	var out []string
	for {
		s := c.next(t)
		if s == `data: {"type":"end"}` {
			return out
		}
		out = append(out, strings.TrimPrefix(s, "data: "))
	}
}

func TestStreamSnapshotThenEvents(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.rdb.Set(ctx, realtime.KeyLiveSnapshot, `[{"id":"DT-101","speed":12.5}]`, 0)
	f.rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2026-12-05T01:00:00.000Z", "speed", "2", "paused", "1")
	c := f.connect(t, "dispatcher")
	for k, v := range map[string]string{
		"Content-Type": "text/event-stream; charset=utf-8", "Cache-Control": "no-cache, no-transform",
		"X-Accel-Buffering": "no",
	} {
		if got := c.resp.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	for _, want := range []string{
		"retry: 3000",
		`data: {"type":"snapshot","data":{"units":[{"id":"DT-101","speed":12.5}],"kpi":null}}`,
		`data: {"type":"clock","data":{"simTime":"2026-12-05T01:00:00.000Z","speed":2,"paused":true}}`,
	} {
		if got := c.next(t); got != want {
			t.Fatalf("got %s\nwant %s", got, want)
		}
	}
	f.ready(t, c)
	// unit channels are for the tablet; the raw bytes of ui:events go out unchanged
	publish(t, f.rdb, realtime.ChannelUIUnit("DT-101"), `{"type":"units","data":["unit"]}`)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"units", "data":[]}`)
	publish(t, f.rdb, realtime.ChannelUIEvents, `null`)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"end"}`)
	if got := c.collect(t); len(got) != 1 || got[0] != `{"type":"units", "data":[]}` {
		t.Fatalf("events %q", got)
	}
	// the hub closing (server shutdown) ends the stream
	f.hub.Close()
	select {
	case _, ok := <-c.lines:
		for ok {
			_, ok = <-c.lines
		}
	case <-time.After(waitFor):
		t.Fatal("stream still open after hub.Close")
	}
}

func TestStreamSnapshotDefaultsAndFailure(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.rdb.Set(ctx, realtime.KeyLiveKpiShift, `{"bcm":1}`, 0)
	f.rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2026-12-05T01:00:00.000Z")
	c := f.connect(t, "dispatcher")
	c.next(t) // retry
	for _, want := range []string{
		`data: {"type":"snapshot","data":{"units":[],"kpi":{"bcm":1}}}`,
		`data: {"type":"clock","data":{"simTime":"2026-12-05T01:00:00.000Z","speed":1,"paused":false}}`,
	} {
		if got := c.next(t); got != want {
			t.Fatalf("got %s\nwant %s", got, want)
		}
	}
	// a broken snapshot is skipped (no snapshot, no clock), events still flow
	f.rdb.Set(ctx, realtime.KeyLiveSnapshot, `[{`, 0)
	c2 := f.connect(t, "dispatcher")
	c2.next(t) // retry
	f.ready(t, c2)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"kpi","data":{}}`)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"end"}`)
	if got := c2.collect(t); len(got) != 1 || got[0] != `{"type":"kpi","data":{}}` {
		t.Fatalf("events %q", got)
	}
}

func TestStreamFiltersByRole(t *testing.T) {
	f := newFixture(t)
	disp, safety := f.connect(t, "dispatcher"), f.connect(t, "safety")
	for _, c := range []*client{disp, safety} {
		c.next(t) // retry
		c.next(t) // snapshot; no clock without sim:clock (checked by the events below: nothing else comes first)
	}
	f.ready(t, disp, safety)
	for _, ev := range []string{
		`{"type":"alert","data":{"id":1,"targetRoles":["safety"]}}`,
		`{"type":"order","data":{"id":2}}`,
		`{"type":"message","data":{"id":3}}`,
		`{"type":"operator_changed","data":{"unitId":"DT-101"}}`,
		`{"type":"alert_updated","data":{"id":1,"targetRoles":["dispatcher"]}}`,
		`{"type":"kpi","data":{}}`,
		`{"type":"end"}`,
	} {
		publish(t, f.rdb, realtime.ChannelUIEvents, ev)
	}
	got := strings.Join(disp.collect(t), "\n")
	want := strings.Join([]string{
		`{"type":"order","data":{"id":2}}`, `{"type":"message","data":{"id":3}}`,
		`{"type":"operator_changed","data":{"unitId":"DT-101"}}`,
		`{"type":"alert_updated","data":{"id":1,"targetRoles":["dispatcher"]}}`, `{"type":"kpi","data":{}}`,
	}, "\n")
	if got != want {
		t.Fatalf("dispatcher got\n%s\nwant\n%s", got, want)
	}
	got = strings.Join(safety.collect(t), "\n")
	want = strings.Join([]string{
		`{"type":"alert","data":{"id":1,"targetRoles":["safety"]}}`,
		`{"type":"operator_changed","data":{"unitId":"DT-101"}}`, `{"type":"kpi","data":{}}`,
	}, "\n")
	if got != want {
		t.Fatalf("safety got\n%s\nwant\n%s", got, want)
	}
}

func TestStreamReloadsAccess(t *testing.T) {
	f := newFixture(t)
	c := f.connect(t, "safety")
	c.next(t) // retry
	c.next(t) // snapshot
	f.ready(t, c)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"order","data":{"id":1}}`)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"end"}`)
	if got := c.collect(t); len(got) != 0 {
		t.Fatalf("safety got %q before the access change", got)
	}
	if _, err := f.pool.Exec(t.Context(), `INSERT INTO test_role_access (role_id, access_key) VALUES ('safety', 'dispatch')`); err != nil {
		t.Fatal(err)
	}
	f.rdb.Incr(t.Context(), realtime.KeyAccessVersion)
	// another kind does not reload; the access one does (and is itself forwarded)
	publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"site_changed","data":{"kind":"access"}}`)
	if got := c.next(t); got != `data: {"type":"site_changed","data":{"kind":"access"}}` {
		t.Fatalf("got %s", got)
	}
	deadline := time.Now().Add(waitFor)
	for {
		publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"order","data":{"id":2}}`)
		publish(t, f.rdb, realtime.ChannelUIEvents, `{"type":"end"}`)
		if got := c.collect(t); len(got) > 0 {
			if got[0] != `{"type":"order","data":{"id":2}}` {
				t.Fatalf("got %q", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("access not reloaded after site_changed access")
		}
	}
}

// An open stream notices a new role (its browser loads the menu again) and ends when the account may not see the site.
func TestStreamRechecksAccess(t *testing.T) {
	f := newFixture(t)
	f.h.recheck = 50 * time.Millisecond
	c := f.connect(t, "dispatcher")
	f.ready(t, c)
	until := func(what string, done func(line string, open bool) bool) {
		t.Helper()
		for limit := time.After(waitFor); ; {
			select {
			case s, open := <-c.lines:
				if done(s, open) {
					return
				}
				if !open {
					t.Fatal("stream ended before: " + what)
				}
			case <-limit:
				t.Fatal("not in time: " + what)
			}
		}
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE test_account SET role = 'safety' WHERE id = 'dispatcher'`); err != nil {
		t.Fatal(err)
	}
	until("access event", func(s string, _ bool) bool {
		return strings.Contains(s, `{"type":"site_changed","data":{"kind":"access"}}`)
	})
	if _, err := f.pool.Exec(t.Context(), `UPDATE test_account SET is_active = false WHERE id = 'dispatcher'`); err != nil {
		t.Fatal(err)
	}
	until("end of the stream", func(_ string, open bool) bool { return !open })
}

func TestStreamUnauthorizedJSON(t *testing.T) {
	f := newFixture(t)
	const wantEN = `{"error":{"code":"UNAUTHORIZED","message":"Session ended. Please log in again."}}`
	for name, tc := range map[string]struct {
		hdr  map[string]string
		want string
	}{
		"no session":       {nil, wantUnauthorized},
		"inactive":         {map[string]string{"Cookie": auth.CookieControl + "=" + f.token(t, "manager")}, wantUnauthorized},
		"english cookie":   {map[string]string{"Cookie": "fms_lang=en"}, wantEN},
		"bad bearer":       {map[string]string{"Authorization": "Bearer nope", "Accept-Language": "en"}, wantEN},
		"inactive english": {map[string]string{"Cookie": "fms_lang=en; " + auth.CookieControl + "=" + f.token(t, "manager")}, wantEN},
	} {
		resp := f.open(t, tc.hdr)
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusUnauthorized || strings.TrimSpace(string(b)) != tc.want ||
			resp.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: %d %s %s", name, resp.StatusCode, resp.Header.Get("Content-Type"), b)
		}
	}
	// a Bearer token works like the cookie (D-P4-4)
	resp := f.open(t, map[string]string{"Authorization": "Bearer " + f.token(t, "dispatcher")})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("bearer stream %d", resp.StatusCode)
	}
}
