// Package replacement is "Cari pengganti" of the Dispatch board (M:replacements/*): candidates for a truck or an
// excavator in breakdown, the one-shot replacement, and giving the excavator back after the repair.
package replacement

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/fleet"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Names written to Redis.
const (
	opsFleetAssigned = "fleet_assigned"
	simAssignFleet   = "assign_fleet"
	eventSiteChanged = "site_changed"
	siteKindFleets   = "fleets"
	kindAssignFleet  = "assign_fleet"
)

// OpenBreakdownFunc is breakdown.Service.OpenForUnit (old openBreakdownForUnit): the id of the unit's open breakdown.
type OpenBreakdownFunc func(ctx context.Context, unitID string) (*int64, error)

// Service runs Cari pengganti.
type Service struct {
	db        *pgxpool.Pool
	rdb       redis.Cmdable
	orders    *dispatch.APIService
	fleets    *fleet.Service
	roads     *road.GraphCache
	breakdown OpenBreakdownFunc
}

// NewService builds the service. orders prepares, saves and announces the replacement truck's order; fleets swaps the
// excavator of a fleet.
func NewService(db *pgxpool.Pool, rdb redis.Cmdable, orders *dispatch.APIService, fleets *fleet.Service, roads *road.GraphCache, openBreakdown OpenBreakdownFunc) *Service {
	return &Service{db: db, rdb: rdb, orders: orders, fleets: fleets, roads: roads, breakdown: openBreakdown}
}

// liveUnit is the part of a live unit read here (S:live.ts UnitLive).
type liveUnit struct {
	ID  string  `json:"id"`
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
	St  string  `json:"st"`
	Loc *string `json:"loc"`
}

// liveUnits is the old liveUnits(): the live snapshot by unit id; a missing key is no units, a broken one an error.
func (s *Service) liveUnits(ctx context.Context) (map[string]liveUnit, error) {
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveSnapshot).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("replacement: read %s: %w", realtime.KeyLiveSnapshot, err)
	}
	var list []liveUnit
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, fmt.Errorf("replacement: parse %s: %w", realtime.KeyLiveSnapshot, err)
		}
	}
	out := make(map[string]liveUnit, len(list))
	for _, u := range list {
		out[u.ID] = u
	}
	return out, nil
}

// statusOf is `live.get(id)?.st ?? null` ("" is null).
func statusOf(live map[string]liveUnit, id string) mining.UnitStatus {
	return mining.UnitStatus(live[id].St)
}

func locationOf(live map[string]liveUnit, id string) *string {
	if u, ok := live[id]; ok {
		return u.Loc
	}
	return nil
}

// etaMin is the minutes to the loading point (empty) from the road node nearest the live position; nil when anything is
// missing or the node cannot be reached.
func etaMin(g *geo.RoadGraph, u *liveUnit, loadNode *string, speed *mining.TruckSpeedSpec) (*float64, error) {
	if u == nil || loadNode == nil || *loadNode == "" || speed == nil {
		return nil, nil
	}
	if _, _, ok := g.Node(*loadNode); !ok {
		return nil, nil
	}
	near, _, ok := g.NearestNode(g.Proj.ToXY(u.Lon, u.Lat))
	if !ok {
		return nil, nil
	}
	edges, ok := g.ShortestEdges(near, *loadNode)
	if !ok {
		return nil, nil
	}
	steps, err := mining.PlanSteps(g, edges)
	if err != nil {
		return nil, err
	}
	m := jsmath.Round(mining.TravelMinutes(steps, *speed, false))
	return &m, nil
}

func notNeeded(unitID, reason string) ReplacementViewDTO {
	return ReplacementViewDTO{Kind: KindNotNeeded, UnitID: unitID, Reason: &reason}
}

func replaced(unitID string, breakdownID int64, by string, status *string) ReplacementViewDTO {
	return ReplacementViewDTO{Kind: KindReplaced, UnitID: unitID, BreakdownID: &breakdownID, ReplacementUnitID: &by, OrderStatus: &status}
}

