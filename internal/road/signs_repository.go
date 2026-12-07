package road

// SQL of the road signs and the DXF import: the sign half of A:modules/roads/roads.repository.ts. The statements come
// from db/queries/road_signs.sql; two (toWgs84 and the batch nearest segment of the preview) are hand-written pgx
// because sqlc cannot parse a many-argument unnest. Every function takes a pool, a connection or a transaction.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// Prefix and width of the ids of a sign (RS-0001) and of a STA point (STA-0001): nextId(table, prefix, pad).
const (
	signIDPrefix    = "RS"
	signStaIDPrefix = "STA"
	signIDPad       = 4
)

// signLockIDs is lockIds: ids are made in sequence under one transaction lock.
func signLockIDs(ctx context.Context, db dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadSignLockIDs(ctx); err != nil {
		return fmt.Errorf("road: lock ids: %w", err)
	}
	return nil
}

// signNextID is nextId('road_point', prefix, 4): the highest number of that prefix plus one, padded to 4 digits.
func signNextID(ctx context.Context, db dbgen.DBTX, prefix string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).RoadSignNextID(ctx, "^"+prefix+`-(\d+)$`)
	if err != nil {
		return "", fmt.Errorf("road: next %s id: %w", prefix, err)
	}
	return fmt.Sprintf("%s-%0*d", prefix, signIDPad, n), nil
}

// signAt is where a point sticks on the nearest active segment: the segment, the offset from its from_node (m, one
// decimal), the position on it and the distance of the point from it (m).
type signAt struct {
	SegmentID, RoadCode string
	OffsetM, Lon, Lat   float64
	DistM               float64
}

// signNearest is nearestSegment: the nearest active segment within maxM, nil when there is none.
func signNearest(ctx context.Context, db dbgen.DBTX, lon, lat, maxM float64) (*signAt, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadSignNearestSegment(ctx, dbgen.RoadSignNearestSegmentParams{Lon: lon, Lat: lat, MaxM: maxM})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no segment in range is an answer, not an error
	}
	if err != nil {
		return nil, fmt.Errorf("road: nearest segment: %w", err)
	}
	return &signAt{SegmentID: r.SegmentID, RoadCode: r.RoadCode, OffsetM: r.OffsetM, Lon: r.Lon, Lat: r.Lat, DistM: r.DistM}, nil
}

// batchNearestSQL is nearestSegment for every point of the arrays (the preview asks it for up to 500 rows, the old code
// ran it once per row). Same statement as RoadSignNearestSegment; ok is false for a point that is not valid, which then
// has no row. n is the 1-based position.
const batchNearestSQL = `
SELECT t.n::int, b.segment_id, b.road_code, b.offset_m, b.lon, b.lat, b.dist_m
FROM unnest($1::float8[], $2::float8[], $3::boolean[]) WITH ORDINALITY AS t(lon, lat, ok, n)
JOIN LATERAL (
  WITH p AS (SELECT ST_SetSRID(ST_MakePoint(t.lon, t.lat), 4326) AS g),
  s AS (
    SELECT s.id, s.road_code, s.length_m, s.geom, ST_LineLocatePoint(s.geom, p.g) AS f,
           ST_Distance(s.geom::geography, p.g::geography) AS d
    FROM road_segment s, p
    WHERE t.ok AND s.is_active AND ST_DWithin(s.geom::geography, p.g::geography, $4::float8)
    ORDER BY d, s.id LIMIT 1
  )
  SELECT id AS segment_id, road_code, round((f * length_m)::numeric, 1)::float8 AS offset_m,
         ST_X(ST_LineInterpolatePoint(geom, f))::float8 AS lon, ST_Y(ST_LineInterpolatePoint(geom, f))::float8 AS lat,
         d::float8 AS dist_m
  FROM s
) b ON true
ORDER BY t.n`

// signLonLat is a position in degrees; ok says it is a real coordinate (finite).
type signLonLat struct {
	Lon, Lat float64
	OK       bool
}

