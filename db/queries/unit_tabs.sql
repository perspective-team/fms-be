-- Old text: M:units/unit-tabs.repository.ts and M:units/history.repository.ts. Only the placeholders changed. The old
-- `${sql(asLoader ? 'c.loader_unit_id' : 'c.unit_id')}` is two queries (ByUnit and ByLoader), so no SQL is built at run
-- time. The nullable aggregates of unitProduction are hand-written pgx in internal/unit/tabs_repository.go. The casts
-- on greatest, least, min and max only give sqlc the type postgres.js got at run time.

-- name: UnitSessions :many
SELECT s.id, s.login_at, s.logout_at, o.full_name AS operator_name, s.p2h, fc.risks AS fit_risks
FROM operator_session s
JOIN operator o ON o.id = s.operator_id
LEFT JOIN fit_check fc ON fc.session_id = s.id
WHERE s.unit_id = @unit_id::text AND s.login_at < @to_ts::timestamptz AND coalesce(s.logout_at, @to_ts::timestamptz) > @from_ts::timestamptz
ORDER BY s.login_at DESC
LIMIT 100;

-- name: UnitDailyByUnit :many
SELECT shift_date AS date, count(*)::int AS ritase, sum(payload)::float8 AS volume
FROM cycle
WHERE unit_id = @unit_id::text
  AND dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
GROUP BY shift_date ORDER BY shift_date;

-- name: UnitDailyByLoader :many
SELECT shift_date AS date, count(*)::int AS ritase, sum(payload)::float8 AS volume
FROM cycle
WHERE loader_unit_id = @unit_id::text
  AND dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
GROUP BY shift_date ORDER BY shift_date;

-- name: UnitStateTotals :many
SELECT status, count(*) FILTER (WHERE coalesce(ended_at, @to_ts::timestamptz) > started_at)::int AS times,
       sum(extract(epoch FROM least(coalesce(ended_at, @to_ts::timestamptz), @to_ts::timestamptz) - greatest(started_at, @from_ts::timestamptz)))::float8 AS seconds
FROM unit_state_log
WHERE unit_id = @unit_id::text AND started_at < @to_ts::timestamptz AND coalesce(ended_at, @to_ts::timestamptz) > @from_ts::timestamptz
GROUP BY status
ORDER BY seconds DESC;

-- name: UnitBreakdownHistory :many
SELECT b.id, b.category_code, c.name AS category_name, b.description, b.status, b.source,
       b.location_label, b.assigned_to, o.full_name AS operator_name, b.reported_at, b.resolved_at,
       b.hm_at_report, b.hm_at_resolve, b.engine_seconds
FROM breakdown b
JOIN breakdown_category c ON c.code = b.category_code
LEFT JOIN operator o ON o.id = b.operator_id
WHERE b.unit_id = @unit_id::text AND b.reported_at < @to_ts::timestamptz AND coalesce(b.resolved_at, 'infinity') > @from_ts::timestamptz
ORDER BY b.reported_at DESC
LIMIT 100;

-- name: UnitRitasePerDay :many
SELECT (dump_end_at AT TIME ZONE @tz::text)::date AS day, count(*)::int AS ritase
FROM cycle
WHERE unit_id = @unit_id::text AND dump_end_at >= @from_ts::timestamptz AND dump_end_at < @to_ts::timestamptz AND status <> 'suspect'
GROUP BY 1 ORDER BY 1;

-- name: UnitOperatorsInWindow :many
SELECT o.id, o.full_name AS name, count(*)::int AS sessions,
       sum(extract(epoch FROM least(coalesce(s.logout_at, @to_ts::timestamptz), @to_ts::timestamptz) - greatest(s.login_at, @from_ts::timestamptz)))::float8 AS seconds,
       max(s.login_at)::timestamptz AS last_login_at
FROM operator_session s
JOIN operator o ON o.id = s.operator_id
WHERE s.unit_id = @unit_id::text AND s.login_at < @to_ts::timestamptz AND coalesce(s.logout_at, @to_ts::timestamptz) > @from_ts::timestamptz
GROUP BY o.id, o.full_name
ORDER BY seconds DESC;

-- name: UnitStateIslands :many
WITH s AS (
  SELECT status, reason_code, operator_id,
         greatest(started_at, @from_ts::timestamptz) AS a, least(coalesce(ended_at, @to_ts::timestamptz), @to_ts::timestamptz) AS b
  FROM unit_state_log
  WHERE unit_id = @unit_id::text AND started_at < @to_ts::timestamptz AND coalesce(ended_at, @to_ts::timestamptz) > @from_ts::timestamptz
), f AS (
  SELECT *, CASE WHEN lag(status) OVER w = status
                  AND lag(reason_code) OVER w IS NOT DISTINCT FROM reason_code
                  AND lag(b) OVER w >= a - interval '1 second' THEN 0 ELSE 1 END AS brk
  FROM s WINDOW w AS (ORDER BY a)
), g AS (
  SELECT *, sum(brk) OVER (ORDER BY a ROWS UNBOUNDED PRECEDING) AS grp FROM f
), i AS (
  SELECT status, reason_code, min(a)::timestamptz AS started_at, max(b)::timestamptz AS ended_at,
         (array_agg(operator_id ORDER BY a))[1] AS operator_id
  FROM g GROUP BY grp, status, reason_code
)
SELECT i.status, i.reason_code, d.name AS reason_name, o.full_name AS operator_name, i.started_at, i.ended_at
FROM i
LEFT JOIN delay_code d ON d.code = i.reason_code
LEFT JOIN operator o ON o.id = i.operator_id
WHERE i.ended_at > i.started_at
ORDER BY i.started_at;
