-- Road signs and the DXF import (A:modules/roads/roads.repository.ts, the sign half). Names carry RoadSign because
-- sqlc names are global and the site editor roads and points (internal/road) have their own queries.
-- Two statements of the import are hand-written pgx in internal/road/signs_repository.go because sqlc cannot parse a
-- many-argument unnest: toWgs84 and the batch form of nearestSegment used by the preview.

-- name: RoadSignLockIDs :exec
-- lockIds: editor ids are made in sequence, so ids are taken under one lock until the transaction ends. The key is the
-- one the roads and points use.
SELECT pg_advisory_xact_lock(hashtext('road_id'));

-- name: RoadSignNextID :one
-- nextId('road_point', 'RS', 4): the highest RS number plus one (the caller pads it). The pattern is ^RS-(\d+)$.
SELECT (coalesce(max(substring(id FROM sqlc.arg(re)::text)::int), 0) + 1)::int AS n
FROM road_point WHERE id ~ sqlc.arg(re)::text;

-- name: RoadSignNearestSegment :one
-- nearestSegment: the nearest active segment within max_m of the point, the attach position on it and its distance.
WITH p AS (SELECT ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326) AS g),
s AS (
  SELECT s.id, s.road_code, s.length_m, s.geom, ST_LineLocatePoint(s.geom, p.g) AS f,
         ST_Distance(s.geom::geography, p.g::geography) AS d
  FROM road_segment s, p
  WHERE s.is_active AND ST_DWithin(s.geom::geography, p.g::geography, sqlc.arg(max_m)::float8)
  ORDER BY d, s.id LIMIT 1
)
SELECT id AS segment_id, road_code, round((f * length_m)::numeric, 1)::float8 AS offset_m,
       ST_X(ST_LineInterpolatePoint(geom, f))::float8 AS lon, ST_Y(ST_LineInterpolatePoint(geom, f))::float8 AS lat,
       d::float8 AS dist_m
FROM s;

-- name: RoadSignSameAt :one
-- samePointAt: the active point of the same kind (and the same sign type) on the same segment within 1 m. Called under
-- RoadSignLockIDs, so a retry or a second import of the same file finds the first one.
SELECT id, label FROM road_point
WHERE segment_id = @segment_id AND kind = @kind AND is_active
  AND sign_type IS NOT DISTINCT FROM sqlc.narg(sign_type)::text AND abs(offset_m - @offset_m::numeric) <= 1
ORDER BY abs(offset_m - @offset_m::numeric), id LIMIT 1;

-- name: RoadSignInsert :exec
INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, label, source, props,
                        created_by, geom)
VALUES (@id::text, 'sign', @segment_id::text, @offset_m::numeric, @direction::text, @sign_type::text,
        sqlc.narg(speed_limit_kmh)::smallint, sqlc.narg(label)::text, @source::text, @props::jsonb, @actor::text,
        ST_SetSRID(ST_MakePoint(@lon::float8, @lat::float8), 4326));

-- name: RoadSignForUpdate :one
SELECT segment_id, sign_type, speed_limit_kmh, label
FROM road_point WHERE id = @id AND kind = 'sign' FOR UPDATE;

-- name: RoadSignUpdate :exec
-- updateSign: the sign type, limit and label are always written (the rule result), the direction and the active flag
-- only when the patch had them.
UPDATE road_point
SET sign_type = @sign_type::text, speed_limit_kmh = sqlc.narg(speed_limit_kmh)::smallint, label = sqlc.narg(label)::text,
    direction = coalesce(sqlc.narg(direction)::text, direction),
    is_active = coalesce(sqlc.narg(is_active)::boolean, is_active), updated_at = now()
WHERE id = @id;

-- name: RoadSignDelete :exec
DELETE FROM road_point WHERE id = @id AND kind = 'sign';

-- name: RoadSignAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, @action::text, 'road_segment', @entity_id::text, @data::jsonb);

-- name: RoadSignDxfBlockMappings :many
-- dxfBlockMappings: the sign type of each CAD block name of earlier imports, the newest per block.
SELECT DISTINCT ON (props->>'block') (props->>'block')::text AS block, sign_type
FROM road_point WHERE source = 'dxf' AND kind = 'sign' AND props->>'block' IS NOT NULL
ORDER BY props->>'block', created_at DESC;

-- name: RoadSignChainSegments :many
-- roadChainSegments: the segments of one road code, for the chainage (STA label) of an imported point.
SELECT id, road_code AS road, from_node, to_node, is_active AS active,
       ((ST_AsGeoJSON(geom)::jsonb)->'coordinates')::jsonb AS coordinates
FROM road_segment WHERE road_code = @road_code;

-- name: RoadSignInsertSta :exec
-- insertSta with source 'dxf' (the import writes STA points too).
INSERT INTO road_point (id, kind, segment_id, offset_m, direction, label, source, props, created_by, geom)
VALUES (@id::text, 'sta', @segment_id::text, @offset_m::numeric, 'both', @label::text, 'dxf', @props::jsonb,
        @actor::text, ST_SetSRID(ST_MakePoint(@lon::float8, @lat::float8), 4326));
