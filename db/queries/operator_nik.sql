-- name: OperatorNikTaken :one
-- Is the NIK held by an operator other than except_id (NULL: any operator)? Same rule as the unique index
-- operator_employee_no_key (employee_no, only where it is not NULL) that nikTaken of
-- A:modules/operators/operators.service.ts:14 turns into the 409.
SELECT EXISTS (
  SELECT 1 FROM operator
  WHERE employee_no = @nik::text AND (sqlc.narg('except_id')::text IS NULL OR id <> sqlc.narg('except_id')::text)
) AS taken;
