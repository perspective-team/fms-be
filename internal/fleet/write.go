package fleet

// The writes of Setting fleet (M:fleets/fleets.service.ts): create, update, delete, and the announcements after a save.
// Every write is one transaction like the old `db.begin`; the announcements and the orders to the trucks run after the
// commit (the old code awaited them after `begin` returned).

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Names written to Redis and stored.
const (
	opsFleetChanged  = "fleet_changed"
	simFleetsChanged = "fleets_changed"
	uiSiteChanged    = "site_changed"
	siteKindFleets   = "fleets"
	siteKindGeofence = "geofence"
	auditCreate      = "fleet_create"
	auditUpdate      = "fleet_update"
	auditDelete      = "fleet_delete"
	routeKindHaul    = "haul"
	routeKindReturn  = "return"
	sourceExcel      = "excel"
)

// simFleetsChangedCmd is `{cmd:'fleets_changed'}` of simCommandSchema (S:events.ts): the simulator reloads the fleets.
type simFleetsChangedCmd struct {
	Cmd string `json:"cmd"`
}

// siteChanged is the data of the UI event `site_changed` (S:ui-events.ts).
type siteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// announce tells the worker (ops), the simulator (reload from the DB) and every screen and loader tablet about a saved
// fleet; area (when set) tells the screens that the loading area changed too. The publishes keep the old order.
func (s *Service) announce(ctx context.Context, id string, active bool, actor string, at time.Time, loaders []string, area *string) error {
	err := unitops.PublishOps(ctx, s.rdb, realtime.OpsFleetChanged{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsFleetChanged}, FleetID: id, Active: active,
	})
	if err != nil {
		return fmt.Errorf("fleet: fleet_changed %s: %w", id, err)
	}
	if err := unitops.SendSim(ctx, s.rdb, simFleetsChangedCmd{Cmd: simFleetsChanged}); err != nil {
		return fmt.Errorf("fleet: cmd:sim fleets_changed: %w", err)
	}
	if err := s.publishSite(ctx, siteKindFleets, id, ""); err != nil {
		return err
	}
	for _, l := range uniq(loaders) {
		if err := s.publishSite(ctx, siteKindFleets, id, l); err != nil {
			return err
		}
	}
	if area != nil {
		return s.publishSite(ctx, siteKindGeofence, *area, "")
	}
	return nil
}

// publishSite is publishUi({type:'site_changed', data:{kind, id}}, unitID); unitID "" is the screens only.
func (s *Service) publishSite(ctx context.Context, kind, id, unitID string) error {
	ev := realtime.Event{Type: uiSiteChanged, Data: siteChanged{Kind: kind, ID: id}}
	if err := realtime.Publish(ctx, s.rdb, ev, unitID); err != nil {
		return fmt.Errorf("fleet: site_changed %s %s: %w", kind, id, err)
	}
	return nil
}

// mapUnique turns the unique index errors of a fleet write into the old 409s; any other error is returned as it is.
func mapUnique(ctx context.Context, err error, name, front string) error {
	switch {
	case dispatch.IsUniqueViolation(err, "fleet_name_key"):
		return apperr.New(apperr.CodeFleetNameTaken, i18n.Tr(ctx, "Nama {0} sudah dipakai fleet lain. Pakai nama lain.", name), err)
	case dispatch.IsUniqueViolation(err, "fleet_active_loader_key", "fleet_active_load_area_key"):
		return apperr.New(apperr.CodeFleetFrontInUse, i18n.Tr(ctx,
			"{0} baru saja dipakai fleet aktif lain. Muat ulang lalu pilih front lain.", front), err)
	}
	return err
}

// routeWriteOf is routeWrite of the old service. The route name is stored in Indonesian (the pattern of the seed routes).
func routeWriteOf(id, kind, fleetID, name string, r *road.Between) routeWrite {
	label := fleetID + " angkut (" + name + ")"
	if kind == routeKindReturn {
		label = fleetID + " kembali (" + name + ")"
	}
	edges := make([]edgeJSON, len(r.Edges))
	for i, e := range r.Edges {
		edges[i] = edgeJSON{Edge: e.Edge, Dir: string(e.Dir)}
	}
	return routeWrite{
		ID: id, Name: label, Kind: kind, FleetID: fleetID, FromNode: r.NodeIDs[0], ToNode: r.NodeIDs[len(r.NodeIDs)-1],
		NodeIDs: r.NodeIDs, Edges: edges, LengthM: r.LengthM, Coordinates: r.Coordinates,
	}
}

