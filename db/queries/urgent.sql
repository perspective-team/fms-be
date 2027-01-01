-- Request material (an emergency processor). Old text: packages/db/src/repo/urgent.ts (urgentProgress,
-- closeUrgentIfTargetMet). The ::casts only name the types for sqlc.

-- name: UrgentProgress :many
-- Counted trips (not suspect) and volume (payload, material unit) dumped in each request since props.urgentSince; a geofence without
-- urgentSince gets zero.
SELECT g.id, count(c.id)::int AS rit, COALESCE(sum(c.payload), 0)::float8 AS volume
FROM geofence g
LEFT JOIN cycle c ON c.dump_geofence_id = g.id AND c.status <> 'suspect'
                 AND c.dump_end_at >= (g.props->>'urgentSince')::timestamptz
WHERE g.id = ANY(sqlc.arg(ids)::text[])
GROUP BY g.id;

-- name: UrgentOpen :one
-- The processor when it is an active request material.
SELECT id, name, props FROM geofence
WHERE id = $1 AND type = 'dumping' AND is_active AND props->>'urgent' = 'true';

-- name: UrgentClose :one
-- Switched off with props.closedBy = 'target'; conditional on is_active, so two trips at once do not close it twice.
UPDATE geofence
SET is_active = false, updated_at = now(), props = props || sqlc.arg(closed)::jsonb
WHERE id = sqlc.arg(id)::text AND is_active
RETURNING id;

-- name: UrgentAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES ('worker', 'geofence_update', 'geofence', sqlc.arg(entity_id)::text, sqlc.arg(data)::jsonb);
