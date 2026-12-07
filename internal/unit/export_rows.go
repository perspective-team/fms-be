package unit

import (
	"context"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
)

// exportSources is what buildExportRows reads: the units, the live snapshot, the shift summary and the names, each by id.
type exportSources struct {
	master       map[string]ListRow
	live         map[string]liveUnit
	summary      map[string]UnitSummaryRowDTO
	operatorName map[string]string
	reasonName   map[string]string
	can          Access
}

func newExportSources(master []ListRow, live []liveUnit, summary []UnitSummaryRowDTO, operatorName, reasonName map[string]string, can Access) exportSources {
	src := exportSources{
		master:       make(map[string]ListRow, len(master)),
		live:         make(map[string]liveUnit, len(live)),
		summary:      make(map[string]UnitSummaryRowDTO, len(summary)),
		operatorName: operatorName, reasonName: reasonName, can: can,
	}
	for _, u := range master {
		src.master[u.ID] = u
	}
	for _, u := range live {
		src.live[u.ID] = u
	}
	for _, s := range summary {
		src.summary[s.UnitID] = s
	}
	return src
}

// exportRows is buildExportRows: the order follows ids, an unknown id is skipped.
func exportRows(ctx context.Context, ids []string, src exportSources) []map[string]any {
	rows := []map[string]any{}
	for _, id := range ids {
		if m, ok := src.master[id]; ok {
			rows = append(rows, src.row(ctx, id, m))
		}
	}
	return rows
}

// row is one Excel row. A column the role may not see has no key at all (the column is not in the file either).
func (src exportSources) row(ctx context.Context, id string, m ListRow) map[string]any {
	l, hasLive := src.live[id]
	s, hasSummary := src.summary[id]
	row := map[string]any{"unit": id, "model": m.Brand + " " + m.Model, "status": nil, "reason": nil, "operator": nil, "fleet": nil, "rit": nil, "hm": nil}
	st := "offline"
	if hasLive {
		st = l.St
	}
	if label, known := statusLabel[st]; known {
		row["status"] = i18n.Tr(ctx, label)
	}
	if hasLive {
		src.liveColumns(row, l, m)
	}
	if m.FleetID != nil {
		row["fleet"] = *m.FleetID
	}
	switch { // l?.hm ?? s?.hmLast ?? null
	case hasLive && l.Hm != nil:
		row["hm"] = *l.Hm
	case hasSummary:
		row["hm"] = float64(s.HmLast)
	}
	if hasSummary {
		src.summaryColumns(row, s)
	} else {
		src.emptySummaryColumns(row)
	}
	return row
}

// summaryColumns fills the volume, the unit of the material and the liters of the shift summary.
func (src exportSources) summaryColumns(row map[string]any, s UnitSummaryRowDTO) {
	src.emptySummaryColumns(row)
	if src.can.Production && s.Volume != nil {
		row["volume"] = float64(*s.Volume)
	}
	if src.can.Production && s.MaterialUnit != nil {
		row["materialUnit"] = *s.MaterialUnit
	}
	if src.can.Fuel && s.FuelUsedL != nil {
		row["fuelUsedL"] = float64(*s.FuelUsedL)
	}
}

// emptySummaryColumns sets the columns the role may see to null (a unit that has no summary row).
func (src exportSources) emptySummaryColumns(row map[string]any) {
	if src.can.Production {
		row["volume"], row["materialUnit"] = nil, nil
	}
	if src.can.Fuel {
		row["fuelUsedL"] = nil
	}
}

// liveColumns fills the reason, the operator and the ritase from the live snapshot.
func (src exportSources) liveColumns(row map[string]any, l liveUnit, m ListRow) {
	name, known := "", false
	if l.Rs != nil && *l.Rs != "" {
		name, known = src.reasonName[*l.Rs]
	}
	row["reason"] = reasonText(l.Rs, name, known)
	if l.LoggedIn && l.OperatorID != nil && *l.OperatorID != "" {
		row["operator"] = *l.OperatorID
		if n, ok := src.operatorName[*l.OperatorID]; ok {
			row["operator"] = n
		}
	}
	if !mining.IsLoader(m.Cls) && l.Rit != nil {
		row["rit"] = *l.Rit
	}
}
