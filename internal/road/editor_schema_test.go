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

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
)

// edZodCase is one line of testdata/editor-zod.json, made by testdata/editor-zod-oracle.mjs from the old schemas run with
// zod 4.6.7: the first issue in both languages (en is CUSTOM for a message of the schema, which the catalogue
// translates), or the parsed value of a body that parses.
type edZodCase struct {
	Label  string          `json:"label"`
	Schema string          `json:"schema"`
	Body   string          `json:"body"`
	OK     bool            `json:"ok"`
	Audit  json.RawMessage `json:"audit"`
	Where  string          `json:"where"`
	ID     string          `json:"id"`
	EN     string          `json:"en"`
}

func edDetail(t *testing.T, errs []error) *huma.ErrorDetail {
	t.Helper()
	var d *huma.ErrorDetail
	if len(errs) != 1 || !errors.As(errs[0], &d) {
		t.Fatalf("want one huma.ErrorDetail, got %v", errs)
	}
	return d
}

// edWhere is the " (path)" part httpx prints from the Huma location.
func edWhere(d *huma.ErrorDetail) string {
	_, path, _ := strings.Cut(d.Location, ".")
	if path == "" {
		return ""
	}
	return " (" + path + ")"
}

// edParsed is what the oracle prints for a body that parses: the parsed object (road and STA bodies) or the id itself.
type edRoad struct {
	RoadCode      string       `json:"roadCode"`
	RoadName      string       `json:"roadName"`
	Kind          string       `json:"kind"`
	SpeedLimitKmh int16        `json:"speedLimitKmh"`
	WidthM        int16        `json:"widthM"`
	TwoWay        bool         `json:"twoWay"`
	Coordinates   []geo.LonLat `json:"coordinates"`
}

type edRoadPatch struct {
	RoadName      *string `json:"roadName,omitempty"`
	Kind          *string `json:"kind,omitempty"`
	SpeedLimitKmh *int16  `json:"speedLimitKmh,omitempty"`
	WidthM        *int16  `json:"widthM,omitempty"`
	TwoWay        *bool   `json:"twoWay,omitempty"`
	IsActive      *bool   `json:"isActive,omitempty"`
	// Coordinates and ConfirmRouteChange: the oracle has no parsed patch with confirmRouteChange false
	Coordinates        []geo.LonLat `json:"coordinates,omitempty"`
	ConfirmRouteChange *bool        `json:"confirmRouteChange,omitempty"`
}

func edTrue(b bool) *bool {
	if !b {
		return nil
	}
	return &b
}

// edNodeMove is the parsed moveNodeSchema: only the keys that were given (color null stays).
func edNodeMove(in MoveNodeInput, body string) map[string]any {
	out := map[string]any{}
	if in.Lon != nil {
		out["lon"], out["lat"] = *in.Lon, *in.Lat
	}
	if in.ColorSet {
		out["color"] = in.Color
	}
	if strings.Contains(body, `"confirmRouteChange"`) {
		out["confirmRouteChange"] = in.ConfirmRouteChange
	}
	return out
}

// edNodeCreate is the parsed createNodeSchema (color null and missing both print as given in the body).
func edNodeCreate(in CreateNodeInput, body string) map[string]any {
	out := map[string]any{"lon": in.Lon, "lat": in.Lat}
	if strings.Contains(body, `"color"`) {
		out["color"] = in.Color
	}
	return out
}

type edStaBody struct {
	Lon   float64 `json:"lon"`
	Lat   float64 `json:"lat"`
	Label *string `json:"label,omitempty"`
}

type edStaPatch struct {
	Label    *string `json:"label,omitempty"`
	IsActive *bool   `json:"isActive,omitempty"`
}