// view is the answer plus what replace needs from it.
type view struct {
	dto          ReplacementViewDTO
	truckPlan    *mining.ReplacementPlan
	loaderPlan   *mining.LoaderReplacementPlan
	fleetID      string
	fleetName    string
	breakdownID  int64
	replacedWith string
}

// Replacements is the old replacements(unitId): 404 for an unknown unit.
func (s *Service) Replacements(ctx context.Context, unitID string) (ReplacementViewDTO, error) {
	v, _, err := s.view(ctx, unitID)
	return v.dto, err
}

func (s *Service) view(ctx context.Context, unitID string) (view, *unitInfo, error) {
	unit, err := findUnit(ctx, s.db, unitID)
	if err != nil {
		return view{}, nil, err
	}
	if unit == nil {
		return view{}, nil, apperr.NotFound(ctx, i18n.Tr(ctx, "Unit {0}", unitID))
	}
	if mining.IsLoader(unit.Cls) {
		v, err := s.loaderView(ctx, unit)
		return v, unit, err
	}
	if !mining.IsHauler(unit.Cls) {
		return view{dto: notNeeded(unitID, ReasonUnsupported)}, unit, nil
	}
	v, err := s.truckView(ctx, unit)
	return v, unit, err
}

// truckView is the hauler part of replacements().
func (s *Service) truckView(ctx context.Context, unit *unitInfo) (view, error) {
	unitID := unit.ID
	bd, err := s.breakdown(ctx, unitID)
	if err != nil || bd == nil {
		return view{dto: notNeeded(unitID, ReasonNotInBd)}, err
	}
	done, err := orderOfBreakdown(ctx, s.db, *bd)
	if err != nil {
		return view{}, err
	}
	if done != nil {
		return view{dto: replaced(unitID, *bd, done.UnitID, &done.Status)}, nil
	}
	fleetID, err := openFleetOf(ctx, s.db, unitID)
	if err != nil || fleetID == nil {
		return view{dto: notNeeded(unitID, ReasonNoFleet)}, err
	}
	return s.truckPlanView(ctx, unit, *bd, *fleetID)
}

// truckData is what the old Promise.all of the truck view read.
type truckData struct {
	fleets   []fleetRow
	trucks   []truckRow
	payloads map[string]jsjson.Object[float64] // by model, material order (loadModelPayloads)
	live     map[string]liveUnit
	graph    *geo.RoadGraph
}

func (s *Service) loadTruckData(ctx context.Context) (truckData, error) {
	var d truckData
	var err error
	if d.fleets, err = fleetRows(ctx, s.db); err != nil {
		return d, err
	}
	if d.trucks, err = truckRows(ctx, s.db); err != nil {
		return d, err
	}
	rows, err := modelPayloads(ctx, s.db)
	if err != nil {
		return d, err
	}
	d.payloads = map[string]jsjson.Object[float64]{}
	for _, p := range rows {
		o := d.payloads[p.ModelID]
		o.Set(p.MaterialCode, p.Payload)
		d.payloads[p.ModelID] = o
	}
	if d.live, err = s.liveUnits(ctx); err != nil {
		return d, err
	}
	d.graph, err = s.roads.Get(ctx)
	return d, err
}

// pool is the trucks as the planner sees them, with the ETA to the target's loading point.
func (d truckData) pool(loadNode *string) ([]mining.ReplacementTruck, error) {
	pool := make([]mining.ReplacementTruck, len(d.trucks))
	for i, t := range d.trucks {
		var u *liveUnit
		if lu, ok := d.live[t.UnitID]; ok {
			u = &lu
		}
		eta, err := etaMin(d.graph, u, loadNode, t.Specs.Speed)
		if err != nil {
			return nil, err
		}
		pool[i] = mining.ReplacementTruck{
			UnitID: t.UnitID, ModelID: t.ModelID, FleetID: t.FleetID, Status: statusOf(d.live, t.UnitID),
			Payloads: objectMap(d.payloads[t.ModelID]), EtaMin: eta, OperatorName: t.OperatorName, Location: locationOf(d.live, t.UnitID),
		}
	}
	return pool, nil
}

