package overlay

// SQL of the design overlays (M:site-map/overlay.repository.ts). The plain statements come from db/queries/overlay.sql.
// The row reads (COLS: real elevations rounded in SQL, the bounds as a jsonb array) and toWgs84Many are hand-written pgx
// (CLAUDE.md rule 4: PostGIS and expressions sqlc cannot type with the right nullability, and a many-argument unnest).
// Every function takes a pool, a connection or a transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

const (
	queryTimeout = 5 * time.Second
	// transformTimeout bounds toWgs84Many and the insert of a big design (up to 100000 vertices).
	transformTimeout = 30 * time.Second
)

// Row is an OverlayRow: a list row without the features; Bounds is [west, south, east, north].
type Row struct {
	ID, Name, SourceName string
	Epsg                 int
	LineCount            int
	PointCount           int
	ElevMin, ElevMax     *float64
	Bounds               [4]float64
	IsVisible            bool
	CreatedBy            string
	CreatedAt            time.Time
}

// cols is COLS: elev_min/max are real, rounded so 275.1 does not come back as 275.1000061.
const cols = `
  id, name, source_name, epsg, line_count, point_count,
  round(elev_min::numeric, 3)::float8 AS elev_min, round(elev_max::numeric, 3)::float8 AS elev_max,
  jsonb_build_array(ST_XMin(bounds), ST_YMin(bounds), ST_XMax(bounds), ST_YMax(bounds)) AS bounds,
  is_visible, created_by, created_at`

func scanRow(row pgx.Row) (Row, error) {
	var r Row
	var bounds []byte
	if err := row.Scan(&r.ID, &r.Name, &r.SourceName, &r.Epsg, &r.LineCount, &r.PointCount, &r.ElevMin, &r.ElevMax,
		&bounds, &r.IsVisible, &r.CreatedBy, &r.CreatedAt); err != nil {
		return Row{}, err
	}
	var b []float64
	if err := json.Unmarshal(bounds, &b); err != nil || len(b) != len(r.Bounds) {
		return Row{}, fmt.Errorf("overlay: bounds %s: %w", bounds, err)
	}
	copy(r.Bounds[:], b)
	return r, nil
}

// toWgs84SQL is toWgs84Many: drawing coordinates (epsg) to WGS84 for all points at once, order kept, 7 decimals.
const toWgs84SQL = `
SELECT round(ST_X(g)::numeric, 7)::float8 AS lon, round(ST_Y(g)::numeric, 7)::float8 AS lat
FROM unnest($1::float8[], $2::float8[]) WITH ORDINALITY AS t(x, y, n),
     LATERAL ST_Transform(ST_SetSRID(ST_MakePoint(t.x, t.y), $3::int), 4326) AS g
ORDER BY t.n`

func toWgs84Many(ctx context.Context, db dbgen.DBTX, pts [][2]float64, epsg int) ([][2]float64, error) {
	ctx, cancel := context.WithTimeout(ctx, transformTimeout)
	defer cancel()
	xs, ys := make([]float64, len(pts)), make([]float64, len(pts))
	for i, p := range pts {
		xs[i], ys[i] = p[0], p[1]
	}
	rows, err := db.Query(ctx, toWgs84SQL, xs, ys, epsg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([][2]float64, 0, len(pts))
	for rows.Next() {
		var p [2]float64
		if err := rows.Scan(&p[0], &p[1]); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// insertRow is the row a create writes.
type insertRow struct {
	Name, SourceName string
	Epsg             int
	Data             []byte
	Sum              summary
	Actor            string
}

const insertSQL = `
INSERT INTO site_overlay (id, name, source_name, epsg, features, line_count, point_count, elev_min, elev_max,
                          bounds, created_by)
VALUES ('OV-' || lpad(nextval('site_overlay_seq')::text, 4, '0'), $1, $2, $3, $4::jsonb, $5, $6, $7, $8,
        ST_MakeEnvelope($9, $10, $11, $12, 4326), $13)
RETURNING ` + cols

func insert(ctx context.Context, db dbgen.DBTX, r insertRow) (Row, error) {
	ctx, cancel := context.WithTimeout(ctx, transformTimeout)
	defer cancel()
	b := r.Sum.Bounds
	row, err := scanRow(db.QueryRow(ctx, insertSQL, r.Name, r.SourceName, r.Epsg, r.Data, r.Sum.LineCount,
		r.Sum.PointCount, r.Sum.ElevMin, r.Sum.ElevMax, b[0], b[1], b[2], b[3], r.Actor))
	if err != nil {
		return Row{}, fmt.Errorf("overlay: insert: %w", err)
	}
	return row, nil
}

func list(ctx context.Context, db dbgen.DBTX) ([]Row, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, `SELECT `+cols+` FROM site_overlay ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, fmt.Errorf("overlay: list: %w", err)
	}
	defer rows.Close()
	out := []Row{}
	for rows.Next() {
		r, err := scanRow(rows)
		if err != nil {
			return nil, fmt.Errorf("overlay: list: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// findForUpdate locks the row; nil when there is none.
func findForUpdate(ctx context.Context, db dbgen.DBTX, id string) (*Row, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := scanRow(db.QueryRow(ctx, `SELECT `+cols+` FROM site_overlay WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("overlay: find %s: %w", id, err)
	}
	return &r, nil
}

func setVisible(ctx context.Context, db dbgen.DBTX, id string, visible bool) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).OverlaySetVisible(ctx, dbgen.OverlaySetVisibleParams{IsVisible: visible, ID: id}); err != nil {
		return fmt.Errorf("overlay: set visible %s: %w", id, err)
	}
	return nil
}

func remove(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).OverlayRemove(ctx, id); err != nil {
		return fmt.Errorf("overlay: remove %s: %w", id, err)
	}
	return nil
}

func audit(ctx context.Context, db dbgen.DBTX, actor, action, id string, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).OverlayAudit(ctx, dbgen.OverlayAuditParams{Actor: actor, Action: action, EntityID: id, Data: data})
	if err != nil {
		return fmt.Errorf("overlay: audit %s: %w", action, err)
	}
	return nil
}

// visibleRow is a shown overlay with its features as stored (jsonb text).
type visibleRow struct {
	ID, Name string
	Data     json.RawMessage
}

func visible(ctx context.Context, db dbgen.DBTX) ([]visibleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, transformTimeout)
	defer cancel()
	rows, err := dbgen.New(db).OverlayVisible(ctx)
	if err != nil {
		return nil, fmt.Errorf("overlay: visible: %w", err)
	}
	out := make([]visibleRow, len(rows))
	for i, r := range rows {
		out[i] = visibleRow(r)
	}
	return out, nil
}
