package dispatch

// SQL of the control-room half of the old dispatch module (M:dispatch/dispatch.repository.ts and DB:assignments.ts
// openTruckSessions, DB:materials.ts loadModelPayloads). The two board reads with PostGIS and scalar sub-selects
// (fleets, trucks) are hand-written pgx because sqlc cannot give their columns the right nullability (CLAUDE.md rule 4);
// everything else is sqlc in db/queries/dispatch_board.sql.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

// uniqueViolation is the Postgres error code of unique_violation.
const uniqueViolation = "23505"

// IsUniqueViolation is the old isUniqueViolation: Postgres 23505, optionally only for the given indexes.
func IsUniqueViolation(err error, constraints ...string) bool {
	var pe *pgconn.PgError
	if !errors.As(err, &pe) || pe.Code != uniqueViolation {
		return false
	}
	return len(constraints) == 0 || slices.Contains(constraints, pe.ConstraintName)
}

// OrderLockKey is the advisory lock key of a unit's orders: creating an order (check, cancel the old one, save) and
// "Cari pengganti" queue behind the same key.
func OrderLockKey(unitID string) string { return "order:" + unitID }

// fleetBoardRow is the old FleetBoardRow; the fields are in the column order of the query.
type fleetBoardRow struct {
	ID             string
	Name           string
	MaterialCode   string
	MaterialName   string
	MaterialUnit   string
	IsActive       bool
	LoadGeofenceID string
	LoadName       string
	DumpName       *string
	HaulKm         *float64
	Calibration    json.RawMessage
	LoadLon        *float64
	LoadLat        *float64
}

const boardFleetsSQL = `
SELECT f.id, f.name, f.material_code, m.name AS material_name,
       m.unit AS material_unit, f.is_active, f.load_geofence_id, lg.name AS load_name, dg.name AS dump_name,
       round((r.length_m / 1000)::numeric, 2) AS haul_km, f.calibration,
       ST_X(ST_Centroid(lg.geom))::float8 AS load_lon, ST_Y(ST_Centroid(lg.geom))::float8 AS load_lat
FROM fleet f
JOIN material m ON m.code = f.material_code
JOIN geofence lg ON lg.id = f.load_geofence_id
LEFT JOIN geofence dg ON dg.id = f.dump_geofence_id
LEFT JOIN route r ON r.id = f.haul_route_id
ORDER BY f.id`

