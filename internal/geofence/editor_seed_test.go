package geofence

// The parity cases of parity/cases/geofences/ run on the bka seed. This sends every step of those files to the routes
// here, on the same seed and in path order, so a status the data does not give shows without the parity stack. It also
// checks the cases leave geofence as they found it.

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"go.yaml.in/yaml/v3"
)

type seedStep struct {
	Method       string            `yaml:"method"`
	Path         string            `yaml:"path"`
	Body         any               `yaml:"body"`
	BodyFile     string            `yaml:"body_file"`
	Headers      map[string]string `yaml:"headers"`
	ExpectStatus int               `yaml:"expect_status"`
}

type seedCase struct {
	Name     string           `yaml:"name"`
	Role     string           `yaml:"role"`
	Steps    []seedStep       `yaml:"steps"`
	seedStep `yaml:",inline"` // a case of one request writes it at the top
}

func TestEditorOnBkaSeed(t *testing.T) {
	w := newWeb(t)
	tokens := map[string]string{"none": "", "dispatcher": w.disp, "safety": w.safety, "manager": w.manager}
	var before string
	w.env.scan(t, `SELECT md5(string_agg(id || name || type || is_active || coalesce(node_id, '') || props::text || geom::text, '|' ORDER BY id)) FROM geofence`, &before)
	files, err := filepath.Glob("../../parity/cases/geofences/*.yaml")
	if err != nil || len(files) < 7 {
		t.Fatalf("cases %v %v", files, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		mustOK(t, err)
		var c seedCase
		mustOK(t, yaml.Unmarshal(raw, &c))
		token, ok := tokens[c.Role]
		if !ok {
			t.Fatalf("%s: role %s", f, c.Role)
		}
		if len(c.Steps) == 0 {
			c.Steps = []seedStep{c.seedStep}
		}
		for i, s := range c.Steps {
			body := ""
			switch {
			case s.BodyFile != "":
				b, err := os.ReadFile("../../parity/cases/data/" + s.BodyFile)
				mustOK(t, err)
				body = string(b)
			case s.Body != nil:
				b, err := json.Marshal(s.Body)
				mustOK(t, err)
				body = string(b)
			}
			r := req{method: s.Method, path: s.Path, token: token, body: body}
			if s.Headers["Cookie"] == "fms_lang=en" {
				r.lang = "en"
			}
			if code, _, got := w.do(t, r); code != s.ExpectStatus {
				t.Errorf("%s step %d %s %s: %d %s, want %d", c.Name, i+1, s.Method, s.Path, code, got, s.ExpectStatus)
			}
		}
	}
	var after string
	w.env.scan(t, `SELECT md5(string_agg(id || name || type || is_active || coalesce(node_id, '') || props::text || geom::text, '|' ORDER BY id)) FROM geofence`, &after)
	if after != before {
		t.Error("the cases left geofence changed")
	}
	if code, _, _ := w.do(t, req{method: http.MethodGet, path: "/api/site/geofences", token: w.disp}); code != http.StatusOK {
		t.Errorf("list %d", code)
	}
}
