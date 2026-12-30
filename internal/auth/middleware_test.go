package auth

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	echoDispatcher = `{"user":{"UserID":"dispatcher","Role":"dispatcher","BaseRole":"dispatcher","Name":"Rizky"},"tablet":{"UnitID":"","OperatorID":"","SessionID":0}}`
	echoAdmin      = `{"user":{"UserID":"admin","Role":"admin","BaseRole":"admin","Name":"Andi"},"tablet":{"UnitID":"","OperatorID":"","SessionID":0}}`
)

func echoTablet(sid int64) string {
	return `{"user":{"UserID":"","Role":"","BaseRole":"","Name":""},"tablet":{"UnitID":"DT-101","OperatorID":"OPR-1001","SessionID":` +
		strconv.FormatInt(sid, 10) + `}}`
}

func TestRequireUserCookieAndBearer(t *testing.T) {
	f := newFixture(t)
	h, tok := f.handler(), f.control(t, "dispatcher")
	expect(t, get(t, h, "/user", cookie(CookieControl, tok)), http.StatusOK, echoDispatcher)
	expect(t, get(t, h, "/user", bearer(tok)), http.StatusOK, echoDispatcher)
	expect(t, get(t, h, "/user", map[string]string{"Authorization": "bearer " + tok}), http.StatusOK, echoDispatcher)
	expect(t, get(t, h, "/user", nil), http.StatusUnauthorized, wantUnauthorized)
	// the control token in the tablet cookie is not a control session
	expect(t, get(t, h, "/user", cookie(CookieTablet, tok)), http.StatusUnauthorized, wantUnauthorized)
	for _, bad := range []string{"abc", "", tok + "x", strings.Repeat("A", 43)} {
		expect(t, get(t, h, "/user", bearer(bad)), http.StatusUnauthorized, wantUnauthorized)
		expect(t, get(t, h, "/user", cookie(CookieControl, bad)), http.StatusUnauthorized, wantUnauthorized)
	}
}

// D-P4-4: with both, the Bearer token decides, also when it is not valid (no fallback to the cookie).
func TestBearerWinsOverCookie(t *testing.T) {
	f := newFixture(t)
	h := f.handler()
	disp, admin := f.control(t, "dispatcher"), f.control(t, "admin")
	hdr := cookie(CookieControl, disp)
	hdr["Authorization"] = "Bearer " + admin
	expect(t, get(t, h, "/user", hdr), http.StatusOK, echoAdmin)
	hdr["Authorization"] = "Bearer nope"
	expect(t, get(t, h, "/user", hdr), http.StatusUnauthorized, wantUnauthorized)
	// a Basic header is not a Bearer: the cookie decides
	hdr["Authorization"] = "Basic abc"
	expect(t, get(t, h, "/user", hdr), http.StatusOK, echoDispatcher)
}

func TestExpiredTokenUnauthorized(t *testing.T) {
	f := newFixture(t)
	h, tok, tab := f.handler(), f.control(t, "dispatcher"), f.tablet(t)
	for _, pool := range []*pgxpool.Pool{f.pool, f.core} {
		if _, err := pool.Exec(t.Context(), `UPDATE auth_session SET expires_at = now() - interval '1 second'`); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, get(t, h, "/user", bearer(tok)), http.StatusUnauthorized, wantUnauthorized)
	expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusUnauthorized, wantTabletLogin)
}

func TestTokenLifetimeIs13Hours(t *testing.T) {
	f := newFixture(t)
	f.control(t, "dispatcher")
	var secs float64
	if err := f.core.QueryRow(t.Context(), `SELECT extract(epoch FROM expires_at - created_at) FROM auth_session`).Scan(&secs); err != nil {
		t.Fatal(err)
	}
	if secs != 13*3600 {
		t.Fatalf("lifetime %v s, want %d", secs, 13*3600)
	}
}

func TestRevokedTokenUnauthorized(t *testing.T) {
	f := newFixture(t)
	h, tok, tab := f.handler(), f.control(t, "dispatcher"), f.tablet(t)
	other := f.control(t, "dispatcher")
	if err := errors.Join(f.store.Core().Revoke(t.Context(), tok), f.store.Revoke(t.Context(), tab)); err != nil {
		t.Fatal(err)
	}
	expect(t, get(t, h, "/user", cookie(CookieControl, tok)), http.StatusUnauthorized, wantUnauthorized)
	expect(t, get(t, h, "/tablet", cookie(CookieTablet, tab)), http.StatusUnauthorized, wantTabletLogin)
	// revoking one token leaves the user's other sessions alone
	expect(t, get(t, h, "/user", bearer(other)), http.StatusOK, echoDispatcher)
	// revoking a malformed, unknown or already revoked token is not an error
	for _, x := range []string{"", "abc", tok} {
		if err := errors.Join(f.store.Core().Revoke(t.Context(), x), f.store.Revoke(t.Context(), x)); err != nil {
			t.Errorf("Revoke(%q) = %v", x, err)
		}
	}
}

