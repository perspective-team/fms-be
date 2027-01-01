-- Old text: packages/db/src/repo/state-daily.ts (refreshStateDaily), packages/db/src/repo/trail.ts (edges, refreshTrailHourly)
-- and apps/worker/src/main.ts (retention). Only the placeholders changed; the casts only give sqlc the type
-- postgres.js inferred at run time. The INSERT of unit_state_daily is in repository.go (sqlc cannot parse unnest
-- with two arrays). The trail_hourly INSERT is hand-written pgx in internal/trail/repository.go (PostGIS lateral road
-- snap, shared with GET /api/site/trail, run without JIT).

-- name: StateDailyBounds :one
SELECT d.last, CASE WHEN d.last IS NULL THEN (SELECT min(started_at) FROM unit_state_log) ELSE d.last END AS first
FROM (SELECT max(day_start) AS last FROM unit_state_daily) d;

-- name: DeleteStateDaily :exec
DELETE FROM unit_state_daily WHERE day_start >= @from_start::timestamptz AND day_start < @until::timestamptz;

-- name: StateDailyHasDay :one
SELECT EXISTS (SELECT 1 FROM unit_state_daily WHERE day_start = @day_start::timestamptz) AS has;

-- name: DeleteStateDayOfUnit :exec
DELETE FROM unit_state_daily WHERE day_start = @day_start::timestamptz AND unit_id = @unit_id;

-- name: TrailHoursDone :many
SELECT DISTINCT hour_start AS h FROM trail_hourly
WHERE hour_start >= @first::timestamptz AND hour_start < @last::timestamptz;

-- name: DeleteTrailBefore :exec
DELETE FROM trail_hourly WHERE hour_start < @first::timestamptz;

-- name: DeleteTelemetryBefore :execrows
DELETE FROM telemetry WHERE ts < @cutoff::timestamptz;

-- name: DeleteAuthLogOlderThan :execrows
DELETE FROM audit_log
WHERE action IN ('login', 'logout', 'login_failed') AND ts < now() - make_interval(days => @days::int);

-- name: PurgeCoreAuthLog :one
SELECT core.purge_auth_log();

-- name: AnalyzeAll :exec
ANALYZE;
