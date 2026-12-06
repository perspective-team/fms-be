-- Material admin (Task 12). Old text: M:materials/materials.repository.ts and DB:materials.ts; only the placeholders
-- and the numeric casts change (the sqlc overrides already map numeric to float64).

-- name: MaterialAdminModelPayloads :many
-- loadModelPayloads (DB:materials.ts:30): model order, then material order, then code; the first row of a model is its
-- fallback nominal payload.
SELECT mp.model_id, mp.material_code, mp.payload
FROM model_payload mp JOIN material m ON m.code = mp.material_code
ORDER BY mp.model_id, m.sort, mp.material_code;

-- name: MaterialAdminUsage :many
-- materialUsage (DB:materials.ts:38): usage of every material; cycles30d counts cycles with dump_end_at >= since.
-- The array is cast to text[] so sqlc types it as a non-null []string (the old coalesce(..., '{}')).
SELECT m.code,
       (SELECT count(*)::int FROM fleet f WHERE f.material_code = m.code) AS fleets,
       coalesce((SELECT array_agg(f.id ORDER BY f.id) FROM fleet f
                 WHERE f.material_code = m.code AND f.is_active), '{}')::text[] AS active_fleet_ids,
       (SELECT count(*)::int FROM geofence g WHERE g.material_code = m.code) AS geofences,
       (SELECT count(*)::int FROM cycle c WHERE c.material_code = m.code) AS cycles,
       (SELECT count(*)::int FROM cycle c WHERE c.material_code = m.code AND c.dump_end_at >= sqlc.arg(since)::timestamptz) AS cycles30d,
       ((SELECT count(*)::int FROM shift_target t WHERE t.material_code = m.code)
         + (SELECT count(*)::int FROM site_setting s WHERE s.key = 'targets' AND s.value ? m.code))::int AS targets
FROM material m ORDER BY m.sort, m.code;

-- name: MaterialAdminTruckModels :many
-- truckModels (M:materials.repository.ts:19): the hauler models; classes come from the caller (HAULER_CLASSES).
SELECT id, brand, model FROM equipment_model WHERE class = ANY(sqlc.arg(classes)::text[]) ORDER BY id;

-- name: MaterialAdminFindForUpdate :one
-- findForUpdate (M:materials.repository.ts:23): locks the row.
SELECT code, name, kind, unit, density_t_per_bcm, color, sort, is_active, updated_at, updated_by
FROM material WHERE code = $1 FOR UPDATE;

-- name: MaterialAdminExists :one
-- exists (M:materials.repository.ts:31)
SELECT EXISTS (SELECT 1 FROM material WHERE code = $1);

-- name: MaterialAdminInsert :exec
-- insert (M:materials.repository.ts:36)
INSERT INTO material (code, name, kind, unit, density_t_per_bcm, color, sort, is_active, updated_at, updated_by)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);

-- name: MaterialAdminUpdate :exec
-- update (M:materials.repository.ts:43): every column is set; the service merges the patch over the row first
-- (`patch.x ?? row.x`, and a given density, null included, wins).
UPDATE material SET
  name = $2, kind = $3, unit = $4, density_t_per_bcm = $5, color = $6, sort = $7, is_active = $8,
  updated_at = $9, updated_by = $10
WHERE code = $1;

-- name: MaterialAdminDeletePayloads :exec
-- replacePayloads and removeMaterial (M:materials.repository.ts:68, :84)
DELETE FROM model_payload WHERE material_code = $1;

-- name: MaterialAdminInsertPayloads :exec
-- replacePayloads (M:materials.repository.ts:70): one multi-row INSERT of the new list (parallel arrays; two set-returning
-- functions in one select list run in step, sqlc does not know the two-argument unnest).
INSERT INTO model_payload (model_id, material_code, payload)
SELECT unnest(sqlc.arg(model_ids)::text[]), sqlc.arg(code)::text, unnest(sqlc.arg(payloads)::numeric[]);

-- name: MaterialAdminDelete :exec
-- removeMaterial (M:materials.repository.ts:85)
DELETE FROM material WHERE code = $1;

-- name: MaterialAdminModelsWithPayload :many
-- modelsWithPayload (M:materials.repository.ts:107)
SELECT DISTINCT model_id FROM model_payload ORDER BY model_id;

-- name: MaterialAdminAudit :exec
-- audit (M:materials.repository.ts:117): entity is always 'material'.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES ($1, $2, 'material', $3, $4);
