package main

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/database"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// Two sites behind one front router: what one site holds never reaches the other, whatever the address, header or token.

const (
	siteA, siteB = "bka", "wbn"
	operatorsAt  = "/api/master/operators" // any login of the site may read it
	noSite       = `{"error":{"code":"NOT_FOUND","message":"Site tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
)

// Redis numbers of the two sites in these tests: high, so they do not meet the sites of a dev stack on the same Redis.
var testRedisDB = map[string]int{siteA: 12, siteB: 13}

type world struct {
	h      http.Handler
	core   *pgxpool.Pool
	pools  map[string]*pgxpool.Pool
	rdb    map[string]*redis.Client // the Redis number of each site
	tokens map[string]string        // control room token per account
	tablet string                   // tablet token of site A
}

// newWorld has per site one operator named after it, and the accounts disp (A only), both (owner on A, dispatcher on B)
// and dev (every site).
func newWorld(t *testing.T, siteDB func(admin, siteID string) (string, error), change func(*config.Config)) *world {
	t.Helper()
	ctx := t.Context()
	poolA := migratetest.Migrated(t)
	w := &world{
		pools: map[string]*pgxpool.Pool{siteA: poolA, siteB: migratetest.AddSite(t, poolA, siteB)},
		core:  migratetest.Core(t, poolA), rdb: map[string]*redis.Client{}, tokens: map[string]string{},
	}
	admin := migratetest.Admin(t, poolA)
	redisURL := os.Getenv("TEST_REDIS_URL")
	for id, n := range testRedisDB {
		execAll(t, w.pools[id], `INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-9001', 'Operator `+id+`', 'A', 'operator')`)
		execAll(t, admin, `UPDATE core.site SET redis_db = `+strconv.Itoa(n)+` WHERE id = '`+id+`'`)
		c, err := redisx.OpenDB(ctx, redisURL, n)
		if err != nil {
			t.Fatal(err)
		}
		w.rdb[id] = realtime.ForSite(c, id)
		t.Cleanup(func() { _ = c.Close() })
	}
	execAll(t, w.core,
		`INSERT INTO account (id, full_name, password_hash, global_role) VALUES
			('disp', 'D', 'x', NULL), ('both', 'B', 'x', NULL), ('dev', 'V', 'x', 'developer')`,
		`INSERT INTO account_site (account_id, site_id, role_id) VALUES
			('disp', 'bka', 'dispatcher'), ('both', 'bka', 'owner'), ('both', 'wbn', 'dispatcher')`)

	rdb := testenv.Redis(t)
	store := authtest.Store(t, poolA, rdb)
	for _, id := range []string{"disp", "both", "dev"} {
		tok, err := authtest.IssueControl(ctx, store, id)
		if err != nil {
			t.Fatal(err)
		}
		w.tokens[id] = tok
	}
	_, w.tablet = authtest.Tablet(t, poolA, w.rdb[siteA])

	cfg := config.Config{RedisURL: redisURL, SiteMapsDir: t.TempDir(), LogLevel: "info"}
	if change != nil {
		change(&cfg)
	}
	adminURL := databaseURL(t, poolA)
	h, sets, err := newHandler(cfg, w.core, rdb, func(id string) (string, error) { return siteDB(adminURL, id) })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sets.close)
	w.h = h
	return w
}

func asSite(admin, id string) (string, error) {
	return database.AsRole(admin, database.SiteAccount(id), id)
}

