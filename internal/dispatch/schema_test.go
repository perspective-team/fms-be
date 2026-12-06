package dispatch

import (
	"reflect"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Port of M:dispatch/dispatch.schema.test.ts. The old file also checks `conversationIdSchema` and `broadcastSchema` of the
// chat module (`broadcast:F12`, `F1234`); those belong to the chat control-room task and use FleetIDRe.
func TestFleetIDPattern(t *testing.T) {
	for _, ok := range []string{"F6", "F12", "F123"} {
		if !FleetIDRe.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"F", "F1234", "G1", "F1\n", " F1", "f1"} {
		if FleetIDRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// UNIT_ID_RE: coal codes and the nickel codes with a space.
func TestUnitIDPattern(t *testing.T) {
	for _, ok := range []string{"DT-101", "EX-01", "ADT 108", "LV SANY X97", "TL 31B", "COMPRESSOR 16"} {
		if !UnitIDRe.MatchString(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", "dt-101", "DT101", "DT-", "ADT  108", "ADT 108\n", "TOOLONGCODEX-1"} {
		if UnitIDRe.MatchString(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

// `activateFleetSchema` with the old `.catch(() => ({ unitIds: [] }))`: anything zod refuses gives no trucks.
func TestActivateUnitIDs(t *testing.T) {
	twelve := `{"unitIds":["DT-1","DT-2","DT-3","DT-4","DT-5","DT-6","DT-7","DT-8","DT-9","DT-10","DT-11","DT-12"]}`
	for _, c := range []struct {
		name, body string
		want       []string
	}{
		{"two trucks", `{"unitIds":["DT-101","DT-102"]}`, []string{"DT-101", "DT-102"}},
		{"extra keys are ignored", `{"unitIds":["DT-101"],"x":1}`, []string{"DT-101"}},
		{"12 trucks", twelve, []string{"DT-1", "DT-2", "DT-3", "DT-4", "DT-5", "DT-6", "DT-7", "DT-8", "DT-9", "DT-10", "DT-11", "DT-12"}},
		{"13 trucks", `{"unitIds":["DT-1","DT-2","DT-3","DT-4","DT-5","DT-6","DT-7","DT-8","DT-9","DT-10","DT-11","DT-12","DT-13"]}`, []string{}},
		{"one bad code drops all", `{"unitIds":["DT-101","x"]}`, []string{}},
		{"null item", `{"unitIds":["DT-101",null]}`, []string{}},
		{"unitIds absent", `{}`, []string{}},
		{"unitIds null", `{"unitIds":null}`, []string{}},
		{"unitIds not a list", `{"unitIds":"DT-101"}`, []string{}},
		{"body is a list", `["DT-101"]`, []string{}},
		{"body is null", `null`, []string{}},
		{"not JSON", `nope`, []string{}},
		{"empty", ``, []string{}},
	} {
		if got := activateUnitIDs([]byte(c.body)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

// idSchema: `z.coerce.number().int().positive()` (the same rules as the tablet order accept).
func TestParseID(t *testing.T) {
	for in, want := range map[string]int64{"1": 1, " 42 ": 42, "1e3": 1000, "9007199254740991": 9007199254740991} {
		if got, errs := parseID(in); errs != nil || got != want {
			t.Errorf("parseID(%q) = %d, %v; want %d", in, got, errs, want)
		}
	}
	for _, in := range []string{"", "0", "-1", "1.5", "abc", "Infinity", "0x1A", "9007199254740992"} {
		if _, errs := parseID(in); len(errs) != 1 {
			t.Errorf("parseID(%q) accepted", in)
		}
	}
}

// Every type this package publishes to Redis goes through jsjson (key order, null, -0 and time rules).
func TestPublishedTypes(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[orderUpdate](), reflect.TypeFor[fleetUpdate](), reflect.TypeFor[suggestionUpdate](),
		reflect.TypeFor[simFleetCmd](), reflect.TypeFor[simOrderCmd](), reflect.TypeFor[OrderDTO](),
	} {
		jsjson.CheckType(t, typ)
	}
}
