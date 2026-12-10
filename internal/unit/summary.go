package unit

import (
	"context"
	"time"

	"github.com/perspective-team/fms-be/internal/report"
)

// summarySource is what unitsShiftSummary reads besides the hour meters; a part the role may not see stays empty.
type summarySource struct {
	trucks  []report.UnitCycleRow
	loaders []report.ExcavatorRow
	fuel    []report.FuelUnitRow
	mats    []report.Material
}

// loadSummary reads the production (trucks, loaders, materials) with the production key and the fuel with the fuel key.
func (s *Service) loadSummary(ctx context.Context, from, to time.Time, can Access) (src summarySource, err error) {
	if can.Production {
		if src.trucks, err = s.reports.CyclesByUnit(ctx, from, to); err != nil {
			return src, err
		}
		if src.loaders, err = s.reports.ExcavatorProductivity(ctx, from, to); err != nil {
			return src, err
		}
		if src.mats, err = s.reports.Materials(ctx); err != nil {
			return src, err
		}
	}
	if can.Fuel {
		src.fuel, err = s.reports.FuelByUnit(ctx, from, to)
	}
	return src, err
}

type produced struct {
	volume float64
	code   string
}

// Summary is unitsShiftSummary: one row per active unit. A truck has the volume of its own cycles, an excavator the
// volume of the cycles it loaded. Without the production key the volume and the unit are null, without the fuel key the
// liters are.
func (s *Service) Summary(ctx context.Context, from, to time.Time, can Access) ([]UnitSummaryRowDTO, error) {
	hm, err := s.repo.LastHm(ctx, nil)
	if err != nil {
		return nil, err
	}
	src, err := s.loadSummary(ctx, from, to, can)
	if err != nil {
		return nil, err
	}
	unitOf := make(map[string]string, len(src.mats))
	for _, m := range src.mats {
		unitOf[m.Code] = m.Unit
	}
	prod := map[string]produced{}
	for _, t := range src.trucks {
		prod[t.UnitID] = produced{t.Volume, t.MaterialCode}
	}
	for _, l := range src.loaders { // a loader is rated by what it loaded
		prod[l.LoaderUnitID] = produced{l.Volume, l.MaterialCode}
	}
	used := make(map[string]float64, len(src.fuel))
	for _, f := range src.fuel {
		used[f.UnitID] = f.UsedL
	}
	out := make([]UnitSummaryRowDTO, len(hm))
	for i, h := range hm {
		row := UnitSummaryRowDTO{UnitID: h.UnitID, HmLast: num(h.Hm)}
		if can.Production {
			p := prod[h.UnitID]
			row.Volume = ptr(num(p.volume)) // a unit without cycles has 0
			if u, ok := unitOf[p.code]; ok {
				row.MaterialUnit = &u
			}
		}
		if can.Fuel {
			row.FuelUsedL = ptr(num(used[h.UnitID]))
		}
		out[i] = row
	}
	return out, nil
}
