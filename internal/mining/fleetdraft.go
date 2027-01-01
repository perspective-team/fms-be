package mining

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Validation of the Setting fleet editor (packages/domain/src/fleet-draft.ts): one list of issues per draft, in the
// order the old code finds them. The server runs it before every save; the texts are in package fleet.

// FleetDraft is the fleet the editor asks to save. A nil pointer is the old null. The key of a fleet is its loading
// front (geofence), not an excavator, since 9 Dec 2026.
type FleetDraft struct {
	Name           string   `json:"name"`
	LoadGeofenceID *string  `json:"loadGeofenceId"`
	MaterialCode   *string  `json:"materialCode"`
	DumpGeofenceID *string  `json:"dumpGeofenceId"`
	TruckIDs       []string `json:"truckIds"`
	IsActive       bool     `json:"isActive"`
	// HaulGroup is the hauling report group ("internal", "external"), nil on a site that does not split.
	HaulGroup *string `json:"haulGroup,omitempty"`
}

// FleetMove is a fleet order not in force yet; a nil FleetID takes the truck out of its fleet.
type FleetMove struct {
	UnitID  string  `json:"unitId"`
	FleetID *string `json:"fleetId"`
}

// DraftFleet is an existing fleet as the validation sees it.
type DraftFleet struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	IsActive       bool   `json:"isActive"`
	LoadGeofenceID string `json:"loadGeofenceId"`
}

// DraftFront is a loading front (geofence of type loading).
type DraftFront struct {
	ID       string  `json:"id"`
	NodeID   *string `json:"nodeId"`
	IsActive bool    `json:"isActive"`
}

// DraftDump is a dumping area.
type DraftDump struct {
	ID           string  `json:"id"`
	NodeID       *string `json:"nodeId"`
	MaterialCode *string `json:"materialCode"`
	IsActive     bool    `json:"isActive"`
}

// DraftMaterial is a material and whether it is active.
type DraftMaterial struct {
	Code     string `json:"code"`
	IsActive bool   `json:"isActive"`
}

// DraftTruck is a truck with its model, fleet, live status ("" is the old null) and payload per material.
type DraftTruck struct {
	UnitID   string             `json:"unitId"`
	ModelID  string             `json:"modelId"`
	FleetID  *string            `json:"fleetId"`
	Status   UnitStatus         `json:"status"`
	Payloads map[string]float64 `json:"payloads"`
}

// FleetDraftContext is what the draft is checked against.
type FleetDraftContext struct {
	EditingID *string `json:"editingId"`
	// MaxTrucks is the most trucks one fleet may have (Pengaturan, developer).
	MaxTrucks int             `json:"maxTrucks"`
	Moves     []FleetMove     `json:"moves"`
	Fleets    []DraftFleet    `json:"fleets"`
	Fronts    []DraftFront    `json:"fronts"`
	Dumps     []DraftDump     `json:"dumps"`
	Materials []DraftMaterial `json:"materials"`
	Trucks    []DraftTruck    `json:"trucks"`
}

// FleetIssueField is the field of the editor an issue belongs to.
type FleetIssueField string

// Issue fields.
const (
	FieldName     FleetIssueField = "name"
	FieldFront    FleetIssueField = "front"
	FieldMaterial FleetIssueField = "material"
	FieldDump     FleetIssueField = "dump"
	FieldTrucks   FleetIssueField = "trucks"
)

// FleetIssueCode says what is wrong.
type FleetIssueCode string

// Issue codes.
const (
	IssueNameRequired           FleetIssueCode = "name_required"
	IssueNameTaken              FleetIssueCode = "name_taken"
	IssueFrontRequired          FleetIssueCode = "front_required"
	IssueFrontInUse             FleetIssueCode = "front_in_use"
	IssueFrontInactive          FleetIssueCode = "front_inactive"
	IssueLoadAreaNoNode         FleetIssueCode = "load_area_no_node"
	IssueMaterialRequired       FleetIssueCode = "material_required"
	IssueMaterialInactive       FleetIssueCode = "material_inactive"
	IssueDumpRequired           FleetIssueCode = "dump_required"
	IssueDumpInactive           FleetIssueCode = "dump_inactive"
	IssueDumpNoNode             FleetIssueCode = "dump_no_node"
	IssueDumpMaterialMismatch   FleetIssueCode = "dump_material_mismatch"
	IssueDumpSameAsLoad         FleetIssueCode = "dump_same_as_load"
	IssueTruckModelIncompatible FleetIssueCode = "truck_model_incompatible"
	IssueTruckNoPayload         FleetIssueCode = "truck_no_payload"
	IssueTruckUnavailable       FleetIssueCode = "truck_unavailable"
	IssueTrucksNeedActive       FleetIssueCode = "trucks_need_active"
	IssueTooManyTrucks          FleetIssueCode = "too_many_trucks"
)

