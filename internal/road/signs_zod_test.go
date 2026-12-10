package road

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

// signZodCase is one entry of testdata/signs-zod.json, made by testdata/signs-zod-oracle.mjs from the old schemas run
// with zod 4.6.7: the first issue in both languages (en is CUSTOM for a message of the schema, which the catalogue
// translates) or the parsed value.
type signZodCase struct {
	Label  string          `json:"label"`
	Schema string          `json:"schema"`
	Body   string          `json:"body"`
	OK     bool            `json:"ok"`
	Value  json.RawMessage `json:"value"`
	Keys   []string        `json:"keys"`
	Where  string          `json:"where"`
	ID     string          `json:"id"`
	EN     string          `json:"en"`
}

func signDetail(t *testing.T, errs []error) *huma.ErrorDetail {
	t.Helper()
	var d *huma.ErrorDetail
	if len(errs) != 1 || !errors.As(errs[0], &d) {
		t.Fatalf("want one huma.ErrorDetail, got %v", errs)
	}
	return d
}

// signWhere is the " (path)" part httpx prints from the Huma location.
func signWhere(d *huma.ErrorDetail) string {
	_, path, _ := strings.Cut(d.Location, ".")
	if path == "" {
		return ""
	}
	return " (" + path + ")"
}

// createValue is the parsed create body as zod's output would be as JSON.
func createValue(in signCreate) map[string]any {
	v := map[string]any{"lon": in.Lon, "lat": in.Lat, "signType": in.SignType, "direction": in.Direction}
	if in.SpeedLimitKmh != nil {
		v["speedLimitKmh"] = *in.SpeedLimitKmh
	}
	if in.Label != nil {
		v["label"] = *in.Label
	}
	return v
}

func patchValue(p signPatch) map[string]any {
	v := map[string]any{}
	if p.SignType != nil {
		v["signType"] = *p.SignType
	}
	if p.SpeedSet {
		v["speedLimitKmh"] = nil
		if p.SpeedLimitKmh != nil {
			v["speedLimitKmh"] = *p.SpeedLimitKmh
		}
	}
	if p.LabelSet {
		v["label"] = nil
		if p.Label != nil {
			v["label"] = *p.Label
		}
	}
	if p.Direction != nil {
		v["direction"] = *p.Direction
	}
	if p.IsActive != nil {
		v["isActive"] = *p.IsActive
	}
	return v
}

func importValue(items []importItem) map[string]any {
	list := make([]any, len(items))
	for i, it := range items {
		m := map[string]any{"kind": it.Kind, "block": nil, "lon": it.Lon, "lat": it.Lat}
		if it.Block != nil {
			m["block"] = *it.Block
		}
		if it.SignType != nil {
			m["signType"] = *it.SignType
		}
		if it.SpeedLimitKmh != nil {
			m["speedLimitKmh"] = *it.SpeedLimitKmh
		}
		if it.Label != nil {
			m["label"] = *it.Label
		}
		list[i] = m
	}
	return map[string]any{"items": list}
}

// run applies the schema of the case in the language of ctx: the parsed value as JSON-able data, the keys of a patch
// and the issues.
func (c signZodCase) run(ctx context.Context, t *testing.T) (value any, keys []string, errs []error) {
	t.Helper()
	z := newSignZod(ctx)
	switch c.Schema {
	case "create":
		in, errs := z.create([]byte(c.Body))
		return createValue(in), nil, errs
	case "patch":
		p, errs := z.patch([]byte(c.Body))
		return patchValue(p), p.Keys, errs
	case "import":
		items, errs := z.importBody([]byte(c.Body))
		return importValue(items), nil, errs
	case "id":
		var id string
		if err := json.Unmarshal([]byte(c.Body), &id); err != nil {
			t.Fatal(err)
		}
		return nil, nil, z.signID(id)
	case "epsg":
		var in struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(c.Body), &in); err != nil {
			t.Fatal(err)
		}
		var raw *string
		if in.Kind == "string" {
			raw = &in.Value
		}
		n, errs := z.epsg(raw, in.Kind == "file")
		return n, nil, errs
	}
	t.Fatalf("unknown schema %q", c.Schema)
	return nil, nil, nil
}

func (c signZodCase) checkParsed(t *testing.T, got any, keys []string) {
	t.Helper()
	if c.Schema == "id" {
		return
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var gotV, wantV any
	if err := errors.Join(json.Unmarshal(b, &gotV), json.Unmarshal(c.Value, &wantV)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotV, wantV) {
		t.Errorf("parsed %s\nwant %s", b, c.Value)
	}
	if c.Schema == "patch" && !reflect.DeepEqual(keys, c.Keys) { // the order lands in the audit row (fields)
		t.Errorf("keys %v, want %v", keys, c.Keys)
	}
}

func (c signZodCase) checkIssue(t *testing.T, id, en []error) {
	t.Helper()
	d, dEN := signDetail(t, id), signDetail(t, en)
	if signWhere(d) != c.Where || d.Message != c.ID {
		t.Errorf("id: got %q %q\nwant %q %q", signWhere(d), d.Message, c.Where, c.ID)
	}
	if signWhere(dEN) != c.Where {
		t.Errorf("en path %q, want %q", signWhere(dEN), c.Where)
	}
	if c.EN == "CUSTOM" {
		if dEN.Message == d.Message {
			t.Errorf("en text %q is not translated", dEN.Message)
		}
	} else if dEN.Message != c.EN {
		t.Errorf("en: got %q, want %q", dEN.Message, c.EN)
	}
}

// Every body of the oracle, parsed by the hand-written schemas: the same value or the same first issue in Indonesian and
// English, with the same path.
func TestSignsZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/signs-zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []signZodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 190 { // the file was not read, or the oracle lost cases
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Schema+"/"+c.Label, func(t *testing.T) {
			got, keys, errs := c.run(i18n.WithLocale(t.Context(), i18n.LocaleID), t)
			if !c.OK {
				_, _, errsEN := c.run(i18n.WithLocale(t.Context(), i18n.LocaleEN), t)
				c.checkIssue(t, errs, errsEN)
				return
			}
			if errs != nil {
				t.Fatalf("unexpected issue %v", errs)
			}
			c.checkParsed(t, got, keys)
		})
	}
}

// A body that is not JSON (or empty) is parseJson's 400, before any zod issue.
func TestSignsBodyNotJSON(t *testing.T) {
	z := newSignZod(t.Context())
	for _, body := range []string{"", "   ", "{", "{} {}", "undefined", "{'a':1}"} {
		for name, parse := range map[string]func([]byte) []error{
			"create": func(b []byte) []error { _, e := z.create(b); return e },
			"patch":  func(b []byte) []error { _, e := z.patch(b); return e },
			"import": func(b []byte) []error { _, e := z.importBody(b); return e },
		} {
			errs := parse([]byte(body))
			var ae *apperr.Error
			if len(errs) != 1 || !errors.As(errs[0], &ae) || ae.Code != apperr.CodeBadRequest ||
				ae.Message != "Body permintaan bukan JSON yang valid." {
				t.Errorf("%s body %q: %v", name, body, errs)
			}
		}
	}
}
