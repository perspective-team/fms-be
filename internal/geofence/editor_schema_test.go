package geofence

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// zodCase is one line of testdata/editor-zod.json (testdata/editor-zod-oracle.mjs, the old schemas run with zod 4.6.7):
// the first issue in both languages (en is CUSTOM for a message of the schema), or the parsed value.
type zodCase struct {
	Label  string          `json:"label"`
	Schema string          `json:"schema"`
	Body   string          `json:"body"`
	OK     bool            `json:"ok"`
	Audit  json.RawMessage `json:"audit"`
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

func where(d *huma.ErrorDetail) string {
	_, path, _ := strings.Cut(d.Location, ".")
	if path == "" {
		return ""
	}
	return " (" + path + ")"
}

// parsed is the value as the oracle prints it (JSON.stringify of the zod result).
func (c zodCase) run(ctx context.Context) (any, []error) {
	z := zod{ctx: ctx}
	switch c.Schema {
	case "create":
		in, errs := z.createGeofence([]byte(c.Body))
		if errs != nil {
			return nil, errs
		}
		return map[string]any{
			"name": in.Name, "type": in.Type, "speedLimitKmh": in.SpeedLimitKmh, "materialCode": in.MaterialCode,
			"loaderUnitId": in.LoaderUnitID, "isActive": in.IsActive, "geometry": in.Geometry, "shape": in.Shape,
			"parentId": in.ParentID, keyLoadMin: in.LoadMin, keyUrgent: in.Urgent, keyTarget: in.UrgentTarget,
		}, nil
	case "update":
		p, errs := z.updateGeofence([]byte(c.Body))
		if errs != nil {
			return nil, errs
		}
		out := map[string]any{}
		vals := map[string]any{
			"name": p.Name, "type": p.Type, keySpeed: p.SpeedLimitKmh.Val, keyMaterial: p.MaterialCode.Val,
			keyLoader: p.LoaderUnitID.Val, keyActive: p.IsActive, keyGeometry: p.Geometry, keyShape: p.Shape,
			keyLoadMin: p.LoadMin.Val, keyUrgent: p.Urgent, keyTarget: p.UrgentTarget.Val,
		}
		for _, k := range p.Keys {
			out[k] = vals[k]
		}
		if p.NodeID.Set {
			out[keyNode] = p.NodeID.Val
		}
		var m map[string]any
		_ = json.Unmarshal([]byte(c.Body), &m)
		if _, ok := m[keyConfirm]; ok {
			out[keyConfirm] = p.ConfirmRouteChange
		}
		if p.MoveRoadEnd != nil {
			out[keyMoveEnd] = *p.MoveRoadEnd
		}
		if p.ExpectUpdatedAt != nil {
			out[keyExpect] = m[keyExpect] // checked apart: the parsed instant
		}
		return out, nil
	}
	return c.Body, z.geofenceID(c.Body)
}

func (c zodCase) checkParsed(t *testing.T, got any) {
	t.Helper()
	var gotV, wantV any
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(json.Unmarshal(b, &gotV), json.Unmarshal(c.Audit, &wantV)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotV, wantV) {
		t.Errorf("parsed %s\nwant   %s", b, c.Audit)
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
		// the catalogue translates a message of the schema; some have no English entry, so they stay Indonesian (old)
		if want := i18n.Tr(i18n.WithLocale(t.Context(), i18n.LocaleEN), c.ID); dEN.Message != want {
			t.Errorf("en text %q, want %q", dEN.Message, want)
		}
	} else if dEN.Message != c.EN {
		t.Errorf("en: got %q, want %q", dEN.Message, c.EN)
	}
}

// TestEditorZodParity runs every body of the oracle through the hand-written schemas: same first issue, path and text
// in both languages, same parsed value.
func TestEditorZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/editor-zod.json")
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

// A body that is not JSON is the 400 BAD_REQUEST; the patch keys come in schema order; expectUpdatedAt keeps the
// milliseconds of `new Date(s)`.
func TestEditorBodyNotJSONAndKeys(t *testing.T) {
	z := zod{ctx: t.Context()}
	for _, body := range []string{``, `{`, `nope`, `{} {}`} {
		if _, errs := z.createGeofence([]byte(body)); len(errs) != 1 || !strings.Contains(errs[0].Error(), "bukan JSON") {
			t.Errorf("create %q: %v", body, errs)
		}
		if _, errs := z.updateGeofence([]byte(body)); len(errs) != 1 || !strings.Contains(errs[0].Error(), "bukan JSON") {
			t.Errorf("update %q: %v", body, errs)
		}
	}
	p, errs := z.updateGeofence([]byte(`{"shape":{"kind":"polygon"},"nodeId":null,"isActive":true,"name":"Abc",` +
		`"expectUpdatedAt":"2026-01-01T08:00:00.1239999+08:00"}`))
	if errs != nil || !reflect.DeepEqual(p.Keys, []string{"name", keyActive, keyShape}) {
		t.Fatalf("keys %v (%v)", p.Keys, errs)
	}
	if want := time.Date(2026, 1, 1, 0, 0, 0, 123e6, time.UTC); !p.ExpectUpdatedAt.Equal(want) || !p.NodeID.Set || p.NodeID.Val != nil {
		t.Errorf("expect %v node %+v", p.ExpectUpdatedAt, p.NodeID)
	}
}