// boardFleets is the old fleets(): every fleet with its front, material and areas, in id order.
func boardFleets(ctx context.Context, db DBTX) ([]fleetBoardRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, boardFleetsSQL)
	if err != nil {
		return nil, fmt.Errorf("dispatch: fleets: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[fleetBoardRow])
	if err != nil {
		return nil, fmt.Errorf("dispatch: fleets: %w", err)
	}
	return out, nil
}

// truckRow is the old TruckRow.
type truckRow struct {
	ID        string
	ModelID   string
	FleetID   *string
	CrewAName *string
	CrewBName *string
}

const boardTrucksSQL = `
SELECT u.id, u.model_id, fa.fleet_id,
       (SELECT o.full_name FROM unit_roster r JOIN operator o ON o.id = r.operator_id WHERE r.unit_id = u.id AND r.crew = 'A') AS crew_a_name,
       (SELECT o.full_name FROM unit_roster r JOIN operator o ON o.id = r.operator_id WHERE r.unit_id = u.id AND r.crew = 'B') AS crew_b_name
FROM unit u LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
WHERE u.class = ANY($1::text[]) AND u.is_active ORDER BY u.id`

// boardTrucks is the old trucks(): the active haulers with their open fleet and crews, in id order.
func boardTrucks(ctx context.Context, db DBTX) ([]truckRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, boardTrucksSQL, mining.HaulerClasses)
	if err != nil {
		return nil, fmt.Errorf("dispatch: trucks: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[truckRow])
	if err != nil {
		return nil, fmt.Errorf("dispatch: trucks: %w", err)
	}
	return out, nil
}

// recentOrders are the newest open order of every truck and up to 60 finished orders since the given time.
func recentOrders(ctx context.Context, db DBTX, since time.Time) ([]OrderDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchBoardRecentOrders(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("dispatch: recent orders: %w", err)
	}
	out := make([]OrderDTO, len(rows))
	for i, r := range rows {
		out[i] = toOrderDTO(dbgen.DispatchApiOrderRow(r))
	}
	return out, nil
}

// suggestionRow is one dispatch_suggestion of the board (old SuggestionRow).
type suggestionRow = dbgen.DispatchBoardSuggestionsRow

// suggestions are the newest 20 suggestions with one of the statuses (old suggestions).
func suggestions(ctx context.Context, db DBTX, status []string) ([]suggestionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchBoardSuggestions(ctx, status)
	if err != nil {
		return nil, fmt.Errorf("dispatch: suggestions: %w", err)
	}
	return rows, nil
}

// decided is a suggestion an open row was turned into (old `{ id, unitIds, toFleetId }`).
type decided struct {
	ID        int64
	UnitIDs   []string
	ToFleetID *string
}

// openSuggestionByID is the suggestion while it is still open; nil when it was decided or expired (old openSuggestion).
func openSuggestionByID(ctx context.Context, db DBTX, id int64) (*decided, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchBoardOpenSuggestion(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // not open (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: open suggestion %d: %w", id, err)
	}
	return &decided{ID: r.ID, UnitIDs: r.UnitIds, ToFleetID: r.ToFleetID}, nil
}

// decideSuggestion settles an open suggestion and resolves its alerts; nil when it was not open any more (old
// decideSuggestion). The two statements are not one transaction unless db is one, like the old code.
func decideSuggestion(ctx context.Context, db DBTX, id int64, status, userID string, at time.Time) (*decided, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	r, err := q.DispatchBoardDecideSuggestion(ctx, dbgen.DispatchBoardDecideSuggestionParams{
		Status: status, UserID: &userID, At: at, ID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // not open (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: decide suggestion %d: %w", id, err)
	}
	err = q.DispatchBoardResolveSuggestionAlerts(ctx, dbgen.DispatchBoardResolveSuggestionAlertsParams{
		At: at, UserID: &userID, RefID: &id,
	})
	if err != nil {
		return nil, fmt.Errorf("dispatch: resolve alerts of suggestion %d: %w", id, err)
	}
	return &decided{ID: r.ID, UnitIDs: r.UnitIds, ToFleetID: r.ToFleetID}, nil
}

// setFleetActive switches a fleet on or off. at is the site clock (not now()), by the control room user (the "Dari"
// of the loader card).
func setFleetActive(ctx context.Context, db DBTX, id string, active bool, by string, at time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).DispatchBoardSetFleetActive(ctx, dbgen.DispatchBoardSetFleetActiveParams{
		Active: active, At: at, By: &by, ID: id,
	})
	if err != nil {
		return fmt.Errorf("dispatch: set fleet %s active %t: %w", id, active, err)
	}
	return nil
}

// fleetConflict is another active fleet that uses the same loading front.
type fleetConflict struct{ ID, Name string }

// activeFleetConflict is the other active fleet on the same loading front; nil when there is none.
func activeFleetConflict(ctx context.Context, db DBTX, id string) (*fleetConflict, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).DispatchBoardActiveFleetConflict(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no conflict (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("dispatch: fleet conflict of %s: %w", id, err)
	}
	return &fleetConflict{ID: r.ID, Name: r.Name}, nil
}

// OpenMoves are the fleet orders not in force yet, oldest first; they count for the fleet limit.
func OpenMoves(ctx context.Context, db DBTX) ([]mining.FleetMove, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchBoardOpenMoves(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: open moves: %w", err)
	}
	out := make([]mining.FleetMove, len(rows))
	for i, r := range rows {
		out[i] = mining.FleetMove{UnitID: r.UnitID, FleetID: r.FleetID}
	}
	return out, nil
}

// lockFleetLimit makes the limited orders of one fleet wait for each other. It is taken before the order lock of the
// unit, always in that order.
func lockFleetLimit(ctx context.Context, tx DBTX, fleetID string) error {
	return lockKey(ctx, tx, "fleet-limit:"+fleetID)
}

func lockKey(ctx context.Context, tx DBTX, key string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(tx).DispatchBoardLockOrder(ctx, key); err != nil {
		return fmt.Errorf("dispatch: lock %s: %w", key, err)
	}
	return nil
}

// hasWaitingOrder says whether the unit has an order it did not start yet. It takes the order lock of the unit first, so
// no order can appear between this answer and the insert in the same transaction.
func hasWaitingOrder(ctx context.Context, tx DBTX, unitID string) (bool, error) {
	if err := lockKey(ctx, tx, OrderLockKey(unitID)); err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := dbgen.New(tx).DispatchBoardHasWaitingOrder(ctx, unitID)
	if err != nil {
		return false, fmt.Errorf("dispatch: waiting order of %s: %w", unitID, err)
	}
	return ok, nil
}

// hasDumpOverride says whether the truck's assignment has a dumping area of its own (Dumping now, Next to dump).
func hasDumpOverride(ctx context.Context, tx DBTX, unitID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	ok, err := dbgen.New(tx).DispatchBoardHasDumpOverride(ctx, unitID)
	if err != nil {
		return false, fmt.Errorf("dispatch: dump override of %s: %w", unitID, err)
	}
	return ok, nil
}

// truckSession is an open tablet session on a dump truck (old OpenTruckSession).
type truckSession = dbgen.DispatchBoardTruckSessionsRow

// openTruckSessions are the open tablet sessions on trucks with the accept time of the open assignment (the badge of
// the Dispatch board); simulator sessions are left out.
func openTruckSessions(ctx context.Context, db DBTX) ([]truckSession, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchBoardTruckSessions(ctx, mining.HaulerClasses)
	if err != nil {
		return nil, fmt.Errorf("dispatch: truck sessions: %w", err)
	}
	return rows, nil
}

// modelPayloads is the nominal payload of every model and material: model order, then material order, then code, so
// the first row of a model is the fallback of NominalPayloadFor (old loadModelPayloads).
func modelPayloads(ctx context.Context, db DBTX) ([]mining.PayloadRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).DispatchBoardModelPayloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("dispatch: model payloads: %w", err)
	}
	out := make([]mining.PayloadRow, len(rows))
	for i, r := range rows {
		out[i] = mining.PayloadRow{ModelID: r.ModelID, MaterialCode: r.MaterialCode, Payload: r.Payload}
	}
	return out, nil
}

