package parity

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	// RoleNone sends the request without a session.
	RoleNone        = "none"
	loginPath       = "/api/auth/login"
	tabletLoginPath = "/api/tablet/login"
	requestTimeout  = 20 * time.Second
	maxBodyBytes    = 32 << 20
	tokenBytes      = 6
	randPlaceholder = "{{rand}}"
	// Role kinds of parity/roles.yaml.
	KindControl = "control"
	KindTablet  = "tablet"
)

// Step is one request of a case. The steps of a case share one session (cookie jar).
type Step struct {
	Method string            `yaml:"method"`
	Path   string            `yaml:"path"`
	Query  map[string]string `yaml:"query"`
	Body   any               `yaml:"body"`
	// BodyFile is a file of parity/cases/data sent as the raw body (Content-Type from Headers). Multipart maps a
	// form field to a file of the same folder, sent as one file part. At most one of Body, BodyFile, Multipart.
	BodyFile     string            `yaml:"body_file"`
	Multipart    map[string]string `yaml:"multipart"`
	Headers      map[string]string `yaml:"headers"`
	ExpectStatus int               `yaml:"expect_status"`
}

// Publish is one raw message put on a Redis channel of each side while an SSE stream is open.
type Publish struct {
	Channel string `yaml:"channel"`
	Message string `yaml:"message"`
}

// SSE opens a stream on both sides, publishes Publish after the first ReadEventsBeforePublish data events and
// reads ReadEvents data events in all. The framed lines are compared (see sse.go).
type SSE struct {
	Path                    string            `yaml:"path"`
	Query                   map[string]string `yaml:"query"`
	Headers                 map[string]string `yaml:"headers"`
	ReadEvents              int               `yaml:"read_events"`
	TimeoutMS               int               `yaml:"timeout_ms"`
	ReadEventsBeforePublish int               `yaml:"read_events_before_publish"`
	Publish                 []Publish         `yaml:"publish"`
}

// Case is one scenario sent to both backends. Files in parity/cases hold one case each. A case is one of:
// a single request (method, path, ...), a list of steps, or an SSE stream.
type Case struct {
	Name         string            `yaml:"name"`
	Role         string            `yaml:"role"`
	Method       string            `yaml:"method"`
	Path         string            `yaml:"path"`
	Query        map[string]string `yaml:"query"`
	Body         any               `yaml:"body"`
	BodyFile     string            `yaml:"body_file"`
	Multipart    map[string]string `yaml:"multipart"`
	Headers      map[string]string `yaml:"headers"`
	ExpectStatus int               `yaml:"expect_status"`
	// ExpectCookie is a cookie name the last response must set on both backends (login cases).
	ExpectCookie string `yaml:"expect_cookie"`
	// Repeat sends the request this many times (rate limit probes). Every response is kept and compared;
	// expect_status is for the last one, expect_before for all the earlier ones.
	Repeat       int    `yaml:"repeat"`
	ExpectBefore int    `yaml:"expect_before"`
	Steps        []Step `yaml:"steps"`
	SSE          *SSE   `yaml:"sse"`
	// SetupSQL runs on both databases and RedisSetup on both Redis servers before the case (and before the
	// tablet login of the role).
	SetupSQL   []string   `yaml:"setup_sql"`
	RedisSetup [][]string `yaml:"redis_setup"`
	// Tables are compared (rows, old against new) after the case; RedisKeys are glob patterns of keys whose
	// values are compared too.
	Tables    []string `yaml:"tables"`
	RedisKeys []string `yaml:"redis_keys"`
}

