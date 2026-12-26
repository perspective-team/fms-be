package fleet

// "Cari pengganti excavator": a replacement excavator takes over the loader of an active fleet while the original is in
// breakdown, and gives it back after the repair. The replacement slice (Task 26) calls these two.

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

const (
	auditLoaderReplace = "fleet_loader_replace"
	auditLoaderReturn  = "fleet_loader_return"
	// loaderSwapNote is the note of the calibration while a replacement loads (stored in Indonesian).
	loaderSwapNote = "Alat muat pengganti (Cari pengganti): waktu muat dihitung ulang, rute tetap."
)

// ReplaceParams are the arguments of ReplaceFleetLoader (the old object).
type ReplaceParams struct {
	FleetID           string
	BrokenUnitID      string
	ReplacementUnitID string
	BreakdownID       int64
	// DonorFleetID is the active fleet the replacement comes from; nil is a free excavator.
	DonorFleetID *string
	Actor        string
}

func replaceAlready(ctx context.Context, name string) error {
	return apperr.New(apperr.CodeReplaceAlready, i18n.Tr(ctx, "Alat muat {0} sudah diganti atau fleet berubah. Muat ulang panel.", name), nil)
}

// ReplaceFleetLoader is replaceFleetLoader. The replacement takes the loader of the active fleet: the loading area of the
// fleet follows it (its own loading areas are set free for now), the loading time is calculated again, the donor fleet
// (if any) is switched off and its trucks get an order to no fleet. One transaction with a lock on the fleet; the worker,
// the simulator and the screens hear about it like after any Setting fleet save.
func (s *Service) ReplaceFleetLoader(ctx context.Context, p ReplaceParams) (FleetSaveResultDTO, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	cur := d.fleet(p.FleetID)
	loader, ok, err := loaderSpecs(ctx, s.db, p.ReplacementUnitID)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	if cur == nil || !ok {
		return FleetSaveResultDTO{}, apperr.NotFound(ctx, "Fleet")
	}
	donor := d.donor(p.DonorFleetID)
	specs, err := modelSpecsByID(ctx, s.db)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	cal := cur.calibration()
	calibration, err := calibrationJSON(mining.LoaderSwapCalibration(cal,
		mining.LoaderSwap{
			Passes:       valueOr(loader.Passes, cal.TruckModel, cal.PassesPerTruck),
			LoaderCycleS: ptrOr(loader.CycleS, defaultLoaderCycleS),
		},
		mining.SwapParams{
			PlanParams: mining.PlanParams{
				Trucks: float64(len(cur.TruckIDs)), Payload: d.byModel[cal.TruckModel][cur.MaterialCode],
				TruckWorkingLph: specs[cal.TruckModel].workingLph(), LoaderWorkingLph: loader.workingLph(),
			},
			Note: loaderSwapNote,
		}))
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	area := areaOf(cur)
	at := siteclock.Now(ctx, s.rdb)
	var freed []string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		freed, err = s.swapLoader(ctx, tx, p, cur, donor, area, calibration, at)
		return err
	})
	if err != nil {
		if dispatch.IsUniqueViolation(err, "loader_replacement_open_breakdown_key", "loader_replacement_open_fleet_key") {
			return FleetSaveResultDTO{}, replaceAlready(ctx, cur.Name)
		}
		return FleetSaveResultDTO{}, mapUnique(ctx, err, cur.Name, p.ReplacementUnitID)
	}
	var donorMoves []truckMove
	if donor != nil {
		if err := s.announce(ctx, donor.ID, false, p.Actor, at, []string{p.ReplacementUnitID}, nil); err != nil {
			return FleetSaveResultDTO{}, err
		}
		for _, u := range donor.TruckIDs {
			donorMoves = append(donorMoves, truckMove{unitID: u})
		}
	}
	if err := s.announce(ctx, cur.ID, true, p.Actor, at, []string{p.BrokenUnitID, p.ReplacementUnitID}, area); err != nil {
		return FleetSaveResultDTO{}, err
	}
	for _, g := range freed {
		if err := s.publishSite(ctx, siteKindGeofence, g, ""); err != nil {
			return FleetSaveResultDTO{}, err
		}
	}
	res := s.moveTrucks(ctx, donorMoves, p.Actor)
	res.ID = cur.ID
	return res, nil
}

// swapLoader is the transaction of ReplaceFleetLoader; it returns the loading areas it set free.
func (s *Service) swapLoader(ctx context.Context, tx pgx.Tx, p ReplaceParams, cur, donor *fleetRow, area *string, calibration json.RawMessage, at time.Time) ([]string, error) {
	loaderNow, active, found, err := lockFleetLoader(ctx, tx, cur.ID)
	if err != nil {
		return nil, err
	}
	if !found || !active || !eqStr(loaderNow, &p.BrokenUnitID) {
		return nil, replaceAlready(ctx, cur.Name)
	}
	freed, err := loadAreasOf(ctx, tx, p.ReplacementUnitID, area)
	if err != nil {
		return nil, err
	}
	if err := setAreaLoader(ctx, tx, freed, nil, at); err != nil {
		return nil, err
	}
	// the donor fleet first: the unique index "one excavator per active fleet"
	if donor != nil {
		off := false
		if err := updateFleet(ctx, tx, donor.ID, fleetPatch{IsActive: &off, Actor: p.Actor, At: at}); err != nil {
			return nil, err
		}
	}
	if area != nil {
		if err := setAreaLoader(ctx, tx, []string{*area}, &p.ReplacementUnitID, at); err != nil {
			return nil, err
		}
	}
	if err := updateFleet(ctx, tx, cur.ID, fleetPatch{LoaderUnitID: &p.ReplacementUnitID, Calibration: calibration, Actor: p.Actor, At: at}); err != nil {
		return nil, err
	}
	var donorID *string
	if donor != nil {
		donorID = &donor.ID
	}
	_, err = insertLoaderReplacement(ctx, tx, replacementRow{
		BreakdownID: p.BreakdownID, FleetID: cur.ID, BrokenUnitID: p.BrokenUnitID, ReplacementUnitID: p.ReplacementUnitID,
		DonorFleetID: donorID, FreedAreaIDs: nonNil(freed), PrevCalibration: cur.CalibrationRaw, Actor: p.Actor, At: at,
	})
	if err != nil {
		return nil, err
	}
	err = audit(ctx, tx, p.Actor, auditLoaderReplace, cur.ID, struct {
		BreakdownID  int64    `json:"breakdownId"`
		Broken       string   `json:"broken"`
		Replacement  string   `json:"replacement"`
		DonorFleetID *string  `json:"donorFleetId"`
		FreedAreaIDs []string `json:"freedAreaIds"`
	}{p.BreakdownID, p.BrokenUnitID, p.ReplacementUnitID, donorID, nonNil(freed)})
	return freed, err
}

