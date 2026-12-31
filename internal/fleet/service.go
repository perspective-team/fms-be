// Package fleet is Setting fleet of the control room (M:fleets/fleets.service.ts): the editor data, the preview of a
// fleet, and save, change and delete of a fleet with its two routes, its calibration, its trucks (as orders) and the
// announcements to the worker, the simulator and the screens. Other slices use ActiveFleetsAtArea, RefreshFleetRoutes,
// ReplaceFleetLoader and ReturnFleetLoader (area.go, loader.go), and the Excel import uses ImportContext and CreateMany.
package fleet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/settings"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// calibrationNote is the note of every calibration this module writes (the old CALIBRATION_NOTE, stored in Indonesian).
const calibrationNote = "Dihitung otomatis dari rute dan batas kecepatan (Setting fleet)."

// Defaults of the plan when the model has no value (the old `?? 28`, `?? 60`). loaderCycleS is only for the old
// Cari pengganti excavator flow.
const (
	defaultLoaderCycleS = 28
	defaultTruckDumpS   = 60
)

// loadMinTolerance (minutes): a front load time this close to the calibration counts as unchanged (the old `< 0.05`).
const loadMinTolerance = 0.05

// Service is Setting fleet.
type Service struct {
	db     *pgxpool.Pool
	rdb    redis.Cmdable
	orders *dispatch.APIService
	roads  *road.GraphCache
}

// NewService builds the service. orders is the dispatch service (a fleet change gives its trucks assign_fleet orders),
// roads the road graph cache of the process.
func NewService(db *pgxpool.Pool, rdb redis.Cmdable, orders *dispatch.APIService, roads *road.GraphCache) *Service {
	return &Service{db: db, rdb: rdb, orders: orders, roads: roads}
}

// editorData is what the editor and the checks read: loadEditorData of the old service.
type editorData struct {
	fleets    []fleetRow
	fronts    []frontRow
	dumps     []dumpRow
	trucks    []truckRow
	materials []materialRow
	payloads  map[string]*jsjson.Object[float64] // by truck model, in the order of the material list
	byModel   mining.ModelPayloads
	status    map[string]string // live status by unit
	maxTrucks int               // the fleet limit of the site
	moves     []mining.FleetMove
}

// liveUnit is the part of a live unit this module reads.
type liveUnit struct {
	ID string `json:"id"`
	St string `json:"st"`
}

// liveStatus is the old liveStatus(): the `live:snapshot` statuses by unit; a missing key is no units.
func (s *Service) liveStatus(ctx context.Context) (map[string]string, error) {
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveSnapshot).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("fleet: read %s: %w", realtime.KeyLiveSnapshot, err)
	}
	var list []liveUnit
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &list); err != nil {
			return nil, fmt.Errorf("fleet: parse %s: %w", realtime.KeyLiveSnapshot, err)
		}
	}
	out := make(map[string]string, len(list))
	for _, u := range list {
		out[u.ID] = u.St
	}
	return out, nil
}

// loadEditorData reads everything one after another (the old code ran the reads in parallel).
func (s *Service) loadEditorData(ctx context.Context, db DBTX) (*editorData, error) {
	d := &editorData{}
	var err error
	if d.fleets, err = fleetRows(ctx, db); err != nil {
		return nil, err
	}
	if d.fronts, err = frontRows(ctx, db); err != nil {
		return nil, err
	}
	if d.dumps, err = dumpRows(ctx, db); err != nil {
		return nil, err
	}
	if d.trucks, err = truckRows(ctx, db); err != nil {
		return nil, err
	}
	if d.materials, err = materialRows(ctx, db); err != nil {
		return nil, err
	}
	rows, err := payloadRows(ctx, db)
	if err != nil {
		return nil, err
	}
	if d.status, err = s.liveStatus(ctx); err != nil {
		return nil, err
	}
	if d.maxTrucks, err = settings.FleetLimit(ctx, db); err != nil {
		return nil, err
	}
	if d.moves, err = dispatch.OpenMoves(ctx, db); err != nil {
		return nil, err
	}
	d.payloads, d.byModel = map[string]*jsjson.Object[float64]{}, mining.ModelPayloads{}
	for _, p := range rows {
		o := d.payloads[p.ModelID]
		if o == nil {
			o = &jsjson.Object[float64]{}
			d.payloads[p.ModelID] = o
			d.byModel[p.ModelID] = map[string]float64{}
		}
		o.Set(p.MaterialCode, p.Payload)
		d.byModel[p.ModelID][p.MaterialCode] = p.Payload
	}
	return d, nil
}