// truckPlanView is the candidates part of the truck view (the unit is in breakdown bd and in fleet fleetID).
func (s *Service) truckPlanView(ctx context.Context, unit *unitInfo, bd int64, fleetID string) (view, error) {
	d, err := s.loadTruckData(ctx)
	if err != nil {
		return view{}, err
	}
	fleets := d.fleets
	i := slices.IndexFunc(fleets, func(f fleetRow) bool { return f.ID == fleetID })
	if i < 0 {
		return view{dto: notNeeded(unit.ID, ReasonNoFleet)}, nil
	}
	target := fleets[i]
	pool, err := d.pool(target.LoadNode)
	if err != nil {
		return view{}, err
	}
	unitID, payloads := unit.ID, d.payloads
	var others []mining.ReplacementFleet
	for _, f := range fleets {
		if f.IsActive || f.ID == target.ID {
			others = append(others, toReplacementFleet(f))
		}
	}
	plan := mining.PlanReplacement(unitID, toReplacementFleet(target), others, pool)
	modelID := unit.ModelID
	return view{
		dto: ReplacementViewDTO{
			Kind: KindTruck, UnitID: unitID, ModelID: &modelID, BreakdownID: &bd,
			Fleet: &ReplacementFleetDTO{
				ID: target.ID, Name: target.Name, LoaderUnitID: target.LoaderUnitID, MaterialCode: target.MaterialCode,
				MaterialName: target.MaterialName,
			},
			Plan: truckPlanDTO(plan, payloads),
		},
		truckPlan: &plan, fleetID: target.ID, fleetName: target.Name, breakdownID: bd,
	}, nil
}

func objectMap(o jsjson.Object[float64]) map[string]float64 {
	m := map[string]float64{}
	for _, k := range o.Keys() {
		m[k], _ = o.Get(k)
	}
	return m
}

func toReplacementFleet(f fleetRow) mining.ReplacementFleet {
	var passes map[string]float64 // nil: fleet keyed on a front, any truck model
	if f.LoaderSpecs != nil {
		passes = f.LoaderSpecs.passesMap()
	}
	return mining.ReplacementFleet{
		ID: f.ID, Name: f.Name, IsActive: f.IsActive, LoaderUnitID: f.LoaderUnitID, LoaderPasses: passes,
		MaterialCode: f.MaterialCode, LoadMin: f.Calibration.LoadMin, CycleMinNoQueue: f.Calibration.CycleTimeMinNoQueue,
		TruckIDs: f.TruckIDs,
	}
}

// loaderView is loaderReplacements(): an excavator in breakdown that loads an active fleet.
func (s *Service) loaderView(ctx context.Context, unit *unitInfo) (view, error) {
	unitID := unit.ID
	bd, err := s.breakdown(ctx, unitID)
	if err != nil || bd == nil {
		return view{dto: notNeeded(unitID, ReasonNotInBd)}, err
	}
	open, err := openLoaderReplacement(ctx, s.db, *bd)
	if err != nil {
		return view{}, err
	}
	if open != nil {
		return view{dto: replaced(unitID, *bd, open.ReplacementUnitID, nil), replacedWith: open.ReplacementUnitID}, nil
	}
	fleetID, err := activeFleetOfLoader(ctx, s.db, unitID)
	if err != nil || fleetID == nil {
		return view{dto: notNeeded(unitID, ReasonNoFleet)}, err
	}
	return s.loaderPlanView(ctx, unit, *bd, *fleetID)
}

// truckModels are the sorted models of the fleet's trucks (only those truckRows lists, like the old code).
func truckModels(trucks []truckRow, ids []string) []string {
	var models []string
	for _, t := range trucks {
		if slices.Contains(ids, t.UnitID) && !slices.Contains(models, t.ModelID) {
			models = append(models, t.ModelID)
		}
	}
	slices.Sort(models)
	return models
}