// signNearestBatch is nearestSegment over many points: result[i] is the answer for pts[i], nil for none.
func signNearestBatch(ctx context.Context, db dbgen.DBTX, pts []signLonLat, maxM float64) ([]*signAt, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	lons, lats, oks := make([]float64, len(pts)), make([]float64, len(pts)), make([]bool, len(pts))
	for i, p := range pts {
		if p.OK { // an invalid point is sent as 0 0 and filtered by ok, so PostGIS never sees NaN
			lons[i], lats[i], oks[i] = p.Lon, p.Lat, true
		}
	}
	rows, err := db.Query(ctx, batchNearestSQL, lons, lats, oks, maxM)
	if err != nil {
		return nil, fmt.Errorf("road: nearest segments: %w", err)
	}
	defer rows.Close()
	out := make([]*signAt, len(pts))
	for rows.Next() {
		var n int
		var a signAt
		if err := rows.Scan(&n, &a.SegmentID, &a.RoadCode, &a.OffsetM, &a.Lon, &a.Lat, &a.DistM); err != nil {
			return nil, fmt.Errorf("road: nearest segments: %w", err)
		}
		if n < 1 || n > len(pts) {
			return nil, fmt.Errorf("road: nearest segments: row %d of %d", n, len(pts))
		}
		out[n-1] = &a
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("road: nearest segments: %w", err)
	}
	return out, nil
}

// toWGS84SQL is toWgs84: drawing coordinates (epsg) to WGS84, one query for all points, the order kept.
const toWGS84SQL = `
SELECT ST_X(g)::float8 AS lon, ST_Y(g)::float8 AS lat
FROM unnest($1::float8[], $2::float8[]) WITH ORDINALITY AS t(x, y, n),
     LATERAL ST_Transform(ST_SetSRID(ST_MakePoint(t.x, t.y), $3::int), 4326) AS g
ORDER BY t.n`

// signToWGS84 converts drawing coordinates to lon and lat.
func signToWGS84(ctx context.Context, db dbgen.DBTX, xs, ys []float64, epsg int) ([]signLonLat, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := db.Query(ctx, toWGS84SQL, xs, ys, epsg)
	if err != nil {
		return nil, fmt.Errorf("road: to wgs84: %w", err)
	}
	defer rows.Close()
	out := make([]signLonLat, 0, len(xs))
	for rows.Next() {
		var p signLonLat
		if err := rows.Scan(&p.Lon, &p.Lat); err != nil {
			return nil, fmt.Errorf("road: to wgs84: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("road: to wgs84: %w", err)
	}
	return out, nil
}

// signSame is samePointAt: the active point of that kind and sign type within 1 m on the same segment, nil for none.
func signSame(ctx context.Context, db dbgen.DBTX, segmentID, kind string, signType *string, offsetM float64) (*string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadSignSameAt(ctx, dbgen.RoadSignSameAtParams{
		SegmentID: segmentID, Kind: kind, SignType: signType, OffsetM: offsetM,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // none found is an answer, not an error
	}
	if err != nil {
		return nil, fmt.Errorf("road: same point: %w", err)
	}
	return &r.ID, nil
}

// signRow is what insertSign writes (SignRule is the checked sign type, limit and label).
type signRow struct {
	ID, SegmentID string
	OffsetM       float64
	Rule          signRule
	Direction     string
	Source        string
	Props         map[string]any
	Lon, Lat      float64
	Actor         string
}

func signInsert(ctx context.Context, db dbgen.DBTX, s signRow) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	props, err := json.Marshal(s.Props)
	if err != nil {
		return fmt.Errorf("road: sign props: %w", err)
	}
	err = dbgen.New(db).RoadSignInsert(ctx, dbgen.RoadSignInsertParams{
		ID: s.ID, SegmentID: s.SegmentID, OffsetM: s.OffsetM, Direction: s.Direction, SignType: s.Rule.SignType,
		SpeedLimitKmh: s.Rule.limit16(), Label: s.Rule.Label, Source: s.Source, Props: props, Actor: s.Actor,
		Lon: s.Lon, Lat: s.Lat,
	})
	if err != nil {
		return fmt.Errorf("road: insert sign %s: %w", s.ID, err)
	}
	return nil
}

// signCurrent is the row signForUpdate reads: the segment and the stored type, limit and label.
type signCurrent struct {
	SegmentID, SignType string
	SpeedLimitKmh       *int16
	Label               *string
}

// signForUpdate locks the sign row; false when there is no sign with that id.
func signForUpdate(ctx context.Context, db dbgen.DBTX, id string) (signCurrent, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadSignForUpdate(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return signCurrent{}, false, nil
	}
	if err != nil {
		return signCurrent{}, false, fmt.Errorf("road: sign %s: %w", id, err)
	}
	c := signCurrent{SegmentID: r.SegmentID, SpeedLimitKmh: r.SpeedLimitKmh, Label: r.Label}
	if r.SignType != nil { // a sign always has a type (table check)
		c.SignType = *r.SignType
	}
	return c, true, nil
}

func signUpdate(ctx context.Context, db dbgen.DBTX, id string, rule signRule, direction *string, active *bool) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadSignUpdate(ctx, dbgen.RoadSignUpdateParams{
		ID: id, SignType: rule.SignType, SpeedLimitKmh: rule.limit16(), Label: rule.Label, Direction: direction, IsActive: active,
	})
	if err != nil {
		return fmt.Errorf("road: update sign %s: %w", id, err)
	}
	return nil
}

func signDelete(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadSignDelete(ctx, id); err != nil {
		return fmt.Errorf("road: delete sign %s: %w", id, err)
	}
	return nil
}

// signAudit writes the audit_log row of a sign change (entity road_segment, entity_id the segment).
func signAudit(ctx context.Context, db dbgen.DBTX, actor, action, entityID string, data any) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	raw, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("road: audit data: %w", err)
	}
	err = dbgen.New(db).RoadSignAudit(ctx, dbgen.RoadSignAuditParams{Actor: actor, Action: action, EntityID: entityID, Data: raw})
	if err != nil {
		return fmt.Errorf("road: audit %s: %w", action, err)
	}
	return nil
}

