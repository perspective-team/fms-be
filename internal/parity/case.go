package parity

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// RoleNone sends the request without a session.
	RoleNone        = "none"
	loginPath       = "/api/auth/login"
	requestTimeout  = 20 * time.Second
	maxBodyBytes    = 32 << 20
	tokenBytes      = 6
	randPlaceholder = "{{rand}}"
)

// Case is one request sent to both backends. Files in parity/cases hold one case each.
type Case struct {
	Name         string            `yaml:"name"`
	Role         string            `yaml:"role"`
	Method       string            `yaml:"method"`
	Path         string            `yaml:"path"`
	Query        map[string]string `yaml:"query"`
	Body         any               `yaml:"body"`
	ExpectStatus int               `yaml:"expect_status"`
	// ExpectCookie is a cookie name the last response must set on both backends (login cases).
	ExpectCookie string `yaml:"expect_cookie"`
	// Repeat sends the request this many times (rate limit probes). Every response is kept and compared;
	// expect_status is for the last one, expect_before for all the earlier ones.
	Repeat       int `yaml:"repeat"`
	ExpectBefore int `yaml:"expect_before"`
	// Tables is reserved for table diffs after the call; not supported yet, so a case that sets it is refused.
	Tables []string `yaml:"tables"`
}

// Credential is a login fixture from parity/roles.yaml.
type Credential struct {
	Username string `yaml:"username"`
	Password string `yaml:"password"`
}

// Roles maps a role name used in cases to a seeded account.
type Roles map[string]Credential

