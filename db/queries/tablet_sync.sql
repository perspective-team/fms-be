-- name: TabletSyncOutcome :one
SELECT outcome, code, message FROM tablet_sync WHERE session_id = @session_id AND client_id = @client_id;

-- name: TabletSyncSave :execrows
-- Stored once: of two requests with the same item the first outcome counts.
INSERT INTO tablet_sync (session_id, client_id, kind, payload, at, received_at, outcome, code, message)
VALUES (@session_id, @client_id, @kind, @payload::jsonb, @at, @received_at, @outcome, @code, @message)
ON CONFLICT (session_id, client_id) DO NOTHING;

-- name: TabletSyncBreakdownKnown :one
-- The control room knows the unit is broken: a breakdown still open, or reported or resolved after `at`.
SELECT EXISTS (
  SELECT 1 FROM breakdown
  WHERE unit_id = @unit_id AND (resolved_at IS NULL OR resolved_at > @at::timestamptz OR reported_at > @at::timestamptz)
) AS known;

-- name: TabletSyncBreakdownCategory :one
SELECT name, safety_alert FROM breakdown_category WHERE code = @code;

-- name: TabletSyncNewerOwn :one
-- The operator sent a newer status or breakdown in this session and that one is in force.
SELECT EXISTS (
  SELECT 1 FROM tablet_sync
  WHERE session_id = @session_id AND kind IN ('status', 'breakdown') AND outcome = 'applied' AND at > @at::timestamptz
) AS newer;

-- name: TabletSyncStatusChangedAfter :one
-- The status of the unit changed from outside this item after `at`: a breakdown was reported or resolved, or a status was
-- set by the control room or another tablet button (@sources). Rows cut by a change of activity or shift keep their
-- `source`, so only rows that differ from the status before `at` count. Offline is no status change. An item that already
-- took effect through a direct call whose answer got lost (server time, so a little later than the tap) is no change
-- from outside: the breakdown of operator @own_operator, or the same status and reason.
WITH prev AS (
  SELECT status, reason_code FROM unit_state_log
  WHERE unit_id = @unit_id AND started_at <= @at::timestamptz AND status <> 'offline'
  ORDER BY started_at DESC LIMIT 1)
SELECT (EXISTS (
    SELECT 1 FROM breakdown b WHERE b.unit_id = @unit_id AND (b.resolved_at > @at::timestamptz OR (b.reported_at > @at::timestamptz
      AND (b.source = 'tablet' AND b.operator_id = sqlc.narg('own_operator')::text) IS NOT TRUE)))
  OR EXISTS (
    SELECT 1 FROM unit_state_log l
    WHERE l.unit_id = @unit_id AND l.started_at > @at::timestamptz AND l.source = ANY(@sources::text[]) AND l.status <> 'offline'
      AND NOT (l.status = @status::text AND l.reason_code IS NOT DISTINCT FROM sqlc.narg('reason_code')::text)
      AND NOT EXISTS (SELECT 1 FROM prev p
                      WHERE p.status = l.status AND p.reason_code IS NOT DISTINCT FROM l.reason_code)))::boolean AS changed;

-- Old text: apps/web/src/server/modules/tablet/tablet-sync.repository.ts. Only the placeholders changed.
