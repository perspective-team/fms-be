package fleet

// The SQL of Setting fleet (M:fleets/fleets.repository.ts and DB:fleets.ts). Everything is sqlc (db/queries/fleet.sql)
// except fleetRows and loaderRows: their scalar sub-selects and lateral join cannot be typed by sqlc with the right
// nullability (CLAUDE.md rule 4), so they are hand-written pgx, parameterless, copied from the old text.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

// DBTX is a pool or a transaction: Setting fleet reads and writes inside the caller's transaction when it has one.
type DBTX = dbgen.DBTX

// fleetRow is the old FleetRow: a fleet with everything the editor card shows.
type fleetRow struct {
	ID             string
	Name           string
	IsActive       bool
	LoaderUnitID   string
	LoaderModel    string
	MaterialCode   string
	MaterialName   string
	MaterialUnit   string
	LoadGeofenceID *string
	LoadName       *string
	DumpGeofenceID *string
	DumpName       *string
	HaulRouteID    *string
	ReturnRouteID  *string
	HaulKm         *float64
	// HaulFrom and HaulTo are the ends of the stored haul route; they differ from the stop points of the areas when the
	// route must be calculated again.
	HaulFrom *string
	HaulTo   *string
	// LoadNode and DumpNode are the stop points of the loading and dumping area now (`geofence.node_id`).
	LoadNode         *string
	DumpNode         *string
	CalibrationRaw   []byte
	TruckIDs         []string
	Used             bool
	LoaderCrewAName  *string
	LoaderCrewBName  *string
	UpdatedAt        time.Time
	UpdatedByName    *string
	calibrationCache *mining.FleetCalibration
}

// calibration decodes the stored calibration; a key it does not have is 0 (the old code read it as undefined).
func (f *fleetRow) calibration() mining.FleetCalibration {
	if f.calibrationCache == nil {
		var c mining.FleetCalibration
		_ = json.Unmarshal(f.CalibrationRaw, &c) // jsonb is always valid JSON; a field of another type stays 0
		f.calibrationCache = &c
	}
	return *f.calibrationCache
}

const fleetRowsSQL = `
    SELECT f.id, f.name, f.is_active, f.loader_unit_id, u.model_id AS loader_model, f.material_code,
           m.name AS material_name, m.unit AS material_unit, f.load_geofence_id, lg.name AS load_name,
           f.dump_geofence_id, dg.name AS dump_name, f.haul_route_id, f.return_route_id,
           round((r.length_m / 1000)::numeric, 2)::float8 AS haul_km, r.from_node AS haul_from,
           r.to_node AS haul_to, lg.node_id AS load_node, dg.node_id AS dump_node, f.calibration,
           coalesce((SELECT array_agg(fa.unit_id ORDER BY fa.unit_id) FROM fleet_assignment fa
                     WHERE fa.fleet_id = f.id AND fa.ended_at IS NULL), '{}') AS truck_ids,
           (EXISTS (SELECT 1 FROM cycle c WHERE c.fleet_id = f.id)
             OR EXISTS (SELECT 1 FROM fleet_assignment fa WHERE fa.fleet_id = f.id)
             OR EXISTS (SELECT 1 FROM dispatch_order o WHERE o.fleet_id = f.id
                          OR o.route_id IN (f.haul_route_id, f.return_route_id))
             OR EXISTS (SELECT 1 FROM dispatch_suggestion s WHERE s.from_fleet_id = f.id OR s.to_fleet_id = f.id)
             OR EXISTS (SELECT 1 FROM message ms WHERE ms.conversation_id = 'broadcast:' || f.id)) AS used,
           (SELECT o.full_name FROM unit_roster ur JOIN operator o ON o.id = ur.operator_id WHERE ur.unit_id = f.loader_unit_id AND ur.crew = 'A') AS loader_crew_a_name,
           (SELECT o.full_name FROM unit_roster ur JOIN operator o ON o.id = ur.operator_id WHERE ur.unit_id = f.loader_unit_id AND ur.crew = 'B') AS loader_crew_b_name,
           f.updated_at, au.full_name AS updated_by_name
    FROM fleet f
    JOIN unit u ON u.id = f.loader_unit_id
    JOIN material m ON m.code = f.material_code
    LEFT JOIN geofence lg ON lg.id = f.load_geofence_id
    LEFT JOIN geofence dg ON dg.id = f.dump_geofence_id
    LEFT JOIN route r ON r.id = f.haul_route_id
    LEFT JOIN app_user au ON au.id = f.updated_by
    ORDER BY f.is_active DESC, length(f.id), f.id`

