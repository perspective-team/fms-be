package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// fixture writes the files compare reads and returns the flags that point at them.
func fixture(t *testing.T, cases map[string]string) []string {
	t.Helper()
	dir := t.TempDir()
	write(t, filepath.Join(dir, "roles.yaml"), "admin:\n  username: a\n  password: p\n")
	write(t, filepath.Join(dir, "allow.yaml"), "# none\n")
	write(t, filepath.Join(dir, "tables.yaml"), "# none\n")
	write(t, filepath.Join(dir, "handlers.yaml"), "- handler: GET /api/me\n  session: true\n- handler: GET /api/open\n")
	for name, body := range cases {
		write(t, filepath.Join(dir, "cases", name+".yaml"), body)
	}
	return []string{
		"--cases", filepath.Join(dir, "cases"), "--roles", filepath.Join(dir, "roles.yaml"), "--allow", filepath.Join(dir, "allow.yaml"),
		"--tables", filepath.Join(dir, "tables.yaml"), "--handlers", filepath.Join(dir, "handlers.yaml"), "--report", filepath.Join(dir, "report.md"),
	}
}

func backend() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/me" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
}

const (
	openOK  = "name: open-ok\nrole: none\nmethod: GET\npath: /api/open\nexpect_status: 200\n"
	me401   = "name: me-401\nrole: none\nmethod: GET\npath: /api/me\nexpect_status: 401\n"
	unknown = "name: nope\nrole: none\nmethod: GET\npath: /api/nope\nexpect_status: 200\n"
)

func TestCompareGate(t *testing.T) {
	srv := backend()
	defer srv.Close()
	args := fixture(t, map[string]string{"open-ok": openOK, "me-401": me401})
	base := append([]string{"--old", srv.URL, "--new", srv.URL}, args...)

	if err := compare(base); err != nil {
		t.Fatalf("no gate, same backend: %v", err)
	}
	report := args[len(args)-1]
	b, err := os.ReadFile(report)
	if err != nil || !strings.Contains(string(b), "| `GET /api/me` | 1 | 401 | pass |") {
		t.Fatalf("report must hold the per-handler table: %v\n%s", err, b)
	}
	// /api/me has a 401 case but no 2xx case: the gate fails on it, and /api/open (200 only, no session) passes.
	err = compare(append([]string{"--gate", "GET /api/*"}, base...))
	if err == nil || !strings.Contains(err.Error(), "gate failed: 1 handler") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(report); !strings.Contains(string(b), "GET /api/me: no 2xx case") {
		t.Fatalf("the gate reasons go to the report:\n%s", b)
	}
	if err := compare(append([]string{"--gate", "GET /api/open"}, base...)); err != nil {
		t.Fatalf("a fully covered handler passes the gate: %v", err)
	}
}

func TestCompareRefusals(t *testing.T) {
	srv := backend()
	defer srv.Close()
	args := fixture(t, map[string]string{"nope": unknown})
	if err := compare(append([]string{"--old", srv.URL, "--new", srv.URL}, args...)); err == nil || !strings.Contains(err.Error(), "matches no handler") {
		t.Fatalf("a case without a handler must fail the load: %v", err)
	}
	args = fixture(t, map[string]string{"open-ok": openOK})
	if err := compare(append([]string{"--old", srv.URL, "--new", srv.URL, "--old-db", "postgres://x"}, args...)); err == nil || !strings.Contains(err.Error(), "go together") {
		t.Fatalf("--old-db without --new-db must be refused: %v", err)
	}
	needsDB := "name: db\nrole: none\nmethod: GET\npath: /api/open\nexpect_status: 200\ntables: [unit]\n"
	args = fixture(t, map[string]string{"db": needsDB})
	if err := compare(append([]string{"--old", srv.URL, "--new", srv.URL}, args...)); err == nil || !strings.Contains(err.Error(), "--old-db and --new-db") {
		t.Fatalf("a case with tables and no database flags must fail before any request: %v", err)
	}
}