// donor is the donor fleet of a replacement; nil for a free excavator or an unknown id.
func (d *editorData) donor(id *string) *fleetRow {
	if id == nil {
		return nil
	}
	return d.fleet(*id)
}

// areaOf is the fleet's front as the old `if (area)` saw it: nil for an empty id.
func areaOf(f *fleetRow) *string {
	if f.LoadGeofenceID == "" {
		return nil
	}
	return &f.LoadGeofenceID
}

func valueOr(o jsjson.Object[float64], key string, def float64) float64 {
	if v, ok := o.Get(key); ok {
		return v
	}
	return def
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ReturnParams are the arguments of ReturnFleetLoader (the old object). PrevCalibration is the calibration saved by
// ReplaceFleetLoader (`loader_replacement.prev_calibration`).
type ReturnParams struct {
	ReplacementID     int64
	FleetID           string
	BrokenUnitID      string
	ReplacementUnitID string
	FreedAreaIDs      []string
	PrevCalibration   json.RawMessage
	Actor             string
}

func replaceReturnChanged(ctx context.Context, msg string, args ...any) error {
	return apperr.New(apperr.CodeReplaceReturnChanged, i18n.Tr(ctx, msg, args...), nil)
}

// ReturnFleetLoader is returnFleetLoader: the exact reverse of ReplaceFleetLoader (loader, loading area and the old
// calibration). The donor fleet of the replacement stays off (the dispatcher switches it on again from the board).
func (s *Service) ReturnFleetLoader(ctx context.Context, p ReturnParams) (FleetIDDTO, error) {
	rows, err := fleetRows(ctx, s.db)
	if err != nil {
		return FleetIDDTO{}, err
	}
	var cur *fleetRow
	for i := range rows {
		if rows[i].ID == p.FleetID {
			cur = &rows[i]
		}
	}
	if cur == nil {
		return FleetIDDTO{}, apperr.NotFound(ctx, "Fleet")
	}
	area := areaOf(cur)
	at := siteclock.Now(ctx, s.rdb)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return s.unswapLoader(ctx, tx, p, cur, area, at) })
	if err != nil {
		return FleetIDDTO{}, mapUnique(ctx, err, cur.Name, p.BrokenUnitID)
	}
	if err := s.announce(ctx, cur.ID, cur.IsActive, p.Actor, at, []string{p.BrokenUnitID, p.ReplacementUnitID}, area); err != nil {
		return FleetIDDTO{}, err
	}
	for _, g := range p.FreedAreaIDs {
		if err := s.publishSite(ctx, siteKindGeofence, g, ""); err != nil {
			return FleetIDDTO{}, err
		}
	}
	return FleetIDDTO{ID: cur.ID}, nil
}

// unswapLoader is the transaction of ReturnFleetLoader.
func (s *Service) unswapLoader(ctx context.Context, tx pgx.Tx, p ReturnParams, cur *fleetRow, area *string, at time.Time) error {
	loaderNow, _, found, err := lockFleetLoader(ctx, tx, cur.ID)
	if err != nil {
		return err
	}
	if !found || !eqStr(loaderNow, &p.ReplacementUnitID) {
		return replaceReturnChanged(ctx,
			"Alat muat {0} sudah diubah lewat Setting fleet, jadi {1} tidak dikembalikan otomatis. Atur dari Setting fleet.", cur.Name, p.BrokenUnitID)
	}
	closed, err := closeLoaderReplacement(ctx, tx, p.ReplacementID, p.Actor, at)
	if err != nil {
		return err
	}
	if !closed {
		return replaceReturnChanged(ctx, "{0} sudah dikembalikan. Muat ulang papan.", p.BrokenUnitID)
	}
	if area != nil {
		if err := setAreaLoader(ctx, tx, []string{*area}, &p.BrokenUnitID, at); err != nil {
			return err
		}
	}
	if err := setAreaLoader(ctx, tx, p.FreedAreaIDs, &p.ReplacementUnitID, at); err != nil {
		return err
	}
	err = updateFleet(ctx, tx, cur.ID, fleetPatch{LoaderUnitID: &p.BrokenUnitID, Calibration: p.PrevCalibration, Actor: p.Actor, At: at})
	if err != nil {
		return err
	}
	return audit(ctx, tx, p.Actor, auditLoaderReturn, cur.ID, struct {
		Broken      string `json:"broken"`
		Replacement string `json:"replacement"`
	}{p.BrokenUnitID, p.ReplacementUnitID})
}