// signBlockMappings is dxfBlockMappings: the sign type of each CAD block name of earlier imports.
func signBlockMappings(ctx context.Context, db dbgen.DBTX) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadSignDxfBlockMappings(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: block mappings: %w", err)
	}
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		if r.SignType != nil {
			out[r.Block] = *r.SignType
		}
	}
	return out, nil
}

// signChainSegments is roadChainSegments: the segments of one road code in the shape the chainage needs.
func signChainSegments(ctx context.Context, db dbgen.DBTX, roadCode string) ([]geo.StaSegment, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadSignChainSegments(ctx, roadCode)
	if err != nil {
		return nil, fmt.Errorf("road: chain segments of %s: %w", roadCode, err)
	}
	out := make([]geo.StaSegment, len(rows))
	for i, r := range rows {
		var coords []geo.LonLat
		if err := json.Unmarshal(r.Coordinates, &coords); err != nil {
			return nil, fmt.Errorf("road: geometry of segment %s: %w", r.ID, err)
		}
		active := r.Active
		out[i] = geo.StaSegment{ID: r.ID, Road: r.Road, FromNode: r.FromNode, ToNode: r.ToNode, Coordinates: coords, Active: &active}
	}
	return out, nil
}

// signStaRow is what the import writes of a STA point.
type signStaRow struct {
	ID, SegmentID string
	OffsetM       float64
	Label         string
	Props         map[string]any
	Lon, Lat      float64
	Actor         string
}

func signInsertSta(ctx context.Context, db dbgen.DBTX, p signStaRow) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	props, err := json.Marshal(p.Props)
	if err != nil {
		return fmt.Errorf("road: sta props: %w", err)
	}
	err = dbgen.New(db).RoadSignInsertSta(ctx, dbgen.RoadSignInsertStaParams{
		ID: p.ID, SegmentID: p.SegmentID, OffsetM: p.OffsetM, Label: p.Label, Props: props, Actor: p.Actor, Lon: p.Lon, Lat: p.Lat,
	})
	if err != nil {
		return fmt.Errorf("road: insert sta %s: %w", p.ID, err)
	}
	return nil
}
