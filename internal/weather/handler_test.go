package weather

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

// simNow is Monday 2 March 2020 10:00 WITA: the day shift (06:00 to 18:00 WITA) of shift date 2020-03-02 is running.
const (
	simNow     = "2020-03-02T02:00:00.000Z"
	shiftStart = "2020-03-01T22:00:00.000Z"

	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	badCondition     = `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (condition): Pilihan tidak valid: diharapkan salah satu dari ` +
		`\"cerah\"|\"berawan\"|\"hujan_ringan\"|\"hujan_lebat\"|\"kabut\"."}}`
)

type env struct {
	pool *pgxpool.Pool
	rdb  *redis.Client
	rec  *redisrec.Recorder
	svc  *Service
	h    http.Handler
	tok  map[string]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	// dispatcher may use the dispatch key and see the weather, manager only sees it
	for _, role := range []string{"dispatcher", "manager"} {
		if _, err := pool.Exec(t.Context(), `INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES ($1, $1, $1, 'x', true)`, role); err != nil {
			t.Fatal(err)
		}
	}
	rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simNow)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(t.Context()), realtime.KeySimClock, realtime.StreamOps) })
	rec := redisrec.Attach(rdb)
	provider := sitestate.NewProvider(pool, rdb)
	svc := NewService(pool, rdb)
	store := auth.NewStore(pool, rdb, config.Config{})
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(provider))
	RegisterRoutes(api, NewHandler(svc), auth.RequireAccess(store), auth.RequireAccess(store, access.KeyDispatch))
	e := &env{pool: pool, rdb: rdb, rec: rec, svc: svc, h: httpx.Wrap(mux), tok: map[string]string{}}
	for _, u := range []string{"dispatcher", "manager"} {
		tok, err := store.IssueControl(t.Context(), u)
		if err != nil {
			t.Fatal(err)
		}
		e.tok[u] = tok
	}
	return e
}

func (e *env) do(t *testing.T, method, user, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/api/weather", strings.NewReader(body))
	if user != "" {
		req.Header.Set("Cookie", auth.CookieControl+"="+e.tok[user])
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func wantBody(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != want {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, want)
	}
}

// weather.controller.test.ts "hujan": the simulator is told first (cmd:sim), then the worker (evt:ops); the answer is the
// condition and the site time.
func TestSetWeatherPublishes(t *testing.T) {
	e := newEnv(t)
	rec := e.do(t, http.MethodPost, "dispatcher", `{"condition":"hujan_lebat"}`)
	wantBody(t, rec, http.StatusOK, `{"data":{"condition":"hujan_lebat","since":"`+simNow+`"}}`)
	want := []string{
		`PUBLISH cmd:sim {"cmd":"weather","condition":"hujan_lebat"}`,
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"weather_changed","condition":"hujan_lebat"}`,
	}
	if got := e.rec.Lines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("redis writes\n got  %q\n want %q", got, want)
	}
}

// "kondisi tidak dikenal ditolak sebelum dikirim" and "tanpa hak akses Dispatch: 403, tidak ada yang dikirim"; the messages
// are the ones zod 4.6.7 of the old repo gives (a wrong type and null are an invalid option too).
func TestSetWeatherRefused(t *testing.T) {
	e := newEnv(t)
	for _, body := range []string{`{"condition":"badai"}`, `{}`, `{"condition":5}`, `{"condition":null}`} {
		wantBody(t, e.do(t, http.MethodPost, "dispatcher", body), http.StatusBadRequest, badCondition)
	}
	wantBody(t, e.do(t, http.MethodPost, "dispatcher", `[]`), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid: Input tidak valid: diharapkan object, diterima array."}}`)
	wantBody(t, e.do(t, http.MethodPost, "manager", `{"condition":"cerah"}`), http.StatusForbidden, wantForbidden)
	wantBody(t, e.do(t, http.MethodPost, "manager", `{`), http.StatusForbidden, wantForbidden)
	wantBody(t, e.do(t, http.MethodPost, "", `{"condition":"cerah"}`), http.StatusUnauthorized, wantUnauthorized)
	wantBody(t, e.do(t, http.MethodPost, "dispatcher", `{`), http.StatusBadRequest,
		`{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`)
	if got := e.rec.Lines(); len(got) != 0 {
		t.Errorf("a refused request sent %q", got)
	}
}

