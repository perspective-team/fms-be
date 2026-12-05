-- name: MasterActiveQuickMessages :many
-- Old text: M:master/master.repository.ts quickMessages(sql, activeOnly = true) (:84): `WHERE is_active`.
SELECT code, kind, text, sort, is_active FROM quick_message
WHERE is_active ORDER BY kind, sort, code;
