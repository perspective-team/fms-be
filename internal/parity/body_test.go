package parity

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func putFile(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBodyFileSent(t *testing.T) {
	raw := []byte("0\nSECTION\n2\nENTITIES\n\x00\xff binary \r\n")
	path := putFile(t, t.TempDir(), "plan.dxf", raw)
	var gotBody []byte
	var gotType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		gotType = r.Header.Get("Content-Type")
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer srv.Close()

	step := Step{Method: http.MethodPost, Path: "/up", BodyFile: path, Headers: map[string]string{"Content-Type": "application/dxf"}}
	if _, err := NewTarget(srv.URL, Roles{}).send(t.Context(), srv.Client(), step); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotBody, raw) || gotType != "application/dxf" {
		t.Fatalf("server saw %q with type %q", gotBody, gotType)
	}
	// without a Content-Type in headers none is invented
	step.Headers = nil
	if _, err := NewTarget(srv.URL, Roles{}).send(t.Context(), srv.Client(), step); err != nil {
		t.Fatal(err)
	}
	if gotType != "" {
		t.Fatalf("body_file must not add a Content-Type, got %q", gotType)
	}
}

func TestMultipartFilePart(t *testing.T) {
	dir := t.TempDir()
	cases := []struct{ file, wantType string }{
		{"sheet.xlsx", XLSXContentType},
		{"plan.DXF", "application/dxf"},
		{"photo.jpg", "application/octet-stream"},
	}
	for _, tc := range cases {
		path := putFile(t, dir, tc.file, []byte("payload-"+tc.file))
		var field, filename, partType string
		var content []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mt, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "multipart/form-data" {
				t.Errorf("request type %q: %v", r.Header.Get("Content-Type"), err)
				return
			}
			p, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
			if err != nil {
				t.Error(err)
				return
			}
			field, filename, partType = p.FormName(), p.FileName(), p.Header.Get("Content-Type")
			content, _ = io.ReadAll(p)
			_, _ = w.Write([]byte(`{}`))
		}))
		step := Step{Method: http.MethodPost, Path: "/up", Multipart: map[string]string{"file": path}}
		if _, err := NewTarget(srv.URL, Roles{}).send(t.Context(), srv.Client(), step); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if field != "file" || filename != tc.file || partType != tc.wantType || string(content) != "payload-"+tc.file {
			t.Fatalf("%s: field %q filename %q type %q content %q", tc.file, field, filename, partType, content)
		}
	}
}

func TestLoadCasesBodyKinds(t *testing.T) {
	dir := t.TempDir()
	putFile(t, dir, "data/a.xlsx", []byte("x"))
	putFile(t, dir, "data/notes.yaml", []byte("not: [a case")) // the data folder is not read as cases
	roles := Roles{}
	load := func(body string) error {
		putFile(t, dir, "up.yaml", []byte("name: up\nrole: none\nmethod: POST\npath: /api/up\nexpect_status: 200\n"+body))
		_, err := LoadCases(dir, roles, nil)
		return err
	}
	if err := load("multipart:\n  file: a.xlsx\n"); err != nil {
		t.Fatalf("a valid multipart case: %v", err)
	}
	for body, want := range map[string]string{
		"body_file: a.xlsx\nbody: {a: 1}\n":               "at most one",
		"body_file: a.xlsx\nmultipart:\n  file: a.xlsx\n": "at most one",
		"body_file: missing.xlsx\n":                       "missing.xlsx",
		"multipart:\n  file: ../up.yaml\n":                "must be a path inside",
		"multipart: {}\n":                                 "at least one field",
	} {
		if err := load(body); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want an error with %q, got %v", body, want, err)
		}
	}
}
