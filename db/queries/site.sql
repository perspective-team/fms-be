-- name: SiteAll :many
-- listSites (DB:repo/core.ts): every site, also the inactive ones.
SELECT id, name, redis_db, sort, is_active FROM core.site ORDER BY sort, id;

-- name: SiteSelf :one
-- The row of the site itself, through the view every site account may read (DB:repo/site-self.ts).
SELECT id, redis_db FROM site_self;