// loaderOptions are the excavators as the planner sees them, and their passes in the stored key order by unit.
func loaderOptions(rows []loaderOptionRow, live map[string]liveUnit) ([]mining.LoaderOption, map[string]jsjson.Object[float64]) {
	opts := make([]mining.LoaderOption, len(rows))
	passes := map[string]jsjson.Object[float64]{}
	for i, o := range rows {
		passes[o.UnitID] = o.Specs.Passes
		opts[i] = mining.LoaderOption{
			UnitID: o.UnitID, ModelID: o.ModelID, Passes: o.Specs.passesMap(), CycleS: o.Specs.CycleS,
			Status: statusOf(live, o.UnitID), Location: locationOf(live, o.UnitID),
		}
		if o.FleetID == nil {
			continue
		}
		name := *o.FleetID // old `o.fleetName ?? o.fleetId`
		if o.FleetName != nil {
			name = *o.FleetName
		}
		ids := o.FleetTruckIDs
		if ids == nil {
			ids = []string{}
		}
		opts[i].Fleet = &mining.LoaderOptionFleet{ID: *o.FleetID, Name: name, TruckIDs: ids}
	}
	return opts, passes
}

// loaderPlanView is the candidates part of the excavator view (the unit is in breakdown bd and loads fleetID).
func (s *Service) loaderPlanView(ctx context.Context, unit *unitInfo, bd int64, fleetID string) (view, error) {
	unitID := unit.ID
	fleets, err := fleetRows(ctx, s.db)
	if err != nil {
		return view{}, err
	}
	trucks, err := truckRows(ctx, s.db)
	if err != nil {
		return view{}, err
	}
	options, err := loaderOptionRows(ctx, s.db, fleetID)
	if err != nil {
		return view{}, err
	}
	live, err := s.liveUnits(ctx)
	if err != nil {
		return view{}, err
	}
	i := slices.IndexFunc(fleets, func(f fleetRow) bool { return f.ID == fleetID })
	if i < 0 {
		return view{dto: notNeeded(unitID, ReasonNoFleet)}, nil
	}
	target := fleets[i]
	models := truckModels(trucks, target.TruckIDs)
	working, _ := mining.SplitWorkingTrucks(target.TruckIDs, func(id string) mining.UnitStatus { return statusOf(live, id) })
	opts, passes := loaderOptions(options, live)
	plan := mining.PlanLoaderReplacement(mining.LoaderTarget{
		ID: target.ID, Name: target.Name, LoaderUnitID: unitID, TruckModels: models, Calibration: target.Calibration,
		WorkingTrucks: len(working),
	}, opts)
	modelID := unit.ModelID
	loadMin := jsjson.Num(target.Calibration.LoadMin)
	truckIDs := target.TruckIDs
	if truckIDs == nil {
		truckIDs = []string{}
	}
	return view{
		dto: ReplacementViewDTO{
			Kind: KindLoader, UnitID: unitID, ModelID: &modelID, BreakdownID: &bd,
			Fleet: &ReplacementFleetDTO{
				ID: target.ID, Name: target.Name, LoaderUnitID: target.LoaderUnitID, MaterialCode: target.MaterialCode,
				MaterialName: target.MaterialName, LoadMin: &loadMin, TruckIDs: &truckIDs,
			},
			Plan: loaderPlanDTO(plan, passes),
		},
		loaderPlan: &plan, fleetID: target.ID, fleetName: target.Name, breakdownID: bd,
	}, nil
}

func notBreakdown(ctx context.Context, unitID string) error {
	return apperr.New(apperr.CodeReplaceNotBreakdown, i18n.Tr(ctx, "{0} tidak sedang breakdown. Muat ulang panel.", unitID), nil)
}

