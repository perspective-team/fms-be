// Package parity records responses from the old backend and compares them with the new one.
package parity

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Allow rules, as written in parity/allow.yaml.
const (
	RuleIgnoreValue      = "ignore-value"
	RuleISOTime          = "iso-time"
	RuleUUID             = "uuid"
	RulePrefixUntilColon = "prefix-until-colon"
	RuleNumberClose      = "number-close" // two numbers within numberTolerance (float sums added in another order)
)

const (
	missing           = "<missing>"
	emptyBody         = "<empty>"
	pathBody          = "body" // diff path of a body that is not compared as JSON
	maxShowRunes      = 160
	headerContentType = "Content-Type"
)

// comparedHeaders are the only headers that count; everything else (Date, Server) is noise.
var comparedHeaders = []string{
	headerContentType, "Content-Disposition", "Cache-Control", "Location",
	"X-Content-Type-Options", "Referrer-Policy", "X-Frame-Options", "Permissions-Policy",
}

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

// What an allow entry applies to.
const (
	SourceBody  = "body"
	SourceRedis = "redis"
	SourceTable = "table"
)

// AllowEntry lets one JSON path differ in the cases whose name matches CaseGlob.
type AllowEntry struct {
	CaseGlob string `yaml:"case_glob"`
	JSONPath string `yaml:"json_path"`
	Rule     string `yaml:"rule"`
	Reason   string `yaml:"reason"`
	// Source is body (default: the response body, also the framed events of an SSE case), redis (a stream, pub/sub
	// channel or key) or table (the rows of a table). Channel narrows redis to one stream, channel or key name
	// (`evt:ops`, `ui:events`, `live:snapshot`) and table to one table name; required for redis and table.
	Source  string `yaml:"source"`
	Channel string `yaml:"channel"`
}

// AllowList is the content of parity/allow.yaml.
type AllowList []AllowEntry

// ParseAllow reads and validates allow.yaml. Every entry needs a known rule, a $-rooted path and a reason.
func ParseAllow(data []byte) (AllowList, error) {
	var l AllowList
	if err := DecodeStrict(data, &l); err != nil && !errors.Is(err, io.EOF) { // EOF: file with only comments
		return nil, fmt.Errorf("allow.yaml: %w", err)
	}
	for i, e := range l {
		switch e.Rule {
		case RuleIgnoreValue, RuleISOTime, RuleUUID, RulePrefixUntilColon, RuleNumberClose:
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
		switch e.Source {
		case "", SourceBody:
			if e.Channel != "" {
				return nil, fmt.Errorf("allow.yaml entry %d: channel only goes with source redis or table", i+1)
			}
		case SourceRedis, SourceTable:
			if e.Channel == "" {
				return nil, fmt.Errorf("allow.yaml entry %d: source %s needs a channel (stream, channel or key name; table name), an entry without one would match everything", i+1, e.Source)
			}
		default:
			return nil, fmt.Errorf("allow.yaml entry %d: unknown source %q (body, redis or table)", i+1, e.Source)
		}
	}
	return l, nil
}

// For keeps the entries of one source (empty source means body) and, when they name one, one channel.
func (l AllowList) For(source, channel string) AllowList {
	var out AllowList
	for _, e := range l {
		s := e.Source
		if s == "" {
			s = SourceBody
		}
		if s == source && (e.Channel == "" || e.Channel == channel) {
			out = append(out, e)
		}
	}
	return out
}

// DecodeStrict reads YAML and fails on keys the target type does not know (a typo must not pass quietly).
func DecodeStrict(data []byte, v any) error {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(v); err != nil {
		return err
	}
	// A second document would be ignored by Decode, so a stray "---" must fail loudly.
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("more than one YAML document in the file")
	}
	return nil
}

// Unmatched lists entries whose case_glob matches none of the given case names (a stale or misspelled entry).
func (l AllowList) Unmatched(caseNames []string) AllowList {
	var out AllowList
	for _, e := range l {
		hit := false
		for _, n := range caseNames {
			if ok, _ := path.Match(e.CaseGlob, n); ok {
				hit = true
				break
			}
		}
		if !hit {
			out = append(out, e)
		}
	}
	return out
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
	if o, n := cookieSummary(oldR.Header), cookieSummary(newR.Header); o != n {
		diffs = append(diffs, Diff{"header.Set-Cookie", o, n, "cookie names or attributes differ"})
	}
	switch {
	case isXLSX(oldR) && isXLSX(newR):
		return append(diffs, CompareXLSX(oldR.Body, newR.Body)...)
	case isBinary(oldR) || isBinary(newR):
		if o, n := BodyText(oldR), BodyText(newR); o != n {
			diffs = append(diffs, Diff{pathBody, clip(o), clip(n), "binary body differs (SHA-256)"})
		}
		return diffs
	}
	return append(diffs, compareBody(oldR.Body, newR.Body, allow)...)
}

func isXLSX(r Response) bool { return headerValue(r.Header, headerContentType) == XLSXContentType }

// isBinary is a body that is not text: an image (map tiles are image/webp), octet-stream, or bytes that are not
// UTF-8. Such a body is compared by SHA-256, never printed.
func isBinary(r Response) bool {
	t := headerValue(r.Header, headerContentType)
	return strings.HasPrefix(t, "image/") || t == typeOctet || !utf8.Valid(r.Body)
}

