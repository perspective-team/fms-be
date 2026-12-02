package parity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestCommittedFilesAreValid(t *testing.T) {
	roles, err := LoadRoles("../../parity/roles.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cases, err := LoadCases("../../parity/cases", roles)
	if err != nil {
		t.Fatal(err)
	}
	if len(cases) < 10 {
		t.Fatalf("want at least 10 cases, got %d", len(cases))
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

	resp, err := NewTarget(srv.URL, roles).Do(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != http.StatusOK || !strings.Contains(string(resp.Body), `"q":"b"`) || hits != 3 {
		t.Fatalf("status %d body %s hits %d", resp.Status, resp.Body, hits)
	}

	c.Role = RoleNone
	none := NewTarget(srv.URL, roles)
	login := Case{Role: RoleNone, Method: http.MethodPost, Path: "/api/auth/login"}
	if _, err = none.Do(context.Background(), login); err != nil {
		t.Fatal(err)
	}
	resp, err = none.Do(context.Background(), c)
	if err != nil || resp.Status != http.StatusUnauthorized {
		t.Fatalf("role none must never carry a session, even after a login case: %d %v", resp.Status, err)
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
		"name with space": func(c *Case) { c.Name = "a b" },
		"no status":       func(c *Case) { c.ExpectStatus = 0 },
		"unknown role":    func(c *Case) { c.Role = "zzz" },
		"tables":          func(c *Case) { c.Tables = []string{"unit"} },
		"relative path":   func(c *Case) { c.Path = "x" },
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