func (d *editorData) fleet(id string) *fleetRow {
	if i := slices.IndexFunc(d.fleets, func(f fleetRow) bool { return f.ID == id }); i >= 0 {
		return &d.fleets[i]
	}
	return nil
}

func (d *editorData) front(id string) *frontRow {
	if i := slices.IndexFunc(d.fronts, func(f frontRow) bool { return f.ID == id }); i >= 0 {
		return &d.fronts[i]
	}
	return nil
}

// frontName is the old frontName(d, draft): the name of the draft's front, else its id (nil stays nil).
func (d *editorData) frontName(id *string) *string {
	if id == nil {
		return nil
	}
	if f := d.front(*id); f != nil {
		return &f.Name
	}
	return id
}

// loadMinOf is the load time per truck of the front (minutes): DefaultLoadMin when the Site Editor left it empty.
func loadMinOf(f *frontRow) float64 {
	if f.LoadMin > 0 {
		return f.LoadMin
	}
	return mining.DefaultLoadMin
}

func (d *editorData) dump(id string) *dumpRow {
	if i := slices.IndexFunc(d.dumps, func(x dumpRow) bool { return x.ID == id }); i >= 0 {
		return &d.dumps[i]
	}
	return nil
}

func (d *editorData) truck(unitID string) *truckRow {
	if i := slices.IndexFunc(d.trucks, func(t truckRow) bool { return t.UnitID == unitID }); i >= 0 {
		return &d.trucks[i]
	}
	return nil
}

func (d *editorData) material(code string) *materialRow {
	if i := slices.IndexFunc(d.materials, func(m materialRow) bool { return m.Code == code }); i >= 0 {
		return &d.materials[i]
	}
	return nil
}

// draftContext is draftContext of the old service: what ValidateFleetDraft checks a draft against.
func (d *editorData) draftContext(editingID *string) mining.FleetDraftContext {
	c := mining.FleetDraftContext{EditingID: editingID, MaxTrucks: d.maxTrucks, Moves: d.moves}
	for _, f := range d.fleets {
		c.Fleets = append(c.Fleets, mining.DraftFleet{
			ID: f.ID, Name: f.Name, IsActive: f.IsActive, LoadGeofenceID: f.LoadGeofenceID,
		})
	}
	for _, f := range d.fronts {
		c.Fronts = append(c.Fronts, mining.DraftFront{ID: f.ID, NodeID: f.NodeID, IsActive: f.IsActive})
	}
	for _, x := range d.dumps {
		c.Dumps = append(c.Dumps, mining.DraftDump{ID: x.ID, NodeID: x.NodeID, MaterialCode: x.MaterialCode, IsActive: x.IsActive})
	}
	for _, m := range d.materials {
		c.Materials = append(c.Materials, mining.DraftMaterial{Code: m.Code, IsActive: m.IsActive})
	}
	for _, t := range d.trucks {
		c.Trucks = append(c.Trucks, mining.DraftTruck{
			UnitID: t.UnitID, ModelID: t.ModelID, FleetID: t.FleetID, Status: mining.UnitStatus(d.status[t.UnitID]),
			Payloads: d.byModel[t.ModelID],
		})
	}
	return c
}