func noFleet(ctx context.Context, unitID string) error {
	return apperr.New(apperr.CodeReplaceNoFleet, i18n.Tr(ctx, "{0} sudah dikeluarkan dari fleet. Muat ulang panel.", unitID), nil)
}

// notEligible is the 409 of a unit that is no candidate: its reason when the plan lists one, else "not a candidate".
func notEligible(ctx context.Context, unitID, fleetName string, list []mining.Unavailable, reasons map[string]string) error {
	i := slices.IndexFunc(list, func(u mining.Unavailable) bool { return u.UnitID == unitID })
	msg := i18n.Tr(ctx, "{0} bukan kandidat pengganti {1}. Pilih kandidat dari daftar.", unitID, fleetName)
	if i >= 0 {
		msg = i18n.Tr(ctx, "{0} tidak bisa dipakai: {1}. Pilih kandidat lain.", unitID, i18n.Tr(ctx, reasons[list[i].Reason]))
	}
	return apperr.New(apperr.CodeReplaceNotEligible, msg, nil)
}

// reasonText is REASON_TEXT (trucks) and loaderReasonText LOADER_REASON_TEXT (excavators), translated at use.
var (
	reasonText = map[string]string{
		"model_incompatible": "model truk tidak bisa dimuat alat muat fleet ini",
		"no_payload":         "payload material fleet ini belum diisi",
		"breakdown":          "sedang breakdown",
		"offline":            "sedang offline",
		"maintenance":        "sedang maintenance",
	}
	loaderReasonText = map[string]string{
		"model_incompatible": "tidak bisa memuat semua model truk di fleet ini",
		"breakdown":          "sedang breakdown",
		"offline":            "sedang offline",
		"maintenance":        "sedang maintenance",
	}
)

// ReplaceInput is replaceSchema after the parse.
type ReplaceInput struct {
	BrokenUnitID      string
	ReplacementUnitID string
}

// Replace is the old replace: an excavator goes through the fleet service; a truck leaves its fleet (an administrative
// step, no tablet order) and the replacement gets a plain assign_fleet order. A second request for the same breakdown
// is a 409.
func (s *Service) Replace(ctx context.Context, in ReplaceInput, actor string) (ReplaceResultDTO, error) {
	v, unit, err := s.view(ctx, in.BrokenUnitID)
	if err != nil {
		return ReplaceResultDTO{}, err
	}
	if mining.IsLoader(unit.Cls) {
		return s.replaceLoader(ctx, in, actor, v)
	}
	d := v.dto
	switch {
	case d.Kind == KindNotNeeded && *d.Reason == ReasonUnsupported:
		return ReplaceResultDTO{}, apperr.BadRequest(i18n.Tr(ctx,
			"Cari pengganti hanya untuk hauler (dump truck, ADT) dan alat muat (excavator, wheel loader)."))
	case d.Kind == KindNotNeeded && *d.Reason == ReasonNotInBd:
		return ReplaceResultDTO{}, notBreakdown(ctx, in.BrokenUnitID)
	case d.Kind != KindTruck:
		return ReplaceResultDTO{}, noFleet(ctx, in.BrokenUnitID)
	}
	if !slices.ContainsFunc(v.truckPlan.Candidates, func(c mining.ReplacementCandidate) bool { return c.UnitID == in.ReplacementUnitID }) {
		return ReplaceResultDTO{}, notEligible(ctx, in.ReplacementUnitID, v.fleetName, v.truckPlan.Unavailable, reasonText)
	}
	fleetID := v.fleetID
	p, err := s.orders.PrepareOrder(ctx, dispatch.CreateOrderInput{UnitID: in.ReplacementUnitID, Kind: kindAssignFleet, FleetID: &fleetID}, actor,
		dispatch.CreateOrderOpts{Target: map[string]any{"replaces": in.BrokenUnitID, "breakdownId": v.breakdownID, "label": v.fleetName}})
	if err != nil {
		return ReplaceResultDTO{}, err
	}
	ins, cancelled, err := s.detachAndOrder(ctx, in, v, p, actor)
	if err != nil {
		return ReplaceResultDTO{}, err
	}
	// committed: the announces must not be cut by a client that went away
	ctx = context.WithoutCancel(ctx)
	for _, id := range cancelled {
		if err := dispatch.AnnounceCancelled(ctx, s.rdb, id, in.BrokenUnitID, actor, p.Row.At); err != nil {
			return ReplaceResultDTO{}, err
		}
	}
	if err := s.announce(ctx, in.BrokenUnitID, fleetID, actor, ins, p); err != nil {
		return ReplaceResultDTO{}, err
	}
	return ReplaceResultDTO{Kind: KindTruck, Order: &ins.Order, BreakdownID: v.breakdownID}, nil
}

