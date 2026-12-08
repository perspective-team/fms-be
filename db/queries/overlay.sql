-- Design overlays (M:site-map/overlay.repository.ts). The queries with the row columns (rounded real elevations, the
-- bounds as a jsonb array) and the PostGIS transform are hand-written pgx in internal/overlay/repository.go.

-- name: OverlaySetVisible :exec
UPDATE site_overlay SET is_visible = @is_visible WHERE id = @id;

-- name: OverlayRemove :exec
DELETE FROM site_overlay WHERE id = @id;

-- name: OverlayAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, @action::text, 'site_overlay', @entity_id::text, @data::jsonb);

-- name: OverlayVisible :many
SELECT id, name, features AS data FROM site_overlay WHERE is_visible ORDER BY created_at, id;
