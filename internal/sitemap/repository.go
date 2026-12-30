package sitemap

// SQL of the base maps (M:site-map/basemap.repository.ts), db/queries/sitemap.sql.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
)

const queryTimeout = 5 * time.Second

// basemapRow is BasemapDbRow. Bounds is [west, south, east, north] or nil.
type basemapRow struct {
	ID          string
	Name        string
	SourceName  string
	SourceKind  string
	SourceBytes int64
	PartsTotal  int32
	Status      string
	ErrorCode   *string
	Bounds      []float64
	MinZoom     *int16
	MaxZoom     *int16
	TilesBytes  *int64
	IsActive    bool
	CreatedBy   string
	CreatedAt   time.Time
	ProcessedAt *time.Time
}

// fromRow decodes a row; the four selects return the same columns, so each row type converts to SitemapListRow.
func fromRow(r dbgen.SitemapListRow) (basemapRow, error) {
	out := basemapRow{
		ID: r.ID, Name: r.Name, SourceName: r.SourceName, SourceKind: r.SourceKind, SourceBytes: r.SourceBytes,
		PartsTotal: r.PartsTotal, Status: r.Status, ErrorCode: r.ErrorCode, MinZoom: r.MinZoom, MaxZoom: r.MaxZoom,
		TilesBytes: r.TilesBytes, IsActive: r.IsActive, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, ProcessedAt: r.ProcessedAt,
	}
	if len(r.Bounds) > 0 && string(r.Bounds) != "null" {
		if err := json.Unmarshal(r.Bounds, &out.Bounds); err != nil {
			return basemapRow{}, fmt.Errorf("sitemap: bounds: %w", err)
		}
	}
	return out, nil
}

func one(r dbgen.SitemapListRow, err error) (*basemapRow, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sitemap: baca peta dasar: %w", err)
	}
	row, err := fromRow(r)
	return &row, err
}

type uploadWrite struct {
	name, sourceName, sourceKind string
	bytes                        int64
	partsTotal                   int32
	actor                        string
}

func insertUpload(ctx context.Context, db dbgen.DBTX, w uploadWrite) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	id, err := dbgen.New(db).SitemapInsertUpload(ctx, dbgen.SitemapInsertUploadParams{
		Name: w.name, SourceName: w.sourceName, SourceKind: w.sourceKind, SourceBytes: w.bytes, PartsTotal: w.partsTotal,
		CreatedBy: w.actor,
	})
	if err != nil {
		return "", fmt.Errorf("sitemap: simpan upload: %w", err)
	}
	return id, nil
}

func find(ctx context.Context, db dbgen.DBTX, id string) (*basemapRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).SitemapFind(ctx, id)
	return one(dbgen.SitemapListRow(r), err)
}

func findForUpdate(ctx context.Context, tx pgx.Tx, id string) (*basemapRow, error) {
	r, err := dbgen.New(tx).SitemapFindForUpdate(ctx, id)
	return one(dbgen.SitemapListRow(r), err)
}

func list(ctx context.Context, db dbgen.DBTX) ([]basemapRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).SitemapList(ctx)
	if err != nil {
		return nil, fmt.Errorf("sitemap: daftar peta dasar: %w", err)
	}
	out := make([]basemapRow, len(rows))
	for i, r := range rows {
		if out[i], err = fromRow(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// active is the active row, nil when none (the old `const [row] = ...`: the first one).
func active(ctx context.Context, db dbgen.DBTX) (*basemapRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).SitemapActive(ctx)
	if err != nil {
		return nil, wrap("peta aktif", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return one(dbgen.SitemapListRow(rows[0]), nil)
}

// previewShapes is the lines of the active roads and the active geofences.
func previewShapes(ctx context.Context, db dbgen.DBTX) ([][][]float64, []previewArea, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	segments, err := q.CtxRoadSegments(ctx)
	if err != nil {
		return nil, nil, wrap("jalan", err)
	}
	fences, err := q.GeofenceAll(ctx)
	if err != nil {
		return nil, nil, wrap("geofence", err)
	}
	roads := make([][][]float64, 0, len(segments))
	for _, r := range segments {
		var g struct{ Coordinates [][]float64 }
		if err := json.Unmarshal(r.Geometry, &g); err != nil {
			return nil, nil, wrap("jalan "+r.ID, err)
		}
		if r.IsActive {
			roads = append(roads, g.Coordinates)
		}
	}
	areas := make([]previewArea, 0, len(fences))
	for _, f := range fences {
		var g struct{ Coordinates [][][][]float64 }
		if err := json.Unmarshal(f.Geometry, &g); err != nil {
			return nil, nil, wrap("geofence "+f.ID, err)
		}
		if f.IsActive {
			areas = append(areas, previewArea{f.Type, g.Coordinates})
		}
	}
	return roads, areas, nil
}

func markQueued(ctx context.Context, tx pgx.Tx, id string) error {
	return wrap("antre", dbgen.New(tx).SitemapMarkQueued(ctx, id))
}

// setActive turns the others off first (partial unique index), then id on.
func setActive(ctx context.Context, tx pgx.Tx, id string) error {
	q := dbgen.New(tx)
	if err := q.SitemapClearOtherActive(ctx, id); err != nil {
		return wrap("nonaktifkan yang lain", err)
	}
	return wrap("aktifkan", q.SitemapSetActive(ctx, id))
}

func clearActive(ctx context.Context, tx pgx.Tx, id string) error {
	return wrap("nonaktifkan", dbgen.New(tx).SitemapClearActive(ctx, id))
}

func remove(ctx context.Context, tx pgx.Tx, id string) error {
	return wrap("hapus", dbgen.New(tx).SitemapDelete(ctx, id))
}

func markMissing(ctx context.Context, db dbgen.DBTX, ids []string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return wrap("tandai file hilang", dbgen.New(db).SitemapMarkMissing(ctx, ids))
}

func audit(ctx context.Context, tx pgx.Tx, actor, action, id string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("sitemap: audit: %w", err)
	}
	return wrap("audit", dbgen.New(tx).SitemapAudit(ctx, dbgen.SitemapAuditParams{Actor: &actor, Action: action, EntityID: &id, Data: b}))
}

func wrap(what string, err error) error {
	if err != nil {
		return fmt.Errorf("sitemap: %s: %w", what, err)
	}
	return nil
}