// LoadRoles reads parity/roles.yaml.
func LoadRoles(file string) (Roles, error) {
	b, err := os.ReadFile(file) //nolint:gosec // path comes from the CLI flag of the developer running the tool
	if err != nil {
		return nil, err
	}
	var r Roles
	if err := DecodeStrict(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return r, nil
}

// LoadCases reads every *.yaml under dir (recursively), sorted by case name.
func LoadCases(dir string, roles Roles) ([]Case, error) {
	var cases []Case
	seen := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		switch filepath.Ext(p) {
		case ".yml":
			return fmt.Errorf("%s: use the .yaml extension, .yml files are not loaded", p)
		case ".yaml":
		default:
			return nil
		}
		b, err := os.ReadFile(p) //nolint:gosec // walking the cases dir given by the developer
		if err != nil {
			return err
		}
		var c Case
		if err := DecodeStrict(b, &c); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if err := c.validate(roles); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if prev, dup := seen[c.Name]; dup {
			return fmt.Errorf("%s: case name %q already used in %s", p, c.Name, prev)
		}
		seen[c.Name] = p
		cases = append(cases, c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no cases found in %s", dir)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	return cases, nil
}

func (c *Case) validate(roles Roles) error {
	switch {
	case c.Name == "" || strings.ContainsAny(c.Name, `/\ `):
		return fmt.Errorf("name %q must be non-empty without spaces or slashes (it is the output file name)", c.Name)
	case c.Method == "" || !strings.HasPrefix(c.Path, "/"):
		return errors.New("method and a path starting with / are required")
	case c.ExpectStatus == 0:
		return errors.New("expect_status is required")
	case len(c.Tables) > 0:
		return errors.New("tables is not supported yet")
	case c.Role == "":
		return errors.New(`role is required ("none" for no login)`)
	}
	if _, ok := roles[c.Role]; c.Role != RoleNone && !ok {
		return fmt.Errorf("role %q is not in roles.yaml", c.Role)
	}
	if c.Repeat == 0 {
		c.Repeat = 1
	}
	if c.Repeat > 1 && c.ExpectBefore == 0 {
		return errors.New("repeat above 1 needs expect_before (the status of every response before the last)")
	}
	if c.Repeat == 1 && c.ExpectBefore != 0 {
		return errors.New("expect_before only makes sense with repeat above 1")
	}
	return nil
}

// Target is one running backend. It logs in once per role and keeps the session cookie.
type Target struct {
	Base    string
	roles   Roles
	clients map[string]*http.Client
}

// NewTarget makes a target for a base URL such as http://localhost:3200.
func NewTarget(base string, roles Roles) *Target {
	return &Target{Base: strings.TrimRight(base, "/"), roles: roles, clients: map[string]*http.Client{}}
}

// noRedirect returns the 3xx itself, so a redirect is compared (status and Location) instead of followed.
func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (t *Target) client(ctx context.Context, role string) (*http.Client, error) {
	if role == RoleNone {
		// No jar: a login case with role none must not leave a session for the next case.
		return &http.Client{Timeout: requestTimeout, CheckRedirect: noRedirect}, nil
	}
	if c, ok := t.clients[role]; ok {
		return c, nil
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: requestTimeout, Jar: jar, CheckRedirect: noRedirect}
	cred := t.roles[role]
	login := Case{Method: http.MethodPost, Path: loginPath, Body: map[string]string{"username": cred.Username, "password": cred.Password}}
	resp, err := t.send(ctx, c, login)
	if err != nil {
		return nil, fmt.Errorf("login as %s on %s: %w", role, t.Base, err)
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("login as %s on %s: status %d: %s", role, t.Base, resp.Status, clip(string(resp.Body)))
	}
	t.clients[role] = c
	return c, nil
}

// Do sends the case (Repeat times) and returns every response in order. "{{rand}}" in body strings becomes a
// fresh random token per Do, so a rate limit probe never depends on counters left by an earlier run.
func (t *Target) Do(ctx context.Context, c Case) ([]Response, error) {
	cl, err := t.client(ctx, c.Role)
	if err != nil {
		return nil, err
	}
	token, err := randomToken()
	if err != nil {
		return nil, err
	}
	c.Body = substitute(c.Body, token)
	out := make([]Response, 0, max(c.Repeat, 1))
	for range max(c.Repeat, 1) {
		resp, err := t.send(ctx, cl, c)
		if err != nil {
			return nil, err
		}
		out = append(out, resp)
	}
	return out, nil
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

func (t *Target) send(ctx context.Context, cl *http.Client, c Case) (Response, error) {
	u, err := url.Parse(t.Base)
	if err != nil {
		return Response{}, err
	}
	u.Path = strings.TrimRight(u.Path, "/") + c.Path // keep a path prefix of the base URL
	q := url.Values{}
	for k, v := range c.Query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	var body io.Reader
	if c.Body != nil {
		b, err := json.Marshal(c.Body)
		if err != nil {
			return Response{}, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, u.String(), body)
	if err != nil {
		return Response{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := cl.Do(req) //nolint:gosec // the target URL is the developer's own --base/--old/--new flag
	if err != nil {
		return Response{}, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBodyBytes+1))
	if err != nil {
		return Response{}, err
	}
	if len(b) > maxBodyBytes {
		return Response{}, fmt.Errorf("%s %s: body over %d bytes", c.Method, c.Path, maxBodyBytes)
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

// Check sends the case to both targets and compares every response of the sequence. A status other than the
// expected one, or a missing expected cookie, on either side is a diff too, so a case that stopped doing what
// its name says cannot pass quietly.
func Check(ctx context.Context, c Case, oldT, newT *Target, allow AllowList) Result {
	r := Result{Case: c.Name}
	var err error
	if r.Old, err = oldT.Do(ctx, c); err != nil {
		r.Err = fmt.Errorf("old: %w", err)
		return r
	}
	if r.New, err = newT.Do(ctx, c); err != nil {
		r.Err = fmt.Errorf("new: %w", err)
		return r
	}
	al := allow.ForCase(c.Name)
	for i := range r.Old {
		for _, d := range Compare(r.Old[i], r.New[i], al) {
			if len(r.Old) > 1 {
				d.Path = fmt.Sprintf("#%d %s", i+1, d.Path)
			}
			r.Diffs = append(r.Diffs, d)
		}
	}
	for _, s := range []struct {
		side string
		rs   []Response
	}{{"old", r.Old}, {"new", r.New}} {
		r.Diffs = append(r.Diffs, c.Expectations(s.side, s.rs)...)
	}
	return r
}

// Expectations checks the sequence against expect_status, expect_before and expect_cookie.
func (c Case) Expectations(side string, rs []Response) []Diff {
	var out []Diff
	for i, resp := range rs {
		want := c.ExpectBefore
		if i == len(rs)-1 {
			want = c.ExpectStatus
		}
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
