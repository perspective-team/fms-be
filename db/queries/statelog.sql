-- Old text: apps/worker/src/processor.ts (transition :363-374, openLogs :222). Only the placeholders changed.

-- name: CloseOpenStateLog :exec
UPDATE unit_state_log SET ended_at = @at::timestamptz
WHERE unit_id = @unit_id AND ended_at IS NULL AND started_at < @at::timestamptz;

-- name: UpsertStateLog :exec
INSERT INTO unit_state_log (unit_id, status, activity, reason_code, started_at, source, operator_id, shift_date, shift_code)
VALUES (@unit_id, @status, @activity, @reason_code, @started_at, @source, @operator_id, @shift_date, @shift_code)
ON CONFLICT (unit_id, started_at) DO UPDATE SET status = EXCLUDED.status, activity = EXCLUDED.activity,
  reason_code = EXCLUDED.reason_code, source = EXCLUDED.source, operator_id = EXCLUDED.operator_id;

-- name: OpenStateLogs :many
SELECT unit_id, status, reason_code, activity, started_at, shift_date, shift_code, source
FROM unit_state_log WHERE ended_at IS NULL;