func TestRequireTablet(t *testing.T) {
	f := newFixture(t)
	h, tab := f.handler(), f.tablet(t)
	expect(t, get(t, h, "/tablet", cookie(CookieTablet, tab)), http.StatusOK, echoTablet(f.sid))
	expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusOK, echoTablet(f.sid))
	expect(t, get(t, h, "/tablet", nil), http.StatusUnauthorized, wantTabletLogin)
	expect(t, get(t, h, "/tablet", bearer("abc")), http.StatusUnauthorized, wantTabletLogin)
	// a tablet token is not a control session
	expect(t, get(t, h, "/user", bearer(tab)), http.StatusUnauthorized, wantUnauthorized)
	expect(t, get(t, h, "/user", cookie(CookieControl, tab)), http.StatusUnauthorized, wantUnauthorized)
}

// The operator_session was closed by another login (or shift end): the token is no longer a session, like old
// requireTablet's sessionActive check.
func TestTabletTokenClosedOperatorSession(t *testing.T) {
	f := newFixture(t)
	h, tab := f.handler(), f.tablet(t)
	if _, err := f.pool.Exec(t.Context(), `UPDATE operator_session SET logout_at = now() WHERE id = $1`, f.sid); err != nil {
		t.Fatal(err)
	}
	expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusUnauthorized, wantTabletLogin)
}

// B-14 (fixed old bug): after a reseed the ids restart, so an open operator_session can carry the token's id for
// another unit or operator. The token must not attach to it.
func TestTabletTokenReusedSessionID(t *testing.T) {
	f := newFixture(t)
	h, tab := f.handler(), f.tablet(t)
	for _, q := range []string{
		`INSERT INTO unit (id, model_id, class) VALUES ('DT-102', 'M-DT', 'dump_truck')`,
		`INSERT INTO operator (id, full_name, crew, role) VALUES ('OPR-1002', 'Nina', 'B', 'operator')`,
	} {
		if _, err := f.pool.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	for _, set := range []string{
		`unit_id = 'DT-102', operator_id = 'OPR-1001'`, `unit_id = 'DT-101', operator_id = 'OPR-1002'`,
	} {
		if _, err := f.pool.Exec(t.Context(), `UPDATE operator_session SET `+set+` WHERE id = $1`, f.sid); err != nil {
			t.Fatal(err)
		}
		expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusUnauthorized, wantTabletLogin)
	}
}

func TestControlTokenOnTabletEndpoint(t *testing.T) {
	f := newFixture(t)
	h, tok := f.handler(), f.control(t, "dispatcher")
	expect(t, get(t, h, "/tablet", bearer(tok)), http.StatusUnauthorized, wantTabletLogin)
	expect(t, get(t, h, "/tablet", cookie(CookieTablet, tok)), http.StatusUnauthorized, wantTabletLogin)
	expect(t, get(t, h, "/tablet", cookie(CookieControl, tok)), http.StatusUnauthorized, wantTabletLogin)
}

// old touchTablet: tablet:seen:<sid> = {"wall":<Date.now()>,"sim":<siteNow ms>} EX 86400 on every authorised request.
func TestRequireTabletTouchesSeen(t *testing.T) {
	f := newFixture(t)
	h, tab := f.handler(), f.tablet(t)
	ctx := t.Context()
	f.rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2026-12-05T01:02:03.456Z")
	t.Cleanup(func() { f.rdb.Del(ctx, realtime.KeySimClock) })
	key := realtime.KeyTabletSeen(f.sid)

	expect(t, get(t, h, "/tablet", nil), http.StatusUnauthorized, wantTabletLogin)
	if n := f.rdb.Exists(ctx, key).Val(); n != 0 {
		t.Fatalf("a refused request wrote %s", key)
	}
	before := time.Now().UnixMilli()
	expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusOK, echoTablet(f.sid))
	raw := f.rdb.Get(ctx, key).Val()
	var v struct{ Wall, Sim int64 }
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, `{"wall":`) || v.Sim != time.Date(2026, 12, 5, 1, 2, 3, 456e6, time.UTC).UnixMilli() ||
		v.Wall < before || v.Wall > time.Now().UnixMilli() {
		t.Fatalf("%s = %s", key, raw)
	}
	if ttl := f.rdb.TTL(ctx, key).Val(); ttl <= 86390*time.Second || ttl > 86400*time.Second {
		t.Fatalf("TTL %v, want 86400 s", ttl)
	}
}