// ------------------------------------------------------------------ create

// createPlan is a new fleet that passed the checks: routes and calibration ready to write (the old CreatePlan). The
// Excel import builds it too.
type createPlan struct {
	input           DraftInput
	plan            *plan
	areaID          string
	materialChanged bool
	calibration     mining.FleetCalibration
}

func (s *Service) planCreate(ctx context.Context, d *editorData, in DraftInput) (*createPlan, error) {
	pl, err := s.computePlan(ctx, d, planInput{in.LoadGeofenceID, in.MaterialCode, in.DumpGeofenceID, in.TruckIDs}, nil)
	if err != nil {
		return nil, err
	}
	front := d.front(in.LoadGeofenceID)
	if front == nil {
		return nil, noRoute(ctx) // computePlan already refused it; kept so a caller that skipped the checks cannot panic
	}
	return &createPlan{
		input: in, plan: pl, areaID: front.ID, materialChanged: !eqStr(front.MaterialCode, &in.MaterialCode),
		calibration: mining.ToCalibration(pl.base, pl.figures, mining.CalibrationMeta{
			TruckModel: pl.truckModel, UnitLabel: pl.unit, Note: calibrationNote,
		}),
	}, nil
}

// createAudit is `{ ...input, ...audit }` of the old insertCreate.
type createAudit struct {
	DraftInput
	Source string `json:"source,omitempty"`
}

// insertCreate writes a new fleet in the caller's transaction: the next code, its two routes, the fleet, the material of
// the loading area, the audit row.
func insertCreate(ctx context.Context, tx pgx.Tx, c *createPlan, actor string, at time.Time, source string) (string, error) {
	in := c.input
	id, err := nextFleetID(ctx, tx)
	if err != nil {
		return "", err
	}
	haul, ret := routeWriteOf(haulRouteID(id), routeKindHaul, id, in.Name, c.plan.haulWrite), routeWriteOf(returnRouteID(id), routeKindReturn, id, in.Name, c.plan.retWrite)
	if err := upsertFleetRoute(ctx, tx, haul, actor); err != nil {
		return "", err
	}
	if err := upsertFleetRoute(ctx, tx, ret, actor); err != nil {
		return "", err
	}
	err = insertFleet(ctx, tx, fleetWrite{
		ID: id, Name: in.Name, MaterialCode: in.MaterialCode, LoadGeofenceID: c.areaID,
		DumpGeofenceID: in.DumpGeofenceID, IsActive: in.IsActive, HaulGroup: optional(in.HaulGroup),
		Calibration: c.calibration, Actor: actor, At: at,
	})
	if err != nil {
		return "", err
	}
	if c.materialChanged {
		if err := setLoadAreaMaterial(ctx, tx, c.areaID, in.MaterialCode, at); err != nil {
			return "", err
		}
	}
	if err := audit(ctx, tx, actor, auditCreate, id, createAudit{DraftInput: in, Source: source}); err != nil {
		return "", err
	}
	return id, nil
}

// afterCreate runs after the commit: tell the worker, the simulator and the screens, then give the trucks their orders.
func (s *Service) afterCreate(ctx context.Context, id string, c *createPlan, actor string, at time.Time) (FleetSaveResultDTO, error) {
	var area *string
	if c.materialChanged {
		area = &c.areaID
	}
	if err := s.announce(ctx, id, c.input.IsActive, actor, at, nil, area); err != nil {
		return FleetSaveResultDTO{}, err
	}
	moves := make([]truckMove, len(c.input.TruckIDs))
	for i, u := range c.input.TruckIDs {
		moves[i] = truckMove{unitID: u, fleetID: &id}
	}
	res := s.moveTrucks(ctx, moves, actor)
	res.ID = id
	return res, nil
}

