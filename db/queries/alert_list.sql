-- Old text: M:alerts/alerts.repository.ts listAlerts (:21), countOpen (:36), getAlert (:44). Only the placeholders changed,
-- except that the filters the old code added or left out in JS are static here: `@sees_all OR role = ANY(target_roles)`
-- for `seesAllAlerts(role) ? '' : ...`, `@any_time` for `onlyOpen ? sql`true` : ...`, and an empty list or a NULL unit for
-- "no filter". The old LIMIT was a placeholder too. lon and lat come back as `any` for the reason given in alert.sql.

-- name: AlertListRows :many
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat
FROM alert
WHERE (@any_time::bool OR (created_at >= @since::timestamptz AND created_at <= @until::timestamptz))
  AND (@sees_all::bool OR @role::text = ANY(target_roles))
  AND (cardinality(@status::text[]) = 0 OR status = ANY(@status::text[]))
  AND (cardinality(@type::text[]) = 0 OR type = ANY(@type::text[]))
  AND (cardinality(@severity::text[]) = 0 OR severity = ANY(@severity::text[]))
  AND (sqlc.narg('unit')::text IS NULL OR unit_id = sqlc.narg('unit')::text)
ORDER BY created_at DESC
LIMIT @row_limit::int;

-- name: AlertListCountOpen :one
SELECT count(*)::int AS n FROM alert
WHERE status IN ('open', 'acknowledged', 'in_progress')
  AND (@sees_all::bool OR @role::text = ANY(target_roles));

-- name: AlertListGet :one
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat,
  ref_table, ref_id, payload, acknowledged_at, acknowledged_by, resolved_at, resolved_by
FROM alert WHERE id = @id;

-- name: AlertListActivity :many
SELECT id, ts, actor, action, note FROM alert_activity WHERE alert_id = @alert_id ORDER BY ts, id;

-- name: AlertListTopOpen :many
-- topOpen (Sites overview): the ones created after fresh_from first, then critical, then the newest; no info level.
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat
FROM alert
WHERE status IN ('open', 'acknowledged', 'in_progress') AND severity IN ('critical', 'warning')
  AND (@sees_all::bool OR @role::text = ANY(target_roles))
ORDER BY created_at >= @fresh_from::timestamptz DESC, severity = 'critical' DESC, created_at DESC
LIMIT @row_limit::int;
