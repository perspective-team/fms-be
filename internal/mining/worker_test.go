package mining

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/testvec"
)

func TestWorkerVectors(t *testing.T) {
	testvec.Run(t, "mining-worker", map[string]testvec.Handler{
		"constants":            vecWorkerConstants,
		"isHauler":             vecClass(IsHauler),
		"isLoader":             vecClass(IsLoader),
		"statusAfterRepair":    vecStatusAfterRepair,
		"arrivedAt":            vecArrivedAt,
		"unitLabel":            vecUnitLabel,
		"nominalPayload":       vecNominalPayload,
		"primaryWaste":         vecPrimaryWaste,
		"shiftTargetsToEnsure": vecShiftTargetsToEnsure,
		"fuelConstants":        vecFuelConstants,
		"smoothFuelLevel":      vecSmoothFuelLevel,
		"smoothFuelChain":      vecSmoothFuelChain,
		"fuelLevelView":        vecFuelLevelView,
	})
}

func vecFuelConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	match(t, out, map[string]any{"FUEL_LOW_PCT": FuelLowPct})
}

type vecFuelState struct {
	L  testvec.Num
	TS int64
}

func (s vecFuelState) state() FuelLevelState { return FuelLevelState{L: float64(s.L), TS: s.TS} }

func checkFuelState(t *testing.T, name string, want vecFuelState, got FuelLevelState) {
	t.Helper()
	testvec.Exact(t, name+".l", float64(want.L), got.L)
	if got.TS != want.TS {
		t.Errorf("%s.ts: got %d want %d", name, got.TS, want.TS)
	}
}

func vecSmoothFuelLevel(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Prev        *vecFuelState
		RawL, TankL testvec.Num
		TS          int64
	}
	testvec.Decode(t, in, &i)
	var prev *FuelLevelState
	if i.Prev != nil {
		p := i.Prev.state()
		prev = &p
	}
	var want vecFuelState
	testvec.Decode(t, out, &want)
	checkFuelState(t, "state", want, SmoothFuelLevel(prev, float64(i.RawL), i.TS, float64(i.TankL)))
}

func vecSmoothFuelChain(t *testing.T, in, out json.RawMessage) {
	var i struct {
		TankL   testvec.Num
		Samples []struct {
			RawL testvec.Num
			TS   int64
		}
	}
	testvec.Decode(t, in, &i)
	var want []vecFuelState
	testvec.Decode(t, out, &want)
	if len(want) != len(i.Samples) {
		t.Fatalf("got %d samples want %d", len(i.Samples), len(want))
	}
	var s *FuelLevelState
	for k, x := range i.Samples {
		next := SmoothFuelLevel(s, float64(x.RawL), x.TS, float64(i.TankL))
		s = &next
		checkFuelState(t, "step", want[k], next)
	}
}

func vecFuelLevelView(t *testing.T, in, out json.RawMessage) {
	var i struct {
		L     testvec.Num
		TankL *testvec.Num
	}
	testvec.Decode(t, in, &i)
	tank := 0.0
	if i.TankL != nil {
		tank = float64(*i.TankL)
	}
	pct, liters, ok := FuelLevelView(float64(i.L), tank)
	var want *struct{ Pct, Liters testvec.Num }
	testvec.Decode(t, out, &want)
	if want == nil {
		if ok {
			t.Errorf("got %v %v want null", pct, liters)
		}
		return
	}
	if !ok {
		t.Fatalf("got null want %+v", *want)
	}
	testvec.Exact(t, "pct", float64(want.Pct), pct)
	testvec.Exact(t, "liters", float64(want.Liters), liters)
}

func vecWorkerConstants(t *testing.T, in, out json.RawMessage) {
	testvec.Decode(t, in, &struct{}{})
	match(t, out, map[string]any{
		"HAULER_CLASSES":           HaulerClasses,
		"LOADER_CLASSES":           LoaderClasses,
		"SHIFT_CHANGE_REASON":      ShiftChangeReason,
		"READY_REASON":             ReadyReason,
		"NO_OPERATOR_REASON":       NoOperatorReason,
		"READY_NO_OPERATOR_REASON": ReadyNoOperatorReason,
		"ARRIVAL_RADIUS_M":         ArrivalRadiusM,
		"ARRIVAL_MAX_KMH":          ArrivalMaxKmh,
	})
}

func vecClass(f func(string) bool) testvec.Handler {
	return func(t *testing.T, in, out json.RawMessage) {
		var i struct{ Cls *string }
		testvec.Decode(t, in, &i)
		cls := ""
		if i.Cls != nil {
			cls = *i.Cls
		}
		match(t, out, f(cls))
	}
}

