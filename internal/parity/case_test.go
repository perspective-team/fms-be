package parity

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestCommittedFilesAreValid(t *testing.T) {
	roles, err := LoadRoles("../../parity/roles.yaml")
	if err != nil {
		t.Fatal(err)
	}
	handlers, err := LoadHandlers("../../parity/handlers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := LoadCases("../../parity/cases", roles, handlers)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("want at least 10 cases, got %d", len(cases))
	}
	for _, c := range cases {
		if c.Name == "auth-login-ok" && c.ExpectCookie == "" {
			t.Fatal("auth-login-ok must check the session cookie")
		}
		if c.Name == "auth-login-rate-limited" && (c.Repeat != 9 || c.ExpectBefore != 401 || !strings.Contains(fmt.Sprint(c.Body), "{{rand}}")) {
			t.Fatalf("rate limit case must send 9 times with a random username: %+v", c)
		}
	}
	b, err := os.ReadFile("../../parity/allow.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseAllow(b); err != nil {
		t.Fatal(err)
	}
}

// fakeBackend answers 401 without the session cookie set by /api/auth/login, and counts /api/hit calls.
func fakeBackend(hits *int) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "s", Value: "1", Path: "/"})
		_, _ = w.Write([]byte(`{"data":{}}`))
	})
	mux.HandleFunc("GET /api/hit", func(w http.ResponseWriter, r *http.Request) {
		*hits++
		if _, err := r.Cookie("s"); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"q":"` + r.URL.Query().Get("a") + `"}`))
	})
	return mux
}

func TestTargetLoginRepeatAndQuery(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(fakeBackend(&hits))
	defer srv.Close()
	roles := Roles{"dispatcher": {Username: "u", Password: "p"}}
	c := Case{Name: "x", Role: "dispatcher", Method: http.MethodGet, Path: "/api/hit", Query: map[string]string{"a": "b"}, ExpectStatus: 200, Repeat: 3}

	rs, err := NewTarget(srv.URL, roles).Do(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	resp := Last(rs)
	if len(rs) != 3 || resp.Status != http.StatusOK || !strings.Contains(string(resp.Body), `"q":"b"`) || hits != 3 {
		t.Fatalf("responses %d status %d body %s hits %d", len(rs), resp.Status, resp.Body, hits)
	}

	c.Role = RoleNone
	none := NewTarget(srv.URL, roles)
	login := Case{Role: RoleNone, Method: http.MethodPost, Path: "/api/auth/login"}
	if _, err = none.Do(context.Background(), login); err != nil {
		t.Fatal(err)
	}
	rs, err = none.Do(context.Background(), c)
	if err != nil || Last(rs).Status != http.StatusUnauthorized {
		t.Fatalf("role none must never carry a session, even after a login case: %d %v", Last(rs).Status, err)
	}
}

func TestCheckFlagsUnexpectedStatus(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(fakeBackend(&hits))
	defer srv.Close()
	roles := Roles{}
	c := Case{Name: "x", Role: RoleNone, Method: http.MethodGet, Path: "/api/hit", ExpectStatus: 200, Repeat: 1}
	r := Check(context.Background(), c, NewTarget(srv.URL, roles), NewTarget(srv.URL, roles), nil)
	if r.Err != nil || len(r.Diffs) != 2 || r.Diffs[0].Path != "expect_status" {
		t.Fatalf("want 2 expect_status diffs, got %+v %v", r.Diffs, r.Err)
	}
}

func TestCaseValidate(t *testing.T) {
	roles := Roles{"a": {}}
	good := Case{Name: "n", Role: "a", Method: "GET", Path: "/x", ExpectStatus: 200}
	for name, mutate := range map[string]func(*Case){
		"name with space":              func(c *Case) { c.Name = "a b" },
		"no status":                    func(c *Case) { c.ExpectStatus = 0 },
		"unknown role":                 func(c *Case) { c.Role = "zzz" },
		"relative path":                func(c *Case) { c.Path = "x" },
		"expect_before without repeat": func(c *Case) { c.ExpectBefore = 401 },
	} {
		c := good
		mutate(&c)
		if err := c.validate(roles); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if err := good.validate(roles); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

const goodCase = "name: n\nrole: none\nmethod: GET\npath: /x\nexpect_status: 200\n"

func TestLoadCasesStrictAndStrict(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", goodCase+"expect_statuss: 200\n")
	if _, err := LoadCases(dir, Roles{}, nil); err == nil || !strings.Contains(err.Error(), "expect_statuss") || !strings.Contains(err.Error(), "a.yaml") {
		t.Fatalf("misspelled key must fail naming file and key, got %v", err)
	}
}

func TestLoadCasesRefusesYmlAndEmpty(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadCases(dir, Roles{}, nil); err == nil {
		t.Fatal("zero cases must be an error")
	}
	writeFile(t, dir, "a.yml", goodCase)
	if _, err := LoadCases(dir, Roles{}, nil); err == nil || !strings.Contains(err.Error(), ".yml") {
		t.Fatalf(".yml must not be skipped silently, got %v", err)
	}
}

func TestLoadRolesStrict(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "roles.yaml", "a:\n  username: u\n  pasword: p\n")
	if _, err := LoadRoles(filepath.Join(dir, "roles.yaml")); err == nil || !strings.Contains(err.Error(), "pasword") {
		t.Fatalf("got %v", err)
	}
}

func TestTargetKeepsBasePathPrefix(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := Case{Role: RoleNone, Method: http.MethodGet, Path: "/api/units/ADT 108", Repeat: 1}
	if _, err := NewTarget(srv.URL+"/v1/", Roles{}).Do(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	if got != "/v1/api/units/ADT%20108" {
		t.Fatalf("got %q", got)
	}
	target := NewTarget(srv.URL, Roles{}).ForSite("bka")
	for path, want := range map[string]string{"/api/units/ADT 108": "/bka/api/units/ADT%20108", "/api/sites": "/api/sites", "/api/auth/me": "/api/auth/me"} {
		c.Path = path
		if _, err := target.Do(context.Background(), c); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("site bka, %s: got %q", path, got)
		}
	}
}

func TestTargetRefusesOversizedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, maxBodyBytes+1))
	}))
	defer srv.Close()
	c := Case{Role: RoleNone, Method: http.MethodGet, Path: "/", Repeat: 1}
	if _, err := NewTarget(srv.URL, Roles{}).Do(context.Background(), c); err == nil {
		t.Fatal("a body over the limit must fail, not be truncated")
	}
}

// limiter answers 401 for the first 2 calls per user and 429 from the 3rd, like a rate limit of 2.
func limiter() http.Handler {
	var mu sync.Mutex
	counts := map[string]int{}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Username string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		mu.Lock()
		counts[b.Username]++
		n := counts[b.Username]
		mu.Unlock()
		if n > 2 {
			w.WriteHeader(http.StatusTooManyRequests)
		} else {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"error":{"code":"X"}}`))
	})
}