// SetWeather (used by the demo scenarios): same two writes, no result; an unknown condition is refused before anything is sent.
func TestSetWeatherService(t *testing.T) {
	e := newEnv(t)
	if err := e.svc.SetWeather(t.Context(), "cerah", "dispatcher"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`PUBLISH cmd:sim {"cmd":"weather","condition":"cerah"}`,
		`XADD evt:ops {"ts":"` + simNow + `","actor":"dispatcher","type":"weather_changed","condition":"cerah"}`,
	}
	if got := e.rec.Lines(); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("redis writes\n got  %q\n want %q", got, want)
	}
	e.rec.Reset()
	if err := e.svc.SetWeather(t.Context(), "badai", "dispatcher"); err == nil {
		t.Error("an unknown condition was accepted")
	}
	// nothing is sent, neither to the simulator (PUBLISH cmd:sim) nor to the worker (XADD evt:ops)
	if got := e.rec.Lines(); len(got) != 0 {
		t.Errorf("an unknown condition sent %q", got)
	}
}

// "GET: semua pengguna control room, tanpa catatan = cerah" (also the manager, who has no Dispatch key).
func TestWeatherStateEmpty(t *testing.T) {
	e := newEnv(t)
	for _, u := range []string{"manager", "dispatcher"} {
		wantBody(t, e.do(t, http.MethodGet, u, ""), http.StatusOK,
			`{"data":{"condition":"cerah","since":null,"shiftStart":"`+shiftStart+`","now":"`+simNow+`","rainS":0,"rains":[]}}`)
	}
	wantBody(t, e.do(t, http.MethodGet, "", ""), http.StatusUnauthorized, wantUnauthorized)
}

// The records that touch the running shift count: the weather is the one still open, the rain seconds are the rain inside
// the shift up to now (rounded), and the list has the rain records only (open one with endedAt null).
func TestWeatherStateWithRain(t *testing.T) {
	e := newEnv(t)
	if _, err := e.pool.Exec(t.Context(), `INSERT INTO weather_log (started_at, ended_at, condition) VALUES
	  ('2020-03-01T20:00:00Z', '2020-03-01T22:30:00Z', 'berawan'),
	  ('2020-03-01T10:00:00Z', '2020-03-01T11:00:00Z', 'hujan_lebat'),
	  ('2020-03-02T00:00:00Z', '2020-03-02T00:30:00.400Z', 'hujan_ringan'),
	  ('2020-03-02T00:30:00.400Z', '2020-03-02T01:30:00Z', 'cerah'),
	  ('2020-03-02T01:30:00Z', NULL, 'hujan_lebat')`); err != nil {
		t.Fatal(err)
	}
	// rain: 00:00:00 to 00:30:00.4 (1800.4 s) and 01:30 to 02:00 (1800 s) = 3600.4 s, rounded to 3600
	wantBody(t, e.do(t, http.MethodGet, "dispatcher", ""), http.StatusOK,
		`{"data":{"condition":"hujan_lebat","since":"2020-03-02T01:30:00.000Z","shiftStart":"`+shiftStart+`","now":"`+simNow+`","rainS":3600,`+
			`"rains":[{"condition":"hujan_ringan","startedAt":"2020-03-02T00:00:00.000Z","endedAt":"2020-03-02T00:30:00.400Z"},`+
			`{"condition":"hujan_lebat","startedAt":"2020-03-02T01:30:00.000Z","endedAt":null}]}}`)
}
