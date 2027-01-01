package replacement

// The SQL of Cari pengganti (M:replacements/replacements.repository.ts). Everything is sqlc (db/queries/replacement.sql)
// except fleetRows, truckRows and loaderOptionRows: their scalar sub-selects and array_agg cannot be typed by sqlc with
// the right nullability (CLAUDE.md rule 4), so they are hand-written pgx copied from the old text, with the class list as
// the only parameter.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
)

// DBTX is a pool or a transaction.
type DBTX = dbgen.DBTX

// modelSpecs is the part of `equipment_model.specs` read here; Passes keeps the jsonb key order (the answer shows it).
type modelSpecs struct {
	Passes jsjson.Object[float64] `json:"passes"`
	CycleS *float64               `json:"cycle_s"`
	Speed  *mining.TruckSpeedSpec `json:"speed"`
}

// passesMap is `specs.passes ?? {}` as a plain map.
func (s modelSpecs) passesMap() map[string]float64 {
	m := map[string]float64{}
	for _, k := range s.Passes.Keys() {
		m[k], _ = s.Passes.Get(k)
	}
	return m
}

func decodeSpecs(raw []byte) (modelSpecs, error) {
	var s modelSpecs
	if len(raw) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("replacement: model specs: %w", err)
	}
	return s, nil
}

type unitInfo = dbgen.ReplacementUnitInfoRow

