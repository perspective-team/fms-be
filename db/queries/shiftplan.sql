-- name: ShiftPlanLock :exec
-- lockSchedule (M:shifts/shifts.repository.ts): one save or cancel at a time, released at commit or rollback.
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext('shift_schedule'))) AS l;

-- name: ShiftPlanList :many
-- listVersions (M:shifts/shifts.repository.ts): every version, cancelled ones too, newest first by id. -infinity comes
-- back as NULL (the CASE has no ELSE, so sqlc types it as any: a time.Time or nil).
SELECT s.id::int AS id,
       CASE WHEN isfinite(s.effective_from) THEN s.effective_from END AS effective_from,
       s.transition_start,
       to_char(s.ds_start, 'HH24:MI')::text AS ds_start,
       to_char(s.ns_start, 'HH24:MI')::text AS ns_start,
       to_char(s.ds_ishoma_start, 'HH24:MI')::text AS ds_ishoma_start,
       to_char(s.ns_ishoma_start, 'HH24:MI')::text AS ns_ishoma_start,
       s.created_at,
       cu.full_name AS created_by_name,
       s.cancelled_at,
       xu.full_name AS cancelled_by_name
FROM shift_schedule s
LEFT JOIN app_user cu ON cu.id = s.created_by
LEFT JOIN app_user xu ON xu.id = s.cancelled_by
ORDER BY s.id DESC;

-- name: ShiftPlanInsert :one
-- insertVersion (M:shifts/shifts.repository.ts); the hours are `HH:MM` text, cast to time like the server did for the
-- untyped postgres.js parameters.
INSERT INTO shift_schedule
  (effective_from, transition_start, ds_start, ns_start, ds_ishoma_start, ns_ishoma_start, created_by, created_at)
VALUES (sqlc.arg(effective_from)::timestamptz, sqlc.arg(transition_start)::timestamptz, sqlc.arg(ds_start)::text::time,
        sqlc.arg(ns_start)::text::time, sqlc.arg(ds_ishoma_start)::text::time, sqlc.arg(ns_ishoma_start)::text::time,
        sqlc.arg(actor)::text, sqlc.arg(at)::timestamptz)
RETURNING id::int AS id;

-- name: ShiftPlanCancelPending :one
-- cancelPending (M:shifts/shifts.repository.ts): cancel the change whose transition shift has not started; no row
-- (pgx.ErrNoRows) means there is none.
UPDATE shift_schedule SET cancelled_at = sqlc.arg(now)::timestamptz, cancelled_by = sqlc.arg(actor)::text
WHERE cancelled_at IS NULL AND transition_start > sqlc.arg(now)::timestamptz
RETURNING id::int AS id;

-- name: ShiftPlanAudit :exec
-- audit (M:shifts/shifts.repository.ts): ts is left to now(), like the old insert.
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.arg(actor)::text, sqlc.arg(action)::text, 'shift_schedule', sqlc.arg(entity_id)::text, sqlc.arg(data)::jsonb);

-- name: ShiftHasHaulGroups :one
SELECT (EXISTS (SELECT FROM unit WHERE haul_group IS NOT NULL) OR EXISTS (SELECT FROM fleet WHERE haul_group IS NOT NULL))::boolean;