// detachAndOrder is the transaction of a truck replacement: the replacement is locked and must have no move order
// pending, the open fleet and dumping orders of the broken truck are closed (the cancelled ids are returned), it leaves the
// fleet (409 when it already did), the order and the audit row are saved.
func (s *Service) detachAndOrder(ctx context.Context, in ReplaceInput, v view, p dispatch.PreparedOrder, actor string) (dispatch.InsertedOrder, []int64, error) {
	at, fleetID := p.Row.At, v.fleetID
	var ins dispatch.InsertedOrder
	var cancelled []int64
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		pending, err := lockPendingAssign(ctx, tx, in.ReplacementUnitID)
		if err != nil {
			return err
		}
		if pending {
			return apperr.New(apperr.CodeReplaceNotEligible, i18n.Tr(ctx,
				"{0} baru saja dapat perintah pindah fleet lain. Pilih kandidat lain.", in.ReplacementUnitID), nil)
		}
		if cancelled, err = closeOpenMoves(ctx, tx, in.BrokenUnitID, at); err != nil {
			return err
		}
		closed, err := closeAssignment(ctx, tx, in.BrokenUnitID, fleetID, at)
		if err != nil {
			return err
		}
		if closed == 0 {
			return noFleet(ctx, in.BrokenUnitID)
		}
		err = insertDetachedAssignment(ctx, tx, detached{
			UnitID: in.BrokenUnitID, At: at, Actor: actor, BreakdownID: v.breakdownID,
			Reason: fmt.Sprintf("Breakdown #%d, diganti %s", v.breakdownID, in.ReplacementUnitID),
		})
		if err != nil {
			return err
		}
		if ins, err = s.orders.InsertPrepared(ctx, tx, p); err != nil {
			return err
		}
		return audit(ctx, tx, actor, v.breakdownID, replaceAudit{Broken: in.BrokenUnitID, Replacement: in.ReplacementUnitID, FleetID: fleetID})
	})
	return ins, cancelled, err
}

// simAssignCmd is `{cmd:'assign_fleet', unitId, fleetId}` of simCommandSchema.
type simAssignCmd struct {
	Cmd     string  `json:"cmd"`
	UnitID  string  `json:"unitId"`
	FleetID *string `json:"fleetId"`
}

// siteChange is the data of `site_changed`.
type siteChange struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// announce is what the old replace published after the commit, in its order.
func (s *Service) announce(ctx context.Context, broken, fleetID, actor string, ins dispatch.InsertedOrder, p dispatch.PreparedOrder) error {
	err := unitops.PublishOps(ctx, s.rdb, realtime.OpsFleetAssigned{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(p.Row.At), Actor: actor, Type: opsFleetAssigned}, UnitID: broken,
	})
	if err != nil {
		return fmt.Errorf("replacement: fleet_assigned %s: %w", broken, err)
	}
	if err := unitops.SendSim(ctx, s.rdb, simAssignCmd{Cmd: simAssignFleet, UnitID: broken}); err != nil {
		return fmt.Errorf("replacement: cmd:sim assign_fleet %s: %w", broken, err)
	}
	if err := s.orders.AnnounceOrder(ctx, ins, p); err != nil {
		return err
	}
	ev := realtime.Event{Type: eventSiteChanged, Data: siteChange{Kind: siteKindFleets, ID: fleetID}}
	if err := realtime.Publish(ctx, s.rdb, ev, ""); err != nil {
		return fmt.Errorf("replacement: site_changed %s: %w", fleetID, err)
	}
	return nil
}

