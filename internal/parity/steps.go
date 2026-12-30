package parity

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"

	"github.com/perspective-team/fms-be/internal/site"
)

// Target is one running backend. A control role logs in once and keeps the session cookie; a tablet role logs in
// again at the start of every case, with a fresh cookie jar. fx (optional) gives the database and Redis of this
// side for setup, tables and side effects.
type Target struct {
	Base    string
	roles   Roles
	clients map[string]*http.Client
	fx      *Effects
	site    string
}

// NewTarget makes a target for a base URL such as http://localhost:3200.
func NewTarget(base string, roles Roles) *Target {
	return &Target{Base: strings.TrimRight(base, "/"), roles: roles, clients: map[string]*http.Client{}}
}

// WithEffects connects the database and Redis of this side.
func (t *Target) WithEffects(fx *Effects) *Target {
	t.fx = fx
	return t
}

// ForSite puts every request under the address of one site (`/bka/api/...`), except the paths that have no site.
func (t *Target) ForSite(siteID string) *Target {
	t.site = siteID
	t.fx.ForSite(siteID)
	return t
}

// noRedirect returns the 3xx itself, so a redirect is compared (status and Location) instead of followed.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (t *Target) client(ctx context.Context, role string) (*http.Client, error) {
	if role == RoleNone {
		// A jar that lives for this case only: its steps share a session (login, then call), and a login case
		// with role none cannot leave a session for the next case.
		jar, err := cookiejar.New(nil)
		if err != nil {
			return nil, err
		}
		return &http.Client{Timeout: requestTimeout, Jar: jar, CheckRedirect: noRedirect}, nil
	}
	cred := t.roles[role]
	if cred.Kind == KindTablet {
		return t.login(ctx, role, cred) // never cached: every case starts from a fresh tablet session
	}
	if c, ok := t.clients[role]; ok {
		return c, nil
	}
	c, err := t.login(ctx, role, cred)
	if err != nil {
		return nil, err
	}
	t.clients[role] = c
	return c, nil
}

func (t *Target) login(ctx context.Context, role string, cred Credential) (*http.Client, error) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: requestTimeout, Jar: jar, CheckRedirect: noRedirect}
	step := Step{Method: http.MethodPost, Path: loginPath, Body: map[string]string{"username": cred.Username, "password": cred.Password}}
	if cred.Kind == KindTablet {
		step.Path = tabletLoginPath
		step.Body = map[string]string{"unitId": cred.Unit, "operatorId": cred.Operator, "pin": cred.PIN}
	}
	resp, err := t.send(ctx, c, step)
	if err != nil {
		return nil, fmt.Errorf("login as %s on %s: %w", role, t.Base, err)
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("login as %s on %s: status %d: %s", role, t.Base, resp.Status, clip(string(resp.Body)))
	}
	return c, nil
}

// Outcome is what one backend did for one case: every response in order and the side effects.
type Outcome struct {
	Responses []Response
	Effects   *Captured // nil when the target has no database or Redis connected
	Late      *Late     // effects that arrived between the previous case and this one; nil when none
}

// FinalCheck reports what reached Redis after the last case finished (the next Execute would have reported it).
// It is a result of its own, named after-last-case, with one diff per side that had late effects; nil when none.
func FinalCheck(ctx context.Context, oldT, newT *Target) (*Result, error) {
	r := &Result{Case: FinalCase}
	for _, s := range []struct {
		side string
		t    *Target
	}{{sideOld, oldT}, {sideNew, newT}} {
		if s.t.fx == nil {
			continue
		}
		l, err := s.t.fx.Late(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.side, err)
		}
		r.Diffs = append(r.Diffs, lateDiffs(s.side, l)...)
	}
	if len(r.Diffs) == 0 {
		return nil, nil //nolint:nilnil // nil means nothing arrived late
	}
	return r, nil
}

// FinalCase is the name of the result that FinalCheck makes.
const FinalCase = "after-last-case"

// The two sides, as named in diffs.
const (
	sideOld = "old"
	sideNew = "new"
)