// validate is validate() of the old service: the first issue of the draft becomes 400 FLEET_INVALID.
func validate(ctx context.Context, draft mining.FleetDraft, d *editorData, editingID *string) error {
	issues := mining.ValidateFleetDraft(draft, d.draftContext(editingID))
	if len(issues) == 0 {
		return nil
	}
	return apperr.New(apperr.CodeFleetInvalid, FleetIssueText(ctx, issues[0], d.frontName(draft.LoadGeofenceID)), nil)
}

func noRoute(ctx context.Context) error {
	return apperr.New(apperr.CodeNoRoute, i18n.Tr(ctx,
		"Dumping point tidak tersambung ke front loading lewat jalan. Pilih dumping point lain atau perluas areanya."), nil)
}

// routeGeo is RouteGeo: a route with its line.
type routeGeo struct {
	edges   []byte // JSON list of {edge, dir}
	nodeIDs []string
	lengthM float64
	coords  [][2]float64
}

// plan is Plan of the old service: the preview plus the routes to write.
type plan struct {
	routeChanged bool
	haul, ret    routeGeo
	base         mining.FleetCycleBase
	figures      mining.FleetPlanFigures
	truckModel   string
	mixedModels  bool
	haulWrite    *road.Between // nil when the stored routes stay
	retWrite     *road.Between
	unit         string
}

func toGeo(r *road.Between) (routeGeo, error) {
	edges, err := json.Marshal(r.Edges)
	if err != nil {
		return routeGeo{}, fmt.Errorf("fleet: route edges: %w", err)
	}
	return routeGeo{edges: edges, nodeIDs: r.NodeIDs, lengthM: r.LengthM, coords: r.Coordinates}, nil
}

func eqStr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// stopMoved: a stop point of the loading or dumping area was moved in the Site Editor since the route was saved, so the
// route is calculated again.
func stopMoved(f *fleetRow, loadNode, dumpNode *string) bool {
	return !eqStr(f.HaulFrom, loadNode) || !eqStr(f.HaulTo, dumpNode)
}

