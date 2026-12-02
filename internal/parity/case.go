package parity

import (
	"bytes"
	"context"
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

	"go.yaml.in/yaml/v3"
)

const (
	// RoleNone sends the request without a session.
	RoleNone       = "none"
	loginPath      = "/api/auth/login"
	requestTimeout = 20 * time.Second
	maxBodyBytes   = 32 << 20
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
	// Repeat sends the request this many times and keeps only the last answer (rate limit probes).
	Repeat int `yaml:"repeat"`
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
	if err := yaml.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return r, nil
}

// LoadCases reads every *.yaml under dir (recursively), sorted by case name.
func LoadCases(dir string, roles Roles) ([]Case, error) {
	var cases []Case
	seen := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".yaml" {
			return err
		}
		b, err := os.ReadFile(p) //nolint:gosec // walking the cases dir given by the developer
		if err != nil {
			return err
		}
		var c Case
		if err := yaml.Unmarshal(b, &c); err != nil {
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

func (t *Target) client(ctx context.Context, role string) (*http.Client, error) {
	if role == RoleNone {
		// No jar: a login case with role none must not leave a session for the next case.
		return &http.Client{Timeout: requestTimeout}, nil
	}
	if c, ok := t.clients[role]; ok {
		return c, nil
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	c := &http.Client{Timeout: requestTimeout, Jar: jar}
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

// Do sends the case (Repeat times) and returns the last response.
func (t *Target) Do(ctx context.Context, c Case) (Response, error) {
	cl, err := t.client(ctx, c.Role)
	if err != nil {
		return Response{}, err
	}
	var resp Response
	for range max(c.Repeat, 1) {
		if resp, err = t.send(ctx, cl, c); err != nil {
			return Response{}, err
		}
	}
	return resp, nil
}

func (t *Target) send(ctx context.Context, cl *http.Client, c Case) (Response, error) {
	u, err := url.Parse(t.Base)
	if err != nil {
		return Response{}, err
	}
	u.Path = c.Path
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
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBodyBytes))
	if err != nil {
		return Response{}, err
	}
	return Response{Status: res.StatusCode, Header: res.Header, Body: b}, nil
}

// Result is the outcome of one case.
type Result struct {
	Case  string
	Old   Response
	New   Response
	Diffs []Diff
	Err   error
}

// Check sends the case to both targets and compares. A status other than expect_status on either side is a diff too,
// so a case that stopped doing what its name says cannot pass quietly.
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
	r.Diffs = Compare(r.Old, r.New, allow.ForCase(c.Name))
	for _, s := range []struct {
		side string
		resp Response
	}{{"old", r.Old}, {"new", r.New}} {
		if s.resp.Status != c.ExpectStatus {
			r.Diffs = append(r.Diffs, Diff{"expect_status", strconv.Itoa(s.resp.Status), strconv.Itoa(c.ExpectStatus), s.side + " backend did not answer the expected status"})
		}
	}
	return r
}
