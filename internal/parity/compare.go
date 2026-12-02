// Package parity records responses from the old backend and compares them with the new one.
package parity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"mime"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Allow rules, as written in parity/allow.yaml.
const (
	RuleIgnoreValue      = "ignore-value"
	RuleISOTime          = "iso-time"
	RuleUUID             = "uuid"
	RulePrefixUntilColon = "prefix-until-colon"
)

const (
	missing      = "<missing>"
	maxShowRunes = 160
)

// comparedHeaders are the only headers that count; everything else (Date, Server, security headers) is noise.
var comparedHeaders = []string{"Content-Type", "Cache-Control"}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Response is what one backend answered for one request.
type Response struct {
	Status int
	Header http.Header
	Body   []byte
}

// Diff is one difference between the old and the new response.
type Diff struct {
	Path   string
	Old    string
	New    string
	Reason string
}

// AllowEntry lets one JSON path differ in the cases whose name matches CaseGlob.
type AllowEntry struct {
	CaseGlob string `yaml:"case_glob"`
	JSONPath string `yaml:"json_path"`
	Rule     string `yaml:"rule"`
	Reason   string `yaml:"reason"`
}

// AllowList is the content of parity/allow.yaml.
type AllowList []AllowEntry

// ParseAllow reads and validates allow.yaml. Every entry needs a known rule, a $-rooted path and a reason.
func ParseAllow(data []byte) (AllowList, error) {
	var l AllowList
	if err := yaml.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("allow.yaml: %w", err)
	}
	for i, e := range l {
		switch e.Rule {
		case RuleIgnoreValue, RuleISOTime, RuleUUID, RulePrefixUntilColon:
		default:
			return nil, fmt.Errorf("allow.yaml entry %d: unknown rule %q", i+1, e.Rule)
		}
		if !strings.HasPrefix(e.JSONPath, "$") {
			return nil, fmt.Errorf("allow.yaml entry %d: json_path %q must start with $", i+1, e.JSONPath)
		}
		if e.CaseGlob == "" || strings.TrimSpace(e.Reason) == "" {
			return nil, fmt.Errorf("allow.yaml entry %d: case_glob and reason are required", i+1)
		}
		if _, err := path.Match(e.CaseGlob, ""); err != nil {
			return nil, fmt.Errorf("allow.yaml entry %d: bad case_glob: %w", i+1, err)
		}
	}
	return l, nil
}

// ForCase keeps the entries whose case_glob matches the case name.
func (l AllowList) ForCase(name string) AllowList {
	var out AllowList
	for _, e := range l {
		if ok, _ := path.Match(e.CaseGlob, name); ok {
			out = append(out, e)
		}
	}
	return out
}

// Compare lists every difference between two responses. Entries of allow are applied as they are:
// filter by case first with ForCase.
func Compare(oldR, newR Response, allow AllowList) []Diff {
	var diffs []Diff
	if oldR.Status != newR.Status {
		diffs = append(diffs, Diff{"status", strconv.Itoa(oldR.Status), strconv.Itoa(newR.Status), "status code differs"})
	}
	for _, h := range comparedHeaders {
		o, n := headerValue(oldR.Header, h), headerValue(newR.Header, h)
		if o != n {
			diffs = append(diffs, Diff{"header." + h, o, n, "header differs"})
		}
	}
	return append(diffs, compareBody(oldR.Body, newR.Body, allow)...)
}

func headerValue(h http.Header, name string) string {
	v := strings.TrimSpace(h.Get(name))
	if name == "Content-Type" {
		// Parameters such as charset do not change what the client reads.
		if mt, _, err := mime.ParseMediaType(v); err == nil {
			return mt
		}
	}
	return v
}

func parseJSON(b []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	return v, true
}

func compareBody(oldB, newB []byte, allow AllowList) []Diff {
	o, oOK := parseJSON(oldB)
	n, nOK := parseJSON(newB)
	if !oOK || !nOK {
		os, ns := strings.TrimSpace(string(oldB)), strings.TrimSpace(string(newB))
		if os == ns {
			return nil
		}
		return []Diff{{"body", clip(os), clip(ns), "body differs (not JSON on at least one side)"}}
	}
	w := &walker{}
	for _, e := range allow {
		w.rules = append(w.rules, &compiledRule{entry: e, re: pathRegexp(e.JSONPath), exact: !strings.Contains(e.JSONPath, "[*]")})
	}
	w.walk("$", o, n, true, true)
	for _, r := range w.rules {
		if r.exact && !r.seen {
			w.add(r.entry.JSONPath, missing, missing, "allowed path is absent on both sides (stale rule?)")
		}
	}
	return w.diffs
}

