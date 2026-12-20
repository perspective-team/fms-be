-- Site editor, geofences and destination boxes. Old text: A:modules/geofences/geofences.repository.ts and
-- DB:repo/site-geo.ts (loadGeofences, fillGeofenceNode, upsertDestinationBox).
-- Differences from the old text, none changes a value: a parameter that sqlc cannot type from a column has a cast
-- (sqlc.arg(x)::type); `SELECT 1 ...` existence checks are EXISTS; numbers sqlc cannot see through a PostGIS function
-- are cast to float8.

-- name: GeofenceEditorList :many
-- loadGeofences: every geofence (inactive ones too) with its GeoJSON.
SELECT id, name, type, parent_id, speed_limit_kmh, material_code, loader_unit_id, node_id, is_active, props, updated_at,
       ST_AsGeoJSON(geom, 7)::jsonb AS geometry
FROM geofence ORDER BY id;

-- name: GeofenceEditorForUpdate :one
-- findForUpdate: the row to change or delete, locked until the transaction ends.
SELECT id, type, name, props, material_code, loader_unit_id, is_active, parent_id, node_id, updated_at,
       ST_X(ST_Centroid(geom))::float8 AS centroid_lon, ST_Y(ST_Centroid(geom))::float8 AS centroid_lat
FROM geofence WHERE id = $1 FOR UPDATE;

-- name: GeofenceEditorRoadThroughArea :one
-- roadThroughArea: the active segment through the work area nearest its centroid, and where on it (m from from_node)
-- the point nearest the centroid lies. Used to place a loading/dump point in the middle of a road.
SELECT s.id AS edge_id,
       (ST_LineLocatePoint(s.geom, ST_Centroid(g.geom)) * ST_Length(s.geom::geography))::float8 AS at_m,
       ST_Length(s.geom::geography)::float8 AS length_m
FROM geofence g JOIN road_segment s ON s.is_active AND ST_Intersects(s.geom, g.geom)
WHERE g.id = sqlc.arg(id)::text
ORDER BY ST_Distance(s.geom::geography, ST_Centroid(g.geom)::geography), s.id
LIMIT 1;

-- name: GeofenceEditorCentroidOf :one
SELECT ST_X(ST_Centroid(geom))::float8 AS lon, ST_Y(ST_Centroid(geom))::float8 AS lat FROM geofence WHERE id = $1;

-- name: GeofenceEditorMovableStopNode :one
-- movableStopNode: the stop point of a work area that may move with it: a loading/dump point or a dead end (one
-- segment), still inside or <= max_m from the area (called before the area changes), and not the stop point of another
-- active work area. A junction on the main road stays.
SELECT ST_X(n.geom)::float8 AS lon, ST_Y(n.geom)::float8 AS lat
FROM road_node n
WHERE n.id = sqlc.arg(node_id)::text
  AND EXISTS (SELECT 1 FROM geofence g WHERE g.id = sqlc.arg(geofence_id)::text
                AND ST_DWithin(n.geom::geography, g.geom::geography, sqlc.arg(max_m)::float8))
  AND (n.kind IN ('dump_point', 'loading_point')
       OR (SELECT count(*) FROM road_segment s WHERE s.from_node = n.id OR s.to_node = n.id) <= 1)
  AND NOT EXISTS (SELECT 1 FROM geofence o
                  WHERE o.node_id = n.id AND o.id <> sqlc.arg(geofence_id)::text AND o.is_active
                    AND o.type IN ('loading', 'dumping'));

