package activity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

// testNow is the clock of the old test, a day far ahead so only the rows of the test fall in "today".
var testNow = time.Date(2030, 1, 15, 6, 0, 0, 0, time.UTC)

// at is testNow minus h hours.
func at(h float64) time.Time { return testNow.Add(-time.Duration(h * float64(time.Hour))) }

type env struct {
	pool  *pgxpool.Pool
	rdb   *redis.Client
	store *auth.Store
	clock time.Time // what the service thinks "now" is
	dev   string    // control token of the developer (has the `activity` key)
	admin string    // control token of the admin (the key is locked to developer)
	disp  string
}

// newEnv is a migrated database with the accounts admin ("Admin Sistem"), dispatcher ("Rizky") and developer, a unit
// and an operator.
func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	hash, err := bcrypt.GenerateFromPassword([]byte("benar"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('admin', 'Admin Sistem', 'admin', '` + string(hash) + `', true), ('dispatcher', 'Rizky', 'dispatcher', 'x', true),
		   ('dev', 'Dev Satu', 'developer', 'x', true)`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M-DT', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus', 'A', 'operator')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	e := &env{pool: pool, rdb: rdb, store: authtest.Store(t, pool, rdb), clock: testNow}
	e.dev, e.admin, e.disp = e.token(t, "dev"), e.token(t, "admin"), e.token(t, "dispatcher")
	return e
}

func (e *env) token(t *testing.T, user string) string {
	t.Helper()
	tok, err := authtest.IssueControl(t.Context(), e.store, user)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *env) server() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(NewService(e.pool, e.store, WithClock(func() time.Time { return e.clock }))), e.store)
	return httpx.Wrap(mux)
}

// seed is the rows of the old `seed`: three audit rows of core, one of the site and one tablet session, at fixed hours before `now`.
func (e *env) seed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	core := e.store.Core().Pool()
	if _, err := core.Exec(ctx, `INSERT INTO core.audit_log (ts, actor, action, entity, entity_id, data) VALUES
		($1, 'admin', 'login', 'app_user', 'admin', '{"ip": "10.1.2.3", "ua": "Mozilla/5.0 Chrome/131.0"}'),
		($2, NULL, 'login_failed', 'app_user', NULL, '{"ip": "10.9.9.9", "username": "tamu", "reason": "unknown_user"}'),
		($3, 'dispatcher', 'logout', 'app_user', 'dispatcher', '{"ip": "direct"}')`, at(1), at(3), at(4)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO audit_log (ts, actor, action, entity, entity_id, data)
		   VALUES ($1, 'admin', 'fleet_update', 'fleet', 'F2', '{"name": "Fleet 100%"}')`, []any{at(2)}},
		{`INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout)
		   VALUES ('DT-101', 'OPR-1001', '2030-01-15', 'DS', $1, $2, 100.5, 108)`, []any{at(5), at(0.5)}},
	} {
		if _, err := e.pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
}

type call struct {
	method, path, token, lang string
}

func do(t *testing.T, h http.Handler, c call) *httptest.ResponseRecorder {
	t.Helper()
	if c.method == "" {
		c.method = http.MethodGet
	}
	req := httptest.NewRequestWithContext(t.Context(), c.method, c.path, nil)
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

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	if rec.Code != status || body(rec) != want {
		t.Errorf("got %d %s\nwant %d %s", rec.Code, body(rec), status, want)
	}
}

type activityData struct {
	PeriodLabel string `json:"periodLabel"`
	Total       int    `json:"total"`
	Items       []struct {
		ID    string `json:"id"`
		At    string `json:"at"`
		Kind  string `json:"kind"`
		Actor *struct {
			ID   string  `json:"id"`
			Name *string `json:"name"`
			Role *string `json:"role"`
		} `json:"actor"`
		Action   string         `json:"action"`
		Entity   *string        `json:"entity"`
		EntityID *string        `json:"entityId"`
		IP       *string        `json:"ip"`
		UA       *string        `json:"ua"`
		Data     map[string]any `json:"data"`
	} `json:"items"`
	Summary struct {
		Logins, Failed, Users, Changes, Tablet int
	} `json:"summary"`
	Users []struct {
		ID, Name string
		Role     *string
	} `json:"users"`
}

func (a activityData) kinds() []string {
	out := make([]string, len(a.Items))
	for i, it := range a.Items {
		out[i] = it.Kind
	}
	return out
}

// get is the JSON answer of GET /api/activity as the developer.
func (e *env) get(t *testing.T, h http.Handler, query string) activityData {
	t.Helper()
	rec := do(t, h, call{path: "/api/activity?" + query, token: e.dev})
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, body(rec))
	}
	var out struct {
		Data activityData `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", body(rec), err)
	}
	return out.Data
}
