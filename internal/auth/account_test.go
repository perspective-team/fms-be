package auth

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
	"github.com/perspective-team/fms-be/internal/site"
)

// Two sites on one login side. Port of the DB cases of A:server/auth/session.test.ts, password.test.ts and sites.test.ts.

const (
	tempPassword = "sementara-uji-1"
	nextPassword = "password-baru-uji"
	wantNoSite   = `{"error":{"code":"NOT_FOUND","message":"Site tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`
	wantReadOnly = `{"error":{"code":"FORBIDDEN","message":"Role Owner hanya bisa melihat. Minta admin kalau ada data yang perlu diubah."}}`
	wantChangePw = `{"error":{"code":"PASSWORD_CHANGE_REQUIRED","message":"Password harus diganti dulu. Buka halaman utama."}}`
)

// twoSites is loginFixture plus site wbn and one account of every kind. dispatcher, admin and safety only have bka.
func twoSites(t *testing.T) (f *fixture, wbn *Store) {
	t.Helper()
	f = loginFixture(t)
	pool := migratetest.AddSite(t, f.pool, "wbn")
	wbn = NewStore(NewCore(f.core, f.rdb, site.NewList(f.core), config.Config{}), "wbn", pool, f.rdb)
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO account (id, full_name, password_hash, global_role, is_demo) VALUES
		('dev', 'Dev', $1, 'developer', false), ('pusat', 'Pusat', $1, 'central_admin', false),
		('owner', 'Owner', $1, NULL, false), ('both', 'Both', $1, NULL, false),
		('none', 'None', $1, NULL, false), ('demo', 'Demo', $1, NULL, true)`, string(hash))
	f.exec(t, `INSERT INTO account_site (account_id, site_id, role_id) VALUES
		('owner', 'bka', 'owner'), ('both', 'bka', 'owner'), ('both', 'wbn', 'dispatcher'), ('demo', 'bka', 'dispatcher')`)
	return f, wbn
}

func (f *fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.core.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// siteAPI answers every method on /x with the role of the user on the site of s.
func siteAPI(s *Store) http.Handler {
	mux := http.NewServeMux()
	api := httpx.NewAPI(mux)
	for _, m := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		huma.Register(api, huma.Operation{OperationID: "x-" + m, Method: m, Path: "/x", Middlewares: huma.Middlewares{RequireUser(s)}}, echoRole)
	}
	return httpx.Wrap(mux)
}

func TestRolePerSite(t *testing.T) {
	f, wbn := twoSites(t)
	bkaAPI, wbnAPI := siteAPI(f.store), siteAPI(wbn)
	for _, tc := range []struct{ id, bka, wbn string }{
		{"dispatcher", "dispatcher/dispatcher", ""},
		{"both", "owner/owner", "dispatcher/dispatcher"},
		{"dev", "developer/developer", "developer/developer"},
		{"pusat", "central_admin/admin", "central_admin/admin"},
		{"none", "", ""},
	} {
		tok := cookie(CookieControl, f.control(t, tc.id))
		check := func(h http.Handler, want string) {
			if want == "" {
				expect(t, get(t, h, "/x", tok), http.StatusNotFound, wantNoSite)
				return
			}
			expect(t, get(t, h, "/x", tok), http.StatusOK, `{"role":"`+want+`"}`)
		}
		check(bkaAPI, tc.bka)
		check(wbnAPI, tc.wbn)
	}
}

// The token of a tablet of one site is no session on the other.
func TestTabletTokenOfAnotherSite(t *testing.T) {
	f, wbn := twoSites(t)
	tab := f.tablet(t)
	if ts, err := wbn.CurrentTablet(t.Context(), http.Header{}, request(t, bearer(tab))); ts != nil || err != nil {
		t.Fatalf("tablet of bka on wbn = %+v, %v", ts, err)
	}
}

// Port of tablet-site.test.ts "perpanjangan cookie": at most once an hour, only a session that may still be used, and only
// for an operator that is active.
func TestTabletRenewal(t *testing.T) {
	const old = `UPDATE auth_session SET expires_at = now() + interval '11 hours'`
	left := func(f *fixture) (hours float64) {
		if err := f.pool.QueryRow(t.Context(), `SELECT extract(epoch FROM expires_at - now()) / 3600 FROM auth_session`).Scan(&hours); err != nil {
			t.Fatal(err)
		}
		return hours
	}
	for _, c := range []struct {
		name, change     string
		status, setCount int
		renewed          bool
	}{
		{"live session", `SELECT 1`, 200, 1, true},
		{"operator switched off", `UPDATE operator SET is_active = false`, 200, 0, false},
		{"closed session", `UPDATE operator_session SET logout_at = now()`, 401, 0, false},
		{"past two shifts", `UPDATE operator_session SET shift_date = shift_date - 3`, 401, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			h, hdr := f.handler(), cookie(CookieTablet, f.tablet(t))
			if rec := get(t, h, "/tablet", hdr); rec.Code != 200 || rec.Header().Get("Set-Cookie") != "" {
				t.Errorf("fresh token: %d %q", rec.Code, rec.Header().Get("Set-Cookie"))
			}
			for _, q := range []string{old, c.change} {
				if _, err := f.pool.Exec(t.Context(), q); err != nil {
					t.Fatal(err)
				}
			}
			set := 0
			for range 2 {
				rec := get(t, h, "/tablet", hdr)
				if rec.Code != c.status {
					t.Errorf("status %d, want %d", rec.Code, c.status)
				}
				set += len(rec.Header().Values("Set-Cookie"))
			}
			if set != c.setCount || (left(f) > 12.9) != c.renewed {
				t.Errorf("%d cookies, %.1f h left", set, left(f))
			}
		})
	}
}

func TestOwnerOnlyLooks(t *testing.T) {
	f, wbn := twoSites(t)
	h, tok := siteAPI(f.store), cookie(CookieControl, f.control(t, "both"))
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		expect(t, do(t, h, m, "/x", tok), http.StatusForbidden, wantReadOnly)
	}
	expect(t, get(t, h, "/x", tok), http.StatusOK, `{"role":"owner/owner"}`)
	// only on the site where the role is owner
	expect(t, do(t, siteAPI(wbn), http.MethodPost, "/x", tok), http.StatusOK, `{"role":"dispatcher/dispatcher"}`)
}

// What is taken away counts at the next request, also while the list of sites is cached.
func TestAccessTakenAway(t *testing.T) {
	f, _ := twoSites(t)
	admin := migratetest.Admin(t, f.pool)
	h := siteAPI(f.store)
	for _, tc := range []struct {
		name, id, take, back string
		status               int
		body                 string
	}{
		{"grant off", "dispatcher", `UPDATE core.account_site SET is_active = false`, `UPDATE core.account_site SET is_active = true`, 404, wantNoSite},
		{"site off", "dispatcher", `UPDATE core.site SET is_active = false`, `UPDATE core.site SET is_active = true`, 404, wantNoSite},
		{"site off, global role", "dev", `UPDATE core.site SET is_active = false`, `UPDATE core.site SET is_active = true`, 404, wantNoSite},
		{"account off", "dev", `UPDATE core.account SET is_active = false`, `UPDATE core.account SET is_active = true`, 401, wantUnauthorized},
		{"must change password", "dispatcher", `UPDATE core.account SET must_change_password = true`, `UPDATE core.account SET must_change_password = false`, 403, wantChangePw},
		{"password reset", "dispatcher", `UPDATE core.account SET password_hash = 'reset'`, ``, 401, wantUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok := bearer(f.control(t, tc.id))
			if rec := get(t, h, "/x", tok); rec.Code != http.StatusOK {
				t.Fatalf("before: %d %s", rec.Code, rec.Body)
			}
			if _, err := admin.Exec(t.Context(), tc.take); err != nil {
				t.Fatal(err)
			}
			expect(t, get(t, h, "/x", tok), tc.status, tc.body)
			if tc.back != "" {
				if _, err := admin.Exec(t.Context(), tc.back); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestQuickLoginSwitch(t *testing.T) {
	f, _ := twoSites(t)
	h, ctx := f.authAPI(f.rdb, false), t.Context()
	// off by default: a demo account does not get in, with the answer of a wrong password
	expect(t, post(t, h, "/api/auth/login", loginBody("demo", testPassword), nil), http.StatusUnauthorized, wantBadCredentials)
	a := audits(t, f)
	if len(a) != 1 || a[0].Data["reason"] != reasonQuickLoginOff {
		t.Fatalf("audit %+v", a)
	}
	for range 2 { // the second changes nothing and writes no row
		if err := f.store.Core().SetQuickLogin(ctx, true, "dev"); err != nil {
			t.Fatal(err)
		}
	}
	tok := bearer(sessionToken(t, post(t, h, "/api/auth/login", loginBody("demo", testPassword), nil)))
	if rec := get(t, h, "/api/auth/me", tok); rec.Code != http.StatusOK {
		t.Fatalf("me: %d %s", rec.Code, rec.Body)
	}
	if err := f.store.Core().SetQuickLogin(ctx, false, "dev"); err != nil {
		t.Fatal(err)
	}
	expect(t, get(t, h, "/api/auth/me", tok), http.StatusUnauthorized, wantUnauthorized)
	var switches int
	for _, x := range audits(t, f) {
		if x.Action == "quick_login_update" {
			switches++
		}
	}
	if switches != 2 {
		t.Errorf("%d quick_login_update rows, want 2", switches)
	}
}

func TestLandingAfterLogin(t *testing.T) {
	f, _ := twoSites(t)
	f.exec(t, `INSERT INTO account (id, full_name, password_hash, must_change_password)
		SELECT 'baru', 'Baru', password_hash, true FROM account WHERE id = 'dev'`)
	f.exec(t, `INSERT INTO account_site (account_id, site_id, role_id) VALUES ('baru', 'bka', 'safety')`)
	h := f.authAPI(f.rdb, false)
	for _, tc := range []struct{ id, next, last, want string }{
		{"dispatcher", "", "", "/bka"},
		{"dev", "", "", "/sites"},
		{"both", "", "", "/sites"},
		{"none", "", "", "/sites"},
		{"baru", "", "", "/password"},
		{"baru", "/bka/live", "", "/password"},
		{"dispatcher", "/bka/alerts?id=3", "", "/bka/alerts?id=3"},
		{"dispatcher", "/bka", "", "/bka"},
		{"dispatcher", "/wbn/alerts", "", "/bka"}, // no access there
		{"dispatcher", "/xyz/alerts", "", "/bka"},
		{"dispatcher", "//evil.com", "", "/bka"},
		{"both", "/live", "", "/bka/live"},
		{"both", "/live", "wbn", "/wbn/live"},
		{"dispatcher", "/live", "wbn", "/bka/live"}, // last site no longer allowed
		{"none", "/live", "", "/sites"},
	} {
		body, _ := json.Marshal(map[string]string{"username": tc.id, "password": testPassword, "next": tc.next})
		rec := post(t, h, "/api/auth/login", string(body), cookie(CookieLastSite, tc.last))
		var got struct{ Data struct{ RedirectTo string } }
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Data.RedirectTo != tc.want {
			t.Errorf("%+v: %d %s", tc, rec.Code, rec.Body)
		}
	}
}

// Port of A:lib/nav.test.ts safeNextPath.
func TestSafeNext(t *testing.T) {
	for raw, want := range map[string][2]string{
		"/mbma/alerts?id=3":                {"mbma", "/alerts?id=3"},
		"/live":                            {"", "/live"},
		"/mbma/units/ADT%20108":            {"mbma", "/units/ADT%20108"},
		"/reports?from=a%2Fb":              {"", "/reports?from=a%2Fb"},
		"/dispatch?tab=setting&q=FLEET+01": {"", "/dispatch?tab=setting&q=FLEET+01"},
		"/mbma/reports?at=10:30,(a)?b":     {"mbma", "/reports?at=10:30,(a)?b"},
		"/mbma":                            {"mbma", "/"},
	} {
		if id, path, ok := safeNext(raw); !ok || [2]string{id, path} != want {
			t.Errorf("safeNext(%q) = %q %q %v", raw, id, path, ok)
		}
	}
	for _, bad := range []string{
		"//evil.com", `/\evil.com`, "/mbma//evil.com", `/mbma/\evil.com`, "/mbma//live", "https://evil.com",
		"javascript:alert(1)", "/mbma/unknown", "/sitex/y", "/%2F%2Fevil", "/live/%2F%2Fevil.com", "/live/%5Cevil.com",
		"/live/../..//evil.com", "/mbma/live/../../wbn/live", "/mbma/live/%2e%2E/x", "/\t/evil.com", "/live\n",
		"/live/%0d%0aSet-Cookie", "/live+x", `/live?a=\evil.com`, "/live?a=\tb", "/live?a=b\n", "/live?a=é", " /live", "/", "",
	} {
		if id, path, ok := safeNext(bad); ok {
			t.Errorf("safeNext(%q) = %q %q, want refused", bad, id, path)
		}
	}
}

// At most once an hour, never past 30 days after the login.
func TestRenew(t *testing.T) {
	f := newFixture(t)
	c := f.store.Core()
	login := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tok := f.control(t, "dispatcher")
	for _, tc := range []struct {
		renewed, now time.Duration
		want         bool
	}{
		{0, 59 * time.Minute, false},
		{0, time.Hour, true},
		{time.Hour, 90 * time.Minute, false},
		{time.Hour, 2 * time.Hour, true},
		{2 * time.Hour, renewMax, true},
		{2 * time.Hour, renewMax + time.Second, false},
	} {
		f.exec(t, `UPDATE auth_session SET expires_at = now() + interval '1 minute'`)
		c.now = func() time.Time { return login.Add(tc.now) }
		h := http.Header{}
		if err := c.Renew(t.Context(), h, &Session{token: tok, loginAt: login, renewedAt: login.Add(tc.renewed)}); err != nil {
			t.Fatal(err)
		}
		var extended bool
		if err := f.core.QueryRow(t.Context(), `SELECT expires_at > now() + interval '12 hours' FROM auth_session`).Scan(&extended); err != nil {
			t.Fatal(err)
		}
		if extended != tc.want || (h.Get("Set-Cookie") != "") != tc.want {
			t.Errorf("renewed %v, now %v: extended %v, cookie %q, want %v", tc.renewed, tc.now, extended, h.Get("Set-Cookie"), tc.want)
		}
	}
}

func changeBody(current, next string) string {
	b, _ := json.Marshal(map[string]string{"currentPassword": current, "newPassword": next})
	return string(b)
}

// ownerWithTemp makes the account `owner` need a new password: the route must not refuse that role as read only.
func ownerWithTemp(t *testing.T) (f *fixture, h http.Handler, tok map[string]string) {
	t.Helper()
	f, _ = twoSites(t)
	hash, err := bcrypt.GenerateFromPassword([]byte(tempPassword), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	f.exec(t, `UPDATE account SET password_hash = $1, must_change_password = true WHERE id = 'owner'`, string(hash))
	return f, f.authAPI(f.rdb, false), cookie(CookieControl, f.control(t, "owner"))
}

func TestChangePassword(t *testing.T) {
	f, h, tok := ownerWithTemp(t)
	other := bearer(f.control(t, "owner"))
	expect(t, get(t, siteAPI(f.store), "/x", tok), http.StatusForbidden, wantChangePw)
	expect(t, get(t, h, "/api/auth/me", tok), http.StatusOK, `{"data":{"user":{"id":"owner","name":"Owner"},"mustChangePassword":true,"sites":[]}}`)

	rec := post(t, h, "/api/auth/password", changeBody(tempPassword, nextPassword), tok)
	expect(t, rec, http.StatusOK, `{"data":{"redirectTo":"/bka"}}`)
	// the new cookie works, the old session and the other one do not
	expect(t, get(t, siteAPI(f.store), "/x", bearer(sessionToken(t, rec))), http.StatusOK, `{"role":"owner/owner"}`)
	expect(t, get(t, h, "/api/auth/me", tok), http.StatusUnauthorized, wantUnauthorized)
	expect(t, post(t, h, "/api/auth/password", changeBody(tempPassword, "password-pembajak"), other), http.StatusUnauthorized, wantUnauthorized)

	a := audits(t, f)
	if len(a) != 1 || a[0].Action != actionPasswordChange || *a[0].EntityID != "owner" || !reflect.DeepEqual(a[0].Data, map[string]any{}) {
		t.Fatalf("audit %+v", a)
	}
	expect(t, post(t, h, "/api/auth/login", loginBody("owner", nextPassword), nil), http.StatusOK,
		`{"data":{"user":{"id":"owner","name":"Owner"},"redirectTo":"/bka"}}`)
	// nothing to change any more
	again := bearer(f.control(t, "owner"))
	if rec := post(t, h, "/api/auth/password", changeBody(nextPassword, "password-lain-lagi"), again); rec.Code != http.StatusConflict {
		t.Errorf("not required: %d %s", rec.Code, rec.Body)
	}
}

func TestChangePasswordRefused(t *testing.T) {
	f, h, tok := ownerWithTemp(t)
	expect(t, post(t, h, "/api/auth/password", changeBody(tempPassword, nextPassword), nil), http.StatusUnauthorized, wantUnauthorized)
	for _, next := range []string{tempPassword, strings.Repeat("a", 11), strings.Repeat("a", 73)} {
		if rec := post(t, h, "/api/auth/password", changeBody(tempPassword, next), tok); rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), next) {
			t.Errorf("new password of %d: %d %s", len(next), rec.Code, rec.Body)
		}
	}
	const guess = "tebakan-yang-salah"
	if rec := post(t, h, "/api/auth/password", changeBody(guess, nextPassword), tok); rec.Code != http.StatusUnauthorized ||
		!strings.Contains(rec.Body.String(), "INVALID_CREDENTIALS") {
		t.Errorf("wrong password: %d %s", rec.Code, rec.Body)
	}
	// guesses count with the login attempts of the account: past the limit the right one is refused too
	if n := f.rdb.Get(t.Context(), "rl:login:owner").Val(); n != "1" {
		t.Errorf("rl:login:owner = %q, want 1", n)
	}
	f.rdb.Set(t.Context(), "rl:login:owner", maxPerUser, time.Minute)
	expect(t, post(t, h, "/api/auth/password", changeBody(tempPassword, nextPassword), tok), http.StatusTooManyRequests, wantTooMany)

	raw, _ := json.Marshal(audits(t, f))
	for _, secret := range []string{guess, tempPassword, nextPassword, "$2"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("audit holds %q: %s", secret, raw)
		}
	}
	if !strings.Contains(string(raw), actionLoginFailed) {
		t.Errorf("no login_failed row: %s", raw)
	}
}

// A reset by an admin while the password is being changed wins.
func TestReplacePasswordOnlyOverTheOldHash(t *testing.T) {
	f := newFixture(t)
	if ok, err := replacePassword(t.Context(), f.core, "dispatcher", "other", "new"); ok || err != nil {
		t.Fatalf("stale hash: %v, %v", ok, err)
	}
	if ok, err := replacePassword(t.Context(), f.core, "dispatcher", "x", "new"); !ok || err != nil {
		t.Fatalf("current hash: %v, %v", ok, err)
	}
}

// Cookies only; refused is the 404 of a site that does not exist; a session that passed is trusted for 30 s.
func TestMapSession(t *testing.T) {
	f, wbn := twoSites(t)
	now := time.Now()
	f.store.now = func() time.Time { return now }
	jar := func(name, value string) func(string) string {
		return func(n string) string {
			if n == name {
				return value
			}
			return ""
		}
	}
	ctx, tok, tab := t.Context(), f.control(t, "dispatcher"), f.tablet(t)
	refused := func(s *Store, name, value string) {
		t.Helper()
		if e := s.CheckMapSession(ctx, jar(name, value)); e == nil || e.GetStatus() != http.StatusNotFound {
			t.Errorf("%s %s: %v, want 404", s.siteID, name, e)
		}
	}
	allowed := func(name, value string) {
		t.Helper()
		if e := f.store.CheckMapSession(ctx, jar(name, value)); e != nil {
			t.Errorf("%s: %v", name, e)
		}
	}
	allowed(CookieControl, tok)
	allowed(CookieTablet, tab)
	refused(wbn, CookieControl, tok)
	refused(wbn, CookieTablet, tab)
	refused(f.store, "", "")
	refused(f.store, CookieTablet, tok) // a control token is no tablet
	refused(f.store, CookieControl, f.control(t, "none"))

	f.exec(t, `UPDATE account SET is_active = false WHERE id = 'dispatcher'`)
	allowed(CookieControl, tok)
	now = now.Add(mapSessionTTL)
	refused(f.store, CookieControl, tok)
}

// Recheck is what an open stream asks: it must not answer from the session of the first request.
func TestRecheckSeesRevokedAccess(t *testing.T) {
	f := newFixture(t)
	tok := f.control(t, "dispatcher")
	sess, err := f.store.Core().Session(t.Context(), tok)
	if err != nil || sess == nil {
		t.Fatalf("session = %v, %v", sess, err)
	}
	ctx := WithSession(t.Context(), sess)
	f.exec(t, `UPDATE account_site SET is_active = false`)
	if u, err := f.store.Recheck(ctx, tok); u != nil || err != nil {
		t.Fatalf("Recheck = %+v, %v, want nil", u, err)
	}
}
