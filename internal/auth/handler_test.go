package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"

	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
)

const (
	testPassword       = "rahasia-123"
	wantBadCredentials = `{"error":{"code":"INVALID_CREDENTIALS","message":"Username atau password salah. Cek lagi lalu coba masuk."}}`
	wantTooMany        = `{"error":{"code":"TOO_MANY_ATTEMPTS","message":"Terlalu banyak percobaan masuk. Tunggu 5 menit lalu coba lagi."}}`
	wantLoginDispatch  = `{"data":{"user":{"id":"dispatcher","name":"Rizky","role":"dispatcher"},"redirectTo":"/live"}}`
)

// loginFixture is the auth fixture with a real bcrypt password for dispatcher and safety (inactive) and the
// login rate limit keys of the test users cleared before and after.
func loginFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(t.Context(), `UPDATE test_account SET password_hash = $1`, string(hash)); err != nil {
		t.Fatal(err)
	}
	clearRL := func() {
		ctx := context.WithoutCancel(t.Context())
		keys, _ := f.rdb.Keys(ctx, "rl:login:*").Result()
		if len(keys) > 0 {
			f.rdb.Del(ctx, keys...)
		}
	}
	clearRL()
	t.Cleanup(clearRL)
	return f
}

func (f *fixture) authAPI(rdb redis.Cmdable, trustProxy bool) http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	RegisterRoutes(api, NewHandler(NewService(f.pool, rdb), f.store, trustProxy))
	return httpx.Wrap(mux)
}

