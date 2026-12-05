-- name: MaterialList :many
-- Old text: DB:materials.ts loadMaterials (:19). `density_t_per_bcm::float8` is gone: the sqlc overrides already map
-- numeric to *float64 (a cast would make sqlc type it NOT NULL).
SELECT code, name, kind, unit, density_t_per_bcm, color, sort, is_active, updated_at, updated_by
FROM material ORDER BY sort, code;
