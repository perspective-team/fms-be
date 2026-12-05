-- name: BreakdownAppendDescription :exec
-- Old text: M:breakdowns/breakdowns.repository.ts appendDescription (:127). The note goes on a new line under the old
-- description. (The big getBreakdown SELECT is hand-written pgx in internal/breakdown/api_repository.go: sqlc would type
-- the PostGIS, range and scalar sub-select columns as NOT NULL.)
UPDATE breakdown SET description = CASE
  WHEN coalesce(description, '') = '' THEN @text::text
  ELSE description || E'\n' || @text::text END
WHERE id = @id;

-- name: BreakdownCategoryExists :one
-- Old text: categoryExists (:135).
SELECT code FROM breakdown_category WHERE code = @code;