// optional is `v ?? null` of a field that may be missing or null.
func optional(v **string) *string {
	if v == nil {
		return nil
	}
	return *v
}

// asDraft is the input as the validation reads it.
func (in DraftInput) asDraft() mining.FleetDraft {
	return mining.FleetDraft{
		Name: in.Name, LoadGeofenceID: &in.LoadGeofenceID, MaterialCode: &in.MaterialCode, DumpGeofenceID: &in.DumpGeofenceID,
		TruckIDs: in.TruckIDs, IsActive: in.IsActive,
	}
}

// Create is createFleet: validate, route, save the fleet with its routes, announce, give the trucks their orders.
func (s *Service) Create(ctx context.Context, in DraftInput, actor string) (FleetSaveResultDTO, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	if err := validate(ctx, in.asDraft(), d, nil); err != nil {
		return FleetSaveResultDTO{}, err
	}
	c, err := s.planCreate(ctx, d, in)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	at := siteclock.Now(ctx, s.rdb)
	var id string
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var err error
		id, err = insertCreate(ctx, tx, c, actor, at, "")
		return err
	})
	if err != nil {
		return FleetSaveResultDTO{}, mapUnique(ctx, err, in.Name, deref(d.frontName(&in.LoadGeofenceID)))
	}
	return s.afterCreate(ctx, id, c, actor, at)
}

// ------------------------------------------------------------------ update

// updateAudit is `{ ...patch, routeChanged, loadChanged }` of the old updateFleet.
type updateAudit struct {
	UpdateInput
	RouteChanged bool `json:"routeChanged"`
	LoadChanged  bool `json:"loadChanged"`
}

func orString(p *string, def string) string {
	if p != nil {
		return *p
	}
	return def
}

// Update is updateFleet: only the fields of the patch change. A change of loader or area or dump point (or a road that
// was switched off) calculates the routes again, and for an active fleet with trucks it needs confirmRouteChange.
func (s *Service) Update(ctx context.Context, id string, patch UpdateInput, actor string) (FleetSaveResultDTO, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	cur := d.fleet(id)
	if cur == nil {
		return FleetSaveResultDTO{}, apperr.NotFound(ctx, "Fleet")
	}
	frontID, material := orString(patch.LoadGeofenceID, cur.LoadGeofenceID), orString(patch.MaterialCode, cur.MaterialCode)
	dumpID := cur.DumpGeofenceID
	if patch.DumpGeofenceID != nil {
		dumpID = patch.DumpGeofenceID
	}
	draft := mining.FleetDraft{
		Name: orString(patch.Name, cur.Name), LoadGeofenceID: &frontID, MaterialCode: &material, DumpGeofenceID: dumpID,
		TruckIDs: cur.TruckIDs, IsActive: cur.IsActive,
	}
	if patch.TruckIDs != nil {
		draft.TruckIDs = *patch.TruckIDs
	}
	if patch.IsActive != nil {
		draft.IsActive = *patch.IsActive
	}
	if err := validate(ctx, draft, d, &id); err != nil {
		return FleetSaveResultDTO{}, err
	}
	if !draft.IsActive && len(cur.TruckIDs) > 0 {
		return FleetSaveResultDTO{}, apperr.Conflict(i18n.Tr(ctx, "Masih ada truk di {0}. Pindahkan truknya dulu sebelum menonaktifkan.", cur.Name))
	}
	return s.applyUpdate(ctx, d, cur, draft, patch, actor)
}

