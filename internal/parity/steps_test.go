package parity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestLoadTabletRole(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "roles.yaml", "admin:\n  username: admin\n  password: p\n"+
		"tablet-a:\n  kind: tablet\n  unit: DT-101\n  operator: OPR-1001\n  pin: \"1234\"\n")
	roles, err := LoadRoles(filepath.Join(dir, "roles.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if r := roles["tablet-a"]; r.Kind != KindTablet || r.Unit != "DT-101" || r.Operator != "OPR-1001" || r.PIN != "1234" {
		t.Fatalf("got %+v", r)
	}
	if roles["admin"].Kind != "" || roles["admin"].Username != "admin" {
		t.Fatalf("a role without kind stays a control role: %+v", roles["admin"])
	}
	for name, body := range map[string]string{
		"tablet without pin":       "a:\n  kind: tablet\n  unit: DT-101\n  operator: OPR-1001\n",
		"tablet with a password":   "a:\n  kind: tablet\n  unit: DT-101\n  operator: OPR-1001\n  pin: \"1234\"\n  password: x\n",
		"control without password": "a:\n  username: u\n",
		"control with a unit":      "a:\n  username: u\n  password: p\n  unit: DT-101\n",
		"unknown kind":             "a:\n  kind: robot\n",
	} {
		writeFile(t, dir, "bad.yaml", body)
		if _, err := LoadRoles(filepath.Join(dir, "bad.yaml")); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	committed, err := LoadRoles("../../parity/roles.yaml")
	if err != nil {
		t.Fatal(err)
	}
	units := map[string]bool{}
	for _, n := range []string{"tablet-a", "tablet-b", "tablet-c", "tablet-d"} {
		r := committed[n]
		if r.Kind != KindTablet || units[r.Unit] {
			t.Fatalf("%s: want a tablet role on its own unit, got %+v", n, r)
		}
		units[r.Unit] = true
	}
}

// tabletBackend counts tablet logins, hands out a session cookie and records whether the login request already
// carried one (it must not: every case starts from a fresh jar).
func tabletBackend(logins *int, withCookie *int) http.Handler {
	var mu sync.Mutex
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case tabletLoginPath:
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			mu.Lock()
			*logins++
			if _, err := r.Cookie("fms_tablet"); err == nil {
				*withCookie++
			}
			mu.Unlock()
			if b["unitId"] != "DT-101" || b["operatorId"] != "OPR-1001" || b["pin"] != "1234" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "fms_tablet", Value: "s", Path: "/"})
			_, _ = w.Write([]byte(`{"data":{}}`))
		case "/api/tablet/state":
			if _, err := r.Cookie("fms_tablet"); err != nil {
				w.WriteHeader(http.StatusUnauthorized)
			}
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	})
}

func TestTabletRoleLogsInOncePerCase(t *testing.T) {
	logins, withCookie := 0, 0
	srv := httptest.NewServer(tabletBackend(&logins, &withCookie))
	defer srv.Close()
	roles := Roles{"tablet-a": {Kind: KindTablet, Unit: "DT-101", Operator: "OPR-1001", PIN: "1234"}}
	tg := NewTarget(srv.URL, roles)
	c := Case{Name: "s", Role: "tablet-a", Method: "GET", Path: "/api/tablet/state", ExpectStatus: 200}
	for range 2 {
		rs, err := tg.Do(context.Background(), c)
		if err != nil || Last(rs).Status != http.StatusOK {
			t.Fatalf("status %d err %v", Last(rs).Status, err)
		}
	}
	if logins != 2 || withCookie != 0 {
		t.Fatalf("want a fresh login per case (2) with no cookie carried over (0), got %d and %d", logins, withCookie)
	}
	roles["tablet-a"] = Credential{Kind: KindTablet, Unit: "DT-101", Operator: "OPR-1001", PIN: "0000"}
	if _, err := NewTarget(srv.URL, roles).Do(context.Background(), c); err == nil || !strings.Contains(err.Error(), "login as tablet-a") {
		t.Fatalf("a refused tablet login must fail the case, got %v", err)
	}
}

func TestStepsShareSession(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/login":
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "1", Path: "/"})
		case "/api/me":
			if _, err := r.Cookie("sid"); err != nil {
				w.WriteHeader(http.StatusUnauthorized)
			}
		}
		if r.Header.Get("X-Test") != "" {
			w.Header().Set("X-Echo", r.Header.Get("X-Test"))
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()
	c := Case{Name: "s", Role: RoleNone, Steps: []Step{
		{Method: "GET", Path: "/api/me", ExpectStatus: 401},
		{Method: "POST", Path: "/api/login", ExpectStatus: 200},
		{Method: "GET", Path: "/api/me", ExpectStatus: 200, Headers: map[string]string{"X-Test": "yes"}},
	}}
	if err := c.validate(Roles{}); err != nil {
		t.Fatal(err)
	}
	r := Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil)
	if r.Err != nil || len(r.Diffs) != 0 || len(r.Old) != 3 || r.Old[2].Header.Get("X-Echo") != "yes" {
		t.Fatalf("steps must share one session and send their headers: %+v %v", r.Diffs, r.Err)
	}
	// The session ends with the case: the same steps on a second Do start without a cookie again.
	rs, err := NewTarget(srv.URL, Roles{}).Do(context.Background(), Case{Role: RoleNone, Steps: c.Steps[:1]})
	if err != nil || Last(rs).Status != http.StatusUnauthorized {
		t.Fatalf("a role none case must not keep a session: %d %v", Last(rs).Status, err)
	}
	// A wrong status in one step is a diff on that step.
	c.Steps[1].ExpectStatus = 201
	r = Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil)
	if len(r.Diffs) != 2 || r.Diffs[0].Path != "expect_status" {
		t.Fatalf("want one expect_status diff per side, got %+v", r.Diffs)
	}
}