// lateDiffs makes one diff per kind of late effect: the items sit in the column of their side.
func lateDiffs(side string, l *Late) []Diff {
	if l.empty() {
		return nil
	}
	reason := fmt.Sprintf("arrived after case %s finished (%s backend); effects between cases are not part of any case", l.AfterCase, side)
	mk := func(label string, items []any) Diff {
		d := Diff{Path: "late " + side + " " + label, Old: missing, New: missing, Reason: reason}
		if side == sideOld {
			d.Old = show(items)
		} else {
			d.New = show(items)
		}
		return d
	}
	var out []Diff
	for _, s := range unionKeys(l.Streams, nil) {
		out = append(out, mk("redis:"+s, l.Streams[s]))
	}
	for _, ch := range unionKeys(l.Pub, nil) {
		out = append(out, mk("redis:"+pubsubPrefix+ch, l.Pub[ch]))
	}
	return out
}

// Do sends the case and returns every response in order. "{{rand}}" in body strings becomes a fresh random
// token per Do, so a rate limit probe never depends on counters left by an earlier run.
func (t *Target) Do(ctx context.Context, c Case) ([]Response, error) {
	o, err := t.Execute(ctx, c)
	return o.Responses, err
}

// Execute runs one case on this backend: setup_sql and redis_setup, the login of the role, then the requests,
// then the capture of side effects. The capture starts after the login, so it holds what the case did.
func (t *Target) Execute(ctx context.Context, c Case) (Outcome, error) {
	var out Outcome
	if db, rdb := c.Needs(); (db && (t.fx == nil || t.fx.db == nil)) || (rdb && (t.fx == nil || t.fx.rdb == nil)) {
		return out, errors.New("the case uses setup_sql or tables (needs --old-db/--new-db) or redis_setup, redis_keys or sse.publish (needs --old-redis/--new-redis)")
	}
	if t.fx != nil {
		// First thing: what arrived since the last case ended, before setup and login add their own effects.
		var err error
		if out.Late, err = t.fx.Late(ctx); err != nil {
			return out, err
		}
		if err := t.fx.Setup(ctx, c); err != nil {
			return out, err
		}
	}
	cl, err := t.client(ctx, c.Role)
	if err != nil {
		return out, err
	}
	var mark Mark
	if t.fx != nil {
		if mark, err = t.fx.Mark(ctx); err != nil {
			return out, err
		}
	}
	if out.Responses, err = t.requests(ctx, cl, c); err != nil {
		return out, err
	}
	if t.fx != nil {
		out.Effects, err = t.fx.Collect(ctx, mark, c)
	}
	return out, err
}