// applyUpdate is the second half of updateFleet, after the checks that need no routes.
func (s *Service) applyUpdate(ctx context.Context, d *editorData, cur *fleetRow, draft mining.FleetDraft, patch UpdateInput, actor string) (FleetSaveResultDTO, error) {
	front := d.front(*draft.LoadGeofenceID)
	if front == nil || draft.DumpGeofenceID == nil {
		return FleetSaveResultDTO{}, noRoute(ctx) // the validation made sure of both
	}
	areaID, dumpID := front.ID, *draft.DumpGeofenceID
	routeChanged, err := s.updateRouteChanged(ctx, d, cur, front, dumpID)
	if err != nil {
		return FleetSaveResultDTO{}, err
	}
	// the load time of the front changed in the Site Editor: the calibration is calculated again, the route stays (no
	// orders to the trucks)
	loadChanged := math.Abs(cur.calibration().LoadMin-loadMinOf(front)) >= loadMinTolerance
	if routeChanged && cur.IsActive && len(cur.TruckIDs) > 0 && !patch.ConfirmRouteChange {
		return FleetSaveResultDTO{}, apperr.New(apperr.CodeFleetRouteConfirm, i18n.Tr(ctx,
			"Rute {0} berubah dan sampai {1} truk menerima perintah baru. Konfirmasi dulu sebelum menyimpan.", cur.Name, len(cur.TruckIDs)), nil)
	}
	var pl *plan
	if routeChanged || loadChanged {
		pl, err = s.computePlan(ctx, d, planInput{areaID, *draft.MaterialCode, dumpID, draft.TruckIDs}, cur)
		if err != nil {
			return FleetSaveResultDTO{}, err
		}
	}
	materialChanged := !eqStr(front.MaterialCode, draft.MaterialCode)
	at := siteclock.Now(ctx, s.rdb)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		refs := updateRefs{areaID: areaID, dumpID: dumpID, materialChanged: materialChanged}
		return writeUpdate(ctx, tx, cur, draft, pl, refs, actor, at, updateAudit{UpdateInput: patch, RouteChanged: routeChanged, LoadChanged: loadChanged})
	})
	if err != nil {
		return FleetSaveResultDTO{}, mapUnique(ctx, err, draft.Name, front.Name)
	}
	var area *string
	if materialChanged {
		area = &areaID
	}
	if err := s.announce(ctx, cur.ID, draft.IsActive, actor, at, nil, area); err != nil {
		return FleetSaveResultDTO{}, err
	}
	res := s.moveTrucks(ctx, updateMoves(cur, draft, routeChanged), actor)
	res.ID = cur.ID
	return res, nil
}

// updateRouteChanged: the front or the dumping area changed, a stop point moved, or a road of the saved routes is off.
func (s *Service) updateRouteChanged(ctx context.Context, d *editorData, cur *fleetRow, front *frontRow, dumpID string) (bool, error) {
	var dumpNode *string
	if x := d.dump(dumpID); x != nil {
		dumpNode = x.NodeID
	}
	if front.ID != cur.LoadGeofenceID || !eqStr(&dumpID, cur.DumpGeofenceID) || stopMoved(cur, front.NodeID, dumpNode) {
		return true, nil
	}
	return s.usesInactiveRoad(ctx, s.db, cur.HaulRouteID, cur.ReturnRouteID)
}

// updateRefs are the ids the transaction of an update writes.
type updateRefs struct {
	areaID, dumpID  string
	materialChanged bool
}

// writeUpdate is the transaction of updateFleet: new routes and calibration when the plan has them, the fleet, the
// material of the loading area, the audit row.
func writeUpdate(ctx context.Context, tx pgx.Tx, cur *fleetRow, draft mining.FleetDraft, pl *plan, r updateRefs, actor string, at time.Time, auditData updateAudit) error {
	var calibration []byte
	if pl != nil && pl.haulWrite != nil && pl.retWrite != nil {
		haulID, retID := haulRouteID(cur.ID), returnRouteID(cur.ID)
		if cur.HaulRouteID != nil {
			haulID = *cur.HaulRouteID
		}
		if cur.ReturnRouteID != nil {
			retID = *cur.ReturnRouteID
		}
		if err := upsertFleetRoute(ctx, tx, routeWriteOf(haulID, routeKindHaul, cur.ID, draft.Name, pl.haulWrite), actor); err != nil {
			return err
		}
		if err := upsertFleetRoute(ctx, tx, routeWriteOf(retID, routeKindReturn, cur.ID, draft.Name, pl.retWrite), actor); err != nil {
			return err
		}
	}
	if pl != nil {
		var err error
		calibration, err = calibrationJSON(mining.ToCalibration(pl.base, pl.figures, mining.CalibrationMeta{
			TruckModel: pl.truckModel, UnitLabel: pl.unit, Note: calibrationNote,
		}))
		if err != nil {
			return err
		}
	}
	err := updateFleet(ctx, tx, cur.ID, fleetPatch{
		Name: &draft.Name, MaterialCode: draft.MaterialCode, LoadGeofenceID: &r.areaID,
		DumpGeofenceID: &r.dumpID, IsActive: &draft.IsActive, HaulGroup: auditData.HaulGroup, Calibration: calibration, Actor: actor, At: at,
	})
	if err != nil {
		return err
	}
	if r.materialChanged {
		if err := setLoadAreaMaterial(ctx, tx, r.areaID, *draft.MaterialCode, at); err != nil {
			return err
		}
	}
	return audit(ctx, tx, actor, auditUpdate, cur.ID, auditData)
}

