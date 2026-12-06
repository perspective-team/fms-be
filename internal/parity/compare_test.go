package parity

import (
	"net/http"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func resp(body string) Response {
	return Response{Status: http.StatusOK, Header: http.Header{}, Body: []byte(body)}
}

func paths(diffs []Diff) string {
	out := make([]string, 0, len(diffs))
	for _, d := range diffs {
		out = append(out, d.Path)
	}
	return strings.Join(out, ",")
}

func TestCompareIdentical(t *testing.T) {
	if d := Compare(resp(`{"data":{"a":1,"b":[1,2],"c":"x","d":null}}`), resp(`{"data":{"a":1,"b":[1,2],"c":"x","d":null}}`), nil); len(d) != 0 {
		t.Fatalf("want no diff, got %+v", d)
	}
}

func TestCompareKeyOrderAndWhitespaceIgnored(t *testing.T) {
	o := resp(`{"a":1,"b":{"x":true,"y":false}}`)
	n := resp("{\n \"b\":{\"y\":false,\"x\":true},\n \"a\":1\n}\n")
	if d := Compare(o, n, nil); len(d) != 0 {
		t.Fatalf("want no diff, got %+v", d)
	}
}

func TestCompareNumbers(t *testing.T) {
	if d := Compare(resp(`{"a":1}`), resp(`{"a":1.0}`), nil); len(d) != 0 {
		t.Fatalf("1 vs 1.0 must be equal, got %+v", d)
	}
	if d := Compare(resp(`{"a":2757.6363636363635}`), resp(`{"a":2757.636363636364}`), nil); len(d) != 1 {
		t.Fatalf("different numbers must differ, got %+v", d)
	}
}

func TestCompareArrayOrderMatters(t *testing.T) {
	d := Compare(resp(`{"a":[1,2]}`), resp(`{"a":[2,1]}`), nil)
	if paths(d) != "$.a[0],$.a[1]" {
		t.Fatalf("got %q", paths(d))
	}
	d = Compare(resp(`{"a":[1]}`), resp(`{"a":[1,2]}`), nil)
	if paths(d) != "$.a" {
		t.Fatalf("length diff: got %q", paths(d))
	}
}

func TestCompareStatusAndHeaders(t *testing.T) {
	o := resp(`{}`)
	n := resp(`{}`)
	n.Status = http.StatusNotFound
	o.Header.Set("Cache-Control", "no-store")
	d := Compare(o, n, nil)
	if paths(d) != "status,header.Cache-Control" {
		t.Fatalf("got %q", paths(d))
	}
	// Headers outside the compared list never matter.
	o2, n2 := resp(`{}`), resp(`{}`)
	o2.Header.Set("X-Powered-By", "Next.js")
	if d := Compare(o2, n2, nil); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
}

func TestCompareNonJSONBody(t *testing.T) {
	if d := Compare(resp("hello\n"), resp("hello"), nil); len(d) != 0 {
		t.Fatalf("trailing newline must not matter, got %+v", d)
	}
	if d := Compare(resp("hello"), resp("world"), nil); paths(d) != "body" {
		t.Fatalf("got %q", paths(d))
	}
}

func allow(path, rule string) AllowList {
	return AllowList{{JSONPath: path, Rule: rule}}
}

func TestAllowIgnoreValue(t *testing.T) {
	a := allow("$.data.ts", RuleIgnoreValue)
	if d := Compare(resp(`{"data":{"ts":"a","n":1}}`), resp(`{"data":{"ts":"b","n":1}}`), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	// Other fields still compared.
	if d := Compare(resp(`{"data":{"ts":"a","n":1}}`), resp(`{"data":{"ts":"b","n":2}}`), a); paths(d) != "$.data.n" {
		t.Fatalf("got %q", paths(d))
	}
}

func TestAllowIgnoreValueMissingOnOneSide(t *testing.T) {
	a := allow("$.data.ts", RuleIgnoreValue)
	d := Compare(resp(`{"data":{"ts":"a"}}`), resp(`{"data":{}}`), a)
	if paths(d) != "$.data.ts" {
		t.Fatalf("missing on new side must differ, got %+v", d)
	}
	d = Compare(resp(`{"data":{}}`), resp(`{"data":{"ts":"a"}}`), a)
	if paths(d) != "$.data.ts" {
		t.Fatalf("missing on old side must differ, got %+v", d)
	}
	// Exact path missing on both sides: a stale rule must not pass silently.
	d = Compare(resp(`{"data":{}}`), resp(`{"data":{}}`), a)
	if paths(d) != "$.data.ts" {
		t.Fatalf("missing on both sides must differ, got %+v", d)
	}
	// Explicit null counts as present, but null is its own kind.
	if d := Compare(resp(`{"data":{"ts":null}}`), resp(`{"data":{"ts":null}}`), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	if d := Compare(resp(`{"data":{"ts":null}}`), resp(`{"data":{"ts":"x"}}`), a); len(d) != 1 {
		t.Fatalf("null vs string must differ, got %+v", d)
	}
}

func TestAllowIgnoreValueNeedsSameKind(t *testing.T) {
	a := allow("$.v", RuleIgnoreValue)
	for _, c := range [][2]string{
		{`{"v":"a"}`, `{"v":1}`},
		{`{"v":1}`, `{"v":true}`},
		{`{"v":"a"}`, `{"v":[1]}`},
		{`{"v":{"a":1}}`, `{"v":"a"}`},
	} {
		if d := Compare(resp(c[0]), resp(c[1]), a); len(d) != 1 {
			t.Errorf("%s vs %s must differ, got %+v", c[0], c[1], d)
		}
	}
	// Objects and arrays are never ignored, even when both sides have the same kind.
	for _, c := range [][2]string{
		{`{"v":{"a":1}}`, `{"v":{"a":2}}`},
		{`{"v":[1]}`, `{"v":[2]}`},
		{`{"v":{}}`, `{"v":{}}`},
	} {
		if d := Compare(resp(c[0]), resp(c[1]), a); len(d) != 1 {
			t.Errorf("%s vs %s: ignore-value on object or array must be a diff, got %+v", c[0], c[1], d)
		}
	}
	if d := Compare(resp(`{"v":1}`), resp(`{"v":2.5}`), a); len(d) != 0 {
		t.Fatalf("numbers of any value are fine: %+v", d)
	}
	if d := Compare(resp(`{"v":true}`), resp(`{"v":false}`), a); len(d) != 0 {
		t.Fatalf("bools are fine: %+v", d)
	}
}

func TestAllowWildcard(t *testing.T) {
	a := allow("$.data[*].at", RuleIgnoreValue)
	o := resp(`{"data":[{"id":1,"at":"a"},{"id":2,"at":"b"}]}`)
	n := resp(`{"data":[{"id":1,"at":"x"},{"id":2,"at":"y"}]}`)
	if d := Compare(o, n, a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	// Empty array: nothing to match, no complaint.
	if d := Compare(resp(`{"data":[]}`), resp(`{"data":[]}`), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	n = resp(`{"data":[{"id":1,"at":"x"},{"id":2}]}`)
	if d := Compare(o, n, a); paths(d) != "$.data[1].at" {
		t.Fatalf("got %q", paths(d))
	}
}

func TestAllowISOTime(t *testing.T) {
	a := allow("$.data.ts", RuleISOTime)
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20.683Z"}}`), resp(`{"data":{"ts":"2026-12-03T01:02:03.004Z"}}`), a); len(d) != 0 {
		t.Fatalf("same layout must pass, got %+v", d)
	}
	for _, c := range [][2]string{
		{"2026-12-02T17:35:20.683Z", "2026-12-02T17:35:21Z"},          // millis on one side only
		{"2026-12-02T17:35:20.683Z", "2026-12-02T17:35:20.683+00:00"}, // Z vs offset
		{"2026-12-02T17:35:20.683Z", "2026-12-02T17:35:20.68Z"},       // different fraction length
		{"2026-12-02T17:35:20.683Z", "2026-12-02t17:35:20.683z"},      // lower case letters
	} {
		if d := Compare(resp(`{"data":{"ts":"`+c[0]+`"}}`), resp(`{"data":{"ts":"`+c[1]+`"}}`), a); len(d) != 1 {
			t.Errorf("%s vs %s must differ, got %+v", c[0], c[1], d)
		}
	}
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20+08:00"}}`), resp(`{"data":{"ts":"2026-12-02T17:35:20+07:00"}}`), a); len(d) != 1 {
		t.Fatalf("other zone offset must differ, got %+v", d)
	}
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20+08:00"}}`), resp(`{"data":{"ts":"2026-12-03T01:02:03+08:00"}}`), a); len(d) != 0 {
		t.Fatalf("same offset must pass, got %+v", d)
	}
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20.683Z"}}`), resp(`{"data":{"ts":"yesterday"}}`), a); len(d) != 1 {
		t.Fatalf("non ISO must differ, got %+v", d)
	}
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20Z"}}`), resp(`{"data":{"ts":5}}`), a); len(d) != 1 {
		t.Fatalf("non string must differ, got %+v", d)
	}
}