// fleetRows is every fleet for the editor cards and the validation context.
func fleetRows(ctx context.Context, db DBTX) ([]fleetRow, error) {
	rows, err := db.Query(ctx, fleetRowsSQL)
	if err != nil {
		return nil, fmt.Errorf("fleet: list: %w", err)
	}
	defer rows.Close()
	var out []fleetRow
	for rows.Next() {
		var f fleetRow
		err := rows.Scan(&f.ID, &f.Name, &f.IsActive, &f.LoaderUnitID, &f.LoaderModel, &f.MaterialCode,
			&f.MaterialName, &f.MaterialUnit, &f.LoadGeofenceID, &f.LoadName, &f.DumpGeofenceID, &f.DumpName,
			&f.HaulRouteID, &f.ReturnRouteID, &f.HaulKm, &f.HaulFrom, &f.HaulTo, &f.LoadNode, &f.DumpNode,
			&f.CalibrationRaw, &f.TruckIDs, &f.Used, &f.LoaderCrewAName, &f.LoaderCrewBName, &f.UpdatedAt,
			&f.UpdatedByName)
		if err != nil {
			return nil, fmt.Errorf("fleet: scan list: %w", err)
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fleet: list: %w", err)
	}
	return out, nil
}

// modelSpecs is the part of `equipment_model.specs` this module reads. Passes keeps the key order of the stored jsonb
// (the old Object.keys order), which dominantTruckModel follows.
type modelSpecs struct {
	Passes jsjson.Object[float64] `json:"passes"`
	CycleS *float64               `json:"cycle_s"`
	DumpS  *float64               `json:"dump_s"`
	Speed  *mining.TruckSpeedSpec `json:"speed"`
	Fuel   *struct {
		WorkingLph *float64 `json:"working_lph"`
	} `json:"fuel"`
}

// workingLph is `specs.fuel?.working_lph ?? 0`.
func (s modelSpecs) workingLph() float64 {
	if s.Fuel == nil || s.Fuel.WorkingLph == nil {
		return 0
	}
	return *s.Fuel.WorkingLph
}

// passesMap is the passes as a plain map (`specs.passes ?? {}`).
func (s modelSpecs) passesMap() map[string]float64 {
	m := map[string]float64{}
	for _, k := range s.Passes.Keys() {
		m[k], _ = s.Passes.Get(k)
	}
	return m
}

// loaderRow is an active loader with its loading area (the first one: active first, then by id).
type loaderRow struct {
	UnitID       string
	ModelID      string
	Specs        modelSpecs
	AreaID       *string
	AreaName     *string
	AreaNodeID   *string
	AreaActive   *bool
	AreaMaterial *string
}

const loaderRowsSQL = `
    SELECT u.id AS unit_id, u.model_id, m.specs,
           g.id AS area_id, g.name AS area_name, g.node_id AS area_node_id, g.is_active AS area_active,
           g.material_code AS area_material
    FROM unit u
    JOIN equipment_model m ON m.id = u.model_id
    LEFT JOIN LATERAL (
      SELECT id, name, node_id, is_active, material_code FROM geofence
      WHERE type = 'loading' AND loader_unit_id = u.id
      ORDER BY is_active DESC, id LIMIT 1
    ) g ON true
    WHERE u.class = ANY($1::text[]) AND u.is_active
    ORDER BY u.id`

// loaderRows is every active excavator and wheel loader with its loading area.
func loaderRows(ctx context.Context, db DBTX) ([]loaderRow, error) {
	rows, err := db.Query(ctx, loaderRowsSQL, mining.LoaderClasses)
	if err != nil {
		return nil, fmt.Errorf("fleet: loaders: %w", err)
	}
	defer rows.Close()
	var out []loaderRow
	for rows.Next() {
		var l loaderRow
		err := rows.Scan(&l.UnitID, &l.ModelID, &l.Specs, &l.AreaID, &l.AreaName, &l.AreaNodeID, &l.AreaActive, &l.AreaMaterial)
		if err != nil {
			return nil, fmt.Errorf("fleet: scan loaders: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("fleet: loaders: %w", err)
	}
	return out, nil
}

// dumpRow is a dumping area.
type dumpRow = dbgen.FleetDumpsRow

func dumpRows(ctx context.Context, db DBTX) ([]dumpRow, error) {
	rows, err := dbgen.New(db).FleetDumps(ctx)
	if err != nil {
		return nil, fmt.Errorf("fleet: dumps: %w", err)
	}
	return rows, nil
}

// truckRow is an active hauler with its open fleet.
type truckRow struct {
	UnitID  string
	ModelID string
	FleetID *string
}

func truckRows(ctx context.Context, db DBTX) ([]truckRow, error) {
	rows, err := dbgen.New(db).FleetTrucks(ctx, mining.HaulerClasses)
	if err != nil {
		return nil, fmt.Errorf("fleet: trucks: %w", err)
	}
	out := make([]truckRow, len(rows))
	for i, r := range rows {
		out[i] = truckRow{UnitID: r.UnitID, ModelID: r.ModelID, FleetID: r.FleetID}
	}
	return out, nil
}

// modelSpecsByID is modelSpecs() of the old repository: the specs of every equipment model.
func modelSpecsByID(ctx context.Context, db DBTX) (map[string]modelSpecs, error) {
	rows, err := dbgen.New(db).FleetModelSpecs(ctx)
	if err != nil {
		return nil, fmt.Errorf("fleet: model specs: %w", err)
	}
	out := make(map[string]modelSpecs, len(rows))
	for _, r := range rows {
		var s modelSpecs
		if err := json.Unmarshal(r.Specs, &s); err != nil {
			return nil, fmt.Errorf("fleet: specs of %s: %w", r.ID, err)
		}
		out[r.ID] = s
	}
	return out, nil
}

// materialRow is a material of the editor.
type materialRow = dbgen.FleetMaterialsRow

func materialRows(ctx context.Context, db DBTX) ([]materialRow, error) {
	rows, err := dbgen.New(db).FleetMaterials(ctx)
	if err != nil {
		return nil, fmt.Errorf("fleet: materials: %w", err)
	}
	return rows, nil
}

// payloadRows is loadModelPayloads: model order, then material order.
func payloadRows(ctx context.Context, db DBTX) ([]dbgen.ModelPayload, error) {
	rows, err := dbgen.New(db).FleetModelPayloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("fleet: payloads: %w", err)
	}
	return rows, nil
}

// storedRoute is a saved route of a fleet with its line.
type storedRoute = dbgen.FleetStoredRoutesRow

func storedRoutes(ctx context.Context, db DBTX, ids []string) ([]storedRoute, error) {
	rows, err := dbgen.New(db).FleetStoredRoutes(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("fleet: stored routes: %w", err)
	}
	return rows, nil
}

// plainFleets is fleets() of M:site/site.repository.ts, for GET /api/fleets.
func plainFleets(ctx context.Context, db DBTX) ([]dbgen.FleetListPlainRow, error) {
	rows, err := dbgen.New(db).FleetListPlain(ctx)
	if err != nil {
		return nil, fmt.Errorf("fleet: plain list: %w", err)
	}
	return rows, nil
}

func setLoadAreaMaterial(ctx context.Context, tx DBTX, geofenceID, materialCode string, at time.Time) error {
	err := dbgen.New(tx).FleetSetLoadAreaMaterial(ctx, dbgen.FleetSetLoadAreaMaterialParams{
		ID: geofenceID, MaterialCode: &materialCode, UpdatedAt: at,
	})
	if err != nil {
		return fmt.Errorf("fleet: load area material %s: %w", geofenceID, err)
	}
	return nil
}

// audit is the old repo.audit: entity is always fleet; data is the JSON of the action.
func audit(ctx context.Context, tx DBTX, actor, action, id string, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("fleet: audit data: %w", err)
	}
	err = dbgen.New(tx).FleetAudit(ctx, dbgen.FleetAuditParams{Actor: &actor, Action: action, EntityID: &id, Data: raw})
	if err != nil {
		return fmt.Errorf("fleet: audit %s %s: %w", action, id, err)
	}
	return nil
}

// Route and conversation ids (DB:fleets.ts:19).
func haulRouteID(fleetID string) string   { return "R-" + fleetID + "-HAUL" }
func returnRouteID(fleetID string) string { return "R-" + fleetID + "-RETURN" }
func broadcastID(fleetID string) string   { return "broadcast:" + fleetID }

// nextFleetID is F{max+1}; the advisory lock holds until the transaction ends.
func nextFleetID(ctx context.Context, tx DBTX) (string, error) {
	q := dbgen.New(tx)
	if err := q.FleetLockID(ctx); err != nil {
		return "", fmt.Errorf("fleet: lock id: %w", err)
	}
	n, err := q.FleetNextID(ctx)
	if err != nil {
		return "", fmt.Errorf("fleet: next id: %w", err)
	}
	return fmt.Sprintf("F%d", n), nil
}

// routeWrite is FleetRouteWrite: a haul or return route to save.
type routeWrite struct {
	ID, Name, Kind, FleetID string
	FromNode, ToNode        string
	NodeIDs                 []string
	Edges                   []edgeJSON
	LengthM                 float64
	Coordinates             [][2]float64
}

// edgeJSON is `{edge, dir}` as the old code stored it.
type edgeJSON struct {
	Edge string `json:"edge"`
	Dir  string `json:"dir"`
}

// minLinePoints is the fewest points of a LineString; a route with fewer is saved without a geometry.
const minLinePoints = 2

func upsertFleetRoute(ctx context.Context, tx DBTX, r routeWrite, actor string) error {
	edges, err := json.Marshal(r.Edges)
	if err != nil {
		return fmt.Errorf("fleet: route edges: %w", err)
	}
	var geojson *string
	if len(r.Coordinates) >= minLinePoints {
		raw, err := json.Marshal(struct {
			Type        string       `json:"type"`
			Coordinates [][2]float64 `json:"coordinates"`
		}{"LineString", r.Coordinates})
		if err != nil {
			return fmt.Errorf("fleet: route geometry: %w", err)
		}
		s := string(raw)
		geojson = &s
	}
	err = dbgen.New(tx).FleetUpsertRoute(ctx, dbgen.FleetUpsertRouteParams{
		ID: r.ID, Name: r.Name, Kind: r.Kind, FleetID: &r.FleetID, FromNode: &r.FromNode, ToNode: &r.ToNode,
		NodeIds: r.NodeIDs, Edges: edges, LengthM: &r.LengthM, Geojson: geojson, CreatedBy: &actor,
	})
	if err != nil {
		return fmt.Errorf("fleet: route %s: %w", r.ID, err)
	}
	return nil
}

// fleetWrite is FleetWrite: a new fleet.
type fleetWrite struct {
	ID, Name, LoaderUnitID, MaterialCode string
	LoadGeofenceID, DumpGeofenceID       string
	IsActive                             bool
	Calibration                          mining.FleetCalibration
	Actor                                string
	At                                   time.Time
}

// insertFleet saves the fleet and its broadcast conversation. The routes R-{id}-HAUL and R-{id}-RETURN must exist.
func insertFleet(ctx context.Context, tx DBTX, f fleetWrite) error {
	cal, err := json.Marshal(f.Calibration)
	if err != nil {
		return fmt.Errorf("fleet: calibration: %w", err)
	}
	q := dbgen.New(tx)
	haul, ret := haulRouteID(f.ID), returnRouteID(f.ID)
	err = q.FleetInsert(ctx, dbgen.FleetInsertParams{
		ID: f.ID, Name: f.Name, LoaderUnitID: f.LoaderUnitID, MaterialCode: f.MaterialCode,
		LoadGeofenceID: &f.LoadGeofenceID, DumpGeofenceID: &f.DumpGeofenceID, HaulRouteID: &haul, ReturnRouteID: &ret,
		IsActive: f.IsActive, Calibration: cal, At: f.At, Actor: &f.Actor,
	})
	if err != nil {
		return fmt.Errorf("fleet: insert %s: %w", f.ID, err)
	}
	err = q.FleetUpsertConversation(ctx, dbgen.FleetUpsertConversationParams{ID: broadcastID(f.ID), FleetID: &f.ID, Title: f.Name})
	if err != nil {
		return fmt.Errorf("fleet: conversation of %s: %w", f.ID, err)
	}
	return nil
}

// fleetPatch is FleetPatch: nil fields are left as they are. Calibration is the JSON of the calibration (nil: unchanged).
type fleetPatch struct {
	Name, LoaderUnitID, MaterialCode *string
	LoadGeofenceID, DumpGeofenceID   *string
	IsActive                         *bool
	Calibration                      json.RawMessage
	Actor                            string
	At                               time.Time
}

// calibrationJSON is the JSON a calibration is stored as.
func calibrationJSON(c mining.FleetCalibration) (json.RawMessage, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("fleet: calibration: %w", err)
	}
	return raw, nil
}

