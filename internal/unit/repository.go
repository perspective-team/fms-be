// Package unit serves the control room unit routes (M:units): the list, the shift stats and summary of a unit, the
// Excel of the list, the four detail tabs (performance, fuel, safety, maintenance), the history and the GPS track.
package unit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
)

// queryTimeout bounds one repository call; the old code had no limit.
const queryTimeout = 30 * time.Second

// Rows of the sqlc queries keep their generated type under a unit name, so callers need no dbgen import.
type (
	// HmRow is one row of LastHm: the last hour meter of an active unit.
	HmRow = dbgen.UnitLastHmRow
	// TrackPointRow is one stored GPS point.
	TrackPointRow = dbgen.UnitTrackPointsRow
	// TrackActivityRow is one status span cut to the window.
	TrackActivityRow = dbgen.UnitTrackActivityRow
	// TrackEventRow is one marker of the playback.
	TrackEventRow = dbgen.UnitTrackEventsRow
)

// ListRow is UnitRow of the old repository: a unit with its model, fleet and the default operators of both crews.
type ListRow struct {
	ID            string
	Cls           string
	ModelID       string
	Brand         string
	Model         string
	Icon          string
	Year          *int16
	Role          *string
	FleetID       *string
	HasTablet     bool
	HasDashcam    bool
	PayloadSource *string
	RatedPayloadT *float64
	CrewAID       *string
	CrewAName     *string
	CrewBID       *string
	CrewBName     *string
}

// ShiftStats is UnitShiftStats of the old repository.
type ShiftStats struct {
	Ritase    int32
	Volume    float64
	AvgCycleS *float64
	AvgQueueS *float64
	FuelUsedL float64
	Overspeed int32
}

// BreakdownHm is the last breakdown of a unit with its hour meter at the report.
type BreakdownHm struct {
	HM            float64
	ReportedAt    time.Time
	EngineSeconds *int32
}

// Repository is the SQL side of M:units/units.repository.ts. Safe for concurrent use.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository returns a Repository on the pool.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func (r *Repository) queries() *dbgen.Queries { return dbgen.New(r.pool) }

func wrap(what string, err error) error { return fmt.Errorf("unit: %s: %w", what, err) }

// nonNil keeps an empty result as [] (a nil slice would encode as null where the old code had []).
func nonNil[T any](rows []T) []T {
	if rows == nil {
		return []T{}
	}
	return rows
}

const listSQL = `
    SELECT u.id, u.class AS cls, u.model_id, m.brand, m.model, m.icon, u.year, u.role,
           fa.fleet_id,
           (u.devices->>'tablet') IS NOT NULL AS has_tablet,
           (u.devices->>'dashcam') IS NOT NULL AS has_dashcam,
           m.specs->>'payload_source' AS payload_source,
           (m.specs->>'rated_payload_t')::float8 AS rated_payload_t,
           ra.operator_id AS crew_a_id, oa.full_name AS crew_a_name,
           rb.operator_id AS crew_b_id, ob.full_name AS crew_b_name
    FROM unit u
    JOIN equipment_model m ON m.id = u.model_id
    LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
    LEFT JOIN unit_roster ra ON ra.unit_id = u.id AND ra.crew = 'A'
    LEFT JOIN operator oa ON oa.id = ra.operator_id
    LEFT JOIN unit_roster rb ON rb.unit_id = u.id AND rb.crew = 'B'
    LEFT JOIN operator ob ON ob.id = rb.operator_id
    WHERE u.is_active
    ORDER BY u.id`

// List is listUnits: every active unit. Hand-written pgx: sqlc cannot give the jsonb scalars the right nullability.
func (r *Repository) List(ctx context.Context) ([]ListRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.pool.Query(ctx, listSQL)
	if err != nil {
		return nil, wrap("list", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ListRow])
	if err != nil {
		return nil, wrap("list", err)
	}
	return nonNil(out), nil
}

const shiftCyclesSQL = `
    SELECT count(*)::int AS ritase, coalesce(sum(payload), 0)::float8 AS volume, avg(total_s)::float8 AS avg_cycle_s,
           avg(queue_load_s)::float8 AS avg_queue_s
    FROM cycle WHERE unit_id = $1 AND shift_date = $2::date AND shift_code = $3 AND status <> 'suspect'`

