package master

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

// zodCase is one line of testdata/zod.json, made by testdata/zod-oracle.mjs from the old schemas run with zod 4.6.7:
// the first issue in both languages (en is CUSTOM for a message of the schema, which the catalogue translates), or the
// audit data of a body that parses.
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

// where is the " (path)" part httpx prints from the Huma location.
func where(d *huma.ErrorDetail) string {
	_, path, _ := strings.Cut(d.Location, ".")
	if path == "" {
		return ""
	}
	return " (" + path + ")"
}

// run applies the schema of the case in the language of ctx: what the old service wrote to audit_log.data (or the
// upper-cased key), and the issues.
func (c zodCase) run(ctx context.Context) (any, []error) {
	z := newZod(ctx)
	switch c.Schema {
	case "unit-create", "unit-update":
		in, errs := z.unit([]byte(c.Body), c.Schema == "unit-create")
		return in, errs
	case "operator-create", "operator-update":
		create := c.Schema == "operator-create"
		in, errs := z.operator([]byte(c.Body), create)
		if create {
			return in, errs
		}
		return operatorUpdateAudit{OperatorInput: in, PinChanged: in.PIN != nil}, errs
	case "delay-create", "delay-update":
		in, errs := z.delayCode([]byte(c.Body), c.Schema == "delay-create")
		return in, errs
	case "quick-create", "quick-update":
		in, errs := z.quickMessage([]byte(c.Body), c.Schema == "quick-create")
		return in, errs
	default:
		k, errs := z.keyParam(c.Body)
		return k, errs
	}
}

func (c zodCase) checkParsed(t *testing.T, got any) {
	t.Helper()
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var gotV, wantV any
	if c.Schema == "param" {
		gotV = got
		if err := json.Unmarshal(c.Audit, &wantV); err != nil {
			t.Fatal(err)
		}
	} else if err := errors.Join(json.Unmarshal(b, &gotV), json.Unmarshal(c.Audit, &wantV)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotV, wantV) {
		t.Errorf("parsed %s\nwant %s", b, c.Audit)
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

func TestZodParity(t *testing.T) {
	raw, err := os.ReadFile("testdata/zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []zodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) < 150 { // the file was not read, or the oracle lost cases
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
		_, errs := z.unit([]byte(body), true)
		var ae *apperr.Error
		if len(errs) != 1 || !errors.As(errs[0], &ae) || ae.Code != apperr.CodeBadRequest ||
			ae.Message != "Body permintaan bukan JSON yang valid." {
			t.Errorf("body %q: %v", body, errs)
		}
	}
}

// The SIMPER of the stored operator: no number is NULL, the permits are split at commas, trimmed, the empty ones dropped.
func TestSimperOf(t *testing.T) {
	num, permits, expiry := "SIM-1", " HD785 ,, PC2000 ,", "2027-12-31"
	b, err := json.Marshal(simperOf(OperatorInput{SimperNumber: &num, SimperPermits: &permits, SimperExpiry: &expiry}))
	if err != nil || string(b) != `{"number":"SIM-1","permits":["HD785","PC2000"],"expiry":"2027-12-31"}` {
		t.Errorf("simper = %s, %v", b, err)
	}
	empty := ""
	if simperOf(OperatorInput{}) != nil || simperOf(OperatorInput{SimperNumber: &empty}) != nil {
		t.Error("an operator without a SIMPER number has a simper")
	}
	b, err = json.Marshal(simperOf(OperatorInput{SimperNumber: &num, SimperExpiry: &expiry}))
	if err != nil || string(b) != `{"number":"SIM-1","permits":[],"expiry":"2027-12-31"}` {
		t.Errorf("simper without permits = %s, %v", b, err)
	}
}

// devicesOf: an empty text is null, and the four keys are always there.
func TestDevicesOf(t *testing.T) {
	imei, empty := "356", ""
	b, err := json.Marshal(devicesOf(UnitInput{GpsImei: &imei, Dashcam: &empty}))
	if err != nil || string(b) != `{"dashcam":null,"fuel_flow_meter":null,"gps_imei":"356","tablet":null}` {
		t.Errorf("devices = %s, %v", b, err)
	}
}

// JSON.parse reads 1e999 as Infinity, so the old rules answer their own message (400 VALIDATION), not "not JSON".
func TestNumberOutOfRange(t *testing.T) {
	z := newZod(i18n.WithLocale(t.Context(), i18n.LocaleID))
	const unit = `{"id":"DT-1","modelId":"HD785-7","year":2024,"hmStart":10,"gpsImei":null,"fuelFlowMeter":null,"dashcam":null,"tablet":null,"isActive":true}`
	for _, c := range []struct{ field, from, to, want string }{
		{"hmStart", `"hmStart":10`, `"hmStart":1e999`, "HM antara 0 dan 999.999."},
		{"hmStart", `"hmStart":10`, `"hmStart":-1e999`, "HM antara 0 dan 999.999."},
		{"year", `"year":2024`, `"year":1e999`, "Tahun antara 1990 dan 2100."},
	} {
		_, errs := z.unit([]byte(strings.Replace(unit, c.from, c.to, 1)), true)
		if d := detail(t, errs); d.Message != c.want || where(d) != " ("+c.field+")" {
			t.Errorf("%s: %q %q, want %q", c.to, where(d), d.Message, c.want)
		}
	}
	_, errs := z.quickMessage([]byte(`{"code":"Q10","kind":"broadcast","text":"Tes","sort":1e999,"isActive":true}`), true)
	if d := detail(t, errs); d.Message != "Urutan 0 sampai 999." {
		t.Errorf("sort 1e999: %q", d.Message)
	}
}
