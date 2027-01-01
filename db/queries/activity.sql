-- name: ActivityList :many
-- listActivity (M:activity/activity.repository.ts): one timeline of audit_log of the site (data changes, old imported
-- logins), core.audit_log (logins, accounts, roles; the rows come as JSON because the site account may not read them) and
-- operator_session (an operator in or out of a unit on the tablet), newest first. The old query added the
-- user and search filters as optional SQL fragments; here each is a NULL-able parameter (NULL = no filter) so the text
-- is fixed. The casts only give sqlc the types (they change no value). total counts every row that matches the filters,
-- before the limit. actor_name is '' for an unknown account.
WITH ev AS (
  SELECT a.id::text AS id, a.ts AS at,
         (CASE WHEN a.action IN ('login', 'logout', 'login_failed') THEN a.action ELSE 'change' END)::text AS kind,
         a.actor AS actor_id, coalesce(n.name, '') AS actor_name, u.role AS actor_role,
         a.action, a.entity, a.entity_id, a.data->>'ip' AS ip, a.data->>'ua' AS ua, a.data
  FROM (
    SELECT 'a' || id AS id, ts, actor, action, entity, entity_id, data FROM audit_log
    WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz
    UNION ALL
    SELECT 'c' || (x.v->>'id'), (x.v->>'ts')::timestamptz, x.v->>'actor', x.v->>'action', x.v->>'entity', x.v->>'entity_id',
           x.v->'data'
    FROM jsonb_array_elements(@core_events::jsonb) AS x(v)
  ) a LEFT JOIN app_user u ON u.id = a.actor
  LEFT JOIN (SELECT (x.v->>'id')::text AS id, (x.v->>'name')::text AS name FROM jsonb_array_elements(@accounts::jsonb) AS x(v)) n
    ON n.id = a.actor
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
  FROM (
    SELECT actor, action FROM audit_log WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz
    UNION ALL
    SELECT x.v->>'actor', x.v->>'action' FROM jsonb_array_elements(@core_events::jsonb) AS x(v)
  ) a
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
-- listUsers (M:activity/activity.repository.ts): the choices of the User filter: accounts with access to this site, and
-- others that have a row in the period.
SELECT n.id::text AS id, n.name::text AS name, u.role
FROM (SELECT (x.v->>'id')::text AS id, (x.v->>'name')::text AS name FROM jsonb_array_elements(@accounts::jsonb) AS x(v)) n
LEFT JOIN app_user u ON u.id = n.id
WHERE u.id IS NOT NULL OR n.id = ANY(@actors::text[])
   OR n.id IN (SELECT actor FROM audit_log WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz)
ORDER BY n.name;

-- name: ActivityAccounts :many
-- listAccountNames, on the pool of the core account: every account, app_user of a site has only those with access to it.
SELECT id, full_name AS name FROM core.account;

-- name: ActivityCoreEvents :many
-- listCoreEvents, on the pool of the core account: rows of this site and rows for every site, never of another site.
-- shortcut: the newest 20,000 failed logins and 20,000 other rows; filters run after it, so above that the rows, the
-- total and the summary are short. Filter and count in core when it is reached. Two limits because anyone can flood the
-- failed logins, which must not push out the other rows.
(SELECT id, ts, actor, action, entity, entity_id, data FROM core.audit_log
 WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz AND (site_id IS NULL OR site_id = @site_id::text)
   AND action = 'login_failed'
 ORDER BY ts DESC, id DESC LIMIT 20000)
UNION ALL
(SELECT id, ts, actor, action, entity, entity_id, data FROM core.audit_log
 WHERE ts >= @from_ts::timestamptz AND ts < @to_ts::timestamptz AND (site_id IS NULL OR site_id = @site_id::text)
   AND action <> 'login_failed'
 ORDER BY ts DESC, id DESC LIMIT 20000);
