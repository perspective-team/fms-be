-- Old text: packages/db/src/repo/shift-close.ts. The same rules for corrections (api) and trips from the units (worker). A
-- double cast (@x::text::date) breaks sqlc, so the date goes through to_date.

-- name: ShiftCloseLock :exec
SELECT 1 FROM (SELECT pg_advisory_xact_lock(hashtext(@key::text))) AS l;

-- name: ShiftCloseExists :one
SELECT EXISTS (SELECT 1 FROM shift_close WHERE shift_date = to_date(@shift_date::text, 'YYYY-MM-DD') AND shift_code = @shift_code) AS closed;

-- name: ShiftCloseTripNear :one
SELECT EXISTS (
  SELECT 1 FROM cycle WHERE unit_id = @unit_id
    AND dump_end_at >= @from_at AND dump_end_at <= @to_at
    AND (NOT @added_only::bool OR (source = 'manual' AND status <> 'suspect'))
) AS near;