// usesInactiveRoad: a saved route runs over a road that was switched off in the Site Editor, which counts as a changed
// route that is calculated again.
func (s *Service) usesInactiveRoad(ctx context.Context, db DBTX, routeIDs ...*string) (bool, error) {
	var ids []string
	for _, id := range routeIDs {
		if id != nil && *id != "" {
			ids = append(ids, *id)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	g, err := s.roads.Get(ctx)
	if err != nil {
		return false, fmt.Errorf("fleet: road graph: %w", err)
	}
	routes, err := storedRoutes(ctx, db, ids)
	if err != nil {
		return false, err
	}
	for _, r := range routes {
		var edges []edgeJSON
		if err := json.Unmarshal(r.Edges, &edges); err != nil {
			return false, fmt.Errorf("fleet: edges of %s: %w", r.ID, err)
		}
		for _, e := range edges {
			if edge, ok := g.Edge(e.Edge); ok && edge.Active != nil && !*edge.Active {
				return true, nil
			}
		}
	}
	return false, nil
}

func baseFromCalibration(c mining.FleetCalibration) mining.FleetCycleBase {
	return mining.FleetCycleBase{
		Passes: c.PassesPerTruck, LoadMin: c.LoadMin, HaulLoadedMin: c.HaulLoadedMin, DumpMin: c.DumpMin,
		ReturnEmptyMin: c.ReturnEmptyMin, CycleMinNoQueue: c.CycleTimeMinNoQueue, HaulKm: c.HaulKm,
	}
}

// planInput is the part of a draft the plan needs.
type planInput struct {
	loadGeofenceID string
	materialCode   string
	dumpGeofenceID string
	truckIDs       []string
}

// computePlan is computePlan of the old service: the routes and the planning figures. An existing fleet whose front and
// dumping area did not change (and whose roads are all active) keeps its stored routes; its base is calculated again
// only when the load time of the front changed in the Site Editor.
func (s *Service) computePlan(ctx context.Context, d *editorData, p planInput, existing *fleetRow) (*plan, error) {
	front, dump := d.front(p.loadGeofenceID), d.dump(p.dumpGeofenceID)
	if !hasStopPoints(front, dump) {
		return nil, noRoute(ctx)
	}
	loadMin := loadMinOf(front)
	routeChanged, err := s.planRouteChanged(ctx, existing, p, front, dump)
	if err != nil {
		return nil, err
	}
	models := d.truckModels(p.truckIDs)
	truckModel, ok := mining.DominantTruckModel(models, nil, d.byModel, p.materialCode)
	if !ok && existing != nil && !routeChanged {
		truckModel = existing.calibration().TruckModel
	}
	if truckModel == "" {
		return nil, apperr.New(apperr.CodeFleetInvalid, i18n.Tr(ctx,
			"Belum ada model truk dengan payload material ini. Isi payload di Master Data."), nil)
	}
	specs, err := modelSpecsByID(ctx, s.db)
	if err != nil {
		return nil, err
	}
	ts := specs[truckModel]
	pl := &plan{routeChanged: routeChanged, truckModel: truckModel, mixedModels: len(uniq(models)) > 1}
	if !routeChanged && hasRoutes(existing) {
		err = s.storedPlan(ctx, existing, pl, loadMin)
	} else {
		err = s.newPlan(ctx, front, dump, ts, pl, loadMin)
	}
	if err != nil {
		return nil, err
	}
	pl.figures = mining.PlanFigures(pl.base, mining.PlanParams{
		Trucks: float64(len(p.truckIDs)), Payload: d.byModel[truckModel][p.materialCode],
		// the excavator is not tracked: its fuel is outside the fleet's fuel ratio
		TruckWorkingLph: ts.workingLph(), LoaderWorkingLph: 0,
	})
	if m := d.material(p.materialCode); m != nil {
		pl.unit = mining.UnitLabel(m.Unit)
	}
	return pl, nil
}

// planRouteChanged: a new fleet always routes; an existing one only when its front or dumping area changed, a stop point
// moved, or a road of its saved routes is off.
func (s *Service) planRouteChanged(ctx context.Context, existing *fleetRow, p planInput, front *frontRow, dump *dumpRow) (bool, error) {
	if existing == nil {
		return true, nil
	}
	if existing.LoadGeofenceID != front.ID || !eqStr(existing.DumpGeofenceID, &p.dumpGeofenceID) ||
		stopMoved(existing, front.NodeID, dump.NodeID) {
		return true, nil
	}
	return s.usesInactiveRoad(ctx, s.db, existing.HaulRouteID, existing.ReturnRouteID)
}

// hasStopPoints: the front and the dumping area both have a stop point (`!front?.nodeId || !dump?.nodeId`).
func hasStopPoints(front *frontRow, dump *dumpRow) bool {
	return front != nil && front.NodeID != nil && *front.NodeID != "" &&
		dump != nil && dump.NodeID != nil && *dump.NodeID != ""
}

// truckModels are the models of the trucks in ids; an unknown truck counts for nothing (`.filter(Boolean)`).
func (d *editorData) truckModels(ids []string) []string {
	var models []string
	for _, id := range ids {
		if t := d.truck(id); t != nil && t.ModelID != "" {
			models = append(models, t.ModelID)
		}
	}
	return models
}

// hasRoutes: the fleet has both of its routes saved.
func hasRoutes(f *fleetRow) bool {
	return f.HaulRouteID != nil && *f.HaulRouteID != "" && f.ReturnRouteID != nil && *f.ReturnRouteID != ""
}

func uniq(xs []string) []string {
	var out []string
	for _, x := range xs {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// storedPlan fills the plan from the stored routes and calibration of the fleet; a front load time that changed in the
// Site Editor replaces the stored one in the cycle (the route stays).
func (s *Service) storedPlan(ctx context.Context, existing *fleetRow, pl *plan, loadMin float64) error {
	stored, err := storedRoutes(ctx, s.db, []string{*existing.HaulRouteID, *existing.ReturnRouteID})
	if err != nil {
		return err
	}
	g, err := s.roads.Get(ctx)
	if err != nil {
		return fmt.Errorf("fleet: road graph: %w", err)
	}
	geoOf := func(id string) (routeGeo, error) {
		i := slices.IndexFunc(stored, func(r storedRoute) bool { return r.ID == id })
		if i < 0 {
			return routeGeo{}, noRoute(ctx)
		}
		r := stored[i]
		coords, err := storedCoordinates(r, g)
		if err != nil {
			return routeGeo{}, err
		}
		return routeGeo{edges: r.Edges, nodeIDs: r.NodeIds, lengthM: r.LengthM, coords: coords}, nil
	}
	if pl.haul, err = geoOf(*existing.HaulRouteID); err != nil {
		return err
	}
	if pl.ret, err = geoOf(*existing.ReturnRouteID); err != nil {
		return err
	}
	pl.base = baseFromCalibration(existing.calibration())
	if math.Abs(pl.base.LoadMin-loadMin) >= loadMinTolerance {
		pl.base.CycleMinNoQueue = pl.base.CycleMinNoQueue - pl.base.LoadMin + loadMin
		pl.base.LoadMin = loadMin
	}
	return nil
}

// storedCoordinates is `r.geometry?.coordinates ?? routeBetween(g, from, to)?.coordinates ?? []`.
func storedCoordinates(r storedRoute, g *geo.RoadGraph) ([][2]float64, error) {
	if len(r.Geometry) > 0 {
		var geom struct {
			Coordinates [][2]float64 `json:"coordinates"`
		}
		if err := json.Unmarshal(r.Geometry, &geom); err != nil {
			return nil, fmt.Errorf("fleet: geometry of %s: %w", r.ID, err)
		}
		if geom.Coordinates != nil {
			return geom.Coordinates, nil
		}
	}
	if r.FromNode != nil && r.ToNode != nil {
		if b, ok := road.RouteBetween(g, *r.FromNode, *r.ToNode); ok {
			return b.Coordinates, nil
		}
	}
	return [][2]float64{}, nil
}

// newPlan routes the fleet from the front to the dumping stop point and back and calculates its cycle.
func (s *Service) newPlan(ctx context.Context, front *frontRow, dump *dumpRow, ts modelSpecs, pl *plan, loadMin float64) error {
	g, err := s.roads.Get(ctx)
	if err != nil {
		return fmt.Errorf("fleet: road graph: %w", err)
	}
	haul, okHaul := road.RouteBetween(g, *front.NodeID, *dump.NodeID)
	ret, okRet := road.RouteBetween(g, *dump.NodeID, *front.NodeID)
	if !okHaul || !okRet {
		return noRoute(ctx)
	}
	pl.haulWrite, pl.retWrite = &haul, &ret
	if pl.haul, err = toGeo(&haul); err != nil {
		return err
	}
	if pl.ret, err = toGeo(&ret); err != nil {
		return err
	}
	haulSteps, err := mining.PlanSteps(g, haul.Edges)
	if err != nil {
		return fmt.Errorf("fleet: haul steps: %w", err)
	}
	retSteps, err := mining.PlanSteps(g, ret.Edges)
	if err != nil {
		return fmt.Errorf("fleet: return steps: %w", err)
	}
	var speeds mining.TruckSpeedSpec
	if ts.Speed != nil {
		speeds = *ts.Speed
	}
	pl.base = mining.NewFleetCycleBase(mining.CycleBaseParams{
		LoadMin:    loadMin,
		TruckDumpS: ptrOr(ts.DumpS, defaultTruckDumpS),
		Speeds:     speeds, Haul: haulSteps, Ret: retSteps,
	})
	return nil
}

func ptrOr(p *float64, def float64) float64 {
	if p == nil {
		return def
	}
	return *p
}

// previewOf is the preview part of a plan (the old code dropped haulWrite, retWrite and unit).
func (p *plan) previewOf() FleetPreviewDTO {
	return FleetPreviewDTO{
		RouteChanged: p.routeChanged, Haul: p.haul.dto(), Ret: p.ret.dto(), Base: baseDTO(p.base), Plan: figuresDTO(p.figures),
		TruckModel: p.truckModel, MixedModels: p.mixedModels,
	}
}

func (r routeGeo) dto() FleetRouteGeoDTO {
	coords := make([][2]jsjson.Num, len(r.coords))
	for i, c := range r.coords {
		coords[i] = [2]jsjson.Num{jsjson.Num(c[0]), jsjson.Num(c[1])}
	}
	nodes := r.nodeIDs
	if nodes == nil {
		nodes = []string{}
	}
	return FleetRouteGeoDTO{
		Edges: FleetJSON{raw: r.edges}, NodeIDs: nodes, LengthM: jsjson.Num(r.lengthM),
		Geometry: FleetGeometryDTO{Type: "LineString", Coordinates: coords},
	}
}

func baseDTO(b mining.FleetCycleBase) FleetBaseDTO {
	return FleetBaseDTO{
		Passes: jsjson.Num(b.Passes), LoadMin: jsjson.Num(b.LoadMin), HaulLoadedMin: jsjson.Num(b.HaulLoadedMin),
		DumpMin: jsjson.Num(b.DumpMin), ReturnEmptyMin: jsjson.Num(b.ReturnEmptyMin),
		CycleMinNoQueue: jsjson.Num(b.CycleMinNoQueue), HaulKm: jsjson.Num(b.HaulKm),
	}
}

func figuresDTO(f mining.FleetPlanFigures) FleetPlanFiguresDTO {
	out := FleetPlanFiguresDTO{
		Trucks: jsjson.Num(f.Trucks), MF: jsjson.Num(f.MF), ProductivityPerHour: jsjson.Num(f.ProductivityPerHour),
		PerShiftEst: jsjson.Num(f.PerShiftEst), RitasePerTruckPerShift: jsjson.Num(f.RitasePerTruckPerShift),
		QueueMin: jsjson.Num(f.QueueMin), HangMin: jsjson.Num(f.HangMin),
	}
	if f.FuelRatioEst != nil {
		r := jsjson.Num(*f.FuelRatioEst)
		out.FuelRatioEst = &r
	}
	return out
}

// ------------------------------------------------------------------- read

// Setting is fleetSetting(): the data of the Setting fleet screen.
func (s *Service) Setting(ctx context.Context) (FleetSettingDTO, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return FleetSettingDTO{}, err
	}
	seeds, err := SeedFleetIDs(sitestate.From(ctx).Profile)
	if err != nil {
		return FleetSettingDTO{}, err
	}
	fleetName := make(map[string]string, len(d.fleets))
	for _, f := range d.fleets {
		fleetName[f.ID] = f.Name
	}
	out := FleetSettingDTO{
		MaxTrucks: d.maxTrucks, Moves: dispatch.MoveDTOs(d.moves),
		Fleets: make([]FleetCardDTO, len(d.fleets)), Fronts: make([]FleetFrontDTO, len(d.fronts)),
		Dumps: make([]FleetDumpDTO, len(d.dumps)), Trucks: make([]FleetTruckDTO, len(d.trucks)),
		Materials: make([]FleetMaterialDTO, len(d.materials)),
	}
	for i := range d.fleets {
		out.Fleets[i] = d.card(&d.fleets[i], slices.Contains(seeds, d.fleets[i].ID))
	}
	for i := range d.fronts {
		out.Fronts[i] = d.frontDTO(&d.fronts[i])
	}
	for i, x := range d.dumps {
		out.Dumps[i] = FleetDumpDTO{ID: x.ID, Name: x.Name, NodeID: x.NodeID, MaterialCode: x.MaterialCode, IsActive: x.IsActive}
	}
	for i, t := range d.trucks {
		out.Trucks[i] = d.truckDTO(t, fleetName)
	}
	for i, m := range d.materials {
		out.Materials[i] = FleetMaterialDTO{Code: m.Code, Name: m.Name, Unit: m.Unit, IsActive: m.IsActive}
	}
	return out, nil
}

// card is one FleetCard.
func (d *editorData) card(f *fleetRow, seed bool) FleetCardDTO {
	cal := f.calibration()
	mf := 0.0
	if f.IsActive {
		mf = mining.MatchFactor(mining.FleetLoadParams{
			Trucks: float64(len(f.TruckIDs)), LoadMin: cal.LoadMin, CycleMinNoQueue: cal.CycleTimeMinNoQueue,
		})
	}
	c := FleetCardDTO{
		ID: f.ID, Name: f.Name, IsActive: f.IsActive, HaulGroup: f.HaulGroup,
		MaterialCode: f.MaterialCode, MaterialName: f.MaterialName, MaterialUnit: f.MaterialUnit,
		LoadGeofenceID: f.LoadGeofenceID, LoadName: f.LoadName, DumpGeofenceID: f.DumpGeofenceID, DumpName: f.DumpName,
		TruckIDs:    f.TruckIDs,
		Calibration: FleetJSON{raw: f.CalibrationRaw}, MfPlan: jsjson.Num(mf), Seed: seed,
		UpdatedAt: jsjson.Time(f.UpdatedAt), UpdatedByName: f.UpdatedByName,
	}
	if c.TruckIDs == nil {
		c.TruckIDs = []string{}
	}
	if f.HaulKm != nil {
		km := jsjson.Num(*f.HaulKm)
		c.HaulKm = &km
	}
	c.DeleteBlock = deleteBlockOf(f, seed)
	return c
}

// Why a fleet cannot be deleted.
const (
	blockActive = "active"
	blockSeed   = "seed"
	blockUsed   = "used"
)

// deleteBlockOf is deleteBlockOf of the old service; nil when the fleet can be deleted.
func deleteBlockOf(f *fleetRow, seed bool) *string {
	var b string
	switch {
	case f.IsActive:
		b = blockActive
	case seed:
		b = blockSeed
	case f.Used:
		b = blockUsed
	default:
		return nil
	}
	return &b
}

func (d *editorData) frontDTO(g *frontRow) FleetFrontDTO {
	out := FleetFrontDTO{
		ID: g.ID, Name: g.Name, NodeID: g.NodeID, IsActive: g.IsActive, MaterialCode: g.MaterialCode,
		LoadMin: jsjson.Num(loadMinOf(g)),
	}
	if i := slices.IndexFunc(d.fleets, func(f fleetRow) bool { return f.IsActive && f.LoadGeofenceID == g.ID }); i >= 0 {
		out.UsedBy = &FleetUsedByDTO{ID: d.fleets[i].ID, Name: d.fleets[i].Name}
	}
	return out
}

func (d *editorData) truckDTO(t truckRow, fleetName map[string]string) FleetTruckDTO {
	out := FleetTruckDTO{UnitID: t.UnitID, ModelID: t.ModelID, FleetID: t.FleetID}
	if t.FleetID != nil {
		name, ok := fleetName[*t.FleetID]
		if !ok {
			name = *t.FleetID
		}
		out.FleetName = &name
	}
	if st, ok := d.status[t.UnitID]; ok {
		out.Status = &st
	}
	if p := d.payloads[t.ModelID]; p != nil {
		out.Payloads = *p
	}
	return out
}

// Plain is fleets() of M:site: GET /api/fleets.
func (s *Service) Plain(ctx context.Context) ([]FleetPlainDTO, error) {
	rows, err := plainFleets(ctx, s.db)
	if err != nil {
		return nil, err
	}
	out := make([]FleetPlainDTO, len(rows))
	for i, r := range rows {
		out[i] = FleetPlainDTO{
			ID: r.ID, Name: r.Name, LoaderUnitID: r.LoaderUnitID, MaterialCode: r.MaterialCode, MaterialName: r.MaterialName,
			MaterialUnit: r.MaterialUnit, IsActive: r.IsActive, LoadGeofenceID: r.LoadGeofenceID, DumpGeofenceID: r.DumpGeofenceID,
			DumpName: r.DumpName, HaulRouteID: r.HaulRouteID, ReturnRouteID: r.ReturnRouteID,
		}
	}
	return out, nil
}

// Preview is previewFleet: the routes and the figures of a fleet that is not saved.
func (s *Service) Preview(ctx context.Context, in PreviewInput) (FleetPreviewDTO, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return FleetPreviewDTO{}, err
	}
	var existing *fleetRow
	if in.FleetID != nil {
		if existing = d.fleet(*in.FleetID); existing == nil {
			return FleetPreviewDTO{}, apperr.NotFound(ctx, "Fleet")
		}
	}
	pl, err := s.computePlan(ctx, d, planInput{in.LoadGeofenceID, in.MaterialCode, in.DumpGeofenceID, in.TruckIDs}, existing)
	if err != nil {
		return FleetPreviewDTO{}, err
	}
	return pl.previewOf(), nil
}

// skipReason is the old catch of moveTrucks: the text of a business error as it is; anything else is logged and
// answered with the generic text. A validation error stands for the old ZodError of a command, which was no AppError.
func skipReason(ctx context.Context, err error, unitID string) string {
	var ae *apperr.Error
	if errors.As(err, &ae) && ae.Code != apperr.CodeValidation {
		return ae.Message
	}
	slog.ErrorContext(ctx, "perintah pindah fleet gagal", "unit", unitID, "err", err)
	return i18n.Tr(ctx, "Perintah ke {0} gagal dikirim. Kirim ulang dari papan Dispatch.", unitID)
}

// truckMove is one truck to give an assign_fleet order (FleetID nil takes it out of its fleet).
type truckMove struct {
	unitID  string
	fleetID *string
	refresh bool
}

// kindAssignFleet is the order kind of a fleet move.
const kindAssignFleet = "assign_fleet"

// notifyWait is afterCommit's `ms`: how long a save waits for Redis when it tells a tablet about new routes.
const notifyWait = time.Second

// moveTrucks gives each truck an ordinary assign_fleet order; a truck that is refused is skipped with its reason. A
// renewed order the truck does not need (dispatch.ErrOrderNotNeeded) is not reported: its tablet is only told to load
// the route and the dumping point again, because the tablets do not get `site_changed fleets`.
func (s *Service) moveTrucks(ctx context.Context, moves []truckMove, actor string) FleetSaveResultDTO {
	out := FleetSaveResultDTO{Orders: []FleetOrderRefDTO{}, Skipped: []FleetSkippedDTO{}}
	for _, m := range moves {
		o, err := s.orders.CreateOrder(ctx, dispatch.CreateOrderInput{UnitID: m.unitID, Kind: kindAssignFleet, FleetID: m.fleetID}, actor,
			dispatch.CreateOrderOpts{Refresh: m.refresh, Limited: !m.refresh}) // a renewed order adds no truck
		if errors.Is(err, dispatch.ErrOrderNotNeeded) {
			_, err := redisx.Race(ctx, notifyWait, func(ctx context.Context) (struct{}, error) {
				return struct{}{}, unitops.NotifyAssignmentChanged(ctx, s.rdb, m.unitID)
			})
			if err != nil {
				slog.WarnContext(ctx, "kabar rute baru ke tablet gagal", "unit", m.unitID, "err", err)
			}
			continue
		}
		if err != nil {
			// the fleet is saved: any error only skips this truck, it must not become a 500 with trucks half moved
			out.Skipped = append(out.Skipped, FleetSkippedDTO{UnitID: m.unitID, Reason: skipReason(ctx, err, m.unitID)})
			continue
		}
		out.Orders = append(out.Orders, FleetOrderRefDTO{ID: o.ID, UnitID: o.UnitID})
	}
	return out
}