func TestRepeatKeepsEveryResponseAndRandomUsername(t *testing.T) {
	srv := httptest.NewServer(limiter())
	defer srv.Close()
	c := Case{Name: "rl", Role: RoleNone, Method: http.MethodPost, Path: "/", Body: map[string]any{"username": "u-{{rand}}"}, Repeat: 3, ExpectBefore: 401, ExpectStatus: 429}
	// Same server for old and new: with a shared username the second run would start at 429. A fresh name per Do keeps both at 401,401,429.
	r := Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil)
	if r.Err != nil || len(r.Diffs) != 0 || len(r.Old) != 3 || r.Old[0].Status != 401 || r.Old[2].Status != 429 {
		t.Fatalf("got %+v err %v", r.Diffs, r.Err)
	}
	// A limiter that never limits fails the case: the last answer is not 429.
	loose := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer loose.Close()
	r = Check(context.Background(), c, NewTarget(loose.URL, Roles{}), NewTarget(loose.URL, Roles{}), nil)
	if len(r.Diffs) == 0 {
		t.Fatal("a limiter that never answers 429 must produce diffs")
	}
}

func TestRepeatComparesEachStatus(t *testing.T) {
	loose := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusUnauthorized) }))
	defer loose.Close()
	strict := httptest.NewServer(limiter())
	defer strict.Close()
	c := Case{Name: "rl", Role: RoleNone, Method: http.MethodPost, Path: "/", Body: map[string]any{"username": "u-{{rand}}"}, Repeat: 3, ExpectBefore: 401, ExpectStatus: 401}
	// New limits at the 3rd call, old never does: only the last pair differs, and it must be reported with its position.
	r := Check(context.Background(), c, NewTarget(loose.URL, Roles{}), NewTarget(strict.URL, Roles{}), nil)
	found := false
	for _, d := range r.Diffs {
		if strings.HasPrefix(d.Path, "#3 ") {
			found = true
		}
	}
	if !found {
		t.Fatalf("want a diff on response #3, got %+v", r.Diffs)
	}
}

func TestExpectCookie(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "fms_session", Value: "v", Path: "/", HttpOnly: true})
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := Case{Name: "c", Role: RoleNone, Method: http.MethodPost, Path: "/", ExpectStatus: 200, ExpectCookie: "fms_session", Repeat: 1}
	if r := Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil); len(r.Diffs) != 0 {
		t.Fatalf("got %+v", r.Diffs)
	}
	c.ExpectCookie = "other"
	if r := Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil); len(r.Diffs) != 2 {
		t.Fatalf("want one diff per side, got %+v", r.Diffs)
	}
}

func TestTargetDoesNotFollowRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case loginPath:
			_, _ = w.Write([]byte(`{}`))
		case "/old":
			http.Redirect(w, r, "/new", http.StatusTemporaryRedirect)
		}
	}))
	defer srv.Close()
	roles := Roles{"a": {Username: "u", Password: "p"}}
	for _, role := range []string{RoleNone, "a"} {
		rs, err := NewTarget(srv.URL, roles).Do(context.Background(), Case{Role: role, Method: http.MethodGet, Path: "/old"})
		if err != nil {
			t.Fatal(err)
		}
		if got := Last(rs); got.Status != http.StatusTemporaryRedirect || got.Header.Get("Location") != "/new" {
			t.Errorf("role %s: status %d Location %q, want the 307 itself", role, got.Status, got.Header.Get("Location"))
		}
	}
}

func TestDecodeStrictRefusesSecondDocument(t *testing.T) {
	var c Case
	if err := DecodeStrict([]byte(goodCase+"---\n"+goodCase), &c); err == nil {
		t.Fatal("a second YAML document must be an error")
	}
	if err := DecodeStrict([]byte(goodCase), &c); err != nil {
		t.Fatalf("single document: %v", err)
	}
}
