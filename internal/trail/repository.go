// Package trail serves GET /api/site/trail (M:site/trail.*): where the haulers drove, as grid cell segments with the
// number of passes. The worker keeps the closed hours in `trail_hourly` (internal/rollup), so a window reads the rollup
// for its whole hours and the raw telemetry only at its edges.
package trail

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/mining"
)

const (
	// Grid is the grid cells per degree: 0,0001 degree, about 11 m at the site latitude (TRAIL_GRID of the old repo).
	Grid = 10_000
	// gap is how far before the window the first point of a segment may lie, so a cut hour keeps its edge segments (GAP_MS).
	gap       = 30 * time.Second
	hour      = int64(time.Hour / time.Millisecond)
	queryTime = 60 * time.Second
)

// Row is a segment between two grid cells (whole cells, cell / Grid = degrees), the direction normalised, with the number
// of passes N (TrailRow of the old repo).
type Row struct{ X1, Y1, X2, Y2, N int32 }

// Repository is the SQL side of trailSegments (DB:trail.ts). Safe for concurrent use.
type Repository struct{ pool *pgxpool.Pool }

// NewRepository returns a Repository on the pool.
func NewRepository(pool *pgxpool.Pool) *Repository { return &Repository{pool: pool} }

func wrap(what string, err error) error { return fmt.Errorf("trail: %s: %w", what, err) }

// ceilDiv and floorDiv are Math.ceil(a / b) and Math.floor(a / b) of two positive integers.
func ceilDiv(a, b int64) int64  { return (a + b - 1) / b }
func floorDiv(a, b int64) int64 { return a / b }

const spanSQL = `SELECT min(hour_start), max(hour_start) FROM trail_hourly WHERE hour_start >= $1 AND hour_start < $2`

// Segments is trailSegments: the trail of [from, to), optionally one fleet: whole hours that were summarised from the
// rollup, the rest from the telemetry. The old query joined the three parts and grouped once; each part is grouped here
// and the rows of the same segment are added, which gives the same numbers.
func (r *Repository) Segments(ctx context.Context, from, to time.Time, fleetID *string) ([]Row, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTime)
	defer cancel()
	q := dbgen.New(r.pool)
	raw := func(lo, hi time.Time) ([]Row, error) {
		rows, err := q.TrailRaw(ctx, dbgen.TrailRawParams{
			FleetID: fleetID, Grid: Grid, HaulerClasses: mining.HaulerClasses, WindowFrom: lo.Add(-gap), WindowTo: hi, Lo: lo,
		})
		if err != nil {
			return nil, wrap("raw", err)
		}
		return convert(rows), nil
	}
	h0 := ceilDiv(from.UnixMilli(), hour) * hour
	h1 := floorDiv(to.UnixMilli(), hour) * hour
	var cs, cm *time.Time
	if h1 > h0 {
		if err := r.pool.QueryRow(ctx, spanSQL, time.UnixMilli(h0).UTC(), time.UnixMilli(h1).UTC()).Scan(&cs, &cm); err != nil {
			return nil, wrap("rollup span", err)
		}
	}
	if cs == nil || cm == nil {
		return merge(raw(from, to))
	}
	ce := cm.Add(time.Duration(hour) * time.Millisecond)
	rolled, err := q.TrailRollup(ctx, dbgen.TrailRollupParams{FromHour: *cs, ToHour: ce, FleetID: fleetID})
	if err != nil {
		return nil, wrap("rollup", err)
	}
	parts := [][]Row{convertRollup(rolled)}
	if from.UnixMilli() < cs.UnixMilli() {
		rows, err := raw(from, *cs)
		if err != nil {
			return nil, err
		}
		parts = append(parts, rows)
	}
	if ce.UnixMilli() < to.UnixMilli() {
		rows, err := raw(ce, to)
		if err != nil {
			return nil, err
		}
		parts = append(parts, rows)
	}
	return merge(slices.Concat(parts...), nil)
}

func convert(rows []dbgen.TrailRawRow) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = Row{r.X1, r.Y1, r.X2, r.Y2, r.N}
	}
	return out
}

func convertRollup(rows []dbgen.TrailRollupRow) []Row {
	out := make([]Row, len(rows))
	for i, r := range rows {
		out[i] = Row{r.X1, r.Y1, r.X2, r.Y2, r.N}
	}
	return out
}

// merge adds the passes of equal segments and sorts by x1, y1, x2, y2 (`GROUP BY x1, y1, x2, y2 ORDER BY x1, y1, x2, y2`).
func merge(rows []Row, err error) ([]Row, error) {
	if err != nil {
		return nil, err
	}
	type key struct{ x1, y1, x2, y2 int32 }
	at := make(map[key]int, len(rows))
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		k := key{r.X1, r.Y1, r.X2, r.Y2}
		if i, ok := at[k]; ok {
			out[i].N += r.N
			continue
		}
		at[k] = len(out)
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Row) int {
		for _, c := range [][2]int32{{a.X1, b.X1}, {a.Y1, b.Y1}, {a.X2, b.X2}, {a.Y2, b.Y2}} {
			if c[0] != c[1] {
				if c[0] < c[1] {
					return -1
				}
				return 1
			}
		}
		return 0
	})
	return out, nil
}
