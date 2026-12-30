package shiftplan

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

// Site clock of the old shifts.service.test.ts: Saturday 7 Nov 2026 10.00 WITA, the day shift is running.
const nowDS = "2026-11-07T02:00:00.000Z"

// The four hours of the old test inputs, and the save bodies built from them (expectTransitionStart is the end of the
// running day shift: 18.00 WITA, 10:00Z).
const (
	inputA = `"dsStart":"07:00","nsStart":"19:00","dsIshomaStart":"12:30","nsIshomaStart":"00:30"`
	inputB = `"dsStart":"05:00","nsStart":"17:00","dsIshomaStart":"10:30","nsIshomaStart":"22:30"`
	saveA  = `{` + inputA + `,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":null}`
	saveB  = `{` + inputB + `,"expectTransitionStart":"2026-11-07T10:00:00.000Z","expectScheduledId":null}`
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	store *auth.Store
	admin string // control token of a role with the `shifts` key
	disp  string // control token of a role without it
}

// newEnv is a migrated database (the first schedule version only), the site clock at simTime and two control sessions.
func newEnv(t *testing.T, simTime string) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	clearRedis(t, rdb)
	t.Cleanup(func() { clearRedis(t, rdb) })
	if err := rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simTime).Err(); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('admin', 'Andi', 'admin', 'x', true), ('dispatcher', 'Rizky', 'dispatcher', 'x', true)`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	store := auth.NewStore(pool, rdb, config.Config{})
	e := &env{pool: pool, rdb: rdb, store: store}
	e.admin, e.disp = e.token(t, "admin"), e.token(t, "dispatcher")
	e.rec = redisrec.Attach(rdb)
	return e
}

func (e *env) token(t *testing.T, user string) string {
	t.Helper()
	tok, err := e.store.IssueControl(t.Context(), user)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// clearRedis removes what these tests write to the slot Redis.
func clearRedis(t *testing.T, rdb *redis.Client) {
	t.Helper()
	rdb.Del(context.WithoutCancel(t.Context()), realtime.KeySimClock, realtime.KeyShiftSchedule, realtime.KeyShiftScheduleVersion, realtime.KeyAccessVersion)
}

func (e *env) setClock(t *testing.T, simTime string) {
	t.Helper()
	if err := e.rdb.HSet(t.Context(), realtime.KeySimClock, "simTime", simTime).Err(); err != nil {
		t.Fatal(err)
	}
}

func (e *env) server() http.Handler { return e.serverBrand("") }

// serverBrand is server with FMS_BRAND set to id.
func (e *env) serverBrand(id string) http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	site := sitestate.NewProvider(e.pool, e.rdb).WithBrand(id)
	api.UseMiddleware(sitestate.Middleware(site))
	RegisterRoutes(api, NewHandler(NewService(e.pool, e.rdb, site)), e.store)
	return httpx.Wrap(mux)
}

type call struct {
	method, path, body, token, lang string
}

func do(t *testing.T, h http.Handler, c call) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), c.method, c.path, strings.NewReader(c.body))
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.lang != "" {
		req.Header.Set("Cookie", i18n.LocaleCookie+"="+c.lang)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func body(rec *httptest.ResponseRecorder) string { return strings.TrimSpace(rec.Body.String()) }

// expect fails unless the answer has this status and exact body.
func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status || body(rec) != want {
		t.Errorf("got %d %s\nwant %d %s", rec.Code, body(rec), status, want)
	}
}

// overview is the data of the overview answers.
type overview struct {
	Now             string `json:"now"`
	IshomaWindowMin int    `json:"ishomaWindowMin"`
	Ishoma          struct {
		DurationMin int `json:"durationMin"`
		Groups      int `json:"groups"`
	} `json:"ishoma"`
	Versions []version `json:"versions"`
}

type version struct {
	ID              int     `json:"id"`
	EffectiveFrom   *string `json:"effectiveFrom"`
	TransitionStart *string `json:"transitionStart"`
	DSStart         string  `json:"dsStart"`
	NSStart         string  `json:"nsStart"`
	DSIshomaStart   string  `json:"dsIshomaStart"`
	NSIshomaStart   string  `json:"nsIshomaStart"`
	Status          string  `json:"status"`
	CreatedByName   *string `json:"createdByName"`
	CreatedAt       string  `json:"createdAt"`
	CancelledAt     *string `json:"cancelledAt"`
	CancelledByName *string `json:"cancelledByName"`
}

// data decodes `{ "data": ... }` of a 200 answer.
func data[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, body(rec))
	}
	var out struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", body(rec), err)
	}
	return out.Data
}

// statuses of the versions that are not cancelled, newest first.
func statuses(o overview) []string {
	var out []string
	for _, v := range o.Versions {
		if v.Status != "cancelled" {
			out = append(out, v.Status)
		}
	}
	return out
}

func (e *env) count(t *testing.T, where string) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(t.Context(), `SELECT count(*) FROM shift_schedule WHERE `+where).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// published checks the evt:ops and pub/sub writes since the last reset.
func (e *env) published(t *testing.T, want ...string) {
	t.Helper()
	if got := e.rec.Lines(); !slices.Equal(got, want) {
		t.Errorf("published\n got  %q\n want %q", got, want)
	}
}
