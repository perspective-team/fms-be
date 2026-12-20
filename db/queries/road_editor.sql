-- Site editor, roads and road points (STA). Old text: A:modules/roads/roads.repository.ts (segmentForUpdate, nodes, ids,
-- inserts, updates, deletes, route edges, STA) and DB:fleets.ts rebuildRouteGeom. The segments and signs of the list are
-- RoadSegmentsGeo and RoadSigns of road.sql, the nodes are RoadGraphNodes of road_graph.sql.
-- Differences from the old text, none changes a value: a parameter that sqlc cannot type from a column has a cast
-- (sqlc.arg(x)::type); `SELECT 1 ... LIMIT 1` existence checks are EXISTS; a patch of fixed columns is a coalesce per
-- column (no patch field is ever null: the zod patch refuses null); numbers sqlc cannot see through a PostGIS function
-- are cast to float8.

-- name: RoadEditorLockIDs :exec
-- lockIds: ids of segments, nodes and STA are handed out in order, held until the transaction ends.
SELECT pg_advisory_xact_lock(hashtext('road_id'));

-- name: RoadEditorNextSegmentID :one
SELECT (coalesce(max(substring(id FROM '^E-(\d+)$')::int), 0) + 1)::int AS n FROM road_segment WHERE id ~ '^E-(\d+)$';

-- name: RoadEditorNextNodeID :one
SELECT (coalesce(max(substring(id FROM '^N-(\d+)$')::int), 0) + 1)::int AS n FROM road_node WHERE id ~ '^N-(\d+)$';

-- name: RoadEditorNextPointID :one
-- STA-0001 and RS-0001 live in the same table: the pattern says which series (`^STA-(\d+)$`, `^RS-(\d+)$`).
SELECT (coalesce(max(substring(id FROM sqlc.arg(re)::text)::int), 0) + 1)::int AS n
FROM road_point WHERE id ~ sqlc.arg(re)::text;

-- name: RoadEditorCodeExists :one
SELECT EXISTS (SELECT 1 FROM road_segment WHERE road_code = $1) AS taken;

-- name: RoadEditorLengthOf :one
-- Length of a line in metres (geodesic), the same as the stored length_m before rounding.
SELECT ST_Length(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(line)::text), 4326)::geography)::float8 AS m;

-- name: RoadEditorInsertNode :exec
INSERT INTO road_node (id, kind, name, source, created_by, geom)
VALUES (sqlc.arg(id)::text, sqlc.arg(kind)::text, sqlc.arg(name)::text, 'editor', sqlc.narg(actor)::text,
        ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326));

-- name: RoadEditorInsertSegment :exec
WITH g AS (SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(line)::text), 4326) AS geom)
INSERT INTO road_segment (id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m,
                          grade_pct, two_way, source, is_active, created_by, geom)
SELECT sqlc.arg(id)::text, sqlc.arg(road_code)::text, sqlc.arg(road_name)::text, sqlc.arg(from_node)::text,
       sqlc.arg(to_node)::text, sqlc.arg(kind)::text,
       round(ST_Length(g.geom::geography)::numeric, 1), sqlc.arg(speed_limit_kmh)::smallint,
       sqlc.narg(width_m)::smallint, sqlc.narg(grade_pct)::numeric, sqlc.arg(two_way)::boolean,
       sqlc.arg(source)::text, sqlc.arg(is_active)::boolean, sqlc.narg(actor)::text, g.geom
FROM g;

-- name: RoadEditorSegmentForUpdate :one
SELECT id, road_code, road_name, from_node, to_node, kind, length_m, speed_limit_kmh, width_m, grade_pct, two_way,
       source, is_active, ((ST_AsGeoJSON(geom)::jsonb)->'coordinates')::jsonb AS coordinates
FROM road_segment WHERE id = $1 FOR UPDATE;

