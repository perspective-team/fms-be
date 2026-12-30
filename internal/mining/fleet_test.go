package mining

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/testvec"
)

// The vectors fleet-plan and fleet-draft come from fleet-plan.ts, loader-replacement.ts and fleet-draft.ts of the old
// domain (tools/vectors/cases/fleet-plan.ts and fleet-draft.ts). Numbers are compared bit for bit: the vector writes -0
// as the string "-0", which the Go encoder prints as -0 (matchFleet turns one into the other).

// matchFleet is match with the exporter's "-0" written as the number -0 first.
func matchFleet(t *testing.T, out json.RawMessage, got any) {
	t.Helper()
	match(t, bytes.ReplaceAll(out, []byte(`"-0"`), []byte(`-0`)), got)
}

func TestFleetPlanVectors(t *testing.T) {
	var es []geo.EdgeInput
	var ns []geo.NodeInput
	testvec.Fixture(t, "graph", "edges", &es)
	testvec.Fixture(t, "graph", "nodes", &ns)
	g := geo.NewRoadGraph(es, ns, geo.NewProjection(geo.SiteOrigin))
	testvec.Run(t, "fleet-plan", map[string]testvec.Handler{
		"planSteps": func(t *testing.T, in, out json.RawMessage) {
			var i struct{ Edges []geo.EdgeRef }
			testvec.Decode(t, in, &i)
			steps, err := PlanSteps(g, i.Edges)
			if msg, ok := testvec.Throws(out); ok {
				if err == nil || err.Error() != msg {
					t.Fatalf("err = %v, want %q", err, msg)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			matchFleet(t, out, steps)
		},
		"planSpeedKmh": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Speeds   TruckSpeedSpec
				GradePct float64
				Loaded   bool
			}
			testvec.Decode(t, in, &i)
			exactOut(t, out, PlanSpeedKmh(i.Speeds, i.GradePct, i.Loaded))
		},
		"travelMinutes": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Steps  []PlanStep
				Speeds TruckSpeedSpec
				Loaded bool
			}
			testvec.Decode(t, in, &i)
			exactOut(t, out, TravelMinutes(i.Steps, i.Speeds, i.Loaded))
		},
		"fleetCycleBase": func(t *testing.T, in, out json.RawMessage) {
			var i CycleBaseParams
			testvec.Decode(t, in, &i)
			matchFleet(t, out, NewFleetCycleBase(i))
		},
		"fleetPlanFigures": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Base FleetCycleBase
				P    PlanParams
			}
			testvec.Decode(t, in, &i)
			matchFleet(t, out, PlanFigures(i.Base, i.P))
		},
		"toCalibration": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Base FleetCycleBase
				Plan FleetPlanFigures
				Meta CalibrationMeta
			}
			testvec.Decode(t, in, &i)
			matchFleet(t, out, ToCalibration(i.Base, i.Plan, i.Meta))
		},
		"dominantTruckModel": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				TruckModels []string
				Passes      *jsjson.Object[float64] // null = a fleet keyed on a front (no excavator)
				Payloads    ModelPayloads
				Material    string
			}
			testvec.Decode(t, in, &i)
			var want *string
			testvec.Decode(t, out, &want)
			var loaderModels []string
			if i.Passes != nil {
				loaderModels = append([]string{}, i.Passes.Keys()...) // {} stays a list: no model, not every model
			}
			got, ok := DominantTruckModel(i.TruckModels, loaderModels, i.Payloads, i.Material)
			switch {
			case want == nil && ok:
				t.Errorf("got %q, want null", got)
			case want != nil && (!ok || got != *want):
				t.Errorf("got %q (%v), want %q", got, ok, *want)
			}
		},
		"loaderSwapBase": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Cal    FleetCalibration
				Loader LoaderSwap
			}
			testvec.Decode(t, in, &i)
			matchFleet(t, out, LoaderSwapBase(i.Cal, i.Loader))
		},
		"loaderSwapCalibration": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Cal    FleetCalibration
				Loader LoaderSwap
				P      SwapParams
			}
			testvec.Decode(t, in, &i)
			matchFleet(t, out, LoaderSwapCalibration(i.Cal, i.Loader, i.P))
		},
	})
}

func TestFleetDraftVectors(t *testing.T) {
	testvec.Run(t, "fleet-draft", map[string]testvec.Handler{
		"validateFleetDraft": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Draft FleetDraft
				Ctx   FleetDraftContext
			}
			testvec.Decode(t, in, &i)
			match(t, out, ValidateFleetDraft(i.Draft, i.Ctx))
		},
		"fleetOverLimit": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				FleetID        *string
				InFleet, Asked []string
				Moves          []FleetMove
				Max            int
			}
			testvec.Decode(t, in, &i)
			waiting, _ := FleetOverLimit(i.FleetID, i.InFleet, i.Asked, i.Moves, i.Max)
			match(t, out, waiting)
		},
		"truckFit": func(t *testing.T, in, out json.RawMessage) {
			var i struct {
				Truck struct {
					ModelID  string
					Payloads map[string]float64
				}
				Passes   map[string]float64
				Material string
			}
			testvec.Decode(t, in, &i)
			match(t, out, TruckFit(i.Truck.ModelID, i.Truck.Payloads, i.Passes, i.Material))
		},
	})
}