func TestAllowUUID(t *testing.T) {
	a := allow("$.data.id", RuleUUID)
	o := resp(`{"data":{"id":"0b1d0f5e-8c6a-4f0e-9a3b-6f6c1e2d3a4b"}}`)
	n := resp(`{"data":{"id":"7c9e6679-7425-40de-944b-e07fc1f90ae7"}}`)
	if d := Compare(o, n, a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	if d := Compare(o, resp(`{"data":{"id":"nope"}}`), a); len(d) != 1 {
		t.Fatalf("got %+v", d)
	}
	upper := resp(`{"data":{"id":"7C9E6679-7425-40DE-944B-E07FC1F90AE7"}}`)
	if d := Compare(o, upper, a); len(d) != 1 {
		t.Fatalf("upper case vs lower case must differ, got %+v", d)
	}
	if d := Compare(upper, upper, a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
}

func TestAllowPrefixUntilColon(t *testing.T) {
	a := allow("$.error.message", RulePrefixUntilColon)
	mk := func(msg string) Response { return resp(`{"error":{"code":"VALIDATION","message":"` + msg + `"}}`) }
	if d := Compare(mk("Data yang dikirim tidak valid (name): X."), mk("Data yang dikirim tidak valid (name): Y."), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	if d := Compare(mk("Data yang dikirim tidak valid (name): X."), mk("Data yang dikirim tidak valid (code): X."), a); len(d) != 1 {
		t.Fatalf("different field must differ, got %+v", d)
	}
	if d := Compare(mk("no colon here"), mk("no colon here"), a); len(d) != 1 {
		t.Fatalf("no colon must differ, got %+v", d)
	}
}

func TestAllowForCase(t *testing.T) {
	l := AllowList{
		{CaseGlob: "units-*", JSONPath: "$.a", Rule: RuleIgnoreValue},
		{CaseGlob: "health", JSONPath: "$.b", Rule: RuleIgnoreValue},
	}
	got := l.ForCase("units-list")
	if len(got) != 1 || got[0].JSONPath != "$.a" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseAllowRejectsUnknownRule(t *testing.T) {
	if _, err := ParseAllow([]byte("- case_glob: x\n  json_path: $.a\n  rule: whatever\n")); err == nil {
		t.Fatal("want error for unknown rule")
	}
	if _, err := ParseAllow([]byte("- case_glob: x\n  json_path: a\n  rule: uuid\n")); err == nil {
		t.Fatal("want error for path without $")
	}
	l, err := ParseAllow([]byte("- case_glob: x\n  json_path: $.a\n  rule: uuid\n  reason: because\n"))
	if err != nil || len(l) != 1 {
		t.Fatalf("got %+v %v", l, err)
	}
}

func withCookies(cookies ...string) Response {
	r := resp(`{}`)
	for _, c := range cookies {
		r.Header.Add("Set-Cookie", c)
	}
	return r
}

func TestCompareSetCookie(t *testing.T) {
	const sess = "fms_session=AAA; Path=/; Expires=Thu, 03 Dec 2099 06:34:28 GMT; Max-Age=46740; HttpOnly; SameSite=lax"
	// Values and order do not matter, names and attributes do.
	o := withCookies(sess, "fms_lang=id; Path=/")
	n := withCookies("fms_lang=id; Path=/", strings.Replace(sess, "AAA", "BBB", 1))
	if d := Compare(o, n, nil); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
	for name, other := range map[string]string{
		"no HttpOnly":    "fms_session=AAA; Path=/; Expires=Thu, 03 Dec 2099 06:34:28 GMT; Max-Age=46740; SameSite=lax",
		"other SameSite": "fms_session=AAA; Path=/; Expires=Thu, 03 Dec 2099 06:34:28 GMT; Max-Age=46740; HttpOnly; SameSite=strict",
		"other Path":     "fms_session=AAA; Path=/api; Expires=Thu, 03 Dec 2099 06:34:28 GMT; Max-Age=46740; HttpOnly; SameSite=lax",
		"no lifetime":    "fms_session=AAA; Path=/; HttpOnly; SameSite=lax",
		"deleted":        "fms_session=AAA; Path=/; Max-Age=0; HttpOnly; SameSite=lax",
		"other name":     "fms_tablet=AAA; Path=/; Expires=Thu, 03 Dec 2099 06:34:28 GMT; Max-Age=46740; HttpOnly; SameSite=lax",
	} {
		if d := Compare(withCookies(sess), withCookies(other), nil); paths(d) != "header.Set-Cookie" {
			t.Errorf("%s: want a Set-Cookie diff, got %+v", name, d)
		}
	}
	if d := Compare(withCookies(sess), resp(`{}`), nil); len(d) != 1 {
		t.Fatalf("cookie missing on one side must differ, got %+v", d)
	}
	// Max-Age value is not compared, only that it is set.
	if d := Compare(withCookies(sess), withCookies(strings.Replace(sess, "46740", "46800", 1)), nil); len(d) != 0 {
		t.Fatalf("got %+v", d)
	}
}

func TestCookieLifetimeIsAbsentDeleteOrSet(t *testing.T) {
	const base = "s=A; Path=/; HttpOnly; "
	same := [][2]string{
		{"Max-Age=0", "Expires=Thu, 01 Jan 1970 00:00:00 GMT"},                 // two spellings of delete
		{"Max-Age=-1", "Max-Age=0; Expires=Thu, 01 Jan 1970 00:00:00 GMT"},     // delete with or without Expires
		{"Max-Age=46740", "Expires=Thu, 03 Dec 2099 06:34:28 GMT"},             // two spellings of set
		{"Max-Age=46740; Expires=Thu, 03 Dec 2099 06:34:28 GMT", "Max-Age=60"}, // value is not compared
	}
	for _, c := range same {
		if d := Compare(withCookies(base+c[0]), withCookies(base+c[1]), nil); len(d) != 0 {
			t.Errorf("%q vs %q must match, got %+v", c[0], c[1], d)
		}
	}
	diff := [][2]string{{"Max-Age=0", "Max-Age=60"}, {"Max-Age=0", "SameSite=lax"}, {"Max-Age=60", "SameSite=lax"}}
	for _, c := range diff {
		if d := Compare(withCookies(base+c[0]), withCookies(base+c[1]), nil); paths(d) != "header.Set-Cookie" {
			t.Errorf("%q vs %q must differ, got %+v", c[0], c[1], d)
		}
	}
}

func TestSecurityHeadersAndLocationAreCompared(t *testing.T) {
	for _, h := range []string{"X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options", "Permissions-Policy", "Location"} {
		o, n := resp(`{}`), resp(`{}`)
		o.Header.Set(h, "a")
		if d := Compare(o, n, nil); paths(d) != "header."+h {
			t.Errorf("%s: got %+v", h, d)
		}
	}
}

func TestContentDispositionCompared(t *testing.T) {
	o, n := resp(`{}`), resp(`{}`)
	o.Header.Set("Content-Disposition", `attachment; filename="laporan-2026-12-01.xlsx"`)
	n.Header.Set("Content-Disposition", `attachment; filename="laporan-2026-12-02.xlsx"`)
	if d := Compare(o, n, nil); paths(d) != "header.Content-Disposition" {
		t.Fatalf("got %+v", d)
	}
	n.Header.Set("Content-Disposition", o.Header.Get("Content-Disposition"))
	if d := Compare(o, n, nil); len(d) != 0 {
		t.Fatalf("same header: %+v", d)
	}
}

func TestCompareUsesXLSXOnlyWhenBothSidesAreWorkbooks(t *testing.T) {
	book := func(v string) Response {
		r := resp("")
		r.Header.Set("Content-Type", XLSXContentType)
		r.Body = workbook(t, []string{"Sheet1"}, func(f *excelize.File) { set(t, f, "Sheet1", "A1", v) })
		return r
	}
	// two zips that differ in bytes (the workbook holds its creation time) but not in cells
	if d := Compare(book("a"), book("a"), nil); len(d) != 0 {
		t.Fatalf("same cells: %+v", d)
	}
	if d := Compare(book("a"), book("b"), nil); paths(d) != "xlsx.Sheet1!A1" {
		t.Fatalf("got %+v", d)
	}
	// only one side is a workbook: the headers differ and the bodies are compared as plain bytes
	if d := Compare(book("a"), resp("oops"), nil); paths(d) != "header.Content-Type,body" {
		t.Fatalf("got %+v", d)
	}
}

func TestAllowUnmatched(t *testing.T) {
	l := AllowList{{CaseGlob: "units-*"}, {CaseGlob: "health"}, {CaseGlob: "nope-*"}}
	got := l.Unmatched([]string{"units-list", "health"})
	if len(got) != 1 || got[0].CaseGlob != "nope-*" {
		t.Fatalf("got %+v", got)
	}
}

func TestParseAllowStrictAndEmpty(t *testing.T) {
	if _, err := ParseAllow([]byte("- case_glob: x\n  json_path: $.a\n  rule: uuid\n  reason: r\n  rason: typo\n")); err == nil || !strings.Contains(err.Error(), "rason") {
		t.Fatalf("misspelled key must fail and name the key, got %v", err)
	}
	if l, err := ParseAllow([]byte("# nothing allowed yet\n")); err != nil || len(l) != 0 {
		t.Fatalf("comment only file is an empty list: %v %v", l, err)
	}
}
