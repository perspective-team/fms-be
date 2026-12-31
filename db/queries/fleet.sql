-- Setting fleet (Task 15). Old text: M:fleets/fleets.repository.ts, DB:fleets.ts (haulRouteId .. deleteFleet),
-- DB:materials.ts and M:site/site.repository.ts (fleets). Only the placeholders change. fleetRows is hand-written pgx
-- in internal/fleet/repository.go: its scalar sub-selects cannot be typed by sqlc with the right nullability (CLAUDE.md
-- rule 4).

-- name: FleetListPlain :many
-- fleets() of M:site/site.repository.ts: GET /api/fleets, the plain list of the site pages.
SELECT f.id, f.name, f.loader_unit_id, f.material_code, m.name AS material_name, m.unit AS material_unit,
       f.is_active, f.load_geofence_id, f.dump_geofence_id, g.name AS dump_name, f.haul_route_id, f.return_route_id
FROM fleet f JOIN material m ON m.code = f.material_code LEFT JOIN geofence g ON g.id = f.dump_geofence_id
ORDER BY f.id;

-- name: FleetFronts :many
-- frontRows (M:fleets.repository.ts:94): the loading fronts, key of Setting fleet (not the queue boxes). load_min is
-- coalesced to 0 (sqlc types the cast as NOT NULL); the only reader, loadMinOf, treats null and 0 the same (default).
SELECT id, name, node_id, is_active, material_code, coalesce((props->>'load_min')::float8, 0)::float8 AS load_min
FROM geofence WHERE type = 'loading' ORDER BY is_active DESC, id;

-- name: FleetLoaderSpecs :one
-- loaderSpecs (M:fleets.repository.ts:203): the old Cari pengganti excavator flow.
SELECT m.specs FROM unit u JOIN equipment_model m ON m.id = u.model_id WHERE u.id = $1;

-- name: FleetDumps :many
-- dumpRows (M:fleets.repository.ts:104)
SELECT id, name, node_id, material_code, is_active FROM geofence WHERE type = 'dumping' ORDER BY id;

-- name: FleetTrucks :many
-- truckRows (M:fleets.repository.ts:118); the classes come from the caller (HAULER_CLASSES).
SELECT u.id AS unit_id, u.model_id, fa.fleet_id, m.specs
FROM unit u
JOIN equipment_model m ON m.id = u.model_id
LEFT JOIN fleet_assignment fa ON fa.unit_id = u.id AND fa.ended_at IS NULL
WHERE u.class = ANY(sqlc.arg(classes)::text[]) AND u.is_active
ORDER BY u.id;

-- name: FleetModelSpecs :many
-- modelSpecs (M:fleets.repository.ts:129)
SELECT id, specs FROM equipment_model;

-- name: FleetMaterials :many
-- loadMaterials (DB:materials.ts:19), the columns the editor reads.
SELECT code, name, unit, is_active FROM material ORDER BY sort, code;

-- name: FleetModelPayloads :many
-- loadModelPayloads (DB:materials.ts:30): model order, then material order, then code.
SELECT mp.model_id, mp.material_code, mp.payload
FROM model_payload mp JOIN material m ON m.code = mp.material_code
ORDER BY mp.model_id, m.sort, mp.material_code;

-- name: FleetStoredRoutes :many
-- storedRoutes (M:fleets.repository.ts:152)
SELECT id, from_node, to_node, node_ids, edges, coalesce(length_m, 0)::float8 AS length_m,
       ST_AsGeoJSON(geom, 7)::jsonb AS geometry
FROM route WHERE id = ANY(sqlc.arg(ids)::text[]);

-- name: FleetSetLoadAreaMaterial :exec
-- setLoadAreaMaterial (M:fleets.repository.ts:161)
UPDATE geofence SET material_code = $2, updated_at = $3 WHERE id = $1;

-- name: FleetAudit :exec
-- audit (M:fleets.repository.ts:223): entity is always 'fleet'.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES ($1, $2, 'fleet', $3, $4);

-- name: FleetLockID :exec
-- nextFleetId (DB:fleets.ts:143), first statement: serialises the code counter until commit.
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('fleet_id'))) AS l;

-- name: FleetNextID :one
-- nextFleetId, second statement: F{max+1}.
SELECT coalesce(max(substring(id FROM 2)::int), 0)::int + 1 AS n FROM fleet WHERE id ~ '^F[0-9]+$';

-- name: FleetUpsertRoute :exec
-- upsertFleetRoute (DB:fleets.ts:163). geojson is NULL for a route with fewer than two points: ST_GeomFromGeoJSON is
-- strict, so the geometry is NULL then, like the old NULL branch.
INSERT INTO route (id, name, kind, fleet_id, from_node, to_node, node_ids, edges, length_m, geom, created_by)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(kind), sqlc.arg(fleet_id), sqlc.arg(from_node), sqlc.arg(to_node),
        sqlc.arg(node_ids), sqlc.arg(edges), sqlc.arg(length_m),
        ST_SetSRID(ST_GeomFromGeoJSON(sqlc.narg(geojson)::text), 4326), sqlc.narg(created_by))
