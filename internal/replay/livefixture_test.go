package replay

import (
	"encoding/json"
	"strings"
	"testing"
)

const goldenDir = "../../testdata/replay/golden/bka-2026-11-05-DS"

func TestLiveFixture(t *testing.T) {
	got, err := LiveFixture(goldenDir, mustTime(t, "2026-12-03T02:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	units := 0
	for k := range got {
		if !strings.HasPrefix(k, "live:") {
			t.Errorf("key %s is not live:*", k)
		}
		if strings.HasPrefix(k, "live:unit:") {
			units++
		}
	}
	// 35: the bka seed has no excavators since old 2258cc9e (40 before, EX-01..EX-05 gone)
	if units != 35 || got["live:snapshot"] == "" {
		t.Errorf("want 35 unit keys and a snapshot, got %d units, snapshot %t", units, got["live:snapshot"] != "")
	}
	var kpi struct{ ShiftDate, Start, End string }
	if err := json.Unmarshal([]byte(got["live:kpi:shift"]), &kpi); err != nil {
		t.Fatal(err)
	}
	if kpi.ShiftDate != "2026-12-03" || kpi.Start != "2026-12-02T22:00:00.000Z" || kpi.End != "2026-12-03T10:00:00.000Z" {
		t.Errorf("shift not moved onto the now shift: %+v", kpi)
	}
}

func TestLiveFixtureNoShiftContainsNow(t *testing.T) {
	// the golden shift is 12 h long, so 12:00Z lies in the gap between two day-shifted copies of it
	if _, err := LiveFixture(goldenDir, mustTime(t, "2026-12-03T12:00:00Z")); err == nil {
		t.Error("want an error when no shifted copy of the golden shift contains now")
	}
}
