-- Old text: M:breakdowns/breakdowns.repository.ts. Only the placeholders changed. (listBoard and getBreakdown are the big
-- SELECT with PostGIS, range and sub-select columns: hand-written pgx in internal/breakdown/api_repository.go.)

-- name: BreakdownBoardCategories :many
-- categories (:155)
SELECT code, name, icon FROM breakdown_category ORDER BY code;

-- name: BreakdownBoardSetStatus :execrows
-- setStatus (:84): the stage moves only when the row still has the status and mechanic the caller read; no row means
-- somebody else changed it first. Rows affected is the old `rows.length`.
UPDATE breakdown SET
  status = @status::text,
  acknowledged_at = coalesce(acknowledged_at, @at::timestamptz),
  acknowledged_by = coalesce(acknowledged_by, sqlc.narg('acknowledged_by')::text),
  mechanic_dispatched_at = CASE WHEN @status::text IN ('mechanic_dispatched', 'in_repair', 'resolved')
                           THEN coalesce(mechanic_dispatched_at, @at::timestamptz) ELSE mechanic_dispatched_at END,
  mechanic_arrived_at = CASE WHEN @status::text IN ('in_repair', 'resolved')
                        THEN coalesce(mechanic_arrived_at, @at::timestamptz) ELSE mechanic_arrived_at END,
  resolved_at = CASE WHEN @status::text = 'resolved' THEN @at::timestamptz ELSE resolved_at END,
  assigned_to = coalesce(sqlc.narg('assigned_to')::text, assigned_to)
WHERE id = @id AND status = @expect_status::text AND assigned_to IS NOT DISTINCT FROM sqlc.narg('expect_assigned_to')::text;

-- name: BreakdownBoardLockEta :one
-- setReadyEta (:105), first statement of the transaction
SELECT ready_eta_at FROM breakdown WHERE id = @id FOR UPDATE;

-- name: BreakdownBoardSetEta :exec
-- setReadyEta, second statement
UPDATE breakdown SET ready_eta_at = @eta::timestamptz, ready_eta_by = (SELECT au.id FROM app_user au WHERE au.id = @actor::text),
       ready_eta_set_at = @at::timestamptz
WHERE breakdown.id = @id;

-- name: BreakdownBoardLockHm :one
-- setHmManual (:121), first statement. The old SELECT cast the columns to float8; the Go numeric type is the same double.
SELECT hm_at_report, hm_at_resolve FROM breakdown WHERE id = @id FOR UPDATE;

-- name: BreakdownBoardSetHm :exec
-- setHmManual, second statement
UPDATE breakdown SET hm_at_report = sqlc.narg('hm_at_report'), hm_at_resolve = sqlc.narg('hm_at_resolve'), hm_source = 'manual'
WHERE id = @id;

-- name: BreakdownBoardAudit :exec
-- the audit_log insert of setReadyEta and setHmManual
INSERT INTO audit_log (ts, actor, action, entity, entity_id, data)
VALUES (@ts::timestamptz, @actor::text, @action::text, 'breakdown', @entity_id::text, @data::jsonb);

-- name: BreakdownBoardSetCategory :exec
-- setCategoryCode (:148)
UPDATE breakdown SET category_code = @code WHERE id = @id;

-- name: BreakdownBoardAlertID :one
-- alertIdForBreakdown (:159): the newest alert of this breakdown
SELECT id FROM alert WHERE ref_table = 'breakdown' AND ref_id = @id ORDER BY created_at DESC LIMIT 1;
