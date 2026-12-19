package replacement

// Answers of Cari pengganti: ReplacementView and ReplaceResult (A:lib/fleet-setting.ts:128, replacements.service.ts).
// The old types are unions; each kind's keys are a subset of one struct in the old key order, the others are left out.

import (
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

// View kinds and not_needed reasons.
const (
	KindLoader        = "loader"
	KindTruck         = "truck"
	KindReplaced      = "replaced"
	KindNotNeeded     = "not_needed"
	ReasonNotInBd     = "not_in_breakdown"
	ReasonNoFleet     = "no_fleet"
	ReasonUnsupported = "unsupported"
)

// ReplacementFleetDTO is the `fleet` of the loader and truck views; LoadMin and TruckIDs only in the loader view.
type ReplacementFleetDTO struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	LoaderUnitID *string     `json:"loaderUnitId"` // null: fleet keyed on a front
	MaterialCode string      `json:"materialCode"`
	MaterialName string      `json:"materialName"`
	LoadMin      *jsjson.Num `json:"loadMin,omitempty"`
	TruckIDs     *[]string   `json:"truckIds,omitempty"`
}

// ReplacementViewDTO is ReplacementView. Keys per kind: loader {kind, unitId, modelId, breakdownId, fleet, plan},
// not_needed {kind, unitId, reason}, replaced {kind, unitId, breakdownId, replacementUnitId, orderStatus}, truck as loader.
type ReplacementViewDTO struct {
	Kind              string               `json:"kind" enum:"loader,not_needed,replaced,truck"`
	UnitID            string               `json:"unitId"`
	ModelID           *string              `json:"modelId,omitempty"`
	Reason            *string              `json:"reason,omitempty" enum:"not_in_breakdown,no_fleet,unsupported"`
	BreakdownID       *int64               `json:"breakdownId,omitempty"`
	ReplacementUnitID *string              `json:"replacementUnitId,omitempty"`
	OrderStatus       **string             `json:"orderStatus,omitempty" nullable:"true" doc:"Status of the replacement truck's order; null for an excavator."`
	Fleet             *ReplacementFleetDTO `json:"fleet,omitempty"`
	Plan              any                  `json:"plan,omitempty" doc:"ReplacementTruckPlanDTO (truck) or ReplacementLoaderPlanDTO (loader)."`
}

// ReplacementUnavailableDTO is a unit that cannot be used and why.
type ReplacementUnavailableDTO struct {
	UnitID  string `json:"unitId"`
	ModelID string `json:"modelId"`
	Reason  string `json:"reason"`
}

// ReplacementTruckSourceDTO is the fleet a truck candidate comes from.
type ReplacementTruckSourceDTO struct {
	FleetID  string     `json:"fleetId"`
	MFBefore jsjson.Num `json:"mfBefore"`
	MFAfter  jsjson.Num `json:"mfAfter"`
	Short    bool       `json:"short"`
}

// ReplacementTruckCandidateDTO is ReplacementCandidate (D:replacement.ts:33): the truck, then group, source, targetMfAfter.
type ReplacementTruckCandidateDTO struct {
	UnitID        string                     `json:"unitId"`
	ModelID       string                     `json:"modelId"`
	FleetID       *string                    `json:"fleetId"`
	Status        *string                    `json:"status"`
	Payloads      jsjson.Object[float64]     `json:"payloads"`
	EtaMin        *jsjson.Num                `json:"etaMin"`
	OperatorName  *string                    `json:"operatorName"`
	Location      *string                    `json:"location"`
	Group         string                     `json:"group"`
	Source        *ReplacementTruckSourceDTO `json:"source"`
	TargetMFAfter jsjson.Num                 `json:"targetMfAfter"`
}

// ReplacementTruckContextDTO is the target fleet without the broken truck.
type ReplacementTruckContextDTO struct {
	MFWithout     jsjson.Num `json:"mfWithout"`
	Enough        bool       `json:"enough"`
	TrucksWithout int        `json:"trucksWithout"`
}

// ReplacementTruckPlanDTO is ReplacementPlan.
type ReplacementTruckPlanDTO struct {
	Context     ReplacementTruckContextDTO     `json:"context"`
	Candidates  []ReplacementTruckCandidateDTO `json:"candidates"`
	Unavailable []ReplacementUnavailableDTO    `json:"unavailable"`
}

// ReplacementLoaderSourceDTO is the fleet an excavator candidate comes from.
type ReplacementLoaderSourceDTO struct {
	FleetID   string `json:"fleetId"`
	FleetName string `json:"fleetName"`
	Trucks    int    `json:"trucks"`
}