// run applies the schema of the case in the language of ctx and returns what parsed, as the oracle prints it.
func (c edZodCase) run(ctx context.Context) (any, []error) {
	z := newEditorZod(ctx)
	switch c.Schema {
	case "road-create":
		in, errs := z.createRoad([]byte(c.Body))
		return edRoad(in), errs
	case "road-update":
		in, errs := z.updateRoad([]byte(c.Body))
		return edRoadPatch{
			in.RoadName, in.Kind, in.SpeedLimitKmh, in.WidthM, in.TwoWay, in.IsActive, in.Coordinates,
			edTrue(in.ConfirmRouteChange),
		}, errs
	case "node-move":
		in, errs := z.moveNode([]byte(c.Body))
		return edNodeMove(in, c.Body), errs
	case "node-create":
		in, errs := z.createNode([]byte(c.Body))
		return edNodeCreate(in, c.Body), errs
	case "node-id":
		return c.Body, z.nodeID(c.Body)
	case "sta-create":
		in, errs := z.createSta([]byte(c.Body))
		return edStaBody(in), errs
	case "sta-update":
		in, errs := z.updateSta([]byte(c.Body))
		return edStaPatch{in.Label, in.IsActive}, errs
	case "road-id":
		return c.Body, z.roadID(c.Body)
	default:
		return c.Body, z.staID(c.Body)
	}
}

func (c edZodCase) checkParsed(t *testing.T, got any) {
	t.Helper()
	var gotV, wantV any
	if strings.HasSuffix(c.Schema, "-id") {
		gotV = got
		if err := json.Unmarshal(c.Audit, &wantV); err != nil {
			t.Fatal(err)
		}
	} else {
		b, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(json.Unmarshal(b, &gotV), json.Unmarshal(c.Audit, &wantV)); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(gotV, wantV) {
		t.Errorf("parsed %v\nwant   %s", gotV, c.Audit)
	}
}

func (c edZodCase) checkIssue(t *testing.T, id, en []error) {
	t.Helper()
	d, dEN := edDetail(t, id), edDetail(t, en)
	if edWhere(d) != c.Where || d.Message != c.ID {
		t.Errorf("id: got %q %q\nwant %q %q", edWhere(d), d.Message, c.Where, c.ID)
	}
	if edWhere(dEN) != c.Where {
		t.Errorf("en path %q, want %q", edWhere(dEN), c.Where)
	}
	if c.EN == "CUSTOM" {
		if dEN.Message == d.Message {
			t.Errorf("en text %q is not translated", dEN.Message)
		}
	} else if dEN.Message != c.EN {
		t.Errorf("en: got %q, want %q", dEN.Message, c.EN)
	}
}

// TestEditorZodParity runs every body of the oracle through the hand-written schemas: same first issue, same path, same
// text in both languages, same parsed value (defaults, trim, upper case, the keys that were given).
func TestEditorZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/editor-zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []edZodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 180 { // the file was not read, or the oracle lost cases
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

// A body that is not JSON (or empty, or has text after the value) is the 400 BAD_REQUEST, never an issue; the audit
// keys of a patch come in schema order, not in body order.
func TestEditorBodyNotJSON(t *testing.T) {
	z := newEditorZod(t.Context())
	for _, body := range []string{``, `{`, `nope`, `{"roadName":"x"} x`, `{} {}`, "\xef\xbb\xbf{}"} {
		for name, run := range map[string]func() []error{
			"road create": func() []error { _, e := z.createRoad([]byte(body)); return e },
			"road update": func() []error { _, e := z.updateRoad([]byte(body)); return e },
			"sta create":  func() []error { _, e := z.createSta([]byte(body)); return e },
			"sta update":  func() []error { _, e := z.updateSta([]byte(body)); return e },
			"node move":   func() []error { _, e := z.moveNode([]byte(body)); return e },
			"node create": func() []error { _, e := z.createNode([]byte(body)); return e },
		} {
			errs := run()
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "bukan JSON") {
				t.Errorf("%s %q: %v", name, body, errs)
			}
		}
	}
	p, errs := z.updateRoad([]byte(`{"isActive":false,"kind":"rim","roadName":" A "}`))
	if errs != nil || !reflect.DeepEqual(p.Fields, []string{"roadName", "kind", "isActive"}) {
		t.Errorf("fields %v (%v), want schema order", p.Fields, errs)
	}
	sp, errs := z.updateSta([]byte(`{"isActive":true,"label":"A"}`))
	if errs != nil || !reflect.DeepEqual(sp.Fields, []string{"label", "isActive"}) {
		t.Errorf("sta fields %v (%v), want schema order", sp.Fields, errs)
	}
}
