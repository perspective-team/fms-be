-- Old text: packages/db/src/repo/sessions.ts (the helpers the worker calls). Only the placeholders changed;
-- the dynamic `openSessions` filter is split into the two shapes the worker uses.

-- name: OpsessionOperatorName :one
SELECT full_name AS name FROM operator WHERE id = @id;

-- name: OpsessionOpenBySource :many
SELECT id, unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source
FROM operator_session
WHERE logout_at IS NULL AND source = @source
ORDER BY login_at, id;

-- name: OpsessionOpenOfUnitOrOperator :many
SELECT id, unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source
FROM operator_session
WHERE logout_at IS NULL AND (unit_id = @unit_id OR operator_id = @operator_id)
ORDER BY login_at, id;

-- name: OpsessionSameSim :one
SELECT id FROM operator_session
WHERE source = 'sim' AND unit_id = @unit_id AND operator_id = @operator_id
  AND (logout_at IS NULL OR login_at = @login_at)
ORDER BY (logout_at IS NULL) DESC, id DESC
LIMIT 1;

-- name: OpsessionInsertSim :one
INSERT INTO operator_session (unit_id, operator_id, shift_date, shift_code, login_at, hm_login, p2h, source)
VALUES (@unit_id, @operator_id, @shift_date, @shift_code, @login_at, NULL, @p2h, 'sim')
RETURNING id;

-- name: OpsessionLatestOpenSim :one
SELECT id, unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source FROM operator_session
WHERE source = 'sim' AND logout_at IS NULL AND unit_id = @unit_id AND operator_id = @operator_id
ORDER BY login_at DESC, id DESC
LIMIT 1;

-- name: OpsessionCloseRow :many
UPDATE operator_session
SET logout_at = @logout_at, end_reason = @end_reason, hm_logout = @hm_logout, hm_logout_source = @hm_logout_source,
    summary = @summary
WHERE id = @id AND logout_at IS NULL
RETURNING id;

-- name: OpsessionUnitKind :one
SELECT CASE
         WHEN role = 'loader' THEN 'loader'
         WHEN role IS NULL AND class = ANY(@hauler_classes::text[]) THEN 'hauler'
         ELSE 'support'
       END AS kind
FROM unit WHERE id = @unit_id;

-- name: OpsessionStatusSeconds :many
SELECT status,
       round(sum(extract(epoch FROM (least(coalesce(ended_at, @to_at::timestamptz), @to_at::timestamptz)
                                     - greatest(started_at, @from_at::timestamptz)))))::int AS secs
FROM unit_state_log
WHERE unit_id = @unit_id
  AND started_at < @to_at::timestamptz
  AND coalesce(ended_at, @to_at::timestamptz) > @from_at::timestamptz
GROUP BY status;

-- name: OpsessionHaulerProduction :many
SELECT c.material_code AS material, sum(c.payload)::numeric AS qty, m.unit, count(*) AS n
FROM cycle c
JOIN material m ON m.code = c.material_code
WHERE c.unit_id = @unit_id
  AND c.status <> 'suspect'
  AND c.load_end_at >= @from_at::timestamptz
  AND c.load_end_at < @to_at::timestamptz
GROUP BY c.material_code, m.unit
ORDER BY c.material_code;

-- name: OpsessionLoaderProduction :many
SELECT c.material_code AS material, sum(c.payload)::numeric AS qty, m.unit, count(*) AS n
FROM cycle c
JOIN material m ON m.code = c.material_code
WHERE c.loader_unit_id = @unit_id
  AND c.status <> 'suspect'
  AND c.load_end_at >= @from_at::timestamptz
  AND c.load_end_at < @to_at::timestamptz
GROUP BY c.material_code, m.unit
ORDER BY c.material_code;