// ReplacementLoaderCandidateDTO is LoaderCandidate (D:loader-replacement.ts:61).
type ReplacementLoaderCandidateDTO struct {
	UnitID        string                      `json:"unitId"`
	ModelID       string                      `json:"modelId"`
	Passes        jsjson.Object[float64]      `json:"passes"`
	CycleS        *jsjson.Num                 `json:"cycleS"`
	Status        *string                     `json:"status"`
	Location      *string                     `json:"location"`
	Group         string                      `json:"group"`
	Source        *ReplacementLoaderSourceDTO `json:"source"`
	LoadMinAfter  jsjson.Num                  `json:"loadMinAfter"`
	TargetMFAfter jsjson.Num                  `json:"targetMfAfter"`
}

// ReplacementLoaderContextDTO is `{ trucks }`.
type ReplacementLoaderContextDTO struct {
	Trucks int `json:"trucks"`
}

// ReplacementLoaderPlanDTO is LoaderReplacementPlan.
type ReplacementLoaderPlanDTO struct {
	Context     ReplacementLoaderContextDTO     `json:"context"`
	Candidates  []ReplacementLoaderCandidateDTO `json:"candidates"`
	Unavailable []ReplacementUnavailableDTO     `json:"unavailable"`
}

// ReplaceResultDTO is ReplaceResult: truck {kind, order, breakdownId}; loader {kind, breakdownId, replacementUnitId, id,
// orders, skipped}.
type ReplaceResultDTO struct {
	Kind              string                    `json:"kind" enum:"truck,loader"`
	Order             *dispatch.OrderDTO        `json:"order,omitempty"`
	BreakdownID       int64                     `json:"breakdownId"`
	ReplacementUnitID *string                   `json:"replacementUnitId,omitempty"`
	ID                *string                   `json:"id,omitempty"`
	Orders            *[]fleet.FleetOrderRefDTO `json:"orders,omitempty"`
	Skipped           *[]fleet.FleetSkippedDTO  `json:"skipped,omitempty"`
}

func statusPtr(s mining.UnitStatus) *string {
	if s == "" {
		return nil
	}
	v := string(s)
	return &v
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

func unavailableDTO(list []mining.Unavailable) []ReplacementUnavailableDTO {
	out := make([]ReplacementUnavailableDTO, len(list))
	for i, u := range list {
		out[i] = ReplacementUnavailableDTO(u)
	}
	return out
}

func truckPlanDTO(p mining.ReplacementPlan, payloads map[string]jsjson.Object[float64]) ReplacementTruckPlanDTO {
	cands := make([]ReplacementTruckCandidateDTO, len(p.Candidates))
	for i, c := range p.Candidates {
		d := ReplacementTruckCandidateDTO{
			UnitID: c.UnitID, ModelID: c.ModelID, FleetID: c.FleetID, Status: statusPtr(c.Status),
			Payloads: payloads[c.ModelID], EtaMin: numPtr(c.EtaMin), OperatorName: c.OperatorName, Location: c.Location,
			Group: c.Group, TargetMFAfter: jsjson.Num(c.TargetMFAfter),
		}
		if c.Source != nil {
			d.Source = &ReplacementTruckSourceDTO{
				FleetID: c.Source.FleetID, MFBefore: jsjson.Num(c.Source.MFBefore),
				MFAfter: jsjson.Num(c.Source.MFAfter), Short: c.Source.Short,
			}
		}
		cands[i] = d
	}
	return ReplacementTruckPlanDTO{
		Context:    ReplacementTruckContextDTO{MFWithout: jsjson.Num(p.Context.MFWithout), Enough: p.Context.Enough, TrucksWithout: p.Context.TrucksWithout},
		Candidates: cands, Unavailable: unavailableDTO(p.Unavailable),
	}
}

func loaderPlanDTO(p mining.LoaderReplacementPlan, passes map[string]jsjson.Object[float64]) ReplacementLoaderPlanDTO {
	cands := make([]ReplacementLoaderCandidateDTO, len(p.Candidates))
	for i, c := range p.Candidates {
		o := c.Option
		d := ReplacementLoaderCandidateDTO{
			UnitID: o.UnitID, ModelID: o.ModelID, Passes: passes[o.UnitID], CycleS: numPtr(o.CycleS),
			Status: statusPtr(o.Status), Location: o.Location, Group: c.Group,
			LoadMinAfter: jsjson.Num(c.LoadMinAfter), TargetMFAfter: jsjson.Num(c.TargetMFAfter),
		}
		if c.Source != nil {
			d.Source = &ReplacementLoaderSourceDTO{FleetID: c.Source.FleetID, FleetName: c.Source.FleetName, Trucks: c.Source.Trucks}
		}
		cands[i] = d
	}
	return ReplacementLoaderPlanDTO{
		Context: ReplacementLoaderContextDTO{Trucks: p.Trucks}, Candidates: cands, Unavailable: unavailableDTO(p.Unavailable),
	}
}
