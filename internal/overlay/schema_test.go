package overlay

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
)

type zodCase struct {
	Label  string          `json:"label"`
	Schema string          `json:"schema"`
	Body   *string         `json:"body"`
	Gen    string          `json:"gen"`
	N      int             `json:"n"`
	OK     bool            `json:"ok"`
	Value  json.RawMessage `json:"value"`
	Where  string          `json:"where"`
	ID     string          `json:"id"`
	EN     string          `json:"en"`
}

// genBody builds the big inputs of the oracle (gens in zod-oracle.mjs).
func genBody(kind string, n int) []byte {
	const point = `{"type":"Feature","properties":{"elev":null},"geometry":{"type":"Point","coordinates":[116.85,-0.62]}}`
	head := `{"name":"Desain","epsg":32750,"fileName":"desain.dxf","data":{"type":"FeatureCollection","features":[`
	var b strings.Builder
	b.WriteString(head)
	switch kind {
	case "features", "features-bad-last":
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			if kind == "features-bad-last" && i == n-1 {
				b.WriteString(strings.Replace(point, `"Feature"`, `"X"`, 1))
				continue
			}
			b.WriteString(point)
		}
	case "coords":
		b.WriteString(`{"type":"Feature","properties":{"elev":null},"geometry":{"type":"LineString","coordinates":[`)
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString("[116.85,-0.62]")
		}
		b.WriteString("]}}")
	}
	b.WriteString("]}}")
	return []byte(b.String())
}

func createValue(in CreateInput) any {
	features := make([]any, len(in.Features))
	for i, f := range in.Features {
		var coords any
		if f.Geometry.Type == geomPoint {
			coords = []any{f.Geometry.Coords[0][0], f.Geometry.Coords[0][1]}
		} else {
			cs := make([]any, len(f.Geometry.Coords))
			for j, c := range f.Geometry.Coords {
				cs[j] = []any{c[0], c[1]}
			}
			coords = cs
		}
		var elev any
		if f.Elev != nil {
			elev = *f.Elev
		}
		features[i] = map[string]any{
			"type": typeFeat, "properties": map[string]any{"elev": elev},
			"geometry": map[string]any{"type": f.Geometry.Type, "coordinates": coords},
		}
	}
	return map[string]any{
		"name": in.Name, "epsg": float64(in.Epsg), "fileName": in.FileName,
		"data": map[string]any{"type": typeFC, "features": features},
	}
}

// run parses the case input in ctx and returns the value as JSON-like data, or the issues.
func (c zodCase) run(ctx context.Context, t *testing.T) (any, []error) {
	z := newZod(ctx)
	var body []byte
	if c.Body != nil {
		body = []byte(*c.Body)
	}
	switch c.Schema {
	case "create":
		if c.Gen != "" {
			body = genBody(c.Gen, c.N)
		}
		in, errs := z.create(body)
		if errs != nil {
			return nil, errs
		}
		if c.Gen != "" {
			return map[string]any{"features": float64(len(in.Features))}, nil
		}
		return createValue(in), nil
	case "patch":
		b, errs := z.patch(body)
		return map[string]any{"isVisible": b}, errs
	case "id":
		var s string
		if err := json.Unmarshal(body, &s); err != nil {
			t.Fatal(err)
		}
		return s, z.id(s)
	case "epsg":
		var in struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(body, &in); err != nil {
			t.Fatal(err)
		}
		var raw *string
		if in.Kind == "string" {
			raw = &in.Value
		}
		n, e := FormEpsg(ctx, raw, in.Kind == "file")
		if e != nil {
			return nil, []error{e}
		}
		return float64(n), nil
	}
	t.Fatalf("unknown schema %s", c.Schema)
	return nil, nil
}

// text is the where and message of the first issue (an apperr of FormEpsg carries the whole VALIDATION text).
func issueText(t *testing.T, errs []error) (where, msg string) {
	t.Helper()
	var d *huma.ErrorDetail
	if errors.As(errs[0], &d) {
		if p := strings.TrimPrefix(strings.TrimPrefix(d.Location, zBody), "."); p != "" {
			where = " (" + p + ")"
		}
		return where, d.Message
	}
	var ae *apperr.Error
	if errors.As(errs[0], &ae) {
		return "", ae.Message
	}
	t.Fatalf("issue of type %T", errs[0])
	return "", ""
}

// The schemas against the real zod of the old repo (testdata/zod.json, zod-oracle.mjs).
func TestZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []zodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 170 { // the file was not read, or the oracle lost cases
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Schema+"/"+c.Label, func(t *testing.T) {
			idCtx := i18n.WithLocale(t.Context(), i18n.LocaleID)
			got, errs := c.run(idCtx, t)
			if c.OK {
				if errs != nil {
					t.Fatalf("unexpected issue %v", errs)
				}
				var want any
				if err := json.Unmarshal(c.Value, &want); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("value = %v, want %v", got, want)
				}
				return
			}
			if errs == nil {
				t.Fatalf("no issue, want%s %s", c.Where, c.ID)
			}
			enCtx := i18n.WithLocale(t.Context(), i18n.LocaleEN)
			_, errsEN := c.run(enCtx, t)
			where, msg := issueText(t, errs)
			_, msgEN := issueText(t, errsEN)
			wantEN := c.EN
			if wantEN == "CUSTOM" {
				wantEN = i18n.Tr(enCtx, c.ID)
			}
			if c.Schema == "epsg" { // FormEpsg already wraps the issue
				_, msg, _ = strings.Cut(strings.TrimSuffix(msg, "."), ": ")
				_, msgEN, _ = strings.Cut(strings.TrimSuffix(msgEN, "."), ": ")
			}
			if where != c.Where || msg != c.ID || msgEN != wantEN {
				t.Errorf("issue = %q %q / %q, want %q %q / %q", where, msg, msgEN, c.Where, c.ID, wantEN)
			}
		})
	}
}

// A body that is not JSON is parseJson's 400, before any zod issue.
func TestBodyNotJSON(t *testing.T) {
	z := newZod(t.Context())
	for _, body := range []string{"", "  ", "{", "{} {}", "undefined"} {
		_, e1 := z.create([]byte(body))
		_, e2 := z.patch([]byte(body))
		for _, errs := range [][]error{e1, e2} {
			var ae *apperr.Error
			if len(errs) != 1 || !errors.As(errs[0], &ae) || ae.Code != apperr.CodeBadRequest {
				t.Errorf("body %q: %v", body, errs)
			}
		}
	}
}