-- name: RoadEditorShortenSegment :one
-- First piece of a split segment: geometry and new end node. Returns its new length (m).
UPDATE road_segment SET geom = g.geom, to_node = sqlc.arg(to_node)::text,
       length_m = round(ST_Length(g.geom::geography)::numeric, 1), updated_at = now()
FROM (SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(line)::text), 4326) AS geom) g
WHERE id = sqlc.arg(id)::text RETURNING length_m;

-- name: RoadEditorMovePoints :exec
-- Points on the road (manual STA, signs) past the cut move to the new piece.
UPDATE road_point SET segment_id = sqlc.arg(to_id)::text, offset_m = greatest(offset_m - sqlc.arg(cut_m)::numeric, 0),
       updated_at = now()
WHERE segment_id = sqlc.arg(from_id)::text AND offset_m > sqlc.arg(cut_m)::numeric;

-- name: RoadEditorRoutesUsing :many
SELECT id, from_node, to_node, edges FROM route WHERE edges @> sqlc.arg(refs)::jsonb ORDER BY id;

-- name: RoadEditorUpdateRouteEdges :exec
UPDATE route SET edges = sqlc.arg(edges)::jsonb, node_ids = sqlc.arg(node_ids)::text[], length_m = sqlc.arg(length_m)::numeric
WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorActiveFleetUsing :one
-- Name of the first active fleet whose haul or return route passes the segment.
SELECT f.name FROM fleet f JOIN route r ON r.id IN (f.haul_route_id, f.return_route_id)
WHERE f.is_active AND r.edges @> sqlc.arg(refs)::jsonb
ORDER BY f.id LIMIT 1;

-- name: RoadEditorUsedByRoute :one
SELECT EXISTS (SELECT 1 FROM route WHERE edges @> sqlc.arg(refs)::jsonb) AS used;

-- name: RoadEditorUpdateSegment :exec
UPDATE road_segment SET
  road_name = coalesce(sqlc.narg(road_name)::text, road_name),
  kind = coalesce(sqlc.narg(kind)::text, kind),
  speed_limit_kmh = coalesce(sqlc.narg(speed_limit_kmh)::smallint, speed_limit_kmh),
  width_m = coalesce(sqlc.narg(width_m)::smallint, width_m),
  two_way = coalesce(sqlc.narg(two_way)::boolean, two_way),
  is_active = coalesce(sqlc.narg(is_active)::boolean, is_active),
  updated_at = now()
WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorDeletePoints :exec
DELETE FROM road_point WHERE segment_id = $1;

-- name: RoadEditorDeleteSegment :one
DELETE FROM road_segment WHERE id = $1 RETURNING from_node, to_node;

-- name: RoadEditorDeleteOrphanNodes :exec
-- Editor nodes of a deleted segment that nothing uses any more (no segment, geofence or route).
DELETE FROM road_node n
WHERE n.id IN (sqlc.arg(from_node)::text, sqlc.arg(to_node)::text) AND n.source = 'editor'
  AND NOT EXISTS (SELECT 1 FROM road_segment x WHERE x.from_node = n.id OR x.to_node = n.id)
  AND NOT EXISTS (SELECT 1 FROM geofence g WHERE g.node_id = n.id)
  AND NOT EXISTS (SELECT 1 FROM route r WHERE r.from_node = n.id OR r.to_node = n.id);

-- name: RoadEditorAudit :exec
-- entity is road_segment, or road_node for the way point changes.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.narg(actor)::text, sqlc.arg(action)::text, sqlc.arg(entity)::text, sqlc.arg(entity_id)::text,
        sqlc.arg(data)::jsonb);

-- name: RoadEditorNodeForUpdate :one
SELECT id, kind, name, source, props FROM road_node WHERE id = $1 FOR UPDATE;

-- name: RoadEditorSetNodeProps :exec
UPDATE road_node SET props = sqlc.arg(props)::jsonb, updated_at = now() WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorSegmentIDsAtNode :many
SELECT id FROM road_segment WHERE from_node = sqlc.arg(node_id)::text OR to_node = sqlc.arg(node_id)::text ORDER BY id;