ON CONFLICT (id) DO UPDATE SET
  name = EXCLUDED.name, kind = EXCLUDED.kind, fleet_id = EXCLUDED.fleet_id, from_node = EXCLUDED.from_node,
  to_node = EXCLUDED.to_node, node_ids = EXCLUDED.node_ids, edges = EXCLUDED.edges,
  length_m = EXCLUDED.length_m, geom = EXCLUDED.geom;

-- name: FleetInsert :exec
-- insertFleet (DB:fleets.ts:192), first statement. The two routes must exist already (FK).
INSERT INTO fleet (id, name, material_code, load_geofence_id, dump_geofence_id, haul_route_id,
                   return_route_id, is_active, haul_group, calibration, created_at, created_by, updated_at, updated_by)
VALUES (sqlc.arg(id), sqlc.arg(name), sqlc.arg(material_code), sqlc.arg(load_geofence_id),
        sqlc.arg(dump_geofence_id), sqlc.arg(haul_route_id), sqlc.arg(return_route_id), sqlc.arg(is_active),
        sqlc.narg(haul_group), sqlc.arg(calibration), sqlc.arg(at), sqlc.arg(actor), sqlc.arg(at), sqlc.arg(actor));

-- name: FleetUpsertConversation :exec
-- insertFleet, second statement: the broadcast conversation of the fleet.
INSERT INTO conversation (id, kind, fleet_id, title) VALUES (sqlc.arg(id), 'broadcast', sqlc.arg(fleet_id), sqlc.arg(title))
ON CONFLICT (id) DO UPDATE SET title = EXCLUDED.title, fleet_id = EXCLUDED.fleet_id;

-- name: FleetUpdate :exec
-- updateFleet (DB:fleets.ts:206): only the columns the patch has are set. The old row object left out an undefined
-- field; every caller sets a field to a value, never to null, so coalesce is the same. Only haul_group can be set to null.
UPDATE fleet SET
  updated_at = sqlc.arg(at), updated_by = sqlc.arg(actor),
  name = coalesce(sqlc.narg(name)::text, name),
  loader_unit_id = coalesce(sqlc.narg(loader_unit_id)::text, loader_unit_id),
  material_code = coalesce(sqlc.narg(material_code)::text, material_code),
  load_geofence_id = coalesce(sqlc.narg(load_geofence_id)::text, load_geofence_id),
  dump_geofence_id = coalesce(sqlc.narg(dump_geofence_id)::text, dump_geofence_id),
  is_active = coalesce(sqlc.narg(is_active)::boolean, is_active),
  haul_group = CASE WHEN sqlc.arg(set_haul_group)::boolean THEN sqlc.narg(haul_group)::text ELSE haul_group END,
  calibration = coalesce(sqlc.narg(calibration)::jsonb, calibration)
WHERE id = sqlc.arg(id);

-- name: FleetRenameConversation :exec
-- updateFleet, second statement (only when the name is in the patch).
UPDATE conversation SET title = $2 WHERE id = $1;

-- name: FleetDeleteConversation :exec
-- deleteFleet (DB:fleets.ts:244), first statement.
DELETE FROM conversation WHERE id = $1;

-- name: FleetDelete :exec
DELETE FROM fleet WHERE id = $1;

-- name: FleetDeleteRoutes :exec
DELETE FROM route WHERE fleet_id = sqlc.arg(fleet_id) OR id IN (sqlc.arg(haul_id), sqlc.arg(return_id));

-- name: FleetLockLoader :exec
-- lockFleetLoader (M:fleets.repository.ts:177), first statement.
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext(sqlc.arg(key)::text))) AS l;

-- name: FleetLoaderForUpdate :one
-- lockFleetLoader, second statement: the loader and active flag now, row locked.
SELECT loader_unit_id, is_active FROM fleet WHERE id = $1 FOR UPDATE;

-- name: FleetLoadAreasOf :many
-- loadAreasOf (M:fleets.repository.ts:191): the loading areas of this excavator, except one.
SELECT id FROM geofence
WHERE type = 'loading' AND loader_unit_id = sqlc.arg(unit_id) AND id IS DISTINCT FROM sqlc.narg(except_id)::text
ORDER BY id;

-- name: FleetSetAreaLoader :exec
-- setAreaLoader (M:fleets.repository.ts:199)
UPDATE geofence SET loader_unit_id = sqlc.narg(unit_id)::text, updated_at = sqlc.arg(at) WHERE id = ANY(sqlc.arg(ids)::text[]);

-- name: FleetInsertLoaderReplacement :one
-- insertLoaderReplacement (M:fleets.repository.ts:204)
INSERT INTO loader_replacement (breakdown_id, fleet_id, broken_unit_id, replacement_unit_id, donor_fleet_id,
                                freed_area_ids, prev_calibration, created_at, created_by)
VALUES (sqlc.arg(breakdown_id), sqlc.arg(fleet_id), sqlc.arg(broken_unit_id), sqlc.arg(replacement_unit_id),
        sqlc.narg(donor_fleet_id), sqlc.arg(freed_area_ids), sqlc.arg(prev_calibration), sqlc.arg(at), sqlc.arg(actor))
RETURNING id;

-- name: FleetCloseLoaderReplacement :execrows
-- closeLoaderReplacement (M:fleets.repository.ts:216): 0 rows means it was closed already.
UPDATE loader_replacement SET returned_at = $2, returned_by = $3
WHERE id = $1 AND returned_at IS NULL;
