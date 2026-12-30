package parity

import (
	"errors"
	"strings"
	"testing"
)

func TestHandlerMatch(t *testing.T) {
	hs, err := LoadHandlers("../../parity/handlers.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// 168: old dev 09a6923 (150 plus site map, overlays, dispatch assign/cancel, report detail; catch-up plan);
	// 170: old dev cb54d43 adds POST /api/site/road-nodes and PATCH /api/site/road-nodes/{id} (way points, 5621bd9);
	// 172: old dev 2258cc9e adds GET /api/brand/{file} and GET /api/map/site/{file}
	// 201: old dev 6c092b59 (many sites, users, sites, cutover, haul plans, tablet sync; the site profile routes are gone)
	if len(hs) != 201 {
		t.Fatalf("handlers.yaml has %d entries, want 201 (regenerate with tools/parity/handlers.sh)", len(hs))
	}
	for _, tc := range []struct{ method, path, want string }{
		{"POST", "/api/tablet/orders/12/ack", "POST /api/tablet/orders/{id}/ack"},
		{"GET", "/api/units/summary", "GET /api/units/summary"}, // the literal wins over /api/units/{id}
		{"GET", "/api/units/ADT 108", "GET /api/units/{id}"},
		{"GET", "/api/tablet/operators/OPR-1001/photo", "GET /api/tablet/operators/{id}/photo"},
		{"POST", "/api/tablet/login/", "POST /api/tablet/login"}, // trailing slash
	} {
		h, err := hs.Match(tc.method, tc.path)
		if err != nil || h.Handler != tc.want {
			t.Errorf("%s %s: got %v %v, want %s", tc.method, tc.path, h, err, tc.want)
		}
	}
	for _, tc := range []struct{ method, path string }{
		{"DELETE", "/api/tablet/login"},         // wrong method
		{"GET", "/api/tablet/orders/12/ack"},    // wrong method
		{"POST", "/api/tablet/orders//ack"},     // empty param
		{"POST", "/api/tablet/orders/12/ack/x"}, // too long
	} {
		if _, err := hs.Match(tc.method, tc.path); err == nil {
			t.Errorf("%s %s must match no handler", tc.method, tc.path)
		}
	}
}

func TestHandlerMatchAmbiguousAndDuplicate(t *testing.T) {
	hs, err := ParseHandlers([]byte("- handler: GET /a/{x}\n- handler: GET /a/{y}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hs.Match("GET", "/a/1"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Fatalf("got %v", err)
	}
	if _, err := ParseHandlers([]byte("- handler: GET /a\n- handler: GET /a\n")); err == nil {
		t.Fatal("a duplicate handler must fail")
	}
	if _, err := ParseHandlers([]byte("- handler: /a\n")); err == nil {
		t.Fatal("an entry without a method must fail")
	}
}

func TestLoadCasesFailsWithoutHandler(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "a.yaml", "name: n\nrole: none\nmethod: GET\npath: /api/nope\nexpect_status: 200\n")
	hs, _ := ParseHandlers([]byte("- handler: GET /api/yes\n"))
	if _, err := LoadCases(dir, Roles{}, hs); err == nil || !strings.Contains(err.Error(), "matches no handler") {
		t.Fatalf("got %v", err)
	}
}

func okResults(n int) []Result { return make([]Result, n) }

func TestGateCoverage(t *testing.T) {
	hs, err := ParseHandlers([]byte("- handler: POST /api/x\n  session: true\n  body: true\n- handler: GET /api/open\n"))
	if err != nil {
		t.Fatal(err)
	}
	c200 := Case{Name: "x-ok", Role: "r", Method: "POST", Path: "/api/x", ExpectStatus: 200}
	open := Case{Name: "open-ok", Role: RoleNone, Method: "GET", Path: "/api/open", ExpectStatus: 200}

	fails := Gate(hs, []Case{c200, open}, okResults(2), []string{"*"})
	want := []string{"POST /api/x: no 401 case", "POST /api/x: no 400 case"}
	if strings.Join(fails, "|") != strings.Join(want, "|") {
		t.Fatalf("got %v, want %v", fails, want)
	}

	c401 := Case{Name: "x-401", Role: RoleNone, Method: "POST", Path: "/api/x", ExpectStatus: 401}
	c400 := Case{Name: "x-400", Role: "r", Method: "POST", Path: "/api/x", ExpectStatus: 400}
	all := []Case{c200, open, c401, c400}
	if fails := Gate(hs, all, okResults(4), []string{"POST /api/*", "GET /api/open"}); len(fails) != 0 {
		t.Fatalf("a fully covered handler must pass: %v", fails)
	}

	// A differing case fails the handler even when every status is covered.
	res := okResults(4)
	res[3].Diffs = []Diff{{Path: "$.data"}}
	if fails := Gate(hs, all, res, []string{"POST /api/x"}); len(fails) == 0 || !strings.Contains(fails[0], "differs") {
		t.Fatalf("got %v", fails)
	}
	// ... and an errored case too.
	res = okResults(4)
	res[0].Err = errors.New("boom")
	if fails := Gate(hs, all, res, []string{"POST /api/x"}); len(fails) == 0 {
		t.Fatal("an errored case must fail the gate")
	}

	if fails := Gate(hs, all, okResults(4), []string{"GET /api/typo"}); len(fails) != 1 || !strings.Contains(fails[0], "matches no handler") {
		t.Fatalf("a glob that matches nothing must fail: %v", fails)
	}
	if fails := Gate(hs, []Case{c200}, okResults(1), []string{"GET /api/open"}); len(fails) != 1 || !strings.Contains(fails[0], "no case") {
		t.Fatalf("a handler without cases must fail: %v", fails)
	}
}

func TestHandlerReportRows(t *testing.T) {
	hs, _ := ParseHandlers([]byte("- handler: GET /api/a\n- handler: GET /api/b\n- handler: GET /api/c\n"))
	cases := []Case{
		{Name: "a1", Method: "GET", Path: "/api/a", ExpectStatus: 200},
		{Name: "a2", Method: "GET", Path: "/api/a", ExpectStatus: 401},
		{Name: "b1", Method: "GET", Path: "/api/b", ExpectStatus: 200},
	}
	res := okResults(3)
	res[2].Diffs = []Diff{{Path: "status"}}
	rows := HandlerReport(hs, cases, res)
	got := []string{rows[0].State, rows[1].State, rows[2].State}
	if strings.Join(got, ",") != "pass,fail,not covered" || rows[0].Cases != 2 || statusList(rows[0].Statuses) != "200, 401" {
		t.Fatalf("got %+v", rows)
	}
}