// updateFleet sets the fields of the patch (and the title of the broadcast conversation when the name changes).
func updateFleet(ctx context.Context, tx DBTX, id string, p fleetPatch) error {
	q := dbgen.New(tx)
	err := q.FleetUpdate(ctx, dbgen.FleetUpdateParams{
		At: p.At, Actor: &p.Actor, Name: p.Name, LoaderUnitID: p.LoaderUnitID, MaterialCode: p.MaterialCode,
		LoadGeofenceID: p.LoadGeofenceID, DumpGeofenceID: p.DumpGeofenceID, IsActive: p.IsActive, Calibration: p.Calibration, ID: id,
	})
	if err != nil {
		return fmt.Errorf("fleet: update %s: %w", id, err)
	}
	if p.Name != nil {
		if err := q.FleetRenameConversation(ctx, dbgen.FleetRenameConversationParams{ID: broadcastID(id), Title: *p.Name}); err != nil {
			return fmt.Errorf("fleet: rename conversation of %s: %w", id, err)
		}
	}
	return nil
}

// deleteFleet removes the fleet, its routes and its broadcast conversation. The caller made sure it is unused.
func deleteFleet(ctx context.Context, tx DBTX, id string) error {
	q := dbgen.New(tx)
	if err := q.FleetDeleteConversation(ctx, broadcastID(id)); err != nil {
		return fmt.Errorf("fleet: delete conversation of %s: %w", id, err)
	}
	if err := q.FleetDelete(ctx, id); err != nil {
		return fmt.Errorf("fleet: delete %s: %w", id, err)
	}
	err := q.FleetDeleteRoutes(ctx, dbgen.FleetDeleteRoutesParams{FleetID: &id, HaulID: haulRouteID(id), ReturnID: returnRouteID(id)})
	if err != nil {
		return fmt.Errorf("fleet: delete routes of %s: %w", id, err)
	}
	return nil
}