-- name: RoadEditorMoveNodeGeom :exec
UPDATE road_node SET geom = ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326),
                     props = sqlc.arg(props)::jsonb, updated_at = now()
WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorSegmentLinesAtNode :many
SELECT id, from_node, to_node, ((ST_AsGeoJSON(geom)::jsonb)->'coordinates')::jsonb AS coordinates
FROM road_segment WHERE from_node = sqlc.arg(node_id)::text OR to_node = sqlc.arg(node_id)::text ORDER BY id FOR UPDATE;

-- name: RoadEditorSegmentEnds :one
SELECT ST_X(a.geom)::float8 AS fx, ST_Y(a.geom)::float8 AS fy, ST_X(b.geom)::float8 AS tx, ST_Y(b.geom)::float8 AS ty
FROM road_segment s JOIN road_node a ON a.id = s.from_node JOIN road_node b ON b.id = s.to_node
WHERE s.id = $1;

-- name: RoadEditorReplacePointsOnSegment :exec
-- Manual STA and signs of one segment put again on its new line (offset kept <= the length).
UPDATE road_point p SET
  offset_m = least(p.offset_m, round(ST_Length(s.geom::geography)::numeric, 1)),
  geom = ST_LineInterpolatePoint(
           s.geom,
           CASE WHEN ST_Length(s.geom::geography) = 0 THEN 0
                ELSE least(p.offset_m::float8 / ST_Length(s.geom::geography), 1) END),
  updated_at = now()
FROM road_segment s
WHERE s.id = p.segment_id AND s.id = sqlc.arg(id)::text;

-- name: RoadEditorSetSegmentLine :exec
UPDATE road_segment SET geom = g.geom, length_m = round(ST_Length(g.geom::geography)::numeric, 1),
       updated_at = now()
FROM (SELECT ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(line)::text), 4326) AS geom) g
WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorReplacePointsAtNode :exec
-- Manual STA and signs of the segments at a moved node put again on their new lines.
UPDATE road_point p SET
  offset_m = least(p.offset_m, round(ST_Length(s.geom::geography)::numeric, 1)),
  geom = ST_LineInterpolatePoint(
           s.geom,
           CASE WHEN ST_Length(s.geom::geography) = 0 THEN 0
                ELSE least(p.offset_m::float8 / ST_Length(s.geom::geography), 1) END),
  updated_at = now()
FROM road_segment s
WHERE s.id = p.segment_id AND (s.from_node = sqlc.arg(node_id)::text OR s.to_node = sqlc.arg(node_id)::text);

-- name: RoadEditorKeyNodeIDs :many
-- Nodes that must stay reachable: the site nodes and the nodes of the active work areas and facilities.
SELECT id FROM road_node WHERE source = 'site'
UNION SELECT node_id FROM geofence WHERE node_id IS NOT NULL AND is_active
ORDER BY 1;

-- name: RoadEditorNearestSegment :one
-- Closest active segment within max_m of a point: where it sticks (distance from from_node) and how far it was.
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

-- name: RoadEditorChainSegments :many
-- Segments of one road code, in the shape of StaSegment of the domain, for chainage.
SELECT id, road_code AS road, from_node, to_node, is_active AS active,
       ((ST_AsGeoJSON(geom)::jsonb)->'coordinates')::jsonb AS coordinates
FROM road_segment WHERE road_code = $1;

-- name: RoadEditorInsertSta :exec
INSERT INTO road_point (id, kind, segment_id, offset_m, direction, label, source, props, created_by, geom)
VALUES (sqlc.arg(id)::text, 'sta', sqlc.arg(segment_id)::text, sqlc.arg(offset_m)::numeric, 'both', sqlc.arg(label)::text,
        sqlc.arg(source)::text, sqlc.arg(props)::jsonb, sqlc.narg(actor)::text,
        ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326));