// BodyText is how a body is shown in a diff or a recording: the text, "<empty>", or for a binary body
// "sha256:<hex> (<n> bytes)".
func BodyText(r Response) string {
	switch {
	case len(r.Body) == 0:
		return emptyBody
	case isBinary(r):
		sum := sha256.Sum256(r.Body)
		return fmt.Sprintf("sha256:%s (%d bytes)", hex.EncodeToString(sum[:]), len(r.Body))
	}
	return string(r.Body)
}

// cookieSummary lists the cookies a response sets: name and attributes, never the value (values differ by design).
// The lifetime is compared as absent, delete or set (see lifetime), never as a number, because it moves with the clock.
func cookieSummary(h http.Header) string {
	cookies := (&http.Response{Header: h}).Cookies()
	lines := make([]string, 0, len(cookies))
	for _, c := range cookies {
		lines = append(lines, fmt.Sprintf("%s HttpOnly=%t Secure=%t SameSite=%s Path=%s Lifetime=%s",
			c.Name, c.HttpOnly, c.Secure, sameSiteName(c.SameSite), c.Path, lifetime(c)))
	}
	sort.Strings(lines)
	return strings.Join(lines, "; ")
}

// lifetime reduces Max-Age and Expires to what the browser does with the cookie: Max-Age wins over Expires,
// Max-Age<=0 or a past Expires deletes it, so the two ways to delete a cookie compare equal.
func lifetime(c *http.Cookie) string {
	switch {
	case c.MaxAge > 0:
		return "set"
	case c.MaxAge < 0, !c.Expires.IsZero() && c.Expires.Before(time.Now()):
		return "delete"
	case c.Expires.IsZero():
		return "absent"
	}
	return "set"
}

func sameSiteName(s http.SameSite) string {
	switch s {
	case http.SameSiteLaxMode:
		return "lax"
	case http.SameSiteStrictMode:
		return "strict"
	case http.SameSiteNoneMode:
		return "none"
	}
	return "unset"
}

func headerValue(h http.Header, name string) string {
	v := strings.TrimSpace(h.Get(name))
	if name == headerContentType {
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
		switch {
		case os == ns:
			return nil
		case os == "" || ns == "":
			return []Diff{{pathBody, textOrEmpty(os), textOrEmpty(ns), "body empty on one side only"}}
		}
		return []Diff{{pathBody, clip(os), clip(ns), "body differs (not JSON on at least one side)"}}
	}
	return compareValues(o, n, allow)
}

// compareValues walks two parsed JSON values (a body, a list of stream entries, the rows of a table).
func compareValues(o, n any, allow AllowList) []Diff {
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
	ok, nk := kind(o), kind(n)
	if ok != nk {
		return fmt.Sprintf("%s: JSON kind differs (%s vs %s)", rule, ok, nk)
	}
	if rule == RuleIgnoreValue {
		if ok == kindObject || ok == kindArray {
			return "ignore-value: not allowed on an object or array, point it at the scalar fields inside"
		}
		return ""
	}
	if rule == RuleNumberClose {
		return numberClose(o, n)
	}
	return stringRule(rule, o, n)
}

// stringRule is applyRule for the rules that compare two strings.
func stringRule(rule string, o, n any) string {
	os, isStr := o.(string)
	ns, _ := n.(string)
	if !isStr {
		return rule + ": both values must be strings"
	}
	switch rule {
	case RuleISOTime:
		if !isISOTime(os) || !isISOTime(ns) {
			return "iso-time: value is not an ISO 8601 timestamp"
		}
		if layout(os) != layout(ns) {
			return "iso-time: layout differs (fraction digits or zone)"
		}
	case RuleUUID:
		if !uuidRe.MatchString(os) || !uuidRe.MatchString(ns) {
			return "uuid: value is not a UUID"
		}
		if layout(os) != layout(ns) {
			return "uuid: letter case differs"
		}
	case RulePrefixUntilColon:
		return prefixUntilColon(os, ns)
	}
	return ""
}

func numberClose(o, n any) string {
	on, oOK := o.(json.Number)
	nn, nOK := n.(json.Number)
	if !oOK || !nOK {
		return "number-close: both values must be numbers"
	}
	if !closeNumbers(on.String(), nn.String()) {
		return "number-close: the numbers are not close"
	}
	return ""
}

const (
	kindObject = "object"
	kindArray  = "array"
)

func kind(v any) string {
	switch v.(type) {
	case map[string]any:
		return kindObject
	case []any:
		return kindArray
	case json.Number:
		return "number"
	case string:
		return "string"
	case bool:
		return "bool"
	}
	return "null"
}

// zoneOffsetRe is a numeric UTC offset at the end of a timestamp, such as +08:00.
var zoneOffsetRe = regexp.MustCompile(`[+-]\d{2}:\d{2}$`)

// layout masks the parts that may differ between calls (digits, lower case hex) and keeps the rest, so two
// values with the same shape get the same layout and 20.683Z versus 21Z or A versus a do not.
// A trailing zone offset stays literal: +08:00 versus +07:00 is a real difference.
func layout(s string) string {
	zone := zoneOffsetRe.FindString(s)
	return strings.Map(layoutRune, strings.TrimSuffix(s, zone)) + zone
}

func layoutRune(r rune) rune {
	switch {
	case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		return 'x'
	case r >= 'A' && r <= 'F':
		return 'X'
	}
	return r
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

func textOrEmpty(s string) string {
	if s == "" {
		return emptyBody
	}
	return clip(s)
}

func clip(s string) string {
	r := []rune(s)
	if len(r) > maxShowRunes {
		return string(r[:maxShowRunes]) + "..."
	}
	return s
}
