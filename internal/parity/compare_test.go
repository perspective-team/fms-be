package parity

import (
	"net/http"
	"strings"
	"testing"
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
	// Explicit null counts as present.
	if d := Compare(resp(`{"data":{"ts":null}}`), resp(`{"data":{"ts":"x"}}`), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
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
	if d := Compare(resp(`{"data":{"ts":"2026-12-02T17:35:20.683Z"}}`), resp(`{"data":{"ts":"2026-12-02T17:35:21Z"}}`), a); len(d) != 0 {
		t.Fatalf("got %+v", d)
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
