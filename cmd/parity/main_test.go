package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
	// The gate needs the side effects compared: slot A and slot B of the test environment (skips when unset).
	effects := []string{
		"--old-db", slotEnv(t, "TEST_DATABASE_URL"), "--new-db", slotEnv(t, "TEST_DATABASE_URL_B"),
		"--old-redis", slotEnv(t, "TEST_REDIS_URL"), "--new-redis", slotEnv(t, "TEST_REDIS_URL_B"),
	}
	gated := append(slices.Clone(effects), base...)

	if err := compare(base); err != nil {
		t.Fatalf("no gate, same backend: %v", err)
	}
	if b, _ := os.ReadFile(args[len(args)-1]); !strings.Contains(string(b), "Efek samping: tidak dibandingkan") {
		t.Fatalf("without side effect flags the report must say so:\n%s", b)
	}
	report := args[len(args)-1]
	b, err := os.ReadFile(report)
	if err != nil || !strings.Contains(string(b), "| `GET /api/me` | 1 | 401 | pass |") {
		t.Fatalf("report must hold the per-handler table: %v\n%s", err, b)
	}
	// /api/me has a 401 case but no 2xx case: the gate fails on it, and /api/open (200 only, no session) passes.
	err = compare(append([]string{"--gate", "GET /api/*"}, gated...))
	if err == nil || !strings.Contains(err.Error(), "gate failed: 1 handler") {
		t.Fatalf("got %v", err)
	}
	if b, _ := os.ReadFile(report); !strings.Contains(string(b), "GET /api/me: no 2xx case") {
		t.Fatalf("the gate reasons go to the report:\n%s", b)
	}
	if err := compare(append([]string{"--gate", "GET /api/open"}, gated...)); err != nil {
		t.Fatalf("a fully covered handler passes the gate: %v", err)
	}
}

func TestCheckCommandFindsMissingFile(t *testing.T) {
	up := "name: up\nrole: none\nmethod: GET\npath: /api/open\nexpect_status: 200\n"
	args := fixture(t, map[string]string{"up": up + "multipart:\n  file: nothing.xlsx\n"})
	var out strings.Builder
	if err := check(args[:len(args)-2], &out); err == nil || !strings.Contains(err.Error(), "nothing.xlsx") {
		t.Fatalf("a missing data file must fail the check and name the file: %v", err)
	}

	// the same case with the file in cases/data passes, and the handler line shows what the cases cover
	args = fixture(t, map[string]string{"up": up + "multipart:\n  file: ok.xlsx\n", "me-401": me401})
	casesDir := args[1]
	write(t, filepath.Join(casesDir, "data", "ok.xlsx"), "x")
	out.Reset()
	if err := check(args[:len(args)-2], &out); err != nil {
		t.Fatalf("complete cases: %v", err)
	}
	for _, want := range []string{"GET /api/open", "2xx=y 401=- 403=- 400=-", "GET /api/me", "2xx=- 401=y", "2 case(s) ok, 2 of 2 handler(s)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}

	for name, tc := range map[string]struct{ body, want string }{
		"two body kinds": {up + "body_file: ok.xlsx\nmultipart:\n  file: ok.xlsx\n", "at most one of body, body_file and multipart"},
		"unknown role":   {strings.Replace(up, "role: none", "role: ghost", 1), `role "ghost" is not in roles.yaml`},
		"no handler":     {strings.Replace(up, "/api/open", "/api/nope", 1), "GET /api/nope matches no handler"},
	} {
		args = fixture(t, map[string]string{"up": tc.body})
		write(t, filepath.Join(args[1], "data", "ok.xlsx"), "x")
		if err := check(args[:len(args)-2], &out); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want an error with %q, got %v", name, tc.want, err)
		}
	}
}

func TestCheckCommandRefusesEmptyHandlerList(t *testing.T) {
	args := fixture(t, map[string]string{"open-ok": openOK})
	var handlers string
	for i, a := range args {
		if a == "--handlers" {
			handlers = args[i+1]
		}
	}
	write(t, handlers, "# no handlers\n")
	var out strings.Builder
	if err := check(args[:len(args)-2], &out); err == nil || !strings.Contains(err.Error(), "lists no handler") {
		t.Fatalf("an empty handlers.yaml must fail the check: %v", err)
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

// slotEnv reads a test slot variable and skips the test when it is not set.
func slotEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Skipf("%s is not set: the gate needs slot A and slot B (see CLAUDE.md, Tests: test slots)", name)
	}
	return v
}

func TestGateRefusedWithoutSideEffects(t *testing.T) {
	srv := backend()
	defer srv.Close()
	args := fixture(t, map[string]string{"open-ok": openOK})
	base := append([]string{"--gate", "GET /api/open", "--old", srv.URL, "--new", srv.URL}, args...)
	err := compare(base)
	if err == nil || !strings.Contains(err.Error(), "--gate needs the side effects") {
		t.Fatalf("a gate without database and Redis flags must be refused: %v", err)
	}
	// One of the two pairs is not enough either.
	err = compare(append([]string{"--old-redis", "redis://127.0.0.1:1/0", "--new-redis", "redis://127.0.0.1:1/0"}, base...))
	if err == nil || !strings.Contains(err.Error(), "--gate needs the side effects") {
		t.Fatalf("a gate with only Redis flags must be refused: %v", err)
	}
	if _, statErr := os.Stat(args[len(args)-1]); statErr == nil {
		t.Fatal("a refused gate must not write a report that looks like a pass")
	}
}
