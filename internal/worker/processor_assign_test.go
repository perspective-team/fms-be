package worker

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/detect"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// W:processor.test.ts cases added in 09a6923 (Assign, tank level) plus the ops events order_created/order_cancelled.

func testDumpOverrideTargets(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	st := &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	p.it = st
	info, _ := p.sc.Units.Get("DT-103")
	info.FleetID, info.DumpGeofenceID = ptr("F1"), ptr("GF-DZ-B1")
	p.sc.Units.Set("DT-103", info)
	p.setUnit(liveUnit("DT-103", nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+60_000, nil))
	tg := st.metas[0].Targets
	if tg == nil || deref(tg.LoadGeofenceID) != "GF-LZ-01" || deref(tg.DumpGeofenceID) != "GF-DZ-B1" {
		t.Errorf("targets = %+v", tg)
	}
}

func testLoadStateToDispatch(t *testing.T, e *env) {
	p, d := newProc(t, e, procOpts{})
	st := &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	p.it = st
	p.setUnit(liveUnit("DT-103", nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+60_000, nil))
	st.out.Loaded, st.out.TS = true, tsBase+65_000
	p.HandleTelemetry(tlm("DT-103", tsBase+65_000, nil))
	p.HandleTelemetry(tlm("DT-103", tsBase+65_000, func(x *realtime.Telemetry) { x.Payload = ptr(0.0) }))
	want := []string{
		fmt.Sprintf("DT-103 false %d false", tsBase+60_000), fmt.Sprintf("DT-103 true %d true", tsBase+65_000),
		fmt.Sprintf("DT-103 false %d true", tsBase+65_000), // the sensor reads empty, the front says loaded
	}
	if !slices.Equal(d.loads, want) {
		t.Errorf("onLoadState = %v, want %v", d.loads, want)
	}
	// a loader is not a hauler: no call
	p.setUnit(liveUnit("EX-01", nil))
	p.HandleTelemetry(tlm("EX-01", tsBase+70_000, nil))
	if len(d.loads) != 3 {
		t.Errorf("loader forwarded: %v", d.loads)
	}
}

func testLiteFuel(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	p.it = &stubInterp{out: interpretation(tsBase+60_000, geo.XY{X: 5})}
	info, _ := p.sc.Units.Get("DT-101")
	info.Specs.TankL = 760
	p.sc.Units.Set("DT-101", info)
	p.setUnit(liveUnit("DT-101", nil))
	if l := p.LiteUnits("2026-11-11:DS"); l[0].Fuel != nil || l[0].FuelL != nil {
		t.Fatalf("fuel without a reading: %v %v", l[0].Fuel, l[0].FuelL)
	}
	p.HandleTelemetry(tlm("DT-101", tsBase+60_000, func(x *realtime.Telemetry) {
		x.SpeedKmh, x.FuelLevelL = 20, ptr(471.3)
	}))
	l := p.LiteUnits("2026-11-11:DS")
	if l[0].Fuel == nil || *l[0].Fuel != 62 || l[0].FuelL == nil || *l[0].FuelL != 471 || l[0].Hm != nil ||
		l[0].Payload != nil {
		t.Errorf("fuel = %v %v, want 62 471", l[0].Fuel, l[0].FuelL)
	}
	if fl := p.units["DT-101"].FuelLevel; fl == nil || fl.L != 471.3 || fl.TS != tsBase+60_000 {
		t.Errorf("state fuelLevel = %+v", fl)
	}
	// a model without tank capacity keeps no level
	info.Specs.TankL = 0
	p.sc.Units.Set("DT-101", info)
	p.units["DT-101"].FuelLevel = nil
	p.it = &stubInterp{out: interpretation(tsBase+61_000, geo.XY{X: 5})}
	p.HandleTelemetry(tlm("DT-101", tsBase+61_000, func(x *realtime.Telemetry) { x.FuelLevelL = ptr(400.0) }))
	if p.units["DT-101"].FuelLevel != nil {
		t.Error("level kept without tank capacity")
	}
}