// OrderRow is the row of a new dispatch_order (the parameter of the old insertOrder). Target is the `target` jsonb.
type OrderRow struct {
	UnitID       string
	Kind         string
	FleetID      *string
	RouteID      *string
	Target       map[string]any
	Note         *string
	CreatedBy    string
	At           time.Time
	SuggestionID *int64
}

// InsertedOrder is a saved order and the ids of the unaccepted orders of the unit it replaced.
type InsertedOrder struct {
	Order    OrderDTO
	Replaced []int64
}

// InsertOrder saves an order inside tx (old insertOrder with a transaction). One 'sent' order per unit: two dispatchers
// at once (also on two instances) queue behind the unit's lock, the older unaccepted orders are cancelled and their ids
// returned, so the cancellation can be told to the tablet and the board. db must be a transaction, or the lock is
// released at once.
func InsertOrder(ctx context.Context, db DBTX, o OrderRow) (InsertedOrder, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := lockKey(ctx, db, OrderLockKey(o.UnitID)); err != nil {
		return InsertedOrder{}, err
	}
	replaced, err := q.DispatchBoardCancelSent(ctx, o.UnitID)
	if err != nil {
		return InsertedOrder{}, fmt.Errorf("dispatch: cancel orders of %s: %w", o.UnitID, err)
	}
	if replaced == nil {
		replaced = []int64{}
	}
	target, err := jsjson.Marshal(o.Target)
	if err != nil {
		return InsertedOrder{}, fmt.Errorf("dispatch: target of order for %s: %w", o.UnitID, err)
	}
	r, err := q.DispatchBoardInsertOrder(ctx, dbgen.DispatchBoardInsertOrderParams{
		UnitID: o.UnitID, Kind: o.Kind, FleetID: o.FleetID, RouteID: o.RouteID, Target: target, Note: o.Note,
		CreatedBy: &o.CreatedBy, CreatedAt: o.At, SuggestionID: o.SuggestionID,
	})
	if err != nil {
		return InsertedOrder{}, fmt.Errorf("dispatch: insert order for %s: %w", o.UnitID, err)
	}
	return InsertedOrder{Order: toOrderDTO(dbgen.DispatchApiOrderRow(r)), Replaced: replaced}, nil
}