-- name: GeofenceEditorMoveDestination :one
-- moveDestination: the destination box moves as far as the centroid of its work area moved (from_lon/from_lat: before
-- the update), then is cut by the new shape (when something is left). Returns the name of another active work area the
-- moved box covers (> 1 m2), '' when safe (the old NULL; coalesce only so sqlc can type it, a name is never empty).
WITH moved AS (
  UPDATE geofence d SET
    geom = ST_Multi(ST_CollectionExtract(ST_Difference(ST_Translate(d.geom, ST_X(ST_Centroid(w.geom)) - sqlc.arg(from_lon)::float8, ST_Y(ST_Centroid(w.geom)) - sqlc.arg(from_lat)::float8), w.geom), 3)),
    updated_at = now()
  FROM geofence w
  WHERE w.id = sqlc.arg(parent_id)::text AND d.parent_id = w.id AND d.type = 'destination'
    AND NOT ST_IsEmpty(ST_CollectionExtract(ST_Difference(ST_Translate(d.geom, ST_X(ST_Centroid(w.geom)) - sqlc.arg(from_lon)::float8, ST_Y(ST_Centroid(w.geom)) - sqlc.arg(from_lat)::float8), w.geom), 3))
  RETURNING d.geom, d.is_active
)
SELECT coalesce((SELECT o.name FROM geofence o, moved m
        WHERE m.is_active AND o.type IN ('loading', 'dumping') AND o.is_active AND o.id <> sqlc.arg(parent_id)::text
          AND ST_Intersects(o.geom, m.geom) AND ST_Area(ST_Intersection(o.geom, m.geom)::geography) > 1
        ORDER BY o.name LIMIT 1), '')::text AS hit;

-- name: GeofenceEditorReactivateDestination :one
-- reactivateDestination: request material switched off, the old box is active again with its own shape, unless it
-- covers another active work area. found false: the area never had a box.
WITH d AS (SELECT id, geom FROM geofence WHERE type = 'destination' AND parent_id = sqlc.arg(parent_id)::text),
hit AS (
  SELECT 1 FROM geofence o, d
  WHERE o.type IN ('loading', 'dumping') AND o.is_active AND o.id <> sqlc.arg(parent_id)::text
    AND ST_Intersects(o.geom, d.geom) AND ST_Area(ST_Intersection(o.geom, d.geom)::geography) > 1
),
up AS (
  UPDATE geofence g SET is_active = true, updated_at = now() FROM d
  WHERE g.id = d.id AND NOT EXISTS (SELECT 1 FROM hit) RETURNING g.id
)
SELECT EXISTS (SELECT 1 FROM d) AS found, EXISTS (SELECT 1 FROM hit) AS hit, EXISTS (SELECT 1 FROM up) AS done;

-- name: GeofenceEditorActiveFleetIDsAtFront :many
-- activeFleetIdsAtFront: active fleets locked to this front (Setting fleet).
SELECT id FROM fleet WHERE is_active AND load_geofence_id = sqlc.arg(geofence_id)::text ORDER BY id;

-- name: GeofenceEditorPinNode :execrows
-- pinNode: the admin's stop point is stored (and marked props.nodeManual) when the node exists and lies inside the area
-- or at most max_m away. 0 rows: not stored.
UPDATE geofence g SET node_id = n.id, props = g.props || '{"nodeManual": true}'::jsonb
FROM road_node n
WHERE g.id = sqlc.arg(id)::text AND n.id = sqlc.arg(node_id)::text
  AND ST_DWithin(n.geom::geography, g.geom::geography, sqlc.arg(max_m)::float8)
RETURNING g.id;

-- name: GeofenceEditorUnpinNode :exec
UPDATE geofence SET props = props - 'nodeManual' WHERE id = $1;

-- name: GeofenceEditorParentOf :one
SELECT id, type, name FROM geofence WHERE id = $1;

-- name: GeofenceEditorHasDestination :one
SELECT EXISTS (SELECT 1 FROM geofence WHERE type = 'destination' AND parent_id = sqlc.arg(parent_id)::text) AS has;