// pathRegexp turns "$.data[*].id" into a matcher for concrete paths such as "$.data[3].id".
func pathRegexp(p string) *regexp.Regexp {
	q := regexp.QuoteMeta(p)
	q = strings.ReplaceAll(q, regexp.QuoteMeta("[*]"), `\[\d+\]`)
	return regexp.MustCompile("^" + q + "$")
}

type compiledRule struct {
	entry AllowEntry
	re    *regexp.Regexp
	exact bool
	seen  bool
}

type walker struct {
	rules []*compiledRule
	diffs []Diff
}

func (w *walker) add(p, o, n, reason string) {
	w.diffs = append(w.diffs, Diff{p, o, n, reason})
}

// walkAllowed applies the first allow rule that matches the path and reports whether one did.
func (w *walker) walkAllowed(p string, o, n any, oOK, nOK bool) bool {
	for _, r := range w.rules {
		if !r.re.MatchString(p) {
			continue
		}
		r.seen = true
		if !oOK || !nOK {
			w.add(p, present(o, oOK), present(n, nOK), "allowed path is missing on one side")
		} else if reason := applyRule(r.entry.Rule, o, n); reason != "" {
			w.add(p, show(o), show(n), reason)
		}
		return true
	}
	return false
}

func (w *walker) walk(p string, o, n any, oOK, nOK bool) {
	if w.walkAllowed(p, o, n, oOK, nOK) {
		return
	}
	if !oOK || !nOK {
		w.add(p, present(o, oOK), present(n, nOK), "present on one side only")
		return
	}
	switch ov := o.(type) {
	case map[string]any:
		w.walkObject(p, ov, n)
	case []any:
		w.walkArray(p, ov, n)
	case json.Number:
		if nv, ok := n.(json.Number); !ok || !sameNumber(ov, nv) {
			w.add(p, show(o), show(n), "value differs")
		}
	default:
		if o != n {
			w.add(p, show(o), show(n), "value differs")
		}
	}
}

func (w *walker) walkObject(p string, o map[string]any, nAny any) {
	n, ok := nAny.(map[string]any)
	if !ok {
		w.add(p, show(o), show(nAny), "type differs")
		return
	}
	keys := make([]string, 0, len(o)+len(n))
	for k := range o {
		keys = append(keys, k)
	}
	for k := range n {
		if _, ok := o[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		ov, oOK := o[k]
		nv, nOK := n[k]
		w.walk(p+"."+k, ov, nv, oOK, nOK)
	}
}

func (w *walker) walkArray(p string, o []any, nAny any) {
	n, ok := nAny.([]any)
	if !ok {
		w.add(p, show(o), show(nAny), "type differs")
		return
	}
	if len(o) != len(n) {
		w.add(p, fmt.Sprintf("array of %d", len(o)), fmt.Sprintf("array of %d", len(n)), "array length differs")
	}
	for i := range min(len(o), len(n)) {
		w.walk(fmt.Sprintf("%s[%d]", p, i), o[i], n[i], true, true)
	}
}

// sameNumber compares by value so 1 and 1.0 are equal. Falls back to text when a number is too odd for big.Rat.
func sameNumber(a, b json.Number) bool {
	ra, okA := new(big.Rat).SetString(a.String())
	rb, okB := new(big.Rat).SetString(b.String())
	if !okA || !okB {
		return a == b
	}
	return ra.Cmp(rb) == 0
}

// applyRule returns "" when the pair is allowed by the rule, otherwise the reason it is not.
func applyRule(rule string, o, n any) string {
	if rule == RuleIgnoreValue {
		return ""
	}
	os, oOK := o.(string)
	ns, nOK := n.(string)
	if !oOK || !nOK {
		return rule + ": both values must be strings"
	}
	switch rule {
	case RuleISOTime:
		if !isISOTime(os) || !isISOTime(ns) {
			return "iso-time: value is not an ISO 8601 timestamp"
		}
	case RuleUUID:
		if !uuidRe.MatchString(os) || !uuidRe.MatchString(ns) {
			return "uuid: value is not a UUID"
		}
	case RulePrefixUntilColon:
		return prefixUntilColon(os, ns)
	}
	return ""
}

func isISOTime(s string) bool {
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

func prefixUntilColon(o, n string) string {
	op, _, oFound := strings.Cut(o, ":")
	np, _, nFound := strings.Cut(n, ":")
	switch {
	case !oFound || !nFound:
		return "prefix-until-colon: message has no colon"
	case op != np:
		return "prefix-until-colon: text before the colon differs"
	}
	return ""
}

func present(v any, ok bool) string {
	if !ok {
		return missing
	}
	return show(v)
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return clip(string(b))
}

func clip(s string) string {
	r := []rune(s)
	if len(r) > maxShowRunes {
		return string(r[:maxShowRunes]) + "..."
	}
	return s
}