// ShiftStats is unitShiftStats: the cycles of the shift (manual ones too, suspect ones not), the fuel and the overspeed events of [start, end).
func (r *Repository) ShiftStats(ctx context.Context, unitID, shiftDate, shiftCode string, start, end time.Time) (ShiftStats, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var s ShiftStats
	if err := r.pool.QueryRow(ctx, shiftCyclesSQL, unitID, pgnum.Date(shiftDate), shiftCode).
		Scan(&s.Ritase, &s.Volume, &s.AvgCycleS, &s.AvgQueueS); err != nil {
		return ShiftStats{}, wrap("shift cycles", err)
	}
	q := r.queries()
	fuel, err := q.UnitShiftFuel(ctx, dbgen.UnitShiftFuelParams{UnitID: unitID, FromTs: start, ToTs: end})
	if err != nil {
		return ShiftStats{}, wrap("shift fuel", err)
	}
	n, err := q.UnitShiftOverspeed(ctx, dbgen.UnitShiftOverspeedParams{UnitID: unitID, FromTs: start, ToTs: end})
	if err != nil {
		return ShiftStats{}, wrap("shift overspeed", err)
	}
	s.FuelUsedL, s.Overspeed = fuel, n
	return s, nil
}

// Exists is unitExists: the unit is there, active or not.
func (r *Repository) Exists(ctx context.Context, id string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if _, err := r.queries().UnitExists(ctx, id); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, wrap("exists", err)
	}
	return true, nil
}

// Class is unitClass: the class of the unit (dump_truck, excavator, ...), found false when the unit does not exist.
func (r *Repository) Class(ctx context.Context, id string) (cls string, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	cls, err = r.queries().UnitClass(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrap("class", err)
	}
	return cls, true, nil
}

// LastHm is lastHmByUnit: the last telemetry hour meter of every active unit, else its `hm_start`; one unit when
// unitID is set. Ordered by id.
func (r *Repository) LastHm(ctx context.Context, unitID *string) ([]HmRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitLastHm(ctx, unitID)
	if err != nil {
		return nil, wrap("last hm", err)
	}
	return nonNil(rows), nil
}

// LastBreakdownHm is lastBreakdownHm (HMBD): the hour meter at the report of the last breakdown that has one, with the
// report time and the engine seconds of that breakdown. Nil when there is none.
func (r *Repository) LastBreakdownHm(ctx context.Context, unitID string) (*BreakdownHm, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	row, err := r.queries().UnitLastBreakdownHm(ctx, unitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil means "none", like the old null
	}
	if err != nil {
		return nil, wrap("last breakdown hm", err)
	}
	return &BreakdownHm{HM: row.Hm, ReportedAt: row.ReportedAt, EngineSeconds: row.EngineSeconds}, nil
}

// OpenLoginAt is openLoginAt: the login time of the newest operator session still open on the unit, nil without one.
func (r *Repository) OpenLoginAt(ctx context.Context, unitID string) (*time.Time, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	at, err := r.queries().UnitOpenLoginAt(ctx, unitID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil means "none", like the old null
	}
	if err != nil {
		return nil, wrap("open login", err)
	}
	return &at, nil
}

// Track is track: the stored GPS points (about one per 5 seconds) of [from, to), at most 20000.
func (r *Repository) Track(ctx context.Context, unitID string, from, to time.Time) ([]TrackPointRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitTrackPoints(ctx, dbgen.UnitTrackPointsParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("track", err)
	}
	return nonNil(rows), nil
}

// TrackActivity is trackActivity: the status spans (unit_state_log) cut to the window, for the activity band.
func (r *Repository) TrackActivity(ctx context.Context, unitID string, from, to time.Time) ([]TrackActivityRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitTrackActivity(ctx, dbgen.UnitTrackActivityParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("track activity", err)
	}
	return nonNil(rows), nil
}

// TrackEvents is trackEvents: the overspeed, breakdown and cycle markers of [from, to).
func (r *Repository) TrackEvents(ctx context.Context, unitID string, from, to time.Time) ([]TrackEventRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitTrackEvents(ctx, dbgen.UnitTrackEventsParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("track events", err)
	}
	return nonNil(rows), nil
}