// findUnit is unitInfo: nil when the unit does not exist.
func findUnit(ctx context.Context, db DBTX, id string) (*unitInfo, error) {
	r, err := dbgen.New(db).ReplacementUnitInfo(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no unit (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("replacement: unit %s: %w", id, err)
	}
	return &r, nil
}

// activeFleetOfLoader is the active fleet the excavator loads, nil when none.
func activeFleetOfLoader(ctx context.Context, db DBTX, unitID string) (*string, error) {
	id, err := dbgen.New(db).ReplacementActiveFleetOfLoader(ctx, &unitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no fleet (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("replacement: fleet of loader %s: %w", unitID, err)
	}
	return &id, nil
}

// openFleetOf is the fleet of the truck's open assignment, nil when it has none or no fleet.
func openFleetOf(ctx context.Context, db DBTX, unitID string) (*string, error) {
	rows, err := dbgen.New(db).ReplacementOpenFleetOf(ctx, unitID)
	if err != nil {
		return nil, fmt.Errorf("replacement: fleet of %s: %w", unitID, err)
	}
	if len(rows) == 0 {
		return nil, nil //nolint:nilnil // no open assignment (old null)
	}
	return rows[0], nil
}

type replacementOrder = dbgen.ReplacementOrderRow

// orderOfBreakdown is replacementOrder: the latest not cancelled replacement order of the breakdown, nil when none.
func orderOfBreakdown(ctx context.Context, db DBTX, breakdownID int64) (*replacementOrder, error) {
	r, err := dbgen.New(db).ReplacementOrder(ctx, breakdownID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // none (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("replacement: order of breakdown %d: %w", breakdownID, err)
	}
	return &r, nil
}

// fleetRow is the old FleetRow.
type fleetRow struct {
	ID           string
	Name         string
	IsActive     bool
	LoaderUnitID *string
	LoaderSpecs  *modelSpecs // nil: fleet keyed on a front without an excavator
	MaterialCode string
	MaterialName string
	Calibration  mining.FleetCalibration
	LoadNode     *string
	TruckIDs     []string
}

const fleetRowsSQL = `
    SELECT f.id, f.name, f.is_active, f.loader_unit_id, m.specs AS loader_specs, f.material_code,
           mt.name AS material_name, f.calibration, coalesce(lg.node_id, r.from_node) AS load_node,
           coalesce((SELECT array_agg(fa.unit_id ORDER BY fa.unit_id) FROM fleet_assignment fa
                     WHERE fa.fleet_id = f.id AND fa.ended_at IS NULL), '{}') AS truck_ids
    FROM fleet f
    LEFT JOIN unit u ON u.id = f.loader_unit_id
    LEFT JOIN equipment_model m ON m.id = u.model_id
    JOIN material mt ON mt.code = f.material_code
    LEFT JOIN geofence lg ON lg.id = f.load_geofence_id
    LEFT JOIN route r ON r.id = f.haul_route_id
    ORDER BY f.id`

func fleetRows(ctx context.Context, db DBTX) ([]fleetRow, error) {
	rows, err := db.Query(ctx, fleetRowsSQL)
	if err != nil {
		return nil, fmt.Errorf("replacement: fleets: %w", err)
	}
	defer rows.Close()
	var out []fleetRow
	for rows.Next() {
		var f fleetRow
		var specs, cal []byte
		err := rows.Scan(&f.ID, &f.Name, &f.IsActive, &f.LoaderUnitID, &specs, &f.MaterialCode, &f.MaterialName, &cal,
			&f.LoadNode, &f.TruckIDs)
		if err != nil {
			return nil, fmt.Errorf("replacement: scan fleets: %w", err)
		}
		if specs != nil {
			s, err := decodeSpecs(specs)
			if err != nil {
				return nil, err
			}
			f.LoaderSpecs = &s
		}
		_ = json.Unmarshal(cal, &f.Calibration) // jsonb is valid JSON; a field of another type stays 0 (old undefined)
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("replacement: fleets: %w", err)
	}
	return out, nil
}

// truckRow is the old TruckRow.
type truckRow struct {
	UnitID       string
	ModelID      string
	FleetID      *string
	Specs        modelSpecs
	OperatorName *string
}

const truckRowsSQL = `
    SELECT u.id AS unit_id, u.model_id, fa.fleet_id, m.specs,
           (SELECT o.full_name FROM operator_session s JOIN operator o ON o.id = s.operator_id
            WHERE s.unit_id = u.id AND s.logout_at IS NULL ORDER BY s.login_at DESC LIMIT 1) AS operator_name
    FROM unit u
    JOIN equipment_model m ON m.id = u.model_id
    LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
    WHERE u.class = ANY($1::text[]) AND u.is_active
      AND NOT EXISTS (SELECT 1 FROM dispatch_order d
                      WHERE d.unit_id = u.id AND d.kind = 'assign_fleet' AND d.status = 'sent')
    ORDER BY u.id`

// truckRows are the active haulers with their open fleet and the operator of the open session; a truck with a move
// order not yet accepted is left out (a new order would cancel that one).
func truckRows(ctx context.Context, db DBTX) ([]truckRow, error) {
	rows, err := db.Query(ctx, truckRowsSQL, mining.HaulerClasses)
	if err != nil {
		return nil, fmt.Errorf("replacement: trucks: %w", err)
	}
	defer rows.Close()
	var out []truckRow
	for rows.Next() {
		var t truckRow
		var specs []byte
		if err := rows.Scan(&t.UnitID, &t.ModelID, &t.FleetID, &specs, &t.OperatorName); err != nil {
			return nil, fmt.Errorf("replacement: scan trucks: %w", err)
		}
		if t.Specs, err = decodeSpecs(specs); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("replacement: trucks: %w", err)
	}
	return out, nil
}

// loaderOptionRow is the old LoaderOptionRow: an active excavator and the other active fleet that uses it.
type loaderOptionRow struct {
	UnitID        string
	ModelID       string
	Specs         modelSpecs
	FleetID       *string
	FleetName     *string
	FleetTruckIDs []string // nil when FleetID is nil
}

const loaderOptionRowsSQL = `
    SELECT u.id AS unit_id, u.model_id, m.specs, f.id AS fleet_id, f.name AS fleet_name,
           CASE WHEN f.id IS NULL THEN NULL ELSE
             coalesce((SELECT array_agg(fa.unit_id ORDER BY fa.unit_id) FROM fleet_assignment fa
                       WHERE fa.fleet_id = f.id AND fa.ended_at IS NULL), '{}') END AS fleet_truck_ids
    FROM unit u
    JOIN equipment_model m ON m.id = u.model_id
    LEFT JOIN fleet f ON f.loader_unit_id = u.id AND f.is_active AND f.id <> $2
    WHERE u.class = ANY($1::text[]) AND u.is_active
    ORDER BY u.id`

func loaderOptionRows(ctx context.Context, db DBTX, targetFleetID string) ([]loaderOptionRow, error) {
	rows, err := db.Query(ctx, loaderOptionRowsSQL, mining.LoaderClasses, targetFleetID)
	if err != nil {
		return nil, fmt.Errorf("replacement: loader options: %w", err)
	}
	defer rows.Close()
	var out []loaderOptionRow
	for rows.Next() {
		var o loaderOptionRow
		var specs []byte
		if err := rows.Scan(&o.UnitID, &o.ModelID, &specs, &o.FleetID, &o.FleetName, &o.FleetTruckIDs); err != nil {
			return nil, fmt.Errorf("replacement: scan loader options: %w", err)
		}
		if o.Specs, err = decodeSpecs(specs); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("replacement: loader options: %w", err)
	}
	return out, nil
}

func modelPayloads(ctx context.Context, db DBTX) ([]dbgen.ModelPayload, error) {
	rows, err := dbgen.New(db).ReplacementModelPayloads(ctx)
	if err != nil {
		return nil, fmt.Errorf("replacement: model payloads: %w", err)
	}
	return rows, nil
}

type openLoader = dbgen.ReplacementOpenLoaderRow

// openLoaderReplacement is the excavator replacement of the breakdown not given back yet, nil when none.
func openLoaderReplacement(ctx context.Context, db DBTX, breakdownID int64) (*openLoader, error) {
	r, err := dbgen.New(db).ReplacementOpenLoader(ctx, breakdownID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // none (old null)
	}
	if err != nil {
		return nil, fmt.Errorf("replacement: open loader replacement %d: %w", breakdownID, err)
	}
	return &r, nil
}

// lockPendingAssign locks the replacement unit until the transaction ends (the lock of dispatch.InsertOrder, so a plain
// order to it waits), then tells if it still has a move order not accepted yet.
func lockPendingAssign(ctx context.Context, tx DBTX, unitID string) (bool, error) {
	q := dbgen.New(tx)
	if err := q.ReplacementLockUnit(ctx, dispatch.OrderLockKey(unitID)); err != nil {
		return false, fmt.Errorf("replacement: lock %s: %w", unitID, err)
	}
	rows, err := q.ReplacementPendingAssign(ctx, unitID)
	if err != nil {
		return false, fmt.Errorf("replacement: pending move of %s: %w", unitID, err)
	}
	return len(rows) > 0, nil
}

// closeOpenMoves closes the fleet and dumping orders of the broken truck and returns the ids it cancelled. It runs before
// the assignment is written: orders first, the lock order of the worker.
func closeOpenMoves(ctx context.Context, tx DBTX, unitID string, at time.Time) ([]int64, error) {
	rows, err := dbgen.New(tx).ReplacementCloseOpenMoves(ctx, dbgen.ReplacementCloseOpenMovesParams{UnitID: unitID, At: at})
	if err != nil {
		return nil, fmt.Errorf("replacement: close orders of %s: %w", unitID, err)
	}
	var cancelled []int64
	for _, r := range rows {
		if r.Status == "cancelled" {
			cancelled = append(cancelled, r.ID)
		}
	}
	return cancelled, nil
}

// closeAssignment ends the broken truck's assignment in the fleet; 0 rows means it is out already (a second request).
func closeAssignment(ctx context.Context, tx DBTX, unitID, fleetID string, at time.Time) (int, error) {
	ids, err := dbgen.New(tx).ReplacementCloseAssignment(ctx, dbgen.ReplacementCloseAssignmentParams{At: &at, UnitID: unitID, FleetID: &fleetID})
	if err != nil {
		return 0, fmt.Errorf("replacement: close assignment of %s: %w", unitID, err)
	}
	return len(ids), nil
}

type detached = dbgen.ReplacementInsertDetachedParams

func insertDetachedAssignment(ctx context.Context, tx DBTX, p detached) error {
	if err := dbgen.New(tx).ReplacementInsertDetached(ctx, p); err != nil {
		return fmt.Errorf("replacement: detach %s: %w", p.UnitID, err)
	}
	return nil
}

// replaceAudit is the data of the breakdown_replace audit row (old `{ broken, replacement, fleetId }`).
type replaceAudit struct {
	Broken      string `json:"broken"`
	Replacement string `json:"replacement"`
	FleetID     string `json:"fleetId"`
}

func audit(ctx context.Context, tx DBTX, actor string, breakdownID int64, data replaceAudit) error {
	raw, err := jsjson.Marshal(data)
	if err != nil {
		return fmt.Errorf("replacement: audit data: %w", err)
	}
	err = dbgen.New(tx).ReplacementAudit(ctx, dbgen.ReplacementAuditParams{Actor: &actor, EntityID: strconv.FormatInt(breakdownID, 10), Data: raw})
	if err != nil {
		return fmt.Errorf("replacement: audit breakdown %d: %w", breakdownID, err)
	}
	return nil
}
