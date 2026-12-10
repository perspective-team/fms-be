-- Base maps of the Site Editor (M:site-map/basemap.repository.ts). Every select repeats COLS of the old file; bounds is
-- [west, south, east, north] built as jsonb like the old query, so the numbers keep the same decimal text. The old
-- `source_bytes::float8` and `tiles_bytes::float8` are read as bigint here (the cast hides the NULL from sqlc); both stay
-- under 2^53 (CHECK <= 1 GiB for the source), so the JSON number is the same.

-- name: SitemapInsertUpload :one
-- insertUpload: a new row in status uploading, id BM-<4 digits> from the sequence.
INSERT INTO site_basemap (id, name, source_name, source_kind, source_bytes, parts_total, status, created_by)
VALUES ('BM-' || lpad(nextval('site_basemap_seq')::text, 4, '0'), sqlc.arg(name), sqlc.arg(source_name),
        sqlc.arg(source_kind), sqlc.arg(source_bytes), sqlc.arg(parts_total), 'uploading', sqlc.arg(created_by))
RETURNING id;

-- name: SitemapFind :one
SELECT id, name, source_name, source_kind, source_bytes, parts_total, status, error_code,
  (CASE WHEN bounds IS NULL THEN NULL
        ELSE jsonb_build_array(ST_XMin(bounds), ST_YMin(bounds), ST_XMax(bounds), ST_YMax(bounds)) END)::jsonb AS bounds,
  min_zoom, max_zoom, tiles_bytes, is_active, created_by, created_at, processed_at
FROM site_basemap WHERE id = $1;

-- name: SitemapFindForUpdate :one
SELECT id, name, source_name, source_kind, source_bytes, parts_total, status, error_code,
  (CASE WHEN bounds IS NULL THEN NULL
        ELSE jsonb_build_array(ST_XMin(bounds), ST_YMin(bounds), ST_XMax(bounds), ST_YMax(bounds)) END)::jsonb AS bounds,
  min_zoom, max_zoom, tiles_bytes, is_active, created_by, created_at, processed_at
FROM site_basemap WHERE id = $1 FOR UPDATE;

-- name: SitemapList :many
SELECT id, name, source_name, source_kind, source_bytes, parts_total, status, error_code,
  (CASE WHEN bounds IS NULL THEN NULL
        ELSE jsonb_build_array(ST_XMin(bounds), ST_YMin(bounds), ST_XMax(bounds), ST_YMax(bounds)) END)::jsonb AS bounds,
  min_zoom, max_zoom, tiles_bytes, is_active, created_by, created_at, processed_at
FROM site_basemap ORDER BY created_at DESC, id DESC;

-- name: SitemapActive :many
-- active(): the old code took the first row; the partial unique index allows one at most.
SELECT id, name, source_name, source_kind, source_bytes, parts_total, status, error_code,
  (CASE WHEN bounds IS NULL THEN NULL
        ELSE jsonb_build_array(ST_XMin(bounds), ST_YMin(bounds), ST_XMax(bounds), ST_YMax(bounds)) END)::jsonb AS bounds,
  min_zoom, max_zoom, tiles_bytes, is_active, created_by, created_at, processed_at
FROM site_basemap WHERE is_active;

-- name: SitemapMarkQueued :exec
UPDATE site_basemap SET status = 'queued', updated_at = now() WHERE id = $1;

-- name: SitemapClearOtherActive :exec
-- setActive, first statement: one active map at a time (partial unique index), so the others go off first.
UPDATE site_basemap SET is_active = false, updated_at = now() WHERE is_active AND id <> $1;

-- name: SitemapSetActive :exec
UPDATE site_basemap SET is_active = true, updated_at = now() WHERE id = $1;

-- name: SitemapClearActive :exec
UPDATE site_basemap SET is_active = false, updated_at = now() WHERE id = $1;

-- name: SitemapDelete :exec
DELETE FROM site_basemap WHERE id = $1;

-- name: SitemapMarkMissing :exec
-- markMissing: the tile file is gone, so failed + MISSING_FILE and off (the CHECK allows active only when ready).
UPDATE site_basemap SET status = 'failed', error_code = 'MISSING_FILE', is_active = false, updated_at = now()
WHERE id = ANY(sqlc.arg(ids)::text[]) AND status = 'ready';

-- name: SitemapAudit :exec
INSERT INTO audit_log (actor, action, entity, entity_id, data)
VALUES (sqlc.arg(actor), sqlc.arg(action), 'site_basemap', sqlc.arg(entity_id), sqlc.arg(data));