-- name: RoadEditorSamePointAt :one
-- Natural key of a point on the road: an active point of the same kind (and sign type) on the same segment within 1 m.
SELECT id, label FROM road_point
WHERE segment_id = sqlc.arg(segment_id)::text AND kind = sqlc.arg(kind)::text AND is_active
  AND sign_type IS NOT DISTINCT FROM sqlc.narg(sign_type)::text AND abs(offset_m - sqlc.arg(offset_m)::numeric) <= 1
ORDER BY abs(offset_m - sqlc.arg(offset_m)::numeric), id LIMIT 1;

-- name: RoadEditorStaList :many
SELECT p.id, p.label, p.segment_id, s.road_code AS road, p.offset_m, p.is_active,
       ST_X(p.geom)::float8 AS lon, ST_Y(p.geom)::float8 AS lat
FROM road_point p JOIN road_segment s ON s.id = p.segment_id
WHERE p.kind = 'sta' ORDER BY s.road_code, p.id;

-- name: RoadEditorStaSegment :one
SELECT segment_id FROM road_point WHERE id = $1 AND kind = 'sta' FOR UPDATE;

-- name: RoadEditorUpdateSta :exec
UPDATE road_point SET label = coalesce(sqlc.narg(label)::text, label), is_active = coalesce(sqlc.narg(is_active)::boolean, is_active),
       updated_at = now()
WHERE id = sqlc.arg(id)::text;

-- name: RoadEditorDeleteSta :exec
DELETE FROM road_point WHERE id = $1;

-- name: RoadEditorSpeedSignsOn :many
-- Active speed limit signs on given segments, to carry a limit over a split.
SELECT id, segment_id, offset_m::float8 AS offset_m, direction, speed_limit_kmh::int AS kmh, label, source
FROM road_point
WHERE kind = 'sign' AND sign_type = 'speed_limit' AND is_active AND segment_id = ANY(sqlc.arg(segment_ids)::text[]);

-- name: RoadEditorInsertSign :exec
INSERT INTO road_point (id, kind, segment_id, offset_m, direction, sign_type, speed_limit_kmh, label, source, props,
                        created_by, geom)
VALUES (sqlc.arg(id)::text, 'sign', sqlc.arg(segment_id)::text, sqlc.arg(offset_m)::numeric, sqlc.arg(direction)::text,
        sqlc.arg(sign_type)::text, sqlc.narg(speed_limit_kmh)::smallint, sqlc.narg(label)::text, sqlc.arg(source)::text,
        sqlc.arg(props)::jsonb, sqlc.narg(actor)::text,
        ST_SetSRID(ST_MakePoint(sqlc.arg(lon)::float8, sqlc.arg(lat)::float8), 4326));

-- name: RoadEditorRebuildRouteGeom :exec
-- DB:fleets.ts rebuildRouteGeom: route.geom from the segments of route.edges (reversed ones turned round).
-- all_routes true rebuilds every route, else only ids.
UPDATE route r SET geom = sub.g FROM (
  SELECT r2.id,
         ST_LineMerge(ST_Collect(
           CASE WHEN e->>'dir' = 'forward' THEN s.geom ELSE ST_Reverse(s.geom) END
           ORDER BY ord)) AS g
  FROM route r2,
       jsonb_array_elements(r2.edges) WITH ORDINALITY AS x(e, ord)
       JOIN road_segment s ON s.id = x.e->>'edge'
  WHERE sqlc.arg(all_routes)::boolean OR r2.id = ANY(sqlc.arg(ids)::text[])
  GROUP BY r2.id
) sub WHERE sub.id = r.id;

-- name: RoadEditorBrokenRoutes :one
-- Routes asked for that are not a whole LineString after the rebuild.
SELECT count(*)::int AS n FROM route
WHERE (sqlc.arg(all_routes)::boolean OR id = ANY(sqlc.arg(ids)::text[])) AND (geom IS NULL OR GeometryType(geom) <> 'LINESTRING');