// FleetIssue is one problem of a draft. Ref (empty when the old one was undefined) and UnitIDs fill the message;
// an empty non-nil UnitIDs is sent as [] (too_many_trucks without a truck on its way), nil is left out.
type FleetIssue struct {
	Field   FleetIssueField `json:"field"`
	Code    FleetIssueCode  `json:"code"`
	Ref     string          `json:"ref,omitempty"`
	UnitIDs []string        `json:"unitIds,omitzero"`
}

// minFleetName is the shortest fleet name (UTF-16 units, like `name.length`).
const minFleetName = 3

// TruckFitResult is what TruckFit says about a truck.
type TruckFitResult string

// Results of TruckFit.
const (
	TruckFitOK                TruckFitResult = "ok"
	TruckFitModelIncompatible TruckFitResult = "model_incompatible"
	TruckFitNoPayload         TruckFitResult = "no_payload"
)

// TruckFit checks that the model has a payload for the material. passes non-nil also checks that a loader can load
// the model (the old Cari pengganti excavator flow); nil is a fleet keyed on a front, any model.
func TruckFit(modelID string, payloads, passes map[string]float64, material string) TruckFitResult {
	if passes != nil && !(passes[modelID] > 0) {
		return TruckFitModelIncompatible
	}
	if !(payloads[material] > 0) {
		return TruckFitNoPayload
	}
	return TruckFitOK
}

// NormName is `s.trim().toLowerCase()`.
// shortcut: strings.ToLower is simple case mapping; JS also does full mapping ("İ" gives two characters). Fleet names
// are plain text; upgrade with x/text/cases if one with such a letter must match another.
func NormName(s string) string { return strings.ToLower(jsstr.Trim(s)) }

// unavailable is UNAVAILABLE_STATUSES: a truck in these statuses cannot join a fleet.
func unavailable(s UnitStatus) bool {
	return s == StatusBreakdown || s == StatusOffline || s == StatusMaintenance
}

// ValidateFleetDraft returns every issue of the draft in the old order: name, front, material, dump, trucks.
func ValidateFleetDraft(d FleetDraft, ctx FleetDraftContext) []FleetIssue {
	out := []FleetIssue{}
	others := make([]DraftFleet, 0, len(ctx.Fleets))
	for _, f := range ctx.Fleets {
		if ctx.EditingID == nil || f.ID != *ctx.EditingID {
			others = append(others, f)
		}
	}
	out = append(out, nameIssues(d, others)...)
	loadNode, issues := frontIssues(d, ctx, others)
	out = append(out, issues...)
	material := ""
	if d.MaterialCode != nil {
		material = *d.MaterialCode
	}
	switch {
	case material == "":
		out = append(out, FleetIssue{Field: FieldMaterial, Code: IssueMaterialRequired})
	case !slices.ContainsFunc(ctx.Materials, func(m DraftMaterial) bool { return m.Code == material && m.IsActive }):
		out = append(out, FleetIssue{Field: FieldMaterial, Code: IssueMaterialInactive, Ref: material})
	}
	out = append(out, dumpIssues(d, ctx, material, loadNode)...)
	if material != "" {
		out = append(out, truckIssues(d, ctx, material)...)
	}
	if waiting, over := FleetOverLimit(ctx.EditingID, trucksOf(ctx), d.TruckIDs, ctx.Moves, ctx.MaxTrucks); over {
		out = append(out, FleetIssue{Field: FieldTrucks, Code: IssueTooManyTrucks, Ref: strconv.Itoa(ctx.MaxTrucks), UnitIDs: waiting})
	}
	if len(d.TruckIDs) > 0 && !d.IsActive {
		out = append(out, FleetIssue{Field: FieldTrucks, Code: IssueTrucksNeedActive})
	}
	return out
}

// trucksOf is the trucks now in the edited fleet.
func trucksOf(ctx FleetDraftContext) []string {
	var out []string
	for _, t := range ctx.Trucks {
		if t.FleetID != nil && *t.FleetID != "" && ctx.EditingID != nil && *t.FleetID == *ctx.EditingID {
			out = append(out, t.UnitID)
		}
	}
	return out
}

// FleetOverLimit is the only count of the trucks per fleet (editor, server, import, activation). asked is the wanted
// content of the fleet. Each truck counts once, in the fleet it goes to: one on its way here counts, one on its way
// out does not. The limit may be lowered under the content of a fleet: that stays allowed as long as no truck is
// added. over says the limit is passed; waiting (never nil then) is the trucks outside asked on their way here.
func FleetOverLimit(fleetID *string, inFleet, asked []string, moves []FleetMove, limit int) (waiting []string, over bool) {
	here, askedSet := setOf(inFleet), setOf(asked)
	coming, leaving := map[string]bool{}, map[string]bool{}
	waiting = []string{}
	for _, m := range moves {
		if !sameID(m.FleetID, fleetID) {
			leaving[m.UnitID] = true
			continue
		}
		if fleetID == nil || *fleetID == "" || coming[m.UnitID] {
			continue
		}
		coming[m.UnitID] = true
		if !here[m.UnitID] && !askedSet[m.UnitID] {
			waiting = append(waiting, m.UnitID)
		}
	}
	staying, adds := 0, false
	for id := range askedSet {
		if here[id] && leaving[id] {
			continue
		}
		staying++
		adds = adds || (!here[id] && !coming[id])
	}
	if !adds || staying+len(waiting) <= limit {
		return nil, false
	}
	return waiting, true
}