func testLoadWithoutDump(t *testing.T, e *env) {
	p, d := newProc(t, e, procOpts{})
	p.setUnit(liveUnit("DT-101", nil))
	end := tsBase + 600_000
	p.handleCycle(p.units["DT-101"], &cycleRecord{
		Status: "suspect", SuspectReason: ptr(detect.ReasonNoDump), LoaderUnitID: ptr("EX-01"), LoadGeofenceID: ptr("GF-LZ-01"),
		MaterialCode: ptr("OB"), DumpEndAt: end, LoadEndAt: end - 300_000,
	}, end, nil)
	if len(d.cycles) != 0 || len(d.dumped) != 0 {
		t.Errorf("onCycle %v onDumped %v", d.cycles, d.dumped)
	}
	p.handleCycle(p.units["DT-101"], &cycleRecord{
		Status: "suspect", SuspectReason: ptr("dwell_too_short"), LoaderUnitID: ptr("EX-01"), LoadGeofenceID: ptr("GF-LZ-01"),
		MaterialCode: ptr("OB"), DumpGeofenceID: ptr("GF-DZ-T1"), DumpEndAt: end + 1000, LoadEndAt: end - 200_000,
	}, end+1000, nil)
	if len(d.cycles) != 0 || !slices.Equal(d.dumped, []string{"DT-101"}) {
		t.Errorf("suspect with a dump: onCycle %v onDumped %v", d.cycles, d.dumped)
	}
	flush(t, p)
	exec(t, e, `DELETE FROM cycle WHERE unit_id = 'DT-101' AND dump_end_at >= $1`, time.UnixMilli(end))
}

func testOrderGoneOps(t *testing.T, e *env) {
	p, d := newProc(t, e, procOpts{})
	base := `"ts":"` + opsTS + `","actor":"a","unitId":"DT-101"`
	for _, raw := range []string{
		`{"type":"order_created",` + base + `,"orderId":7}`,
		`{"type":"order_cancelled",` + base + `,"orderId":5}`,
		`{"type":"order_cancelled",` + base + `,"orderId":6}`, // same second, other order: not a duplicate
		`{"type":"order_cancelled",` + base + `,"orderId":6}`, // a resend: deduplicated
		`{"type":"order_created",` + base + `,"orderId":8}`,
	} {
		if err := p.HandleOps(t.Context(), ops(t, raw)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"DT-101 null 7", "DT-101 5 null", "DT-101 6 null", "DT-101 null 8"}
	if !slices.Equal(d.gone, want) {
		t.Errorf("onOrderGone = %v, want %v", d.gone, want)
	}
	for _, raw := range []string{
		`{"type":"order_cancelled",` + base + `,"orderId":6}`,
		`{"type":"order_created",` + base + `,"orderId":8}`,
	} {
		e := ops(t, raw)
		if got := opsUnitID(e) + "|" + OpsDedupeExtra(e); got != "DT-101|"+raw[len(raw)-2:len(raw)-1] {
			t.Errorf("%s: key part %q", raw, got)
		}
	}
}

func testFleetAssignedClears(t *testing.T, e *env) {
	p, _ := newProc(t, e, procOpts{})
	info, _ := p.sc.Units.Get("DT-101")
	info.DumpGeofenceID = ptr("GF-DZ-B1")
	p.sc.Units.Set("DT-101", info)
	raw := `{"type":"fleet_assigned","ts":"` + opsTS + `","actor":"a","unitId":"DT-101","fleetId":"F2"}`
	if err := p.HandleOps(t.Context(), ops(t, raw)); err != nil {
		t.Fatal(err)
	}
	if got, _ := p.sc.Units.Get("DT-101"); deref(got.FleetID) != "F2" || got.DumpGeofenceID != nil {
		t.Errorf("after fleet_assigned: %s %v", deref(got.FleetID), got.DumpGeofenceID)
	}
}
