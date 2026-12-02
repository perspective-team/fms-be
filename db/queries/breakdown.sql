-- Old text: packages/db/src/repo/breakdowns.ts (insertBreakdown :19, latestOpenBreakdownId :32, resolveBreakdown :38).
-- Only the placeholders changed, except: lon/lat build the point in SQL (the old code chose the SQL fragment in JS).

-- name: InsertBreakdown :one
INSERT INTO breakdown (unit_id, operator_id, category_code, description, source, location_label, geom, reported_at,
                       hm_at_report)
VALUES (@unit_id, @operator_id, @category_code, @description, @source, @location_label,
        CASE WHEN sqlc.narg('lon')::float8 IS NOT NULL AND sqlc.narg('lat')::float8 IS NOT NULL
             THEN ST_SetSRID(ST_MakePoint(sqlc.narg('lon')::float8, sqlc.narg('lat')::float8), 4326) END,
        @reported_at, @hm_at_report)
ON CONFLICT (unit_id) WHERE status <> 'resolved' DO NOTHING
RETURNING id;

-- name: LatestOpenBreakdownID :one
SELECT id FROM breakdown WHERE unit_id = @unit_id AND status <> 'resolved' ORDER BY reported_at DESC LIMIT 1;

-- name: ResolveBreakdown :exec
UPDATE breakdown SET status = 'resolved', resolved_at = @at::timestamptz,
       acknowledged_at = coalesce(acknowledged_at, @at::timestamptz),
       mechanic_arrived_at = coalesce(mechanic_arrived_at, @at::timestamptz),
       hm_at_resolve = coalesce(sqlc.narg('hm')::numeric, hm_at_resolve),
       engine_seconds = coalesce(sqlc.narg('engine_seconds')::int, engine_seconds)
WHERE id = @id AND status <> 'resolved';
