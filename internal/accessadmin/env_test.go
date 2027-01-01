package accessadmin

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
	"github.com/perspective-team/fms-be/internal/auth/authtest"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops/redisrec"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
)

type env struct {
	pool  *pgxpool.Pool
	core  *pgxpool.Pool
	rdb   *redis.Client
	rec   *redisrec.Recorder
	store *auth.Store
	admin string // control token of the central admin account, who may change roles
	site  string // control token of a site admin: the `access` key, but only to look
	disp  string // control token of a role without it
}

// newEnv is a migrated database (the default access of the migrations) with three accounts: `admin` (full name
// "Admin Sistem", central admin), `siteadmin` and `dispatcher`.
func newEnv(t *testing.T) *env {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	clearRedis(t, rdb)
	t.Cleanup(func() { clearRedis(t, rdb) })
	if _, err := pool.Exec(t.Context(),
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('admin', 'Admin Sistem', 'central_admin', 'x', true), ('siteadmin', 'Andi', 'admin', 'x', true), ('dispatcher', 'Rizky', 'dispatcher', 'x', true)`); err != nil {
		t.Fatal(err)
	}
	e := &env{pool: pool, rdb: rdb, store: authtest.Store(t, pool, rdb)}
	e.core = e.store.Core().Pool()
	e.admin, e.site, e.disp = e.token(t, "admin"), e.token(t, "siteadmin"), e.token(t, "dispatcher")
	e.rec = redisrec.Attach(rdb)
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

func clearRedis(t *testing.T, rdb *redis.Client) {
	t.Helper()
	rdb.Del(context.WithoutCancel(t.Context()), realtime.KeyAccessVersion)
}

func (e *env) server() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	api.UseMiddleware(sitestate.Middleware(sitestate.NewProvider(e.pool, e.rdb)))
	RegisterRoutes(api, NewHandler(NewService(e.store.Core(), e.pool)), e.store)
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

type accessData struct {
	Roles []struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		BaseRole   string   `json:"baseRole"`
		IsBuiltin  bool     `json:"isBuiltin"`
		FullAccess bool     `json:"fullAccess"`
		HomeKey    string   `json:"homeKey"`
		UserCount  int      `json:"userCount"`
		Keys       []string `json:"keys"`
	} `json:"roles"`
	Catalog []struct {
		Key      string   `json:"key"`
		LockedTo []string `json:"lockedTo"`
	} `json:"catalog"`
	Version   int64   `json:"version"`
	CanEdit   bool    `json:"canEdit"`
	UpdatedAt *string `json:"updatedAt"`
	UpdatedBy *string `json:"updatedBy"`
}

func (a accessData) keys(role string) []string {
	for _, r := range a.Roles {
		if r.ID == role {
			return r.Keys
		}
	}
	return nil
}

func (e *env) get(t *testing.T, h http.Handler) accessData {
	t.Helper()
	return data[accessData](t, do(t, h, call{method: http.MethodGet, path: "/api/access", token: e.admin}))
}

// save sends a PUT with the given body as the admin.
func (e *env) save(t *testing.T, h http.Handler, b string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, call{method: http.MethodPut, path: "/api/access", token: e.admin, body: b})
}

// saveBody builds `{"version":v,"roles":[{id, keys, homeKey}]}`.
func saveBody(version int64, role string, keys []string, home string) string {
	k, _ := json.Marshal(keys)
	v, _ := json.Marshal(version)
	return `{"version":` + string(v) + `,"roles":[{"id":"` + role + `","keys":` + string(k) + `,"homeKey":"` + home + `"}]}`
}

func (e *env) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.core.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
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
