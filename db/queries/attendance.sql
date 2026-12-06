-- Old text: A:modules/attendance/attendance.repository.ts attendanceRaw. Only the placeholders changed; the dynamic
-- `AND o.id = ...` of the drawer is a nullable parameter. `next` = the session that starts exactly when this
-- `replaced` session closes, on the same unit (preferred) or of the same operator (the operator moved unit).

-- name: AttendanceRaw :many
WITH roster AS (
  SELECT r.operator_id, r.unit_id
  FROM unit_roster r
  JOIN unit u ON u.id = r.unit_id
  JOIN operator o ON o.id = r.operator_id
  WHERE r.crew = @crew::text AND u.is_active AND u.devices->>'tablet' IS NOT NULL AND o.is_active
),
sess AS (
  SELECT s.operator_id,
         jsonb_agg(jsonb_build_object(
           'id', s.id, 'unitId', s.unit_id, 'source', s.source, 'loginAt', s.login_at,
           'logoutAt', s.logout_at, 'endReason', s.end_reason, 'hmLogin', s.hm_login,
           'hmLogout', s.hm_logout, 'hmLogoutSource', s.hm_logout_source, 'p2h', s.p2h,
           'summary', s.summary, 'next', nx.next, 'fitRisks', fc.risks
         ) ORDER BY s.login_at, s.id) AS sessions
  FROM operator_session s
  LEFT JOIN fit_check fc ON fc.session_id = s.id
  LEFT JOIN LATERAL (
    SELECT jsonb_build_object('operatorId', n.operator_id, 'name', o2.full_name, 'unitId', n.unit_id) AS next
    FROM operator_session n
    JOIN operator o2 ON o2.id = n.operator_id
    WHERE s.end_reason = 'replaced' AND n.id <> s.id AND n.login_at = s.logout_at
      AND (n.unit_id = s.unit_id OR n.operator_id = s.operator_id)
    ORDER BY (n.unit_id = s.unit_id) DESC, n.id
    LIMIT 1
  ) nx ON true
  WHERE s.shift_date = @shift_date::date AND s.shift_code = @shift_code::text
  GROUP BY s.operator_id
)
SELECT o.id AS operator_id, o.full_name AS name, o.employee_no, o.crew, o.role,
       ro.unit_id AS scheduled_unit_id, coalesce(se.sessions, '[]'::jsonb)::jsonb AS sessions
FROM operator o
LEFT JOIN roster ro ON ro.operator_id = o.id
LEFT JOIN sess se ON se.operator_id = o.id
WHERE (ro.operator_id IS NOT NULL OR se.operator_id IS NOT NULL)
  AND (sqlc.narg('operator_id')::text IS NULL OR o.id = sqlc.narg('operator_id')::text);