// requests sends the requests of the case (or opens its stream) and returns the responses in order.
func (t *Target) requests(ctx context.Context, cl *http.Client, c Case) ([]Response, error) {
	if c.SSE != nil {
		resp, err := t.stream(ctx, cl, c)
		return []Response{resp}, err
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	var out []Response
	for _, s := range c.Requests() {
		s.Body = substitute(s.Body, token)
		resp, err := t.send(ctx, cl, s)
		if err != nil {
			return nil, err
		}
		out = append(out, resp)
	}
	return out, nil
}

// Needs says which of the database and Redis of a side the case uses beyond the always-on capture.
func (c Case) Needs() (db, rdb bool) {
	db = len(c.SetupSQL)+len(c.Tables) > 0
	rdb = len(c.RedisSetup)+len(c.RedisKeys) > 0 || (c.SSE != nil && len(c.SSE.Publish) > 0)
	return db, rdb
}

func randomToken() (string, error) {
	b := make([]byte, tokenBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func substitute(v any, token string) any {
	switch x := v.(type) {
	case string:
		return strings.ReplaceAll(x, randPlaceholder, token)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = substitute(e, token)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = substitute(e, token)
		}
		return out
	}
	return v
}

func (t *Target) request(ctx context.Context, s Step) (*http.Request, error) {
	u, err := url.Parse(t.Base)
	if err != nil {
		return nil, err
	}
	path := s.Path
	if t.site != "" && !site.IsGlobalPath(path) {
		path = "/" + t.site + path
	}
	u.Path = strings.TrimRight(u.Path, "/") + path // keep a path prefix of the base URL
	q := url.Values{}
	for k, v := range s.Query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	body, ctype, err := s.body()
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, s.Method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if ctype != "" {
		req.Header.Set(headerContentType, ctype)
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

func (t *Target) send(ctx context.Context, cl *http.Client, s Step) (Response, error) {
	req, err := t.request(ctx, s)
	if err != nil {
		return Response{}, err
	}
	res, err := cl.Do(req) //nolint:gosec // the target URL is the developer's own --base/--old/--new flag
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = res.Body.Close() }()
	return readResponse(res, s)
}

func readResponse(res *http.Response, s Step) (Response, error) {
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBodyBytes+1))
	if err != nil {
		return Response{}, err
	}
	if len(b) > maxBodyBytes {
		return Response{}, fmt.Errorf("%s %s: body over %d bytes", s.Method, s.Path, maxBodyBytes)
	}
	return Response{Status: res.StatusCode, Header: res.Header, Body: b}, nil
}

// Result is the outcome of one case. Old and New hold every response of the sequence.
type Result struct {
	Case  string
	Old   []Response
	New   []Response
	Diffs []Diff
	Err   error
}

// Last returns the final response of a sequence (zero value when empty).
func Last(rs []Response) Response {
	if len(rs) == 0 {
		return Response{}
	}
	return rs[len(rs)-1]
}

// Check sends the case to both targets and compares every response of the sequence and the side effects. A
// status other than the expected one, or a missing expected cookie, on either side is a diff too, so a case that
// stopped doing what its name says cannot pass quietly.
func Check(ctx context.Context, c Case, oldT, newT *Target, allow AllowList) Result {
	r := Result{Case: c.Name}
	oo, err := oldT.Execute(ctx, c)
	if err != nil {
		r.Err = fmt.Errorf("old: %w", err)
		return r
	}
	no, err := newT.Execute(ctx, c)
	if err != nil {
		r.Err = fmt.Errorf("new: %w", err)
		return r
	}
	r.Old, r.New = oo.Responses, no.Responses
	r.Diffs = append(r.Diffs, lateDiffs(sideOld, oo.Late)...)
	r.Diffs = append(r.Diffs, lateDiffs(sideNew, no.Late)...)
	al := allow.ForCase(c.Name)
	body := al.For(SourceBody, "")
	for i := range r.Old {
		for _, d := range Compare(r.Old[i], r.New[i], body) {
			if len(r.Old) > 1 {
				d.Path = fmt.Sprintf("#%d %s", i+1, d.Path)
			}
			r.Diffs = append(r.Diffs, d)
		}
	}
	for _, s := range []struct {
		side string
		rs   []Response
	}{{sideOld, r.Old}, {sideNew, r.New}} {
		r.Diffs = append(r.Diffs, c.Expectations(s.side, s.rs)...)
	}
	r.Diffs = append(r.Diffs, CompareEffects(oo.Effects, no.Effects, al)...)
	return r
}

// Expectations checks the sequence against the expect_status of each request and expect_cookie.
func (c Case) Expectations(side string, rs []Response) []Diff {
	var out []Diff
	reqs := c.Requests()
	for i, resp := range rs {
		want := reqs[min(i, len(reqs)-1)].ExpectStatus
		if resp.Status != want {
			out = append(out, Diff{"expect_status", strconv.Itoa(resp.Status), strconv.Itoa(want), fmt.Sprintf("%s backend response #%d did not answer the expected status", side, i+1)})
		}
	}
	if c.ExpectCookie != "" && !setsCookie(Last(rs), c.ExpectCookie) {
		out = append(out, Diff{"expect_cookie", missing, c.ExpectCookie, side + " backend did not set the expected cookie"})
	}
	return out
}

func setsCookie(r Response, name string) bool {
	for _, c := range (&http.Response{Header: r.Header}).Cookies() {
		if c.Name == name {
			return true
		}
	}
	return false
}