// lockFleetLoader holds the fleet until the transaction ends and reads its loader and active flag now; false when
// the fleet is gone.
func lockFleetLoader(ctx context.Context, tx DBTX, fleetID string) (loaderUnitID string, isActive, found bool, err error) {
	q := dbgen.New(tx)
	if err := q.FleetLockLoader(ctx, "loader-replace:"+fleetID); err != nil {
		return "", false, false, fmt.Errorf("fleet: lock loader of %s: %w", fleetID, err)
	}
	r, err := q.FleetLoaderForUpdate(ctx, fleetID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, fmt.Errorf("fleet: loader of %s: %w", fleetID, err)
	}
	return r.LoaderUnitID, r.IsActive, true, nil
}

// loadAreasOf are the loading areas of this excavator except exceptID (nil: none excluded).
func loadAreasOf(ctx context.Context, tx DBTX, unitID string, exceptID *string) ([]string, error) {
	ids, err := dbgen.New(tx).FleetLoadAreasOf(ctx, dbgen.FleetLoadAreasOfParams{UnitID: &unitID, ExceptID: exceptID})
	if err != nil {
		return nil, fmt.Errorf("fleet: loading areas of %s: %w", unitID, err)
	}
	return ids, nil
}

// setAreaLoader gives the loading areas to a unit (nil: no loader).
func setAreaLoader(ctx context.Context, tx DBTX, ids []string, unitID *string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	if err := dbgen.New(tx).FleetSetAreaLoader(ctx, dbgen.FleetSetAreaLoaderParams{UnitID: unitID, At: at, Ids: ids}); err != nil {
		return fmt.Errorf("fleet: area loader: %w", err)
	}
	return nil
}

