package cutover

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// zodCase is one line of testdata/zod.json, made by testdata/zod-oracle.mjs from the old schemas.
type zodCase struct {
	Schema, Body string
	Value        map[string]any
	Where        string // " (path)" of the message, "" without a path
	ID, EN       string // EN is CUSTOM for a message of the schema
}

// values gives what was parsed in the key names of the old schema.
func (c correction) values() map[string]any {
	m := map[string]any{"shiftDate": c.Date, "shiftCode": c.Code, "type": c.Type}
	trip := func() {
		m["operatorId"], m["materialCode"], m["payload"] = c.Trip.OperatorID, c.Trip.MaterialCode, c.Trip.Payload
		m["loadGeofenceId"], m["dumpGeofenceId"] = c.Trip.LoadGeofenceID, c.Trip.DumpGeofenceID
	}
	switch c.Type {
	case typeCycleEdit:
		m["id"] = c.ID
		trip()
	case typeCycleAdd:
		m["unitId"], m["dumpEndAt"] = c.UnitID, c.DumpEndAt
		trip()
	case typeCycleVoid, typeCycleAccept:
		m["id"] = c.ID
	case typeFuel:
		m["unitId"], m["liters"] = c.UnitID, c.Liters
	case typeSessionHM:
		m["id"], m["hmLogin"], m["hmLogout"] = c.ID, c.HmLogin, c.HmLogout
	case typeStatus:
		m["unitId"], m["from"], m["to"], m["status"], m["reasonCode"] = c.UnitID, c.From, c.To, c.Status, c.ReasonCode
	}
	return m
}

func parseCase(r *zodx.Reader, schema string) map[string]any {
	switch schema {
	case "shift", "unitShift", "reopen":
		k := readShift(r)
		m := map[string]any{"shiftDate": k.Date, "shiftCode": k.Code}
		if schema == "unitShift" {
			m["unitId"] = readUnitID(r)
		}
		if schema == "reopen" {
			m["reason"] = r.Note("reason", reasonMax)
		}
		return m
	default:
		c := readCorrection(r)
		m := c.values()
		m["reason"] = c.Reason
		return m
	}
}

func TestSchemasMatchZod(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/zod.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []zodCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cases {
		if c.Schema != "shift" && c.Schema != "unitShift" && c.Schema != "reopen" && c.Schema != "correction" {
			continue // package unitcontrol
		}
		n++
		id := zodx.ReadBody(t.Context(), []byte(c.Body))
		got := parseCase(id, c.Schema)
		en := zodx.ReadBody(i18n.WithLocale(t.Context(), i18n.LocaleEN), []byte(c.Body))
		parseCase(en, c.Schema)
		if c.Value != nil {
			checkValue(t, c, id.Errs, got)
			continue
		}
		checkIssue(t, c, id.Errs, c.ID)
		if c.EN != "CUSTOM" {
			checkIssue(t, c, en.Errs, c.EN)
		}
	}
	if n < 100 {
		t.Errorf("only %d cases", n)
	}
}

func checkValue(t *testing.T, c zodCase, errs []error, got map[string]any) {
	t.Helper()
	if errs != nil {
		t.Errorf("%s %s: refused: %v", c.Schema, c.Body, errs)
		return
	}
	if r, _ := c.Value["reason"].(string); r == "" && c.Schema != "shift" && c.Schema != "unitShift" {
		c.Value["reason"] = nil // the old code stores `reason || null`
	}
	b, _ := json.Marshal(got)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if !reflect.DeepEqual(m, c.Value) {
		t.Errorf("%s %s\n got %v\nwant %v", c.Schema, c.Body, m, c.Value)
	}
}

func checkIssue(t *testing.T, c zodCase, errs []error, text string) {
	t.Helper()
	var d *huma.ErrorDetail
	if len(errs) != 1 || !errors.As(errs[0], &d) {
		t.Errorf("%s %s: errs = %v, want %s", c.Schema, c.Body, errs, text)
		return
	}
	where := ""
	if d.Location != "" {
		where = " (" + d.Location[len("body."):] + ")"
	}
	if d.Message != text || where != c.Where {
		t.Errorf("%s %s\n got%s %s\nwant%s %s", c.Schema, c.Body, where, d.Message, c.Where, text)
	}
}
