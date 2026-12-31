package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/site"
)

const (
	wantUnauthorized = `{"error":{"code":"UNAUTHORIZED","message":"Sesi berakhir. Silakan masuk lagi."}}`
	wantForbidden    = `{"error":{"code":"FORBIDDEN","message":"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses."}}`
	wantTabletLogin  = `{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN."}}`
)

// fixture is a migrated database with one site, three accounts, a unit, an operator and one open operator_session.
// pool is the site account, core the core account.
type fixture struct {
	pool  *pgxpool.Pool
	core  *pgxpool.Pool
	rdb   *redis.Client
	store *Store
	sid   int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	if err := rdb.Del(t.Context(), realtime.KeySimClock).Err(); err != nil { // another package may have left its clock
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO test_account (id, full_name, role, password_hash, is_active) VALUES
		   ('dispatcher', 'Rizky', 'dispatcher', 'x', true), ('safety', 'Dewi', 'safety', 'x', false),
		   ('admin', 'Andi', 'admin', 'x', true)`,
		`INSERT INTO equipment_model (id, class, brand, model, icon) VALUES ('M-DT', 'dump_truck', 'B', 'M', 'i')`,
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-101', 'M-DT', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1001', 'Agus', 'A', 'operator')`,
	} {
		if _, err := pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	var sid int64
	if err := pool.QueryRow(t.Context(), `INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at)
		VALUES ('DT-101', 'OPR-1001', (now() AT TIME ZONE 'Asia/Makassar')::date, 'DS', now()) RETURNING id`).Scan(&sid); err != nil {
		t.Fatal(err)
	}
	core := migratetest.Core(t, pool)
	store := NewStore(NewCore(core, rdb, site.NewList(core), config.Config{}), migratetest.Site, pool, rdb)
	return &fixture{pool: pool, core: core, rdb: rdb, store: store, sid: sid}
}

func (f *fixture) control(t *testing.T, userID string) string {
	t.Helper()
	var hash string
	if err := f.core.QueryRow(t.Context(), `SELECT password_hash FROM account WHERE id = $1`, userID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	tok, err := f.store.Core().IssueControl(t.Context(), userID, PasswordStamp(hash))
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (f *fixture) tablet(t *testing.T) string {
	t.Helper()
	tok, err := f.store.IssueTablet(t.Context(), "DT-101", "OPR-1001", f.sid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.rdb.Del(context.WithoutCancel(t.Context()), realtime.KeyTabletSeen(f.sid)) })
	return tok
}

type whoOut struct {
	Body struct {
		User   ControlUser   `json:"user"`
		Tablet TabletSession `json:"tablet"`
	}
}

// handler serves /user (RequireUser), /settings (RequireAccess settings), /any (RequireAccess, no keys) and
// /tablet (RequireTablet), each echoing what the middleware stored in the context.
func (f *fixture) handler() http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	echo := func(ctx context.Context, _ *struct{}) (*whoOut, error) {
		out := &whoOut{}
		out.Body.User, out.Body.Tablet = UserFrom(ctx), TabletFrom(ctx)
		return out, nil
	}
	for path, mw := range map[string]func(huma.Context, func(huma.Context)){
		"/user":     RequireUser(f.store),
		"/settings": RequireAccess(f.store, access.KeySettings),
		"/any":      RequireAccess(f.store),
		"/tablet":   RequireTablet(f.store),
	} {
		huma.Register(api, huma.Operation{
			OperationID: strings.TrimPrefix(path, "/"), Method: http.MethodGet, Path: path,
			Middlewares: huma.Middlewares{mw},
		}, echo)
	}
	return httpx.Wrap(mux)
}

type roleOut struct {
	Body struct {
		Role string `json:"role"`
	}
}

func echoRole(ctx context.Context, _ *struct{}) (*roleOut, error) {
	out := &roleOut{}
	u := UserFrom(ctx)
	out.Body.Role = u.Role + "/" + u.BaseRole
	return out, nil
}

func get(t *testing.T, h http.Handler, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, h, http.MethodGet, path, hdr)
}

func do(t *testing.T, h http.Handler, method, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func expect(t *testing.T, rec *httptest.ResponseRecorder, status int, body string) {
	t.Helper()
	if got := strings.TrimSpace(rec.Body.String()); rec.Code != status || got != body {
		t.Fatalf("got %d %s\nwant %d %s", rec.Code, got, status, body)
	}
}

func bearer(tok string) map[string]string { return map[string]string{"Authorization": "Bearer " + tok} }

func cookie(name, tok string) map[string]string { return map[string]string{"Cookie": name + "=" + tok} }