func post(t *testing.T, h http.Handler, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func loginBody(user, pw string) string {
	b, _ := json.Marshal(map[string]string{"username": user, "password": pw})
	return string(b)
}

type auditRow struct {
	Actor    *string
	Action   string
	Entity   string
	EntityID *string
	Data     map[string]any
}

func audits(t *testing.T, f *fixture) []auditRow {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), `SELECT actor, action, entity, entity_id, data FROM audit_log ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var a auditRow
		if err := rows.Scan(&a.Actor, &a.Action, &a.Entity, &a.EntityID, &a.Data); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

func sessionToken(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieControl {
			return c.Value
		}
	}
	t.Fatalf("no %s cookie in %v", CookieControl, rec.Header().Values("Set-Cookie"))
	return ""
}

func TestLoginOK(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	// username is trimmed and lower-cased (zod trim, then toLowerCase in auth.service.ts:70)
	rec := post(t, h, "/api/auth/login", loginBody("  Dispatcher ", testPassword), map[string]string{"User-Agent": "UA/1"})
	expect(t, rec, http.StatusOK, wantLoginDispatch)
	sc := rec.Header().Values("Set-Cookie")
	if len(sc) != 1 || !strings.HasPrefix(sc[0], CookieControl+"=") || !strings.Contains(sc[0], "; Path=/; Expires=") ||
		!strings.HasSuffix(sc[0], "; Max-Age=46740; HttpOnly; SameSite=lax") {
		t.Fatalf("Set-Cookie %v", sc)
	}
	// the cookie is a live control session
	tok := sessionToken(t, rec)
	expect(t, get(t, h, "/api/auth/me", cookie(CookieControl, tok)), http.StatusOK,
		`{"data":{"user":{"id":"dispatcher","name":"Rizky","role":"dispatcher"},"access":["live","units","overview","alerts","attendance","operators","cameras","dispatch","chat","geofences","site_editor","maintenance","production","fuel","safety","playback","reports","master"]}}`)

	a := audits(t, f)
	if len(a) != 1 || a[0].Action != "login" || *a[0].Actor != "dispatcher" || a[0].Entity != "app_user" ||
		*a[0].EntityID != "dispatcher" || a[0].Data["ip"] != "direct" || a[0].Data["ua"] != "UA/1" || len(a[0].Data) != 2 {
		t.Fatalf("audit %+v", a)
	}
	// a successful login clears both counters
	if n := f.rdb.Exists(t.Context(), "rl:login:dispatcher", "rl:login:dispatcher:direct").Val(); n != 0 {
		t.Fatalf("%d rate limit keys left", n)
	}
}

func TestLoginWrongPassword(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), nil), http.StatusUnauthorized, wantBadCredentials)
	expect(t, post(t, h, "/api/auth/login", loginBody("Nobody", "salah"), nil), http.StatusUnauthorized, wantBadCredentials)
	a := audits(t, f)
	if len(a) != 2 {
		t.Fatalf("audit %+v", a)
	}
	if a[0].Action != "login_failed" || *a[0].Actor != "dispatcher" || a[0].Data["reason"] != "wrong_password" ||
		a[0].Data["username"] != "dispatcher" || a[0].Data["ip"] != "direct" || a[0].Data["ua"] != "" {
		t.Fatalf("wrong password audit %+v", a[0])
	}
	// an unknown user: no actor, the typed username (lower case) in data
	if a[1].Actor != nil || a[1].EntityID != nil || a[1].Data["reason"] != "unknown_user" || a[1].Data["username"] != "nobody" {
		t.Fatalf("unknown user audit %+v", a[1])
	}
	if rec := post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), nil); len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("a failed login set a cookie")
	}
	// English through fms_lang
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), map[string]string{"Cookie": "fms_lang=en"}),
		http.StatusUnauthorized, `{"error":{"code":"INVALID_CREDENTIALS","message":"Wrong username or password. Check them, then try again."}}`)
}

func TestLoginInactive(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	expect(t, post(t, h, "/api/auth/login", loginBody("safety", testPassword), nil), http.StatusUnauthorized, wantBadCredentials)
	a := audits(t, f)
	if len(a) != 1 || *a[0].Actor != "safety" || a[0].Data["reason"] != "inactive" {
		t.Fatalf("audit %+v", a)
	}
}

func TestLoginRateLimitPerIP(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, true)
	ip := map[string]string{"X-Forwarded-For": "10.0.0.9, 192.168.1.7"}
	for i := range 8 {
		if rec := post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), ip); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	// the 9th from the same right-most X-Forwarded-For entry is refused, even with the right password
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", testPassword), ip), http.StatusTooManyRequests, wantTooMany)
	if ttl := f.rdb.TTL(t.Context(), "rl:login:dispatcher:192.168.1.7").Val(); ttl <= 290*time.Second || ttl > 300*time.Second {
		t.Fatalf("TTL %v, want 300 s", ttl)
	}
	// another IP still gets in
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", testPassword), map[string]string{"X-Forwarded-For": "192.168.1.8"}),
		http.StatusOK, wantLoginDispatch)
	a := audits(t, f)
	last := a[8]
	if last.Action != "login_failed" || last.Actor != nil || last.Data["reason"] != "rate_limited" || last.Data["ip"] != "192.168.1.7" {
		t.Fatalf("rate limited audit %+v", last)
	}
	// without TRUST_PROXY the header is ignored: everyone is "direct"
	f.authAPI(f.rdb, false).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodPost,
		"/api/auth/login", strings.NewReader(loginBody("nobody", "x"))))
	if n := f.rdb.Get(t.Context(), "rl:login:nobody:direct").Val(); n != "1" {
		t.Fatalf("rl:login:nobody:direct = %q", n)
	}
}

func TestLoginRateLimitPerUser(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, true)
	for i := range 20 {
		ip := map[string]string{"X-Forwarded-For": "10.0.0." + string(rune('a'+i))}
		if rec := post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), ip); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i+1, rec.Code, rec.Body)
		}
	}
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", testPassword), map[string]string{"X-Forwarded-For": "10.9.9.9"}),
		http.StatusTooManyRequests, wantTooMany)
	// the user limit is checked first: the refused attempt did not count against the new IP
	if n := f.rdb.Exists(t.Context(), "rl:login:dispatcher:10.9.9.9").Val(); n != 0 {
		t.Fatal("per-IP key written after the user limit refused")
	}
	// other users are not affected
	expect(t, post(t, h, "/api/auth/login", loginBody("admin", testPassword), nil), http.StatusOK,
		`{"data":{"user":{"id":"admin","name":"Andi","role":"admin"},"redirectTo":"/live"}}`)
}

// A counter that lost its TTL (an EXPIRE that never reached Redis) would lock the user out for good; the next
// attempt gives it the 300 s window again, and a key that has a TTL keeps it (EXPIRE NX).
func TestLoginRateLimitKeyWithoutTTLHeals(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	ctx := t.Context()
	f.rdb.Set(ctx, "rl:login:dispatcher", "25", 0)
	f.rdb.Set(ctx, "rl:login:dispatcher:direct", "1", 100*time.Second)
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), nil), http.StatusTooManyRequests, wantTooMany)
	if ttl := f.rdb.TTL(ctx, "rl:login:dispatcher").Val(); ttl <= 290*time.Second || ttl > 300*time.Second {
		t.Fatalf("user key TTL %v, want 300 s", ttl)
	}
	expect(t, post(t, h, "/api/auth/login", loginBody("admin", "salah"), nil), http.StatusUnauthorized, wantBadCredentials)
	f.rdb.Del(ctx, "rl:login:dispatcher")
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), nil), http.StatusUnauthorized, wantBadCredentials)
	if ttl := f.rdb.TTL(ctx, "rl:login:dispatcher:direct").Val(); ttl > 100*time.Second {
		t.Fatalf("existing TTL was reset: %v", ttl)
	}
}

func TestLoginRedisDownStillWorks(t *testing.T) {
	f := loginFixture(t)
	dead, err := redisx.Open(t.Context(), "redis://127.0.0.1:1/0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dead.Close() })
	h := f.authAPI(dead, false)
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", testPassword), nil), http.StatusOK, wantLoginDispatch)
	expect(t, post(t, h, "/api/auth/login", loginBody("dispatcher", "salah"), nil), http.StatusUnauthorized, wantBadCredentials)
}

func TestLoginValidation(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	for _, tc := range []struct{ body, want string }{
		{`{"username":"   ","password":"x"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (username): Username wajib diisi."}}`},
		{`{"username":"a","password":""}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (password): Password wajib diisi."}}`},
		{`{"password":"x"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (username): Input tidak valid: diharapkan string, diterima undefined."}}`},
		{`{"username":"` + strings.Repeat("a", 65) + `","password":"x"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (username): Terlalu besar: diharapkan string memiliki <=64 karakter."}}`},
		{`{"username":"a","password":"` + strings.Repeat("p", 129) + `"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (password): Terlalu besar: diharapkan string memiliki <=128 karakter."}}`},
		{`{"username":"a","password":1}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (password): Input tidak valid: diharapkan string, diterima number."}}`},
		{`{"username":null,"password":"x"}`, `{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (username): Input tidak valid: diharapkan string, diterima null."}}`},
		{`nope`, `{"error":{"code":"BAD_REQUEST","message":"Body permintaan bukan JSON yang valid."}}`},
	} {
		rec := post(t, h, "/api/auth/login", tc.body, nil)
		if got := strings.TrimSpace(rec.Body.String()); got != tc.want || rec.Code == http.StatusOK {
			t.Errorf("%s: %d %s\nwant %s", tc.body, rec.Code, got, tc.want)
		}
	}
	// zod 4 counts code points: 64 / 128 emoji pass the schema (then fail the password), 65 / 129 do not
	emoji := func(n int) string { return strings.Repeat("\U0001F600", n) }
	expect(t, post(t, h, "/api/auth/login", loginBody(emoji(64), "x"), nil), http.StatusUnauthorized, wantBadCredentials)
	expect(t, post(t, h, "/api/auth/login", loginBody(emoji(65), "x"), nil), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (username): Terlalu besar: diharapkan string memiliki <=64 karakter."}}`)
	expect(t, post(t, h, "/api/auth/login", loginBody("a", emoji(128)), nil), http.StatusUnauthorized, wantBadCredentials)
	expect(t, post(t, h, "/api/auth/login", loginBody("a", emoji(129)), nil), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"Data yang dikirim tidak valid (password): Terlalu besar: diharapkan string memiliki <=128 karakter."}}`)
	// trimmed before the length check: 64 letters with spaces around is fine
	expect(t, post(t, h, "/api/auth/login", loginBody(" "+strings.Repeat("a", 64)+" ", "x"), nil), http.StatusUnauthorized, wantBadCredentials)
	expect(t, post(t, h, "/api/auth/login", `{"username":"   ","password":"x"}`, map[string]string{"Cookie": "fms_lang=en"}), http.StatusBadRequest,
		`{"error":{"code":"VALIDATION","message":"The submitted data is not valid (username): Username is required."}}`)
}

func TestLogoutRevokes(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	tok := sessionToken(t, post(t, h, "/api/auth/login", loginBody("dispatcher", testPassword), nil))
	rec := post(t, h, "/api/auth/logout", "", cookie(CookieControl, tok))
	expect(t, rec, http.StatusOK, `{"data":{"loggedOut":true}}`)
	if sc := rec.Header().Values("Set-Cookie"); len(sc) != 1 || sc[0] != CookieControl+"=; Path=/; Max-Age=0; HttpOnly; SameSite=lax" {
		t.Fatalf("Set-Cookie %v", sc)
	}
	expect(t, get(t, h, "/api/auth/me", cookie(CookieControl, tok)), http.StatusUnauthorized, wantUnauthorized)
	a := audits(t, f)
	if len(a) != 2 || a[1].Action != "logout" || *a[1].Actor != "dispatcher" || a[1].Data["ip"] != "direct" {
		t.Fatalf("audit %+v", a)
	}
	// without a session (or with the revoked one): 401 of old proxy.ts, no cookie, no audit row
	noSession := post(t, h, "/api/auth/logout", "", nil)
	expect(t, noSession, http.StatusUnauthorized, wantUnauthorized)
	if sc := noSession.Header().Values("Set-Cookie"); len(sc) != 0 {
		t.Fatalf("Set-Cookie %v on 401", sc)
	}
	expect(t, post(t, h, "/api/auth/logout", "", cookie(CookieControl, tok)), http.StatusUnauthorized, wantUnauthorized)
	expect(t, post(t, h, "/api/auth/logout", "", map[string]string{"Cookie": "fms_lang=en"}), http.StatusUnauthorized,
		`{"error":{"code":"UNAUTHORIZED","message":"Session ended. Please log in again."}}`)
	if n := len(audits(t, f)); n != 2 {
		t.Fatalf("%d audit rows, want 2", n)
	}
	// a Bearer token is revoked too (D-P4-4); an inactive user's logout is still recorded
	other := f.control(t, "safety")
	expect(t, post(t, h, "/api/auth/logout", "", bearer(other)), http.StatusOK, `{"data":{"loggedOut":true}}`)
	if a := audits(t, f); len(a) != 3 || *a[2].Actor != "safety" {
		t.Fatalf("audit %+v", a)
	}
	var revoked bool
	if err := f.pool.QueryRow(t.Context(), `SELECT bool_and(revoked_at IS NOT NULL) FROM auth_session`).Scan(&revoked); err != nil || !revoked {
		t.Fatalf("all sessions revoked = %v, %v", revoked, err)
	}
}

// A tablet token sent to the control logout is not a control session: 401, it stays valid and no row is written.
func TestLogoutIgnoresTabletToken(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	tab := f.tablet(t)
	expect(t, post(t, h, "/api/auth/logout", "", bearer(tab)), http.StatusUnauthorized, wantUnauthorized)
	var revoked bool
	if err := f.pool.QueryRow(t.Context(), `SELECT revoked_at IS NOT NULL FROM auth_session WHERE kind = 'tablet'`).Scan(&revoked); err != nil || revoked {
		t.Fatalf("tablet session revoked = %v, %v", revoked, err)
	}
	if n := len(audits(t, f)); n != 0 {
		t.Fatalf("%d audit rows, want 0", n)
	}
}

func TestMeAccessKeys(t *testing.T) {
	f := loginFixture(t)
	h := f.authAPI(f.rdb, false)
	expect(t, get(t, h, "/api/auth/me", nil), http.StatusUnauthorized, wantUnauthorized)
	expect(t, get(t, h, "/api/auth/me", bearer(f.control(t, "admin"))), http.StatusOK,
		`{"data":{"user":{"id":"admin","name":"Andi","role":"admin"},"access":["live","units","overview","alerts","attendance","operators","cameras","dispatch","chat","geofences","site_editor","maintenance","production","fuel","safety","playback","reports","master","settings","shifts","access"]}}`)
	// the keys follow role_access (seeded by the migrations), here with one key taken away
	if _, err := f.pool.Exec(t.Context(), `DELETE FROM test_role_access WHERE role_id = 'admin' AND access_key = 'chat'`); err != nil {
		t.Fatal(err)
	}
	f.store.Access().Invalidate()
	if rec := get(t, h, "/api/auth/me", bearer(f.control(t, "admin"))); strings.Contains(rec.Body.String(), `"chat"`) {
		t.Fatalf("chat still listed: %s", rec.Body)
	}
	// inactive: 401
	expect(t, get(t, h, "/api/auth/me", bearer(f.control(t, "safety"))), http.StatusUnauthorized, wantUnauthorized)
}
