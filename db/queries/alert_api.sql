-- Old text: M:alerts/alerts.repository.ts updateAlertStatus (:81): one transaction, only an alert that is still open may
-- advance, so a late ack or assign never reopens a finished alert and a repeated resolve keeps resolved_by. The four
-- branches of the old function are four queries. lon and lat come back as `any` for the reason given in alert.sql.

-- name: AlertAPIAcknowledge :one
UPDATE alert SET status = CASE WHEN status = 'open' THEN 'acknowledged' ELSE status END,
       acknowledged_at = coalesce(acknowledged_at, @at::timestamptz), acknowledged_by = coalesce(acknowledged_by, @actor::text)
WHERE id = @id AND status IN ('open', 'acknowledged', 'in_progress')
RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat;

-- name: AlertAPIInProgress :one
UPDATE alert SET status = 'in_progress', acknowledged_at = coalesce(acknowledged_at, @at::timestamptz),
       acknowledged_by = coalesce(acknowledged_by, @actor::text)
WHERE id = @id AND status IN ('open', 'acknowledged', 'in_progress')
RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat;

-- name: AlertAPIFinish :one
UPDATE alert SET status = @status::text, resolved_at = @at::timestamptz, resolved_by = @actor::text,
       acknowledged_at = coalesce(acknowledged_at, @at::timestamptz), acknowledged_by = coalesce(acknowledged_by, @actor::text)
WHERE id = @id AND status IN ('open', 'acknowledged', 'in_progress')
RETURNING id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat;

-- name: AlertAPIRead :one
SELECT id, type, severity, unit_id, title, message, location_label, status, created_at, target_roles,
  ST_X(geom) AS lon, ST_Y(geom) AS lat
FROM alert WHERE id = @id;

-- name: AlertAPIActivity :exec
INSERT INTO alert_activity (alert_id, ts, actor, action, note)
VALUES (@alert_id, @ts::timestamptz, @actor::text, @action::text, sqlc.narg('note')::text);
