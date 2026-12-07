package route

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

// zodCase is one line of testdata/zod.json, made by testdata/zod-oracle.mjs from the old schemas run with zod 4: the
// first issue in both languages (en is CUSTOM for a message of the schema, which the catalogue translates).
type zodCase struct {
	Label  string          `json:"label"`
	Schema string          `json:"schema"`
	Body   string          `json:"body"`
	OK     bool            `json:"ok"`
	Value  json.RawMessage `json:"value"`
	Where  string          `json:"where"`
	ID     string          `json:"id"`
	EN     string          `json:"en"`
}

func detail(t *testing.T, errs []error) *huma.ErrorDetail {
	t.Helper()
	var d *huma.ErrorDetail
	if len(errs) != 1 || !errors.As(errs[0], &d) {
		t.Fatalf("want one huma.ErrorDetail, got %v", errs)
	}
	return d
}

// where is the " (path)" part httpx prints from the Huma location.
func where(d *huma.ErrorDetail) string {
	_, path, _ := strings.Cut(d.Location, ".")
	if path == "" {
		return ""
	}
	return " (" + path + ")"
}

// run applies the schema of the case in the language of ctx: the parsed value and the issues.
func (c zodCase) run(ctx context.Context) (any, []error) {
	z := newZod(ctx)
	switch c.Schema {
	case "stops":
		return z.stops([]byte(c.Body))
	case "create":
		return z.create([]byte(c.Body))
	case "send":
		return z.send([]byte(c.Body))
	default:
		return nil, z.routeID(c.Body)
	}
}

func (c zodCase) checkParsed(t *testing.T, got any) {
	t.Helper()
	if c.Schema == "param" {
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
}

func (c zodCase) checkIssue(t *testing.T, id, en []error) {
	t.Helper()
	d, dEN := detail(t, id), detail(t, en)
	if where(d) != c.Where || d.Message != c.ID {
		t.Errorf("id: got %q %q\nwant %q %q", where(d), d.Message, c.Where, c.ID)
	}
	if where(dEN) != c.Where {
		t.Errorf("en path %q, want %q", where(dEN), c.Where)
	}
	if c.EN == "CUSTOM" {
		if dEN.Message == d.Message {
			t.Errorf("en text %q is not translated", dEN.Message)
		}
	} else if dEN.Message != c.EN {
		t.Errorf("en: got %q, want %q", dEN.Message, c.EN)
	}
}

// The first zod issue (path and text, both languages) and the parsed value of every body of the oracle.
func TestZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []zodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 100 { // the file was not read, or the oracle lost cases
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		t.Run(c.Label, func(t *testing.T) {
			got, errs := c.run(i18n.WithLocale(t.Context(), i18n.LocaleID))
			if !c.OK {
				_, errsEN := c.run(i18n.WithLocale(t.Context(), i18n.LocaleEN))
				c.checkIssue(t, errs, errsEN)
				return
			}
			if errs != nil {
				t.Fatalf("unexpected issue %v", errs)
			}
			c.checkParsed(t, got)
		})
	}
}

// A body that is not JSON (or empty) is parseJson's 400, before any zod issue.
func TestBodyNotJSON(t *testing.T) {
	z := newZod(t.Context())
	for _, body := range []string{"", "   ", "{", "{} {}", "undefined", "{'a':1}"} {
		for name, parse := range map[string]func([]byte) (any, []error){
			"stops":  func(b []byte) (any, []error) { return z.stops(b) },
			"create": func(b []byte) (any, []error) { return z.create(b) },
			"send":   func(b []byte) (any, []error) { return z.send(b) },
		} {
			_, errs := parse([]byte(body))
			var ae *apperr.Error
			if len(errs) != 1 || !errors.As(errs[0], &ae) || ae.Code != apperr.CodeBadRequest ||
				ae.Message != "Body permintaan bukan JSON yang valid." {
				t.Errorf("%s body %q: %v", name, body, errs)
			}
		}
	}
}