// Credential is a login fixture from parity/roles.yaml: a control account (kind control, the default) or a
// tablet session (kind tablet: unit, operator and PIN).
type Credential struct {
	Kind     string `yaml:"kind"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Unit     string `yaml:"unit"`
	Operator string `yaml:"operator"`
	PIN      string `yaml:"pin"`
}

func (c Credential) validate() error {
	switch c.Kind {
	case "", KindControl:
		if c.Username == "" || c.Password == "" || c.Unit != "" || c.Operator != "" || c.PIN != "" {
			return errors.New("a control role needs username and password and no unit, operator or pin")
		}
	case KindTablet:
		if c.Unit == "" || c.Operator == "" || c.PIN == "" || c.Username != "" || c.Password != "" {
			return errors.New("a tablet role needs unit, operator and pin and no username or password")
		}
	default:
		return fmt.Errorf("unknown kind %q (control or tablet)", c.Kind)
	}
	return nil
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
	for name, c := range r {
		if err := c.validate(); err != nil {
			return nil, fmt.Errorf("%s: role %s: %w", file, name, err)
		}
	}
	return r, nil
}

// Requests expands the case into the requests it sends, each with the status it must answer. A repeated
// single request gives Repeat copies (expect_before for all but the last); an SSE case is one GET.
func (c Case) Requests() []Step {
	switch {
	case c.SSE != nil:
		return []Step{{Method: http.MethodGet, Path: c.SSE.Path, Query: c.SSE.Query, Headers: c.SSE.Headers, ExpectStatus: c.ExpectStatus}}
	case len(c.Steps) > 0:
		return c.Steps
	}
	n := max(c.Repeat, 1)
	out := make([]Step, n)
	for i := range out {
		out[i] = Step{Method: c.Method, Path: c.Path, Query: c.Query, Body: c.Body, BodyFile: c.BodyFile, Multipart: c.Multipart, Headers: c.Headers, ExpectStatus: c.ExpectBefore}
	}
	out[n-1].ExpectStatus = c.ExpectStatus
	return out
}

// LoadCases reads every *.yaml under dir (recursively), sorted by case name. With handlers set, every request
// of every case must match exactly one handler of parity/handlers.yaml (a nil list skips that check).
func LoadCases(dir string, roles Roles, handlers Handlers) ([]Case, error) {
	var cases []Case
	seen := map[string]string{}
	dataDir := filepath.Join(dir, DataDir)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case d.IsDir() && p == dataDir:
			return filepath.SkipDir // upload files, not cases
		case d.IsDir():
			return nil
		}
		switch filepath.Ext(p) {
		case ".yml":
			return fmt.Errorf("%s: use the .yaml extension, .yml files are not loaded", p)
		case ".yaml":
		default:
			return nil
		}
		c, err := loadCaseFile(p, dataDir, roles, handlers)
		if err != nil {
			return err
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

// loadCaseFile reads one case file and runs every check that needs no network.
func loadCaseFile(p, dataDir string, roles Roles, handlers Handlers) (Case, error) {
	var c Case
	b, err := os.ReadFile(p) //nolint:gosec // walking the cases dir given by the developer
	if err != nil {
		return c, err
	}
	if err := DecodeStrict(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	if err := c.validate(roles); err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	if err := c.resolveFiles(dataDir); err != nil {
		return c, fmt.Errorf("%s: %w", p, err)
	}
	if handlers != nil {
		for i, r := range c.Requests() {
			if _, err := handlers.Match(r.Method, r.Path); err != nil {
				return c, fmt.Errorf("%s: request %d: %w", p, i+1, err)
			}
		}
	}
	return c, nil
}

func (c *Case) validate(roles Roles) error {
	if err := c.validateIdentity(roles); err != nil {
		return err
	}
	single := c.Method != "" || c.Path != "" || c.Body != nil || c.BodyFile != "" || c.Multipart != nil || c.Query != nil || c.Headers != nil
	if n := b2i(single) + b2i(len(c.Steps) > 0) + b2i(c.SSE != nil); n > 1 {
		return errors.New("use one of: method and path, steps, or sse")
	}
	var err error
	switch {
	case c.SSE != nil:
		err = c.validateSSE()
	case len(c.Steps) > 0:
		err = c.validateSteps()
	default:
		err = c.validateSingle()
	}
	if err != nil {
		return err
	}
	for i, cmd := range c.RedisSetup {
		if len(cmd) == 0 {
			return fmt.Errorf("redis_setup entry %d is empty", i+1)
		}
	}
	return nil
}

func (c *Case) validateSteps() error {
	if c.ExpectStatus != 0 || c.Repeat != 0 || c.ExpectBefore != 0 {
		return errors.New("with steps, expect_status goes in each step; repeat and expect_before are not allowed")
	}
	for i, s := range c.Steps {
		if s.Method == "" || !strings.HasPrefix(s.Path, "/") || s.ExpectStatus == 0 {
			return fmt.Errorf("step %d: method, a path starting with / and expect_status are required", i+1)
		}
		if err := bodyKinds(s.Body != nil, s.BodyFile, s.Multipart); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

func (c *Case) validateSingle() error {
	if err := bodyKinds(c.Body != nil, c.BodyFile, c.Multipart); err != nil {
		return err
	}
	switch {
	case c.Method == "" || !strings.HasPrefix(c.Path, "/"):
		return errors.New("method and a path starting with / are required")
	case c.ExpectStatus == 0:
		return errors.New("expect_status is required")
	case c.Repeat > 1 && c.ExpectBefore == 0:
		return errors.New("repeat above 1 needs expect_before (the status of every response before the last)")
	case c.Repeat <= 1 && c.ExpectBefore != 0:
		return errors.New("expect_before only makes sense with repeat above 1")
	}
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// maxSSETimeout stays under requestTimeout, the HTTP client timeout that also bounds a stream.
const maxSSETimeout = 15000

func (c *Case) validateSSE() error {
	s := c.SSE
	switch {
	case !strings.HasPrefix(s.Path, "/"):
		return errors.New("sse.path must start with /")
	case c.ExpectStatus == 0:
		return errors.New("expect_status is required (the status of the stream response)")
	case c.Repeat != 0 || c.ExpectBefore != 0:
		return errors.New("repeat and expect_before are not allowed with sse")
	case s.ReadEvents < 1:
		return errors.New("sse.read_events must be at least 1")
	case s.TimeoutMS < 0 || s.TimeoutMS > maxSSETimeout:
		return fmt.Errorf("sse.timeout_ms must be between 1 and %d", maxSSETimeout)
	case s.ReadEventsBeforePublish < 0 || s.ReadEventsBeforePublish > s.ReadEvents:
		return errors.New("sse.read_events_before_publish must be between 0 and read_events")
	}
	for i, p := range s.Publish {
		if p.Channel == "" {
			return fmt.Errorf("sse.publish entry %d needs a channel", i+1)
		}
	}
	return nil
}

func (c *Case) validateIdentity(roles Roles) error {
	switch {
	case c.Name == "" || strings.ContainsAny(c.Name, `/\ `):
		return fmt.Errorf("name %q must be non-empty without spaces or slashes (it is the output file name)", c.Name)
	case c.Role == "":
		return errors.New(`role is required ("none" for no login)`)
	}
	if _, ok := roles[c.Role]; c.Role != RoleNone && !ok {
		return fmt.Errorf("role %q is not in roles.yaml", c.Role)
	}
	return nil
}