-- name: GeofenceEditorFitDestination :one
-- fitDestination: the drawn box minus its work area (NULL when nothing is left), its distance to the area (m), and
-- whether it covers another active work area (> 1 m2).
WITH c AS (
  SELECT ST_Multi(ST_CollectionExtract(ST_Difference(
           ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geometry)::text), 4326), p.geom), 3)) AS g, p.geom AS w
  FROM geofence p WHERE p.id = sqlc.arg(parent_id)::text
)
SELECT (CASE WHEN ST_IsEmpty(g) THEN NULL ELSE ST_AsGeoJSON(g, 7)::jsonb END)::jsonb AS geometry,
       coalesce(ST_Distance(g::geography, w::geography), 0)::float8 AS gap_m, -- `r?.gapM ?? 0`
       EXISTS (SELECT 1 FROM geofence o
               WHERE o.type IN ('loading', 'dumping') AND o.is_active AND o.id <> sqlc.arg(parent_id)::text
                 AND ST_Intersects(o.geom, c.g) AND ST_Area(ST_Intersection(o.geom, c.g)::geography) > 1) AS overlaps
FROM c;

-- name: GeofenceEditorDeactivateDestination :exec
-- deactivateDestination: the work area became another type, its destination box is switched off (not deleted).
UPDATE geofence SET is_active = false, updated_at = now()
WHERE type = 'destination' AND parent_id = sqlc.arg(parent_id)::text RETURNING id;

-- name: GeofenceEditorActiveFleetUsing :one
-- activeFleetUsing: name of the first active fleet that loads or dumps in the geofence.
SELECT name FROM fleet WHERE is_active AND (load_geofence_id = sqlc.arg(id)::text OR dump_geofence_id = sqlc.arg(id)::text)
ORDER BY id LIMIT 1;

-- name: GeofenceEditorLockIDs :exec
-- nextId: two saves at once must not get the same number, so the ids are handed out under a lock (#43).
SELECT pg_advisory_xact_lock(hashtext('geofence_id'));

-- name: GeofenceEditorNextNumber :one
-- nextId: the next number of a prefix (GF-RZ-01, GF-RZ-02, ...); seed ids that are not numbers are ignored.
SELECT (coalesce(max(substring(id FROM sqlc.arg(capture)::text)::int), 0) + 1)::int AS n
FROM geofence WHERE id ~ sqlc.arg(pattern)::text;

-- name: GeofenceEditorIsValidPolygon :one
-- isValidPolygon: ST_IsValid in the DB, so a polygon that crosses itself does not go in.
SELECT ST_IsValid(ST_GeomFromGeoJSON(sqlc.arg(geometry)::text))::boolean AS ok;

-- name: GeofenceEditorMaterialExists :one
SELECT EXISTS (SELECT 1 FROM material WHERE code = sqlc.arg(code)::text) AS found;

-- name: GeofenceEditorInsert :exec
INSERT INTO geofence (id, name, type, parent_id, speed_limit_kmh, material_code, loader_unit_id, is_active, props, geom, created_by)
VALUES (sqlc.arg(id)::text, sqlc.arg(name)::text, sqlc.arg(type)::text, sqlc.narg(parent_id)::text,
        sqlc.narg(speed_limit_kmh)::smallint, sqlc.narg(material_code)::text, sqlc.narg(loader_unit_id)::text,
        sqlc.arg(is_active)::boolean, sqlc.arg(props)::jsonb,
        ST_Multi(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geometry)::text), 4326)), sqlc.narg(actor)::text);