func TestCaseValidateModes(t *testing.T) {
	roles := Roles{"a": {}}
	good := func() Case { return Case{Name: "n", Role: "a"} }
	for name, mutate := range map[string]func(*Case){
		"steps and method":         func(c *Case) { c.Steps = []Step{{Method: "GET", Path: "/x", ExpectStatus: 200}}; c.Method = "GET" },
		"steps with expect_status": func(c *Case) { c.Steps = []Step{{Method: "GET", Path: "/x", ExpectStatus: 200}}; c.ExpectStatus = 200 },
		"step without status":      func(c *Case) { c.Steps = []Step{{Method: "GET", Path: "/x"}} },
		"sse and steps": func(c *Case) {
			c.Steps = []Step{{Method: "GET", Path: "/x", ExpectStatus: 200}}
			c.SSE = &SSE{Path: "/s", ReadEvents: 1}
			c.ExpectStatus = 200
		},
		"sse without events": func(c *Case) { c.SSE = &SSE{Path: "/s"}; c.ExpectStatus = 200 },
		"sse publish after the end": func(c *Case) {
			c.SSE = &SSE{Path: "/s", ReadEvents: 2, ReadEventsBeforePublish: 3}
			c.ExpectStatus = 200
		},
		"sse timeout too long": func(c *Case) { c.SSE = &SSE{Path: "/s", ReadEvents: 1, TimeoutMS: 60000}; c.ExpectStatus = 200 },
		"sse publish without channel": func(c *Case) {
			c.SSE = &SSE{Path: "/s", ReadEvents: 1, Publish: []Publish{{Message: "x"}}}
			c.ExpectStatus = 200
		},
		"empty redis_setup command": func(c *Case) { c.Method, c.Path, c.ExpectStatus = "GET", "/x", 200; c.RedisSetup = [][]string{{}} },
	} {
		c := good()
		mutate(&c)
		if err := c.validate(roles); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	for name, mutate := range map[string]func(*Case){
		"steps": func(c *Case) { c.Steps = []Step{{Method: "GET", Path: "/x", ExpectStatus: 200}} },
		"sse": func(c *Case) {
			c.SSE = &SSE{Path: "/s", ReadEvents: 2, ReadEventsBeforePublish: 1}
			c.ExpectStatus = 200
		},
		"single with tables and setup": func(c *Case) {
			c.Method, c.Path, c.ExpectStatus = "GET", "/x", 200
			c.Tables, c.SetupSQL, c.RedisSetup, c.RedisKeys = []string{"unit"}, []string{"SELECT 1"}, [][]string{{"SET", "k", "v"}}, []string{"k*"}
		},
	} {
		c := good()
		mutate(&c)
		if err := c.validate(roles); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestExecuteWithoutEffectsRefusesSetup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	for name, c := range map[string]Case{
		"setup_sql":   {Role: RoleNone, Method: "GET", Path: "/", SetupSQL: []string{"SELECT 1"}},
		"tables":      {Role: RoleNone, Method: "GET", Path: "/", Tables: []string{"unit"}},
		"redis_setup": {Role: RoleNone, Method: "GET", Path: "/", RedisSetup: [][]string{{"PING"}}},
		"redis_keys":  {Role: RoleNone, Method: "GET", Path: "/", RedisKeys: []string{"a*"}},
		"publish":     {Role: RoleNone, SSE: &SSE{Path: "/", ReadEvents: 1, Publish: []Publish{{Channel: "c"}}}},
	} {
		if _, err := NewTarget(srv.URL, Roles{}).Execute(context.Background(), c); err == nil || !strings.Contains(err.Error(), "needs --") {
			t.Errorf("%s: want a message naming the flags, got %v", name, err)
		}
	}
}

func TestAllowSourceAndChannel(t *testing.T) {
	l, err := ParseAllow([]byte(`
- {case_glob: a, json_path: "$[*].ts", rule: ignore-value, reason: r, source: table, channel: audit_log}
- {case_glob: a, json_path: "$.data.x", rule: ignore-value, reason: r}
- {case_glob: a, json_path: "$[0].t", rule: ignore-value, reason: r, source: redis, channel: "evt:ops"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if n := len(l.For(SourceBody, "")); n != 1 {
		t.Fatalf("body entries: %d", n)
	}
	if n := len(l.For(SourceTable, "audit_log")); n != 1 || len(l.For(SourceTable, "other")) != 0 {
		t.Fatalf("table entries are per table")
	}
	if len(l.For(SourceRedis, "evt:ops")) != 1 || len(l.For(SourceRedis, "ui:events")) != 0 {
		t.Fatal("redis entries are per channel")
	}
	for _, bad := range []string{
		`- {case_glob: a, json_path: "$.x", rule: uuid, reason: r, source: redis}`,
		`- {case_glob: a, json_path: "$.x", rule: uuid, reason: r, source: table}`,
		`- {case_glob: a, json_path: "$.x", rule: uuid, reason: r, source: nowhere}`,
		`- {case_glob: a, json_path: "$.x", rule: uuid, reason: r, channel: c}`,
	} {
		if _, err := ParseAllow([]byte(bad)); err == nil {
			t.Errorf("want error for %s", bad)
		}
	}
}

func TestParseTables(t *testing.T) {
	if _, err := ParseTables([]byte("# only a comment\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTables([]byte("t:\n  - column: a\n")); err == nil {
		t.Fatal("an ignored column without a reason must fail")
	}
	tb, err := LoadTables("../../parity/tables.yaml")
	if err != nil || len(tb.ignored("audit_log")) != 1 {
		t.Fatalf("committed tables.yaml: %v %v", tb, err)
	}
}
