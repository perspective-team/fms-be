-- name: OperatorPhoto :one
-- A:modules/operators/operators.repository.ts photo: an operator without a photo gives no row.
SELECT photo, photo_mime, photo_updated_at FROM operator WHERE id = $1 AND photo IS NOT NULL;