// replaceLoader is the excavator part of replace: the replacement takes the loader of the fleet (fleet service). A
// second time is 409 REPLACE_ALREADY.
func (s *Service) replaceLoader(ctx context.Context, in ReplaceInput, actor string, v view) (ReplaceResultDTO, error) {
	d := v.dto
	switch {
	case d.Kind == KindNotNeeded && *d.Reason == ReasonNotInBd:
		return ReplaceResultDTO{}, notBreakdown(ctx, in.BrokenUnitID)
	case d.Kind == KindReplaced:
		return ReplaceResultDTO{}, apperr.New(apperr.CodeReplaceAlready,
			i18n.Tr(ctx, "{0} sudah diganti {1}. Muat ulang panel.", in.BrokenUnitID, v.replacedWith), nil)
	case d.Kind != KindLoader:
		return ReplaceResultDTO{}, noFleet(ctx, in.BrokenUnitID)
	}
	i := slices.IndexFunc(v.loaderPlan.Candidates, func(c mining.LoaderCandidate) bool { return c.Option.UnitID == in.ReplacementUnitID })
	if i < 0 {
		return ReplaceResultDTO{}, notEligible(ctx, in.ReplacementUnitID, v.fleetName, v.loaderPlan.Unavailable, loaderReasonText)
	}
	c := v.loaderPlan.Candidates[i]
	var donor *string
	if c.Source != nil {
		donor = &c.Source.FleetID
	}
	// Node never aborts on client disconnect: the after-commit publishes and truck orders must still run.
	res, err := s.fleets.ReplaceFleetLoader(context.WithoutCancel(ctx), fleet.ReplaceParams{
		FleetID: v.fleetID, BrokenUnitID: in.BrokenUnitID, ReplacementUnitID: c.Option.UnitID, BreakdownID: v.breakdownID,
		DonorFleetID: donor, Actor: actor,
	})
	if err != nil {
		return ReplaceResultDTO{}, err
	}
	repl := c.Option.UnitID
	return ReplaceResultDTO{
		Kind: KindLoader, BreakdownID: v.breakdownID, ReplacementUnitID: &repl, ID: &res.ID, Orders: &res.Orders, Skipped: &res.Skipped,
	}, nil
}

// ReturnLoader gives the original excavator back to its fleet after the breakdown is over (old returnLoader).
func (s *Service) ReturnLoader(ctx context.Context, breakdownID int64, actor string) (fleet.FleetIDDTO, error) {
	open, err := openLoaderReplacement(ctx, s.db, breakdownID)
	if err != nil {
		return fleet.FleetIDDTO{}, err
	}
	if open == nil {
		return fleet.FleetIDDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Penggantian excavator Breakdown #{0}", breakdownID))
	}
	bd, err := s.breakdown(ctx, open.BrokenUnitID)
	if err != nil {
		return fleet.FleetIDDTO{}, err
	}
	if bd != nil {
		return fleet.FleetIDDTO{}, apperr.New(apperr.CodeReplaceReturnNotReady, i18n.Tr(ctx,
			"{0} masih breakdown. Selesaikan perbaikan dulu, baru kembalikan.", open.BrokenUnitID), nil)
	}
	return s.fleets.ReturnFleetLoader(context.WithoutCancel(ctx), fleet.ReturnParams{
		ReplacementID: open.ID, FleetID: open.FleetID, BrokenUnitID: open.BrokenUnitID, ReplacementUnitID: open.ReplacementUnitID,
		FreedAreaIDs: open.FreedAreaIds, PrevCalibration: open.PrevCalibration, Actor: actor,
	})
}