func setOf(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func sameID(a, b *string) bool { return a == b || (a != nil && b != nil && *a == *b) }

func nameIssues(d FleetDraft, others []DraftFleet) []FleetIssue {
	name := jsstr.Trim(d.Name)
	if len(utf16.Encode([]rune(name))) < minFleetName {
		return []FleetIssue{{Field: FieldName, Code: IssueNameRequired}}
	}
	if i := slices.IndexFunc(others, func(f DraftFleet) bool { return NormName(f.Name) == NormName(name) }); i >= 0 {
		return []FleetIssue{{Field: FieldName, Code: IssueNameTaken, Ref: others[i].Name}}
	}
	return nil
}

// frontIssues also returns the stop node of the front ("" when there is no usable one).
func frontIssues(d FleetDraft, ctx FleetDraftContext, others []DraftFleet) (string, []FleetIssue) {
	var front *DraftFront
	// the old `d.loadGeofenceId ? find : undefined`: an empty id finds nothing
	if d.LoadGeofenceID != nil && *d.LoadGeofenceID != "" {
		if i := slices.IndexFunc(ctx.Fronts, func(f DraftFront) bool { return f.ID == *d.LoadGeofenceID }); i >= 0 {
			front = &ctx.Fronts[i]
		}
	}
	switch {
	case front == nil:
		return "", []FleetIssue{{Field: FieldFront, Code: IssueFrontRequired}}
	case !front.IsActive:
		return "", []FleetIssue{{Field: FieldFront, Code: IssueFrontInactive, Ref: front.ID}}
	case front.NodeID == nil || *front.NodeID == "":
		return "", []FleetIssue{{Field: FieldFront, Code: IssueLoadAreaNoNode, Ref: front.ID}}
	}
	loadNode := *front.NodeID
	if !d.IsActive {
		return loadNode, nil
	}
	busy := slices.IndexFunc(others, func(f DraftFleet) bool { return f.IsActive && f.LoadGeofenceID == front.ID })
	if busy >= 0 {
		return loadNode, []FleetIssue{{Field: FieldFront, Code: IssueFrontInUse, Ref: others[busy].Name}}
	}
	return loadNode, nil
}

func dumpIssues(d FleetDraft, ctx FleetDraftContext, material, loadNode string) []FleetIssue {
	var dump *DraftDump
	if d.DumpGeofenceID != nil && *d.DumpGeofenceID != "" {
		if i := slices.IndexFunc(ctx.Dumps, func(x DraftDump) bool { return x.ID == *d.DumpGeofenceID }); i >= 0 {
			dump = &ctx.Dumps[i]
		}
	}
	switch {
	case dump == nil:
		return []FleetIssue{{Field: FieldDump, Code: IssueDumpRequired}}
	case !dump.IsActive:
		return []FleetIssue{{Field: FieldDump, Code: IssueDumpInactive, Ref: dump.ID}}
	case dump.NodeID == nil || *dump.NodeID == "":
		return []FleetIssue{{Field: FieldDump, Code: IssueDumpNoNode, Ref: dump.ID}}
	case material != "" && dump.MaterialCode != nil && *dump.MaterialCode != "" && *dump.MaterialCode != material:
		return []FleetIssue{{Field: FieldDump, Code: IssueDumpMaterialMismatch, Ref: *dump.MaterialCode}}
	case loadNode != "" && *dump.NodeID == loadNode:
		return []FleetIssue{{Field: FieldDump, Code: IssueDumpSameAsLoad}}
	}
	return nil
}

func truckIssues(d FleetDraft, ctx FleetDraftContext, material string) []FleetIssue {
	var incompatible, noPayload, unavail []string
	for _, id := range d.TruckIDs {
		i := slices.IndexFunc(ctx.Trucks, func(x DraftTruck) bool { return x.UnitID == id })
		if i < 0 {
			incompatible = append(incompatible, id)
			continue
		}
		t := ctx.Trucks[i]
		switch TruckFit(t.ModelID, t.Payloads, nil, material) {
		case TruckFitModelIncompatible:
			incompatible = append(incompatible, id)
		case TruckFitNoPayload:
			noPayload = append(noPayload, id)
		case TruckFitOK:
			inOwnFleet := ctx.EditingID != nil && t.FleetID != nil && *t.FleetID == *ctx.EditingID
			if !inOwnFleet && t.Status != "" && unavailable(t.Status) {
				unavail = append(unavail, id)
			}
		}
	}
	var out []FleetIssue
	for _, x := range []struct {
		ids  []string
		code FleetIssueCode
	}{{incompatible, IssueTruckModelIncompatible}, {noPayload, IssueTruckNoPayload}, {unavail, IssueTruckUnavailable}} {
		if len(x.ids) > 0 {
			out = append(out, FleetIssue{Field: FieldTrucks, Code: x.code, UnitIDs: x.ids})
		}
	}
	return out
}