func vecStatusAfterRepair(t *testing.T, in, out json.RawMessage) {
	var i struct{ TabletSession, NoOperator bool }
	testvec.Decode(t, in, &i)
	got := StatusAfterRepair(i.TabletSession, i.NoOperator)
	match(t, out, map[string]any{"status": got.Status, "reasonCode": got.ReasonCode})
}

type vecXY struct{ X, Y testvec.Num }

func (p vecXY) xy() geo.XY { return geo.XY{X: float64(p.X), Y: float64(p.Y)} }

func vecArrivedAt(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Pos, Target vecXY
		SpdKmh      testvec.Num
	}
	testvec.Decode(t, in, &i)
	match(t, out, ArrivedAt(i.Pos.xy(), i.Target.xy(), float64(i.SpdKmh)))
}

func vecUnitLabel(t *testing.T, in, out json.RawMessage) {
	var i struct{ Unit string }
	testvec.Decode(t, in, &i)
	match(t, out, UnitLabel(i.Unit))
}

func vecNominalPayload(t *testing.T, in, out json.RawMessage) {
	var i struct {
		Rows []struct {
			ModelID      string `json:"modelId"`
			MaterialCode string
			Payload      testvec.Num
		}
		ModelID      string `json:"modelId"`
		MaterialCode string
	}
	testvec.Decode(t, in, &i)
	rows := make([]PayloadRow, len(i.Rows))
	for k, r := range i.Rows {
		rows[k] = PayloadRow{ModelID: r.ModelID, MaterialCode: r.MaterialCode, Payload: float64(r.Payload)}
	}
	var want struct {
		Payload testvec.Num
		Source  PayloadSource
	}
	testvec.Decode(t, out, &want)
	got := NominalPayloadFor(rows, i.ModelID, i.MaterialCode)
	testvec.Exact(t, "payload", float64(want.Payload), got.Payload)
	if got.Source != want.Source {
		t.Errorf("source: got %q want %q", got.Source, want.Source)
	}
}

// vecMaterial is a TS material row; Active folds `active ?? isActive ?? true` like primaryWaste does.
type vecMaterial struct {
	Code     string
	Kind     string
	Sort     testvec.Num
	Active   *bool
	IsActive *bool
}

func (m vecMaterial) view() MaterialView {
	active := true
	if m.Active != nil {
		active = *m.Active
	} else if m.IsActive != nil {
		active = *m.IsActive
	}
	return MaterialView{Code: m.Code, Kind: m.Kind, Sort: float64(m.Sort), Active: active}
}

func vecPrimaryWaste(t *testing.T, in, out json.RawMessage) {
	var i struct{ Rows []vecMaterial }
	testvec.Decode(t, in, &i)
	rows := make([]MaterialView, len(i.Rows))
	for k, r := range i.Rows {
		rows[k] = r.view()
	}
	got, ok := PrimaryWaste(rows)
	var want *vecMaterial
	testvec.Decode(t, out, &want)
	if want == nil {
		if ok {
			t.Errorf("got %+v want null", got)
		}
		return
	}
	if !ok {
		t.Fatalf("got none want %+v", want.view())
	}
	w := want.view()
	if got.Code != w.Code || got.Kind != w.Kind || got.Active != w.Active {
		t.Errorf("got %+v want %+v", got, w)
	}
	testvec.Exact(t, "sort", w.Sort, got.Sort)
}

// orderedTargets reads a JSON object in key order. The exporter writes Object.entries order (integer-like
// keys first ascending), so the slice is the order a Go caller must build; "gen kunci angka" checks it.
func orderedTargets(t *testing.T, raw json.RawMessage) []Target {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		t.Fatalf("targets %s: %v", raw, err)
	}
	out := []Target{}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			t.Fatalf("targets %s: %v", raw, err)
		}
		var v testvec.Num
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("targets %s: %v", raw, err)
		}
		out = append(out, Target{Code: k.(string), Value: float64(v)})
	}
	return out
}

func vecShiftTargetsToEnsure(t *testing.T, in, out json.RawMessage) {
	var i struct {
		PerShift  json.RawMessage
		Materials []struct {
			Code     string
			IsActive bool
		}
	}
	testvec.Decode(t, in, &i)
	mats := make([]MaterialView, len(i.Materials))
	for k, m := range i.Materials {
		mats[k] = MaterialView{Code: m.Code, Active: m.IsActive}
	}
	got := ShiftTargetsToEnsure(orderedTargets(t, i.PerShift), mats)
	want := orderedTargets(t, out)
	if len(got) != len(want) {
		t.Fatalf("got %+v want %+v", got, want)
	}
	for k := range want {
		if got[k].Code != want[k].Code {
			t.Errorf("[%d] code: got %q want %q", k, got[k].Code, want[k].Code)
		}
		testvec.Exact(t, want[k].Code, want[k].Value, got[k].Value)
	}
}