func TestInactiveUserUnauthorized(t *testing.T) {
	f := newFixture(t)
	h := f.handler()
	tok := f.control(t, "safety") // is_active false
	expect(t, get(t, h, "/user", bearer(tok)), http.StatusUnauthorized, wantUnauthorized)
	// deactivated after login
	disp := f.control(t, "dispatcher")
	expect(t, get(t, h, "/user", bearer(disp)), http.StatusOK, echoDispatcher)
	if _, err := f.pool.Exec(t.Context(), `UPDATE test_account SET is_active = false WHERE id = 'dispatcher'`); err != nil {
		t.Fatal(err)
	}
	expect(t, get(t, h, "/user", bearer(disp)), http.StatusUnauthorized, wantUnauthorized)
}

// Role and name are read from the account on every request, never from the token (old currentUser, audit #2).
func TestRoleReadFromDB(t *testing.T) {
	f := newFixture(t)
	h, tok := f.handler(), f.control(t, "dispatcher")
	expect(t, get(t, h, "/settings", bearer(tok)), http.StatusForbidden, wantForbidden)
	if _, err := f.pool.Exec(t.Context(), `UPDATE test_account SET role = 'admin', full_name = 'Rizky A' WHERE id = 'dispatcher'`); err != nil {
		t.Fatal(err)
	}
	expect(t, get(t, h, "/settings", bearer(tok)), http.StatusOK,
		`{"user":{"UserID":"dispatcher","Role":"admin","BaseRole":"admin","Name":"Rizky A"},"tablet":{"UnitID":"","OperatorID":"","SessionID":0}}`)
}

// old requireAccess: 401 before 403; no keys means login only.
func TestRequireAccess(t *testing.T) {
	f := newFixture(t)
	h := f.handler()
	expect(t, get(t, h, "/settings", nil), http.StatusUnauthorized, wantUnauthorized)
	expect(t, get(t, h, "/any", nil), http.StatusUnauthorized, wantUnauthorized)
	disp, admin := f.control(t, "dispatcher"), f.control(t, "admin")
	expect(t, get(t, h, "/settings", bearer(disp)), http.StatusForbidden, wantForbidden)
	expect(t, get(t, h, "/any", bearer(disp)), http.StatusOK, echoDispatcher)
	expect(t, get(t, h, "/settings", bearer(admin)), http.StatusOK, echoAdmin)
}

// English through the fms_lang cookie (and Accept-Language on Bearer requests, D-P4-5).
func TestAuthErrorsInEnglish(t *testing.T) {
	f := newFixture(t)
	h := f.handler()
	expect(t, get(t, h, "/tablet", map[string]string{"Cookie": "fms_lang=en"}), http.StatusUnauthorized,
		`{"error":{"code":"TABLET_LOGIN_REQUIRED","message":"No operator is logged in on this tablet. Select a name and enter the PIN."}}`)
	expect(t, get(t, h, "/user", map[string]string{"Authorization": "Bearer x", "Accept-Language": "en"}), http.StatusUnauthorized,
		`{"error":{"code":"UNAUTHORIZED","message":"Session ended. Please log in again."}}`)
}

// A DB failure while checking the session is INTERNAL (old handle() turned the thrown error into 500).
func TestSessionDBErrorIsInternal(t *testing.T) {
	f := newFixture(t)
	h, tok, tab := f.handler(), f.control(t, "dispatcher"), f.tablet(t)
	f.pool.Close()
	f.core.Close()
	const internal = `{"error":{"code":"INTERNAL","message":"Terjadi kesalahan di server. Coba lagi sebentar lagi, kalau masih gagal hubungi admin."}}`
	expect(t, get(t, h, "/user", bearer(tok)), http.StatusInternalServerError, internal)
	expect(t, get(t, h, "/tablet", bearer(tab)), http.StatusInternalServerError, internal)
}

// The token and its hash never reach the log, on refused, accepted and failing requests.
func TestTokenNotLogged(t *testing.T) {
	f := newFixture(t)
	h, tok, tab := f.handler(), f.control(t, "dispatcher"), f.tablet(t)
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	get(t, h, "/user", bearer(tok))
	get(t, h, "/tablet", cookie(CookieTablet, tab))
	get(t, h, "/settings", bearer(tok))
	get(t, h, "/user", bearer(tok+"x"))
	get(t, h, "/tablet", bearer(tok))
	f.pool.Close()
	f.core.Close()
	get(t, h, "/user", bearer(tok))
	get(t, h, "/tablet", bearer(tab))

	logs := buf.String()
	if !strings.Contains(logs, `"status":500`) {
		t.Fatalf("expected the failing requests in the log, got %s", logs)
	}
	for _, secret := range []string{tok, tab} {
		h, _ := hashToken(secret)
		for _, s := range []string{secret, hex.EncodeToString(h), base64.RawURLEncoding.EncodeToString(h), base64.StdEncoding.EncodeToString(h)} {
			if strings.Contains(logs, s) {
				t.Fatalf("log contains a token or its hash:\n%s", logs)
			}
		}
	}
}
