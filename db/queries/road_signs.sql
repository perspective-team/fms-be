-- Road signs and the DXF import (A:modules/roads/roads.repository.ts, the sign half). Names carry RoadSign because
-- sqlc names are global and the site editor roads and points (internal/road) have their own queries.
-- Shared with the editor (road_editor.sql, used by the sign service too): lock ids, next id, nearest segment, same
-- point, insert sign, insert STA, chain segments and audit. They were the same statement twice; only these are left here.
-- Two statements of the import are hand-written pgx in internal/road/signs_repository.go because sqlc cannot parse a
-- many-argument unnest: toWgs84 and the batch form of nearestSegment used by the preview.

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

-- name: RoadSignDxfBlockMappings :many
-- dxfBlockMappings: the sign type of each CAD block name of earlier imports, the newest per block.
SELECT DISTINCT ON (props->>'block') (props->>'block')::text AS block, sign_type
FROM road_point WHERE source = 'dxf' AND kind = 'sign' AND props->>'block' IS NOT NULL
ORDER BY props->>'block', created_at DESC;
