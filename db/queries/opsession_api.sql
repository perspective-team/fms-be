-- Old text: packages/db/src/repo/sessions.ts (openSessions, fillMissingHmEnd) and tablet.repository.ts (sessionInfo,
-- the login_at part). Only the placeholders changed; the dynamic openSessions filter is one query with nullable
-- filters (unit OR operator, AND source). The only other change: the `last` CTE of fillMissingHmEnd qualifies its
-- columns (sqlc reads them as ambiguous with the UPDATE target).

-- name: OpsessionOpen :many
SELECT id, unit_id, operator_id, shift_date, shift_code, login_at, hm_login, source
FROM operator_session
WHERE logout_at IS NULL
  AND ((sqlc.narg('unit_id')::text IS NULL AND sqlc.narg('operator_id')::text IS NULL)
       OR unit_id = sqlc.narg('unit_id')::text OR operator_id = sqlc.narg('operator_id')::text)
  AND (sqlc.narg('source')::text IS NULL OR source = sqlc.narg('source')::text)
ORDER BY login_at, id;

-- name: OpsessionFillMissingHmEnd :one
WITH last AS (
  SELECT o.id FROM operator_session o
  WHERE o.unit_id = @unit_id AND o.id <> @current_session_id AND o.logout_at IS NOT NULL
    AND o.source = 'tablet'
  ORDER BY o.login_at DESC, o.id DESC
  LIMIT 1
)
UPDATE operator_session s
SET hm_logout = @hm::numeric, hm_logout_source = 'next_operator',
    summary = jsonb_set(coalesce(s.summary, '{}'::jsonb), '{hmEnd}', to_jsonb(@hm::numeric))
FROM last
WHERE s.id = last.id AND s.hm_logout IS NULL AND s.end_reason IN ('replaced', 'timeout', 'shift_end')
RETURNING s.id;

-- name: OpsessionOperatorShiftRitase :one
SELECT count(*)::int AS n FROM cycle
WHERE shift_date = @shift_date::date AND shift_code = @shift_code AND operator_id = @operator_id::text AND status = 'valid';

-- name: OpsessionLoginAt :one
SELECT login_at FROM operator_session WHERE id = @id;
