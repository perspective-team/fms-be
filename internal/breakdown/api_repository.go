package breakdown

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// ErrNotFound is returned by Get for an id that has no row.
var ErrNotFound = errors.New("breakdown: tidak ditemukan")

// selectSQL is SELECT of M:breakdowns/breakdowns.repository.ts (:70), unchanged. getSQL and listSQL add the WHERE of
// getBreakdown (:116) and listBoard (:108), unchanged except the placeholders. They are hand-written pgx and not sqlc:
// sqlc types the PostGIS, range and scalar sub-select columns as NOT NULL (and the replacement and return fleet as
// interface{}), which would fail to scan the NULLs they return.
const selectSQL = `
  SELECT b.id, b.unit_id, u.model_id AS unit_model, b.operator_id, o.full_name AS operator_name,
         b.category_code, c.name AS category_name, c.icon AS category_icon,
         lower(c.mttr_min) AS mttr_lo, upper(c.mttr_min) - 1 AS mttr_hi,
         b.description, b.source, b.status, b.location_label, ST_X(b.geom) AS lon, ST_Y(b.geom) AS lat,
         b.reported_at, b.acknowledged_at, b.mechanic_dispatched_at, b.mechanic_arrived_at, b.resolved_at, b.assigned_to,
         u.class AS unit_class,
         b.hm_at_report::float8 AS hm_at_report, b.hm_at_resolve::float8 AS hm_at_resolve, b.engine_seconds, b.hm_source,
         b.ready_eta_at, (SELECT au.full_name FROM app_user au WHERE au.id = b.ready_eta_by) AS ready_eta_by_name,
         coalesce(
           (SELECT o.unit_id FROM dispatch_order o
            WHERE o.kind = 'assign_fleet' AND o.status <> 'cancelled' AND (o.target->>'breakdownId')::bigint = b.id
            ORDER BY o.created_at DESC, o.id DESC LIMIT 1),
           (SELECT lr.replacement_unit_id FROM loader_replacement lr WHERE lr.breakdown_id = b.id
            ORDER BY lr.id DESC LIMIT 1)) AS replacement_unit_id,
         coalesce(
           (SELECT prev.fleet_id FROM fleet_assignment fa
            JOIN LATERAL (SELECT p.fleet_id FROM fleet_assignment p
                          WHERE p.unit_id = fa.unit_id AND p.id < fa.id ORDER BY p.id DESC LIMIT 1) prev ON true
            WHERE fa.breakdown_id = b.id AND fa.ended_at IS NULL AND fa.fleet_id IS NULL
            ORDER BY fa.id DESC LIMIT 1),
           (SELECT lr.fleet_id FROM loader_replacement lr
            WHERE lr.breakdown_id = b.id AND lr.returned_at IS NULL)) AS return_fleet_id
  FROM breakdown b
  JOIN unit u ON u.id = b.unit_id
  JOIN breakdown_category c ON c.code = b.category_code
  LEFT JOIN operator o ON o.id = b.operator_id`

// maxBoardRows is the `LIMIT 200` of listSQL (keep both in step).
const maxBoardRows = 200

const (
	getSQL  = selectSQL + ` WHERE b.id = $1`
	listSQL = selectSQL + ` WHERE b.status <> 'resolved' OR b.resolved_at >= $1 ORDER BY b.reported_at DESC LIMIT 200`
)

// get is getBreakdown(id): the DTO of one breakdown, ErrNotFound when there is none.
func get(ctx context.Context, db dbgen.DBTX, id int64) (BreakdownDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := scanDTO(db.QueryRow(ctx, getSQL, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return BreakdownDTO{}, ErrNotFound
	}
	if err != nil {
		return BreakdownDTO{}, fmt.Errorf("breakdown: get %d: %w", id, err)
	}
	return r, nil
}

// listBoard is listBoard(since): the open breakdowns and those resolved since `since`, newest report first, at most 200.
func listBoard(ctx context.Context, db dbgen.DBTX, since time.Time) ([]BreakdownDTO, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, listSQL, since.Truncate(time.Millisecond))
	if err != nil {
		return nil, fmt.Errorf("breakdown: list: %w", err)
	}
	defer rows.Close()
	out := make([]BreakdownDTO, 0, maxBoardRows)
	for rows.Next() {
		r, err := scanDTO(rows)
		if err != nil {
			return nil, fmt.Errorf("breakdown: list: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("breakdown: list: %w", err)
	}
	return out, nil
}

// scanDTO reads one row of selectSQL into the DTO (toDto of the old repository).
func scanDTO(row pgx.Row) (BreakdownDTO, error) {
	var (
		r            BreakdownDTO
		mttrLo       *int32
		mttrHi       *int32
		lon, lat     *float64
		hmReport     *float64
		hmResolve    *float64
		reportedAt   time.Time
		ack, disp    *time.Time
		arrived, res *time.Time
		eta          *time.Time
	)
	err := row.Scan(
		&r.ID, &r.UnitID, &r.UnitModel, &r.OperatorID, &r.OperatorName,
		&r.CategoryCode, &r.CategoryName, &r.CategoryIcon, &mttrLo, &mttrHi,
		&r.Description, &r.Source, &r.Status, &r.LocationLabel, &lon, &lat,
		&reportedAt, &ack, &disp, &arrived, &res, &r.AssignedTo,
		&r.UnitClass, &hmReport, &hmResolve, &r.EngineSeconds, &r.HMSource,
		&eta, &r.ReadyEtaByName, &r.ReplacementUnitID, &r.ReturnFleetID,
	)
	if err != nil {
		return BreakdownDTO{}, err
	}
	r.Lon, r.Lat = numPtr(lon), numPtr(lat)
	r.ReportedAt = jsjson.Time(reportedAt)
	r.AcknowledgedAt, r.MechanicDispatchedAt = timePtr(ack), timePtr(disp)
	r.MechanicArrivedAt, r.ResolvedAt, r.ReadyEtaAt = timePtr(arrived), timePtr(res), timePtr(eta)
	r.HMAtReport, r.HMAtResolve = numPtr(hmReport), numPtr(hmResolve)
	if mttrLo != nil && mttrHi != nil {
		r.MttrMin = &[2]int32{*mttrLo, *mttrHi}
	}
	return r, nil
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// appendDescription adds a line to the breakdown's description (appendDescription, breakdowns.repository.ts:127).
func appendDescription(ctx context.Context, db dbgen.DBTX, id int64, text string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).BreakdownAppendDescription(ctx, dbgen.BreakdownAppendDescriptionParams{Text: text, ID: id}); err != nil {
		return fmt.Errorf("breakdown: append description %d: %w", id, err)
	}
	return nil
}

// categoryExists is categoryExists (breakdowns.repository.ts:135).
func categoryExists(ctx context.Context, db dbgen.DBTX, code string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	_, err := dbgen.New(db).BreakdownCategoryExists(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("breakdown: category %s: %w", code, err)
	}
	return true, nil
}
