package mining

import (
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Validation of the Setting fleet editor (packages/domain/src/fleet-draft.ts): one list of issues per draft, in the
// order the old code finds them. The server runs it before every save; the texts are in package fleet.

// FleetDraft is the fleet the editor asks to save. A nil pointer is the old null.
type FleetDraft struct {
	Name           string   `json:"name"`
	LoaderUnitID   *string  `json:"loaderUnitId"`
	MaterialCode   *string  `json:"materialCode"`
	DumpGeofenceID *string  `json:"dumpGeofenceId"`
	TruckIDs       []string `json:"truckIds"`
	IsActive       bool     `json:"isActive"`
}

// DraftFleet is an existing fleet as the validation sees it.
type DraftFleet struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	IsActive       bool    `json:"isActive"`
	LoaderUnitID   string  `json:"loaderUnitId"`
	LoadGeofenceID *string `json:"loadGeofenceId"`
}

// DraftLoadArea is the loading area of a loader.
type DraftLoadArea struct {
	ID       string  `json:"id"`
	NodeID   *string `json:"nodeId"`
	IsActive bool    `json:"isActive"`
}

// DraftLoader is a loader with the truck models it can load (passes per model) and its loading area.
type DraftLoader struct {
	UnitID   string             `json:"unitId"`
	Passes   map[string]float64 `json:"passes"`
	LoadArea *DraftLoadArea     `json:"loadArea"`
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
	EditingID *string         `json:"editingId"`
	Fleets    []DraftFleet    `json:"fleets"`
	Loaders   []DraftLoader   `json:"loaders"`
	Dumps     []DraftDump     `json:"dumps"`
	Materials []DraftMaterial `json:"materials"`
	Trucks    []DraftTruck    `json:"trucks"`
}

// FleetIssueField is the field of the editor an issue belongs to.
type FleetIssueField string

// Issue fields.
const (
	FieldName     FleetIssueField = "name"
	FieldLoader   FleetIssueField = "loader"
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
	IssueLoaderRequired         FleetIssueCode = "loader_required"
	IssueLoaderInUse            FleetIssueCode = "loader_in_use"
	IssueLoaderNoLoadArea       FleetIssueCode = "loader_no_load_area"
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
)

// FleetIssue is one problem of a draft. Ref (empty when the old one was undefined) and UnitIDs fill the message.
type FleetIssue struct {
	Field   FleetIssueField `json:"field"`
	Code    FleetIssueCode  `json:"code"`
	Ref     string          `json:"ref,omitempty"`
	UnitIDs []string        `json:"unitIds,omitempty"`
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

// TruckFit checks that the loader can load the truck model (passes) and that the model has a payload for the material.
func TruckFit(modelID string, payloads, passes map[string]float64, material string) TruckFitResult {
	if !(passes[modelID] > 0) {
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

// ValidateFleetDraft returns every issue of the draft in the old order: name, loader, material, dump, trucks.
func ValidateFleetDraft(d FleetDraft, ctx FleetDraftContext) []FleetIssue {
	out := []FleetIssue{}
	others := make([]DraftFleet, 0, len(ctx.Fleets))
	for _, f := range ctx.Fleets {
		if ctx.EditingID == nil || f.ID != *ctx.EditingID {
			others = append(others, f)
		}
	}
	out = append(out, nameIssues(d, others)...)
	loader, loadNode, issues := loaderIssues(d, ctx, others)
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
	if loader != nil && material != "" {
		out = append(out, truckIssues(d, ctx, loader, material)...)
	}
	if len(d.TruckIDs) > 0 && !d.IsActive {
		out = append(out, FleetIssue{Field: FieldTrucks, Code: IssueTrucksNeedActive})
	}
	return out
}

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

// loaderIssues also returns the loader found (nil when none) and the stop node of its loading area.
func loaderIssues(d FleetDraft, ctx FleetDraftContext, others []DraftFleet) (*DraftLoader, string, []FleetIssue) {
	var loader *DraftLoader
	if d.LoaderUnitID != nil && *d.LoaderUnitID != "" {
		if i := slices.IndexFunc(ctx.Loaders, func(l DraftLoader) bool { return l.UnitID == *d.LoaderUnitID }); i >= 0 {
			loader = &ctx.Loaders[i]
		}
	}
	switch {
	case loader == nil:
		return nil, "", []FleetIssue{{Field: FieldLoader, Code: IssueLoaderRequired}}
	case loader.LoadArea == nil || !loader.LoadArea.IsActive:
		return loader, "", []FleetIssue{{Field: FieldLoader, Code: IssueLoaderNoLoadArea}}
	case loader.LoadArea.NodeID == nil || *loader.LoadArea.NodeID == "":
		return loader, "", []FleetIssue{{Field: FieldLoader, Code: IssueLoadAreaNoNode, Ref: loader.LoadArea.ID}}
	}
	loadNode := *loader.LoadArea.NodeID
	if !d.IsActive {
		return loader, loadNode, nil
	}
	areaID := loader.LoadArea.ID
	busy := slices.IndexFunc(others, func(f DraftFleet) bool {
		return f.IsActive && (f.LoaderUnitID == loader.UnitID || (f.LoadGeofenceID != nil && *f.LoadGeofenceID == areaID))
	})
	if busy >= 0 {
		return loader, loadNode, []FleetIssue{{Field: FieldLoader, Code: IssueLoaderInUse, Ref: others[busy].Name}}
	}
	return loader, loadNode, nil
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

func truckIssues(d FleetDraft, ctx FleetDraftContext, loader *DraftLoader, material string) []FleetIssue {
	var incompatible, noPayload, unavail []string
	for _, id := range d.TruckIDs {
		i := slices.IndexFunc(ctx.Trucks, func(x DraftTruck) bool { return x.UnitID == id })
		if i < 0 {
			incompatible = append(incompatible, id)
			continue
		}
		t := ctx.Trucks[i]
		switch TruckFit(t.ModelID, t.Payloads, loader.Passes, material) {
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
