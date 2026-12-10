-- Old text: A:modules/operators/operators.repository.ts (updateProfile, setPhoto, audit). Only the placeholders changed.
-- The list query (scalar sub-selects, which sqlc cannot type as nullable) is hand-written pgx in
-- internal/operator/profile_repository.go.

-- name: OperatorUpdateProfile :one
UPDATE operator SET full_name = @name, employee_no = sqlc.narg('employee_no')::text, updated_at = now()
WHERE id = @id RETURNING id;

-- name: OperatorSetPhoto :one
-- A NULL photo removes it (photo_updated_at is then NULL too).
UPDATE operator SET photo = sqlc.narg('photo')::bytea, photo_mime = sqlc.narg('photo_mime')::text,
  photo_updated_at = CASE WHEN sqlc.narg('photo')::bytea IS NOT NULL THEN now() END
WHERE id = @id RETURNING photo_updated_at;

-- name: OperatorAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (@actor::text, @action::text, 'operator', @id::text, @data::jsonb);