-- name: GeofenceEditorUpdate :one
-- update: a field that was not sent keeps its value (keep_* true); a sent null clears it.
UPDATE geofence SET
  name = coalesce(sqlc.narg(name)::text, name),
  type = coalesce(sqlc.narg(type)::text, type),
  is_active = coalesce(sqlc.narg(is_active)::boolean, is_active),
  speed_limit_kmh = CASE WHEN sqlc.arg(keep_speed)::boolean THEN speed_limit_kmh ELSE sqlc.narg(speed_limit_kmh)::smallint END,
  material_code = CASE WHEN sqlc.arg(keep_material)::boolean THEN material_code ELSE sqlc.narg(material_code)::text END,
  loader_unit_id = CASE WHEN sqlc.arg(keep_loader)::boolean THEN loader_unit_id ELSE sqlc.narg(loader_unit_id)::text END,
  props = CASE WHEN sqlc.arg(keep_props)::boolean THEN props ELSE sqlc.arg(props)::jsonb END,
  geom = CASE WHEN sqlc.arg(keep_geom)::boolean THEN geom
         ELSE ST_Multi(ST_SetSRID(ST_GeomFromGeoJSON(sqlc.arg(geometry)::text), 4326)) END,
  updated_at = now()
WHERE id = sqlc.arg(id)::text RETURNING id, updated_at;

-- name: GeofenceEditorIsReferenced :one
-- isReferenced: used by operations data (enter/exit history, cycles, fleets)? Then it may only be switched off.
SELECT (EXISTS (SELECT 1 FROM geofence_event WHERE geofence_id = sqlc.arg(id)::text)
    -- the destination box goes too (CASCADE), its history does not: check it as well
    OR EXISTS (SELECT 1 FROM geofence_event e JOIN geofence d ON d.id = e.geofence_id
               WHERE d.parent_id = sqlc.arg(id)::text AND d.type = 'destination')
    OR EXISTS (SELECT 1 FROM cycle WHERE load_geofence_id = sqlc.arg(id)::text OR dump_geofence_id = sqlc.arg(id)::text)
    OR EXISTS (SELECT 1 FROM fleet WHERE load_geofence_id = sqlc.arg(id)::text OR dump_geofence_id = sqlc.arg(id)::text))::boolean AS used;

-- name: GeofenceEditorDelete :exec
DELETE FROM geofence WHERE id = $1;

-- name: GeofenceEditorAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.arg(actor)::text, sqlc.arg(action)::text, 'geofence', sqlc.arg(entity_id)::text, sqlc.arg(data)::jsonb);

-- name: GeofenceEditorTypeOf :one
-- fillGeofenceNode, step 1: the type of the geofence (only loading and dumping areas get a stop point).
SELECT type FROM geofence WHERE id = $1;

-- name: GeofenceEditorBestNode :one
-- fillGeofenceNode, step 2: the nearest road node inside the polygon or at most max_m away. Order: inside first, the
-- matching kind, distance to the polygon, distance to the centroid, id.
SELECT n.id
FROM road_node n, geofence gf
WHERE gf.id = sqlc.arg(geofence_id)::text
  AND ST_DWithin(n.geom::geography, gf.geom::geography, sqlc.arg(max_m)::float8)
ORDER BY ST_Contains(gf.geom, n.geom) DESC,
         (n.kind = sqlc.arg(want)::text) DESC,
         ST_Distance(n.geom::geography, gf.geom::geography),
         ST_Distance(n.geom::geography, ST_Centroid(gf.geom)::geography),
         n.id
LIMIT 1;

-- name: GeofenceEditorSetNode :exec
UPDATE geofence SET node_id = sqlc.narg(node_id)::text WHERE id = sqlc.arg(id)::text;

-- name: GeofenceEditorUpsertDestination :many
-- upsertDestinationBox: the destination box of a work area from fms_destination_box (the one formula, in SQL). No row:
-- no road crosses the area, the old box (if any) stays.
INSERT INTO geofence (id, name, type, parent_id, is_active, props, geom)
SELECT sqlc.arg(id)::text, 'Destination ' || g.name, 'destination', g.id, true, '{"source":"auto"}', b
FROM geofence g, LATERAL fms_destination_box(g.id) b
WHERE g.id = sqlc.arg(parent_id)::text AND b IS NOT NULL
ON CONFLICT (id) DO UPDATE SET geom = EXCLUDED.geom, is_active = true, updated_at = now()
RETURNING id;
