-- name: OperatorSessionByID :one
SELECT id, unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout, p2h
FROM operator_session
WHERE id = $1;
