-- Old text: M:corrective-actions/corrective-actions.repository.ts (SELECT :26, list :34, find :44, insert :50, update :87).
-- Only the placeholders changed, except: the LIMIT is a placeholder, and the old `${p.x ?? null}` / `p.description !==
-- undefined` fragments are the narg and bool parameters below.

-- name: CorrectiveList :many
SELECT a.id::int AS id, a.problem_key, a.problem_label, a.title, a.description, a.pic, a.due_date::text AS due_date,
       a.status, a.baseline_hours::float8 AS baseline_hours, a.baseline_window_h::float8 AS baseline_window_h,
       a.created_by, u.full_name AS created_by_name, a.created_at, a.updated_at, a.done_at
FROM corrective_action a LEFT JOIN app_user u ON u.id = a.created_by
ORDER BY (a.status = 'done'), CASE WHEN a.status = 'done' THEN NULL ELSE a.due_date END, a.done_at DESC, a.id DESC
LIMIT @row_limit::int;

-- name: CorrectiveFind :one
SELECT a.id::int AS id, a.problem_key, a.problem_label, a.title, a.description, a.pic, a.due_date::text AS due_date,
       a.status, a.baseline_hours::float8 AS baseline_hours, a.baseline_window_h::float8 AS baseline_window_h,
       a.created_by, u.full_name AS created_by_name, a.created_at, a.updated_at, a.done_at
FROM corrective_action a LEFT JOIN app_user u ON u.id = a.created_by
WHERE a.id = @id;

-- name: CorrectiveInsert :one
INSERT INTO corrective_action (problem_key, problem_label, title, description, pic, due_date,
  baseline_hours, baseline_window_h, created_by, created_at, updated_at)
VALUES (@problem_key::text, @problem_label::text, @title::text, sqlc.narg('description')::text, @pic::text, @due_date::date,
  @baseline_hours::numeric, @baseline_window_h::numeric, @created_by::text, @at::timestamptz, @at::timestamptz)
RETURNING id::int AS id;

-- name: CorrectiveUpdate :one
UPDATE corrective_action SET
  title = coalesce(sqlc.narg('title')::text, title),
  description = CASE WHEN @set_description::bool THEN sqlc.narg('description')::text ELSE description END,
  pic = coalesce(sqlc.narg('pic')::text, pic),
  due_date = coalesce(sqlc.narg('due_date')::date, due_date),
  status = coalesce(sqlc.narg('status')::text, status),
  done_at = CASE WHEN coalesce(sqlc.narg('status')::text, status) = 'done' THEN coalesce(done_at, @at::timestamptz) ELSE NULL END,
  updated_at = @at::timestamptz
WHERE id = @id
RETURNING id;
