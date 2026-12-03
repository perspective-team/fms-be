package detect

import (
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Bytes of the old worker:state (replay of a recorded shift, unit DT-103): the tracker keeps the site rules
// object (suspect_if included) and a paired ref keeps loaderUnitId even when null.
const (
	tsRules     = `{"min_load_dwell_s":60,"min_dump_dwell_s":25,"max_cycle_min":120,"suspect_if":["load_without_dump","dump_without_load","dwell_too_short"]}`
	tsPairedRef = `{"id":"GF-DZ-T1","materialCode":"OB","loaderUnitId":null,"paired":true,"target":true}`
)

func TestCycleStateMatchesOldWorker(t *testing.T) {
	ob := "OB"
	suspect := []string{"load_without_dump", "dump_without_load", "dwell_too_short"}
	rules := DefaultCycleRules
	rules.SuspectIf = &suspect
	for _, c := range []struct {
		name string
		v    any
		want string
	}{
		{"site rules", rules, tsRules},
		{"default rules", DefaultCycleRules, `{"min_load_dwell_s":60,"min_dump_dwell_s":25,"max_cycle_min":120}`},
		// pairedRef (D:interpreter.ts:316) of a dumping area
		{"paired null loader", ZoneRef{ID: "GF-DZ-T1", MaterialCode: &ob, LoaderUnitID: Loader(nil), Paired: true, Target: ptr(true)}, tsPairedRef},
		// old-path load area (D:interpreter.ts:353): loaderUnitId always set, null without a loader
		{"load null loader", ZoneRef{ID: "GF-LZ-01", MaterialCode: &ob, LoaderUnitID: Loader(nil)}, `{"id":"GF-LZ-01","materialCode":"OB","loaderUnitId":null}`},
		// old-path dump area (D:interpreter.ts:356): no loaderUnitId key at all
		{"dump no loader", ZoneRef{ID: "GF-DZ-T1", MaterialCode: &ob}, `{"id":"GF-DZ-T1","materialCode":"OB"}`},
	} {
		b, err := jsjson.Marshal(c.v)
		if err != nil || string(b) != c.want {
			t.Errorf("%s: %s %v, want %s", c.name, b, err, c.want)
		}
	}
}

// A saved TS ref decodes and encodes back to the same bytes (restore keeps null vs absent).
func TestZoneRefRoundTrip(t *testing.T) {
	for _, in := range []string{
		tsPairedRef,
		`{"id":"GF-LZ-01","materialCode":"OB","loaderUnitId":"EX-01","paired":true,"target":false}`,
		`{"id":"GF-DZ-T1","materialCode":"OB"}`,
	} {
		var z ZoneRef
		if err := json.Unmarshal([]byte(in), &z); err != nil {
			t.Fatal(err)
		}
		if b, err := jsjson.Marshal(z); err != nil || string(b) != in {
			t.Errorf("round trip %s: %s %v", in, b, err)
		}
	}
}
