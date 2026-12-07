-- name: ActivityList :many
-- listActivity (M:activity/activity.repository.ts): one timeline of audit_log (login, logout, failed login, data
-- changes) and operator_session (an operator in or out of a unit on the tablet), newest first. The old query added the
-- user and search filters as optional SQL fragments; here each is a NULL-able parameter (NULL = no filter) so the text
-- is fixed. The casts only give sqlc the types (they change no value). total counts every row that matches the filters,
-- before the limit.
WITH ev AS (
  SELECT ('a' || a.id)::text AS id, a.ts AS at,
         (CASE WHEN a.action IN ('login', 'logout', 'login_failed') THEN a.action ELSE 'change' END)::text AS kind,
         a.actor AS actor_id, u.full_name AS actor_name, u.role AS actor_role,
         a.action, a.entity, a.entity_id, a.data->>'ip' AS ip, a.data->>'ua' AS ua, a.data
  FROM audit_log a LEFT JOIN app_user u ON u.id = a.actor
  WHERE a.ts >= @from_ts::timestamptz AND a.ts < @to_ts::timestamptz
  UNION ALL
  SELECT ('s' || s.id || 'i')::text, s.login_at, 'tablet_in'::text, s.operator_id, o.full_name, 'operator'::text,
         'tablet_login'::text, 'unit'::text, s.unit_id, NULL::text, NULL::text,
         jsonb_build_object('shift', s.shift_code, 'hm', s.hm_login)
  FROM operator_session s JOIN operator o ON o.id = s.operator_id
  WHERE s.login_at >= @from_ts::timestamptz AND s.login_at < @to_ts::timestamptz
  UNION ALL
  SELECT ('s' || s.id || 'o')::text, s.logout_at, 'tablet_out'::text, s.operator_id, o.full_name, 'operator'::text,
         'tablet_logout'::text, 'unit'::text, s.unit_id, NULL::text, NULL::text,
         jsonb_build_object('shift', s.shift_code, 'hm', s.hm_logout)
  FROM operator_session s JOIN operator o ON o.id = s.operator_id
  WHERE s.logout_at >= @from_ts::timestamptz AND s.logout_at < @to_ts::timestamptz
)
SELECT ev.id, ev.at, ev.kind, ev.actor_id, ev.actor_name, ev.actor_role, ev.action, ev.entity, ev.entity_id, ev.ip, ev.ua,
       ev.data, count(*) OVER ()::int AS total
FROM ev
WHERE kind = ANY(@kinds::text[])
  AND (sqlc.narg(actor)::text IS NULL OR actor_id = sqlc.narg(actor)::text)
  AND (sqlc.narg(pattern)::text IS NULL OR (actor_id ILIKE sqlc.narg(pattern)::text OR actor_name ILIKE sqlc.narg(pattern)::text
       OR action ILIKE sqlc.narg(pattern)::text OR entity_id ILIKE sqlc.narg(pattern)::text OR ip ILIKE sqlc.narg(pattern)::text
       OR data->>'username' ILIKE sqlc.narg(pattern)::text))
ORDER BY at DESC, id DESC
LIMIT @row_limit::int;

-- name: ActivitySummary :one
-- summarize (M:activity/activity.repository.ts): the numbers of the period, without the kind, user and search filters.
WITH ev AS (
  SELECT (CASE WHEN a.action IN ('login', 'logout', 'login_failed') THEN a.action ELSE 'change' END)::text AS kind,
         a.actor AS actor_id
  FROM audit_log a
  WHERE a.ts >= @from_ts::timestamptz AND a.ts < @to_ts::timestamptz
  UNION ALL
  SELECT 'tablet_in'::text, s.operator_id
  FROM operator_session s JOIN operator o ON o.id = s.operator_id
  WHERE s.login_at >= @from_ts::timestamptz AND s.login_at < @to_ts::timestamptz
  UNION ALL
  SELECT 'tablet_out'::text, s.operator_id
  FROM operator_session s JOIN operator o ON o.id = s.operator_id
  WHERE s.logout_at >= @from_ts::timestamptz AND s.logout_at < @to_ts::timestamptz
)
SELECT (count(*) FILTER (WHERE kind = 'login'))::int AS logins,
       (count(*) FILTER (WHERE kind = 'login_failed'))::int AS failed,
       (count(DISTINCT actor_id) FILTER (WHERE kind = 'login'))::int AS users,
       (count(*) FILTER (WHERE kind = 'change'))::int AS changes,
       (count(*) FILTER (WHERE kind = 'tablet_in'))::int AS tablet
FROM ev;

-- name: ActivityUsers :many
-- listUsers (M:activity/activity.repository.ts): the choices of the User filter, control room accounts.
SELECT id, full_name AS name, role FROM app_user ORDER BY full_name;