// updateMoves are the orders after an update: trucks that left (no fleet) first, so a full fleet has room for the trucks that
// joined, and, when the route
// changed on an active fleet, the trucks that stayed (their assignment is renewed).
func updateMoves(cur *fleetRow, draft mining.FleetDraft, routeChanged bool) []truckMove {
	var moves []truckMove
	id := cur.ID
	for _, t := range cur.TruckIDs {
		if !contains(draft.TruckIDs, t) {
			moves = append(moves, truckMove{unitID: t})
		}
	}
	for _, t := range draft.TruckIDs {
		if !contains(cur.TruckIDs, t) {
			moves = append(moves, truckMove{unitID: t, fleetID: &id})
		}
	}
	if routeChanged && draft.IsActive {
		for _, t := range draft.TruckIDs {
			if contains(cur.TruckIDs, t) {
				moves = append(moves, truckMove{unitID: t, fleetID: &id, refresh: true})
			}
		}
	}
	return moves
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ------------------------------------------------------------------ delete

// Delete is deleteFleet: an active fleet, a seed fleet and a fleet with history cannot be deleted (409 FLEET_IN_USE).
func (s *Service) Delete(ctx context.Context, id, actor string) (FleetIDDTO, error) {
	rows, err := fleetRows(ctx, s.db)
	if err != nil {
		return FleetIDDTO{}, err
	}
	var cur *fleetRow
	for i := range rows {
		if rows[i].ID == id {
			cur = &rows[i]
		}
	}
	if cur == nil {
		return FleetIDDTO{}, apperr.NotFound(ctx, "Fleet")
	}
	seed, err := isSeed(sitestate.From(ctx).Profile, id)
	if err != nil {
		return FleetIDDTO{}, err
	}
	if block := deleteBlockOf(cur, seed); block != nil {
		return FleetIDDTO{}, apperr.New(apperr.CodeFleetInUse, deleteBlockText(ctx, *block, cur.Name), nil)
	}
	at := siteclock.Now(ctx, s.rdb)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := deleteFleet(ctx, tx, id); err != nil {
			return err
		}
		return audit(ctx, tx, actor, auditDelete, id, struct {
			Name string `json:"name"`
		}{cur.Name})
	})
	if err != nil {
		return FleetIDDTO{}, err
	}
	if err := s.announce(ctx, id, false, actor, at, nil, nil); err != nil {
		return FleetIDDTO{}, err
	}
	return FleetIDDTO{ID: id}, nil
}

func deleteBlockText(ctx context.Context, block, name string) string {
	switch block {
	case blockActive:
		return i18n.Tr(ctx, "{0} masih aktif. Nonaktifkan dulu sebelum menghapus.", name)
	case blockSeed:
		return i18n.Tr(ctx, "{0} fleet bawaan site, tidak bisa dihapus. Nonaktifkan saja kalau tidak dipakai.", name)
	}
	return i18n.Tr(ctx, "{0} sudah punya riwayat ritase, perintah, atau penugasan. Nonaktifkan saja.", name)
}

// joinNames is the old `names.join(', ')` of the import's unique-index message.
func joinNames(names []string) string { return strings.Join(names, ", ") }
