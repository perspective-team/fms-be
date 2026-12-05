package auth

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/platform/config"
	"github.com/perspective-team/fms-be/internal/realtime"
)

func request(t *testing.T, hdr map[string]string) *http.Request {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	return r
}

// Port of A:server/auth/session.test.ts "role dari DB, bukan dari cookie": the token only names the user.
func TestCurrentUserRoleFromDB(t *testing.T) {
	f := newFixture(t)
	tok := f.control(t, "dispatcher")
	u, err := f.store.CurrentUser(t.Context(), request(t, cookie(CookieControl, tok)))
	if err != nil || u == nil || *u != (ControlUser{UserID: "dispatcher", Role: "dispatcher", Name: "Rizky"}) {
		t.Fatalf("CurrentUser = %+v, %v", u, err)
	}
}

// Port of "user nonaktif atau tidak ada: null".
func TestCurrentUserInactiveOrMissing(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"safety", "ghost"} {
		u, err := f.store.CurrentUser(t.Context(), request(t, bearer(f.control(t, id))))
		if err != nil || u != nil {
			t.Errorf("%s: CurrentUser = %+v, %v, want nil", id, u, err)
		}
	}
}

// Port of "tanpa userId: tidak query DB": no token (or one that cannot be ours) never reaches the database.
// The store has no pool, so a query would panic.
func TestCurrentUserNoTokenNoQuery(t *testing.T) {
	s := NewStore(nil, nil, config.Config{})
	for _, hdr := range []map[string]string{nil, cookie(CookieControl, ""), bearer(""), bearer("abc"), cookie(CookieControl, "!!!")} {
		if u, err := s.CurrentUser(t.Context(), request(t, hdr)); u != nil || err != nil {
			t.Errorf("%v: CurrentUser = %+v, %v", hdr, u, err)
		}
		if ts, err := s.CurrentTablet(t.Context(), request(t, hdr)); ts != nil || err != nil {
			t.Errorf("%v: CurrentTablet = %+v, %v", hdr, ts, err)
		}
	}
}

func TestCurrentTablet(t *testing.T) {
	f := newFixture(t)
	tab := f.tablet(t)
	ts, err := f.store.CurrentTablet(t.Context(), request(t, cookie(CookieTablet, tab)))
	want := TabletSession{UnitID: "DT-101", OperatorID: "OPR-1001", SessionID: f.sid, Token: tab}
	if err != nil || ts == nil || *ts != want {
		t.Fatalf("CurrentTablet = %+v, %v, want %+v", ts, err, want)
	}
	if f.rdb.Exists(t.Context(), realtime.KeyTabletSeen(f.sid)).Val() != 1 {
		t.Fatal("CurrentTablet did not touch tablet:seen like old requireTablet")
	}
}

func TestSessionUserID(t *testing.T) {
	f := newFixture(t)
	tok := f.control(t, "safety") // inactive: logout still records the user, like the old cookie's userId
	if id, err := f.store.SessionUserID(t.Context(), tok); err != nil || id != "safety" {
		t.Fatalf("SessionUserID = %q, %v", id, err)
	}
	for _, bad := range []string{"", "abc", f.tablet(t)} {
		if id, err := f.store.SessionUserID(t.Context(), bad); err != nil || id != "" {
			t.Errorf("SessionUserID(%q) = %q, %v", bad, id, err)
		}
	}
}

func TestTokenFormat(t *testing.T) {
	f := newFixture(t)
	tok := f.control(t, "dispatcher")
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) != 32 || len(tok) != 43 {
		t.Fatalf("token %q: %d bytes, %v; want 32 random bytes as base64url without padding", tok, len(raw), err)
	}
	h, _ := hashToken(tok)
	var n int
	if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM auth_session WHERE token_hash = $1 AND kind = 'control'
		AND user_id = 'dispatcher' AND unit_id IS NULL`, h).Scan(&n); err != nil || n != 1 {
		t.Fatalf("stored rows by sha256 = %d, %v", n, err)
	}
	if f.control(t, "dispatcher") == tok {
		t.Fatal("two logins gave the same token")
	}
}

// Expected strings: iron-session 9.0.1 (node_modules/iron-session/dist/index.js) merges the options of
// A:server/auth/session.ts:21 (httpOnly, sameSite 'lax', secure COOKIE_SECURE, path '/') and sets
// maxAge = computeCookieMaxAge(ttl) = ttl - 60 = 46740 (index.js:33-36, :226-228). session.save() writes through
// Next's cookies() store (cookieStoreJar, index.js:193), whose ResponseCookies.set adds expires = now + maxAge
// (next/dist/compiled/@edge-runtime/cookies/index.js:320-326) and stringifyCookie fixes the attribute order and
// spelling (same file :32-47). destroy() writes "" with maxAge 0 (index.js:271-276), which gets no Expires
// because normalizeCookie skips a falsy maxAge.
func TestCookieAttributesMatchIronSession(t *testing.T) {
	at := time.Date(2026, 12, 5, 3, 0, 0, 0, time.UTC)
	cases := []struct {
		secure bool
		kind   Kind
		set    string
		clear  string
	}{
		{
			false, KindControl,
			"fms_session=TOK; Path=/; Expires=Sat, 05 Dec 2026 15:59:00 GMT; Max-Age=46740; HttpOnly; SameSite=lax",
			"fms_session=; Path=/; Max-Age=0; HttpOnly; SameSite=lax",
		},
		{
			true, KindTablet,
			"fms_tablet=TOK; Path=/; Expires=Sat, 05 Dec 2026 15:59:00 GMT; Max-Age=46740; Secure; HttpOnly; SameSite=lax",
			"fms_tablet=; Path=/; Max-Age=0; Secure; HttpOnly; SameSite=lax",
		},
	}
	for _, c := range cases {
		s := NewStore(nil, nil, config.Config{CookieSecure: c.secure})
		s.now = func() time.Time { return at }
		h := http.Header{}
		s.SetCookie(h, c.kind, "TOK")
		s.ClearCookie(h, c.kind)
		got := h.Values("Set-Cookie")
		if len(got) != 2 || got[0] != c.set || got[1] != c.clear {
			t.Errorf("Set-Cookie = %q\nwant [%q %q]", got, c.set, c.clear)
		}
	}
}
