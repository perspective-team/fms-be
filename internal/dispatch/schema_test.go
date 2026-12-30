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

// Every type this package publishes to Redis goes through jsjson (key order, null, -0 and time rules).
func TestPublishedTypes(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[orderUpdate](), reflect.TypeFor[fleetUpdate](), reflect.TypeFor[suggestionUpdate](),
		reflect.TypeFor[simFleetCmd](), reflect.TypeFor[simOrderCmd](), reflect.TypeFor[OrderDTO](),
	} {
		jsjson.CheckType(t, typ)
	}
}
