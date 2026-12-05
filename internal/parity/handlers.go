package parity

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Handler is one HTTP handler of the old backend, from parity/handlers.yaml (made by tools/parity/handlers.sh).
type Handler struct {
	// Handler is "METHOD /api/path/{param}".
	Handler string `yaml:"handler"`
	// Session: needs a login, so the gate wants a case that gets 401.
	Session bool `yaml:"session"`
	// Body and Query: reads a body or has a required query value, so the gate wants a case that gets 400.
	Body  bool `yaml:"body"`
	Query bool `yaml:"query"`

	method   string
	segments []string
}

// Handlers is the list in parity/handlers.yaml.
type Handlers []Handler

const paramSegment = "{"

// LoadHandlers reads parity/handlers.yaml.
func LoadHandlers(file string) (Handlers, error) {
	b, err := os.ReadFile(file) //nolint:gosec // path comes from the CLI flag of the developer running the tool
	if err != nil {
		return nil, err
	}
	return ParseHandlers(b)
}

// ParseHandlers decodes and validates the list: "METHOD /path", no duplicates.
func ParseHandlers(b []byte) (Handlers, error) {
	var hs Handlers
	if err := DecodeStrict(b, &hs); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("handlers.yaml: %w", err)
	}
	seen := map[string]bool{}
	for i := range hs {
		method, path, ok := strings.Cut(hs[i].Handler, " ")
		if !ok || method == "" || !strings.HasPrefix(path, "/") {
			return nil, fmt.Errorf("handlers.yaml entry %d: %q is not \"METHOD /path\"", i+1, hs[i].Handler)
		}
		if seen[hs[i].Handler] {
			return nil, fmt.Errorf("handlers.yaml: %q listed twice", hs[i].Handler)
		}
		seen[hs[i].Handler] = true
		hs[i].method = method
		hs[i].segments = splitPath(path)
	}
	return hs, nil
}

func splitPath(p string) []string { return strings.Split(strings.Trim(p, "/"), "/") }

// Match finds the one handler a request belongs to. A `{param}` segment matches any value; a literal segment
// wins over a param (`/api/units/summary` over `/api/units/{id}`), like Next.js routing. No match, or two with
// the same number of literals, is an error.
func (hs Handlers) Match(method, path string) (*Handler, error) {
	segs := splitPath(path)
	var best *Handler
	bestLiterals, tie := -1, false
	for i := range hs {
		h := &hs[i]
		lits, ok := h.matches(method, segs)
		switch {
		case !ok:
		case lits > bestLiterals:
			best, bestLiterals, tie = h, lits, false
		case lits == bestLiterals:
			tie = true
		}
	}
	switch {
	case best == nil:
		return nil, fmt.Errorf("%s %s matches no handler in handlers.yaml", method, path)
	case tie:
		return nil, fmt.Errorf("%s %s matches more than one handler in handlers.yaml", method, path)
	}
	return best, nil
}

func (h *Handler) matches(method string, segs []string) (literals int, ok bool) {
	if h.method != method || len(h.segments) != len(segs) {
		return 0, false
	}
	for i, s := range h.segments {
		switch {
		case strings.HasPrefix(s, paramSegment):
			if segs[i] == "" {
				return 0, false
			}
		case s != segs[i]:
			return 0, false
		default:
			literals++
		}
	}
	return literals, true
}

// Handler rows of the report and the gate.
const (
	StatePass       = "pass"
	StateFail       = "fail"
	StateNotCovered = "not covered"
)

// HandlerRow is one line of the per-handler table of the report.
type HandlerRow struct {
	Handler  string
	Cases    int
	Statuses []int // statuses answered by passing cases, sorted
	State    string
}

// HandlerReport says, per handler, how many cases send a request to it, which statuses passing cases answered
// and whether they all passed. cases and results are the same length and order. A case that fails or errors
// does not count towards statuses.
func HandlerReport(hs Handlers, cases []Case, results []Result) []HandlerRow {
	type acc struct {
		cases, failed int
		statuses      map[int]bool
	}
	by := map[string]*acc{}
	for i, c := range cases {
		passed := results[i].Err == nil && len(results[i].Diffs) == 0
		touched := map[string]bool{}
		for _, r := range c.Requests() {
			h, err := hs.Match(r.Method, r.Path)
			if err != nil {
				continue
			}
			a := by[h.Handler]
			if a == nil {
				a = &acc{statuses: map[int]bool{}}
				by[h.Handler] = a
			}
			if !touched[h.Handler] {
				touched[h.Handler] = true
				a.cases++
				if !passed {
					a.failed++
				}
			}
			if passed {
				a.statuses[r.ExpectStatus] = true
			}
		}
	}
	rows := make([]HandlerRow, 0, len(hs))
	for _, h := range hs {
		row := HandlerRow{Handler: h.Handler, State: StateNotCovered}
		if a := by[h.Handler]; a != nil {
			row.Cases = a.cases
			for s := range a.statuses {
				row.Statuses = append(row.Statuses, s)
			}
			sort.Ints(row.Statuses)
			row.State = StatePass
			if a.failed > 0 {
				row.State = StateFail
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// globToRegexp turns a gate glob into a matcher; `*` matches any text, slashes too, because a handler is
// "METHOD /api/a/{id}/b" and `* /api/tablet/*` must reach all of them.
func globToRegexp(glob string) *regexp.Regexp {
	parts := strings.Split(glob, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	return regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
}

// Gate lists why the handlers matching one of the globs are not proven yet. A handler is proven when it has a
// passing case with a 2xx status, a passing 401 case if it needs a session, a passing 400 case if it reads a
// body or has a required query value, and no case that touches it differs. A glob that matches no handler is a
// failure too (a typo must not pass quietly). An empty result means the gate passes.
func Gate(hs Handlers, cases []Case, results []Result, globs []string) []string {
	rows := HandlerReport(hs, cases, results)
	state := map[string]HandlerRow{}
	for _, r := range rows {
		state[r.Handler] = r
	}
	var fails []string
	for _, g := range globs {
		re := globToRegexp(strings.TrimSpace(g))
		hit := false
		for _, h := range hs {
			if !re.MatchString(h.Handler) {
				continue
			}
			hit = true
			fails = append(fails, gateHandler(h, state[h.Handler])...)
		}
		if !hit {
			fails = append(fails, fmt.Sprintf("gate glob %q matches no handler", g))
		}
	}
	return slices.Compact(fails)
}

func gateHandler(h Handler, row HandlerRow) []string {
	var out []string
	add := func(why string) { out = append(out, h.Handler+": "+why) }
	has2xx := slices.ContainsFunc(row.Statuses, func(s int) bool { return s >= http.StatusOK && s < http.StatusMultipleChoices })
	switch {
	case row.Cases == 0:
		add("no case")
		return out
	case row.State == StateFail:
		add("a case differs or errors")
	}
	if !has2xx {
		add("no 2xx case")
	}
	if h.Session && !slices.Contains(row.Statuses, http.StatusUnauthorized) {
		add("no 401 case")
	}
	if (h.Body || h.Query) && !slices.Contains(row.Statuses, http.StatusBadRequest) {
		add("no 400 case")
	}
	return out
}

func statusList(ss []int) string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strconv.Itoa(s)
	}
	return strings.Join(out, ", ")
}
