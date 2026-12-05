package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// tabletOps is the gate list of global.md: every tablet route, with its method.
var tabletOps = map[string]string{
	"/api/tablet/units":                http.MethodGet,
	"/api/tablet/roster":               http.MethodGet,
	"/api/tablet/operators/{id}/photo": http.MethodGet,
	"/api/tablet/login":                http.MethodPost,
	"/api/tablet/logout":               http.MethodPost,
	"/api/tablet/state":                http.MethodGet,
	"/api/tablet/photo":                http.MethodGet,
	"/api/tablet/p2h":                  http.MethodPost,
	"/api/tablet/fit-check":            http.MethodPost,
	"/api/tablet/shift-summary":        http.MethodGet,
	"/api/tablet/shift-end":            http.MethodPost,
	"/api/tablet/status":               http.MethodPost,
	"/api/tablet/start-work":           http.MethodPost,
	"/api/tablet/breakdown":            http.MethodPost,
	"/api/tablet/messages":             http.MethodPost,
	"/api/tablet/messages/read":        http.MethodPost,
	"/api/tablet/orders/{id}/ack":      http.MethodPost,
	"/api/tablet/geofences":            http.MethodGet,
	"/api/tablet/roads":                http.MethodGet,
	"/api/tablet/stream":               http.MethodGet,
}

func spec(t *testing.T) *huma.OpenAPI {
	t.Helper()
	oapi, err := openAPI()
	if err != nil {
		t.Fatal(err)
	}
	return oapi
}

func TestOpenAPIHasTabletOperations(t *testing.T) {
	oapi := spec(t)
	for path, method := range tabletOps {
		checkTabletOp(t, oapi, path, method)
	}
	// the session operations take the cookie or the Bearer token
	if sec := oapi.Paths["/api/tablet/state"].Get.Security; !reflect.DeepEqual(sec,
		[]map[string][]string{{"tabletCookie": {}}, {"bearer": {}}}) {
		t.Errorf("state security = %v", sec)
	}
	if r := oapi.Paths["/api/tablet/login"].Post.Responses["429"]; r == nil || !strings.Contains(r.Description, "PIN_COOLDOWN") {
		t.Errorf("login 429 = %+v", r)
	}
	checkStreams(t, oapi)
	checkSchemes(t, oapi)
}

// checkTabletOp: tagged tablet, summary and description, a documented 500 and a success body.
func checkTabletOp(t *testing.T, oapi *huma.OpenAPI, path, method string) {
	t.Helper()
	item := oapi.Paths[path]
	if item == nil {
		t.Errorf("%s missing", path)
		return
	}
	op := map[string]*huma.Operation{http.MethodGet: item.Get, http.MethodPost: item.Post}[method]
	if op == nil {
		t.Errorf("%s %s missing", method, path)
		return
	}
	if !slices.Contains(op.Tags, "tablet") || op.Summary == "" || op.Description == "" {
		t.Errorf("%s %s: tags %v, summary %q, description %q", method, path, op.Tags, op.Summary, op.Description)
	}
	if op.Responses["500"] == nil || !strings.Contains(op.Responses["500"].Description, "INTERNAL") {
		t.Errorf("%s %s: no documented 500 INTERNAL", method, path)
	}
	for code, r := range op.Responses {
		if code[0] == '2' && len(r.Content) > 0 {
			return
		}
	}
	t.Errorf("%s %s: no success response schema", method, path)
}

func checkStreams(t *testing.T, oapi *huma.OpenAPI) {
	t.Helper()
	for _, p := range []string{"/api/tablet/stream", "/api/stream"} {
		if oapi.Paths[p] == nil || oapi.Paths[p].Get == nil {
			t.Errorf("%s missing", p)
			continue
		}
		r := oapi.Paths[p].Get.Responses["200"]
		if r == nil || r.Content["text/event-stream"] == nil || !strings.Contains(oapi.Paths[p].Get.Description, "snapshot") {
			t.Errorf("%s: not documented as an event stream", p)
		}
	}
}

func checkSchemes(t *testing.T, oapi *huma.OpenAPI) {
	t.Helper()
	schemes := oapi.Components.SecuritySchemes
	if b := schemes["bearer"]; b == nil || b.Type != "http" || b.Scheme != "bearer" {
		t.Errorf("bearer scheme = %+v", b)
	}
	for name, cookie := range map[string]string{"tabletCookie": "fms_tablet", "controlCookie": "fms_session"} {
		if s := schemes[name]; s == nil || s.Type != "apiKey" || s.In != "cookie" || s.Name != cookie {
			t.Errorf("%s scheme = %+v", name, s)
		}
	}
}

// TestOpenAPITypes: every jsjson.Time field is a date-time string and every jsjson.Num a number, and no jsjson type
// reaches the spec as a struct of its own (an ordered map without an alias in httpx.NewAPI would be an empty object).
func TestOpenAPITypes(t *testing.T) {
	oapi := spec(t)
	reg := oapi.Components.Schemas
	timeT, numT := reflect.TypeFor[jsjson.Time](), reflect.TypeFor[jsjson.Num]()
	jsjsonPkg := timeT.PkgPath()
	times := 0
	for name, s := range reg.Map() {
		typ := reg.TypeFromRef("#/components/schemas/" + name)
		if typ == nil {
			continue
		}
		if typ.PkgPath() == jsjsonPkg {
			t.Errorf("schema %s is the jsjson type %s: add a RegisterTypeAlias in httpx.NewAPI", name, typ)
			continue
		}
		if typ.Kind() != reflect.Struct {
			continue
		}
		for f := range typ.Fields() {
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			key, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			p := s.Properties[key]
			if p == nil || (ft != timeT && ft != numT) {
				continue
			}
			if ft == timeT {
				times++
				if p.Format != "date-time" || !typeIs(p, "string") {
					t.Errorf("%s.%s (jsjson.Time) = type %v format %q", name, key, p.Type, p.Format)
				}
			} else if !typeIs(p, "number") {
				t.Errorf("%s.%s (jsjson.Num) = type %v", name, key, p.Type)
			}
		}
	}
	if times == 0 {
		t.Fatal("no jsjson.Time field found: the walk is broken")
	}
}

func typeIs(s *huma.Schema, want string) bool {
	if s.Type == want {
		return true
	}
	for _, sub := range s.OneOf {
		if sub.Type == want {
			return true
		}
	}
	return false
}

// TestOpenAPINoNameClash: two named Go types with one schema name make Huma panic (openAPI returns the error);
// unnamed types with the same hint get a numeric suffix, which would silently document the wrong shape for one of them.
func TestOpenAPINoNameClash(t *testing.T) {
	oapi := spec(t)
	names := oapi.Components.Schemas.Map()
	suffix := regexp.MustCompile(`^(.*\D)\d+$`)
	for name := range names {
		if m := suffix.FindStringSubmatch(name); m != nil {
			if _, dup := names[m[1]]; dup {
				t.Errorf("schema %s clashes with %s: give one of the Go types its own name", name, m[1])
			}
		}
	}
}

// TestOpenAPIWritesValidJSON: what `go run ./cmd/api openapi` prints (make openapi-check compares it with
// docs/api/openapi.json).
func TestOpenAPIWritesValidJSON(t *testing.T) {
	var buf bytes.Buffer
	if err := writeOpenAPI(&buf); err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(buf.Bytes(), &v); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if v["openapi"] == nil || !bytes.HasSuffix(buf.Bytes(), []byte("}\n")) {
		t.Fatal("not an OpenAPI document ending in a newline")
	}
}
