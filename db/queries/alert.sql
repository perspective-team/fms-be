-- Old text: packages/db/src/repo/alerts.ts (insertAlert :57, insertAlertOnce :76, resolveAlertsByRef :83,
-- resolveOpenAlerts :102). Only the placeholders changed, except: lon/lat build the point in SQL (the old code chose
-- the SQL fragment in JS), the two resolve queries write the alert_activity rows in the same statement instead of a loop,
-- and their rows come back ordered by id (the old UPDATE ... RETURNING had no order).
-- lon and lat come back as `any` (float64 or nil): a cast would make sqlc type them as a non-null float64, but geom can
-- be NULL. repository.go turns them into *float64.
-- InsertAlert returns no row when the worker dedupe key alert_worker_once_key already holds the alert (Q-P3-4, fms-be
-- only; the old insertAlertOnce checked with a SELECT first). Other alert types never conflict.

-- name: InsertAlert :one
INSERT INTO alert (type, severity, unit_id, ref_table, ref_id, title, message, location_label, geom,
                   target_roles, created_at, payload)
VALUES (@type, @severity, @unit_id, @ref_table, @ref_id, @title, @message, @location_label,
        CASE WHEN sqlc.narg('lon')::float8 IS NOT NULL AND sqlc.narg('lat')::float8 IS NOT NULL
             THEN ST_SetSRID(ST_MakePoint(sqlc.narg('lon')::float8, sqlc.narg('lat')::float8), 4326) END,
        @target_roles::text[], @created_at, @payload::jsonb)
ON CONFLICT DO NOTHING
RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat;

-- name: InsertAlertCreated :exec
INSERT INTO alert_activity (alert_id, ts, actor, action) VALUES (@alert_id, @ts, @actor::text, 'created');

-- name: ResolveAlertsByRef :many
WITH resolved AS (
  UPDATE alert SET status = 'resolved', resolved_at = @at::timestamptz,
         resolved_by = (SELECT id FROM app_user WHERE id = @actor::text)
  WHERE ref_table = @ref_table::text AND ref_id = @ref_id::bigint AND status IN ('open', 'acknowledged', 'in_progress')
  RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles, geom
), activity AS (
  INSERT INTO alert_activity (alert_id, ts, actor, action)
  SELECT id, @at::timestamptz, @actor::text, 'resolved' FROM resolved ORDER BY id
)
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat
FROM resolved ORDER BY id;

-- name: ResolveOpenAlerts :many
WITH resolved AS (
  UPDATE alert SET status = 'resolved', resolved_at = @at::timestamptz
  WHERE unit_id = @unit_id::text AND type = @type::text AND status IN ('open', 'acknowledged', 'in_progress')
  RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles, geom
), activity AS (
  INSERT INTO alert_activity (alert_id, ts, actor, action, note)
  SELECT id, @at::timestamptz, 'system', 'resolved', @note::text FROM resolved ORDER BY id
)
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat
FROM resolved ORDER BY id;
