package unit

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

// Rows of the tab queries.
type (
	// SessionRow is one operator session of a unit with its P2H and fit check.
	SessionRow = dbgen.UnitSessionsRow
	// DailyRow is the ritase and volume of one production day.
	DailyRow = dbgen.UnitDailyByUnitRow
)

// Production is UnitProduction of the old repository: the production of one unit in a window, with the average time of
// each cycle phase (null phases are left out of the average, and a figure is nil when no cycle has it).
type Production struct {
	Ritase       int32
	Volume       float64
	MaterialUnit *string
	AvgCycleS    *float64
	QueueLoadS   *float64
	LoadS        *float64
	HaulS        *float64
	QueueDumpS   *float64
	DumpS        *float64
	ReturnS      *float64
}

// productionHead and productionTail are the one text of unitProduction; the old code put the column name in with
// `sql(...)`, here the two columns are two constants.
const (
	productionHead = `
    SELECT count(*)::int AS ritase, coalesce(sum(c.payload), 0)::float8 AS volume, max(m.unit) AS material_unit,
           avg(c.total_s) FILTER (WHERE c.total_s < $4)::float8 AS avg_cycle_s,
           avg(c.queue_load_s)::float8 AS queue_load_s, avg(c.load_s)::float8 AS load_s,
           avg(c.haul_s)::float8 AS haul_s, avg(c.queue_dump_s)::float8 AS queue_dump_s,
           avg(c.dump_s)::float8 AS dump_s, avg(c.return_s)::float8 AS return_s
    FROM cycle c JOIN material m ON m.code = c.material_code
    WHERE `
	productionTail = ` = $1
      AND c.dump_end_at >= $2 AND c.dump_end_at < $3 AND c.status <> 'suspect'`

	productionByUnitSQL   = productionHead + "c.unit_id" + productionTail
	productionByLoaderSQL = productionHead + "c.loader_unit_id" + productionTail
)

// UnitProduction is unitProduction: the production of one unit in [from, to). A loader (asLoader) counts the cycles it
// loaded, a truck its own; a cycle of maxCycleS or longer is left out of the average cycle time. Hand-written pgx: the averages are nullable aggregates, which sqlc types as NOT NULL.
func (r *Repository) UnitProduction(ctx context.Context, unitID string, from, to time.Time, asLoader bool, maxCycleS float64) (Production, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	sql := productionByUnitSQL
	if asLoader {
		sql = productionByLoaderSQL
	}
	rows, err := r.pool.Query(ctx, sql, unitID, from, to, maxCycleS)
	if err != nil {
		return Production{}, wrap("production", err)
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Production])
	if err != nil {
		return Production{}, wrap("production", err) // the old code threw "agregat produksi kosong"
	}
	return p, nil
}

// Sessions is sessionsForUnit: the operator sessions of the unit that overlap [from, to), newest first, at most 100.
func (r *Repository) Sessions(ctx context.Context, unitID string, from, to time.Time) ([]SessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.queries().UnitSessions(ctx, dbgen.UnitSessionsParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("sessions", err)
	}
	return nonNil(rows), nil
}

// Daily is unitDaily: the ritase and volume per production day.
func (r *Repository) Daily(ctx context.Context, unitID string, from, to time.Time, asLoader bool) ([]DailyRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := r.queries()
	if asLoader {
		rows, err := q.UnitDailyByLoader(ctx, dbgen.UnitDailyByLoaderParams{UnitID: unitID, FromTs: from, ToTs: to})
		if err != nil {
			return nil, wrap("daily", err)
		}
		out := make([]DailyRow, len(rows))
		for i, d := range rows {
			out[i] = DailyRow(d)
		}
		return out, nil
	}
	rows, err := q.UnitDailyByUnit(ctx, dbgen.UnitDailyByUnitParams{UnitID: unitID, FromTs: from, ToTs: to})
	if err != nil {
		return nil, wrap("daily", err)
	}
	return nonNil(rows), nil
}