func execAll(t *testing.T, pool *pgxpool.Pool, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func databaseURL(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	u, err := url.Parse(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + pool.Config().ConnConfig.Database
	return u.String()
}

func (w *world) call(t *testing.T, method, path, token string, header map[string]string) (int, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func TestSitesAreSeparate(t *testing.T) {
	w := newWorld(t, asSite, nil)
	// every way to name a site: own data, or a refusal without any data
	for _, tc := range []struct {
		name, method, path, who string
		header                  map[string]string
		status                  int
		want                    string
	}{
		{"own site", "GET", "/bka" + operatorsAt, "disp", nil, 200, "Operator bka"},
		{"other site", "GET", "/wbn" + operatorsAt, "disp", nil, 404, noSite},
		{"role on both, A", "GET", "/bka" + operatorsAt, "both", nil, 200, "Operator bka"},
		{"role on both, B", "GET", "/wbn" + operatorsAt, "both", nil, 200, "Operator wbn"},
		{"global role", "GET", "/wbn" + operatorsAt, "dev", nil, 200, "Operator wbn"},
		{"unknown site answers like a refused one", "GET", "/zzz" + operatorsAt, "dev", nil, 404, noSite},
		{"no site", "GET", operatorsAt, "dev", nil, 404, noSite},
		{"no session", "GET", "/bka" + operatorsAt, "", nil, 401, `"UNAUTHORIZED"`},
		{"forged site header", "GET", "/bka" + operatorsAt, "disp", map[string]string{"X-FMS-Site": "wbn"}, 200, "Operator bka"},
		{"forged header without a site", "GET", operatorsAt, "disp", map[string]string{"x-fms-site": "bka"}, 404, noSite},
		{"encoded path, own", "GET", "/bka/%61pi/master/operators", "disp", nil, 200, "Operator bka"},
		{"encoded path, other", "GET", "/wbn/%61pi/master/operators", "disp", nil, 404, noSite},
		{"encoded site", "GET", "/%77bn" + operatorsAt, "dev", nil, 404, `"NOT_FOUND"`},
		{"dots to the other site", "GET", "/bka/%2e%2e/wbn" + operatorsAt, "both", nil, 404, `"NOT_FOUND"`},
		{"site twice", "GET", "/bka/wbn" + operatorsAt, "both", nil, 404, `"NOT_FOUND"`},
		{"route without a site under a site", "GET", "/bka/api/auth/me", "dev", nil, 404, noSite},
		{"owner reads", "GET", "/bka" + operatorsAt, "both", nil, 200, "Operator bka"},
		{"owner writes", "POST", "/bka/api/dispatch/orders", "both", nil, 403, `"FORBIDDEN"`},
		{"owner writes, encoded", "DELETE", "/bka/%61pi/fleets/F1", "both", nil, 403, `"FORBIDDEN"`},
	} {
		code, body := w.call(t, tc.method, tc.path, w.tokens[tc.who], tc.header)
		if code != tc.status || !strings.Contains(body, tc.want) {
			t.Errorf("%s: %s %s = %d %s, want %d %s", tc.name, tc.method, tc.path, code, body, tc.status, tc.want)
		}
	}
	// a site that is switched off is gone for everybody within the cache time of the list, and at once for the session check
	execAll(t, migratetest.Admin(t, w.core), `UPDATE core.site SET is_active = false WHERE id = 'wbn'`)
	if code, body := w.call(t, "GET", "/wbn"+operatorsAt, w.tokens["dev"], nil); code != 404 || body != noSite {
		t.Errorf("inactive site = %d %s", code, body)
	}
}

func TestTabletTokenStaysOnItsSite(t *testing.T) {
	const login = "TABLET_LOGIN_REQUIRED"
	w := newWorld(t, asSite, func(c *config.Config) { c.LegacyTabletSite = siteA })
	for path, refused := range map[string]bool{
		"/bka/api/tablet/state": false, "/wbn/api/tablet/state": true, "/wbn/api/tablet/stream": true,
		"/api/tablet/state": false, // LEGACY_TABLET_SITE
	} {
		code, body := w.call(t, "GET", path, w.tablet, nil)
		if got := strings.Contains(body, login); got != refused || refused && code != 401 {
			t.Errorf("%s = %d %s, want refused %v", path, code, body, refused)
		}
	}
	// a control room token is no tablet session and the other way round
	if code, body := w.call(t, "GET", "/bka/api/tablet/state", w.tokens["dev"], nil); code != 401 || !strings.Contains(body, login) {
		t.Errorf("control token on the tablet = %d %s", code, body)
	}
	if code, body := w.call(t, "GET", "/bka"+operatorsAt, w.tablet, nil); code != 401 {
		t.Errorf("tablet token in the control room = %d %s", code, body)
	}

	off := newWorld(t, asSite, nil)
	if code, body := off.call(t, "GET", "/api/tablet/state", off.tablet, nil); code != 404 || body != noSite {
		t.Errorf("without LEGACY_TABLET_SITE = %d %s", code, body)
	}
}

// One site that cannot be opened or reached leaves the other working.
func TestOneSiteDown(t *testing.T) {
	w := newWorld(t, func(admin, id string) (string, error) {
		if id == siteB {
			return "postgres://fms:x@127.0.0.1:1/fms?sslmode=disable", nil
		}
		return asSite(admin, id)
	}, nil)
	if code, body := w.call(t, "GET", "/wbn"+operatorsAt, w.tokens["dev"], nil); code != 500 || strings.Contains(body, "Operator") {
		t.Errorf("site down = %d %s", code, body)
	}
	if code, body := w.call(t, "GET", "/bka"+operatorsAt, w.tokens["dev"], nil); code != 200 || !strings.Contains(body, "Operator bka") {
		t.Errorf("other site = %d %s", code, body)
	}
	// the wall keeps both cards; only the alerts of the site without a database are missing
	code, body := w.call(t, "GET", "/api/sites/tv", w.tokens["dev"], nil)
	if code != 200 || !strings.Contains(body, `"id":"bka"`) || !strings.Contains(body, `"id":"wbn"`) || strings.Count(body, `"alerts":null`) != 1 {
		t.Errorf("wall = %d %s", code, body)
	}
}

// An account gets a card only for the sites it may open.
func TestSiteCards(t *testing.T) {
	w := newWorld(t, asSite, nil)
	for who, want := range map[string]string{"disp": "bka", "both": "bka wbn", "dev": "bka wbn"} {
		for _, path := range []string{"/api/sites", "/api/sites/tv"} {
			code, body := w.call(t, "GET", path, w.tokens[who], nil)
			got := []string{}
			for _, id := range []string{siteA, siteB} {
				if strings.Contains(body, `"id":"`+id+`"`) {
					got = append(got, id)
				}
			}
			if code != 200 || strings.Join(got, " ") != want {
				t.Errorf("%s %s = %d %v, want %s", who, path, code, got, want)
			}
		}
	}
	if code, _ := w.call(t, "GET", "/api/sites", "", nil); code != 401 {
		t.Errorf("no session = %d", code)
	}
}

// A wall of an account that can only look stays logged in: its session is extended at the first look and then once an hour.
// Other accounts keep theirs.
func TestWallStaysLoggedIn(t *testing.T) {
	w := newWorld(t, asSite, nil)
	execAll(t, w.core, `INSERT INTO account_site (account_id, site_id, role_id) VALUES ('disp', 'wbn', 'owner')`,
		`UPDATE account_site SET role_id = 'owner' WHERE account_id = 'both'`)
	for _, c := range []struct {
		who  string
		want bool
	}{{"both", true}, {"both", false}, {"disp", false}, {"dev", false}} {
		who, want := c.who, c.want
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/sites/tv", nil)
		req.Header.Set("Authorization", "Bearer "+w.tokens[who])
		rec := httptest.NewRecorder()
		w.h.ServeHTTP(rec, req)
		if _, got := rec.Header()["Set-Cookie"]; rec.Code != 200 || got != want {
			t.Errorf("%s = %d, cookie %v, want %v", who, rec.Code, got, want)
		}
	}
}

// Redis pub/sub ignores the database number, so only the channel prefix keeps the streams apart.
func TestStreamsAreSeparate(t *testing.T) { //nolint:cyclop // one scenario, two streams
	w := newWorld(t, asSite, nil)
	srv := httptest.NewServer(w.h)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), waitFor)
	defer cancel()
	open := func(id string) <-chan string {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/"+id+"/api/stream", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+w.tokens["dev"])
		resp, err := srv.Client().Do(req) //nolint:bodyclose // closed below
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s stream = %d", id, resp.StatusCode)
		}
		lines := make(chan string, 1000)
		go func() {
			defer close(lines)
			for s := bufio.NewScanner(resp.Body); s.Scan(); {
				lines <- s.Text()
			}
		}()
		return lines
	}
	streams := map[string]<-chan string{siteA: open(siteA), siteB: open(siteB)}
	// each site gets its own mark; repeated because a subscription may start after the stream answered
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	seen := map[string]bool{}
	for len(seen) < 2 {
		select {
		case <-ctx.Done():
			t.Fatalf("marks seen: %v", seen)
		case <-tick.C:
			for id, rdb := range w.rdb {
				if err := rdb.Publish(ctx, realtime.ChannelUIEvents, `{"type":"alert","mark":"mark-`+id+`"}`).Err(); err != nil {
					t.Fatal(err)
				}
			}
		case l := <-streams[siteA]:
			if markOf(t, l, siteA, siteB) {
				seen[siteA] = true
			}
		case l := <-streams[siteB]:
			if markOf(t, l, siteB, siteA) {
				seen[siteB] = true
			}
		}
	}
}

func markOf(t *testing.T, line, own, other string) bool {
	t.Helper()
	if strings.Contains(line, "mark-"+other) {
		t.Fatalf("stream of %s got an event of %s: %s", own, other, line)
	}
	return strings.Contains(line, "mark-"+own)
}

// The same page context at both addresses: without a site only the account, on a site also the session with its role.
func TestUIContextPerSite(t *testing.T) {
	w := newWorld(t, asSite, nil)
	cookie := map[string]string{"Cookie": auth.CookieControl + "=" + w.tokens["disp"]}
	for path, want := range map[string]string{
		"/api/ui/context": `"account":{"id":"disp"`, "/bka/api/ui/context": `"role":"dispatcher"`, "/wbn/api/ui/context": `"session":null`,
	} {
		code, body := w.call(t, "GET", path, "", cookie)
		if code != 200 || !strings.Contains(body, want) {
			t.Errorf("%s = %d %s, want %s", path, code, body, want)
		}
		if path == "/api/ui/context" && strings.Contains(body, `"session"`) {
			t.Errorf("no site, but a session: %s", body)
		}
	}
}