// replacementRow is insertLoaderReplacement's argument.
type replacementRow struct {
	BreakdownID       int64
	FleetID           string
	BrokenUnitID      string
	ReplacementUnitID string
	DonorFleetID      *string
	FreedAreaIDs      []string
	PrevCalibration   json.RawMessage
	Actor             string
	At                time.Time
}

func insertLoaderReplacement(ctx context.Context, tx DBTX, r replacementRow) (int64, error) {
	id, err := dbgen.New(tx).FleetInsertLoaderReplacement(ctx, dbgen.FleetInsertLoaderReplacementParams{
		BreakdownID: r.BreakdownID, FleetID: r.FleetID, BrokenUnitID: r.BrokenUnitID, ReplacementUnitID: r.ReplacementUnitID,
		DonorFleetID: r.DonorFleetID, FreedAreaIds: r.FreedAreaIDs, PrevCalibration: r.PrevCalibration, At: r.At, Actor: &r.Actor,
	})
	if err != nil {
		return 0, fmt.Errorf("fleet: insert replacement: %w", err)
	}
	return id, nil
}

// closeLoaderReplacement closes an open replacement; false when it was closed already.
func closeLoaderReplacement(ctx context.Context, tx DBTX, id int64, actor string, at time.Time) (bool, error) {
	n, err := dbgen.New(tx).FleetCloseLoaderReplacement(ctx, dbgen.FleetCloseLoaderReplacementParams{ID: id, ReturnedAt: &at, ReturnedBy: &actor})
	if err != nil {
		return false, fmt.Errorf("fleet: close replacement %d: %w", id, err)
	}
	return n > 0, nil
}
