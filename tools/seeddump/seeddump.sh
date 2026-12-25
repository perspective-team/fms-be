#!/usr/bin/env bash
# Dump the old TypeScript seed (perspective-fms) into a fixture that `fmsctl seed` loads (format v1).
#
# Usage: tools/seeddump/seeddump.sh <path-to-perspective-fms> <bka|wbn|mbma> [ref, default dev]
#   SEEDDUMP_DRY_RUN=1  print the environment the seed process would see, then stop (nothing created).
#
# Steps:
#   1. Refuse a profile other than bka/wbn/mbma, a node that is not v24, or an old working tree whose
#      packages/shared, packages/domain or pnpm-lock.yaml differ from <ref> (the seed imports @fms/shared
#      and @fms/domain through the old repo's node_modules, so those must equal <ref>).
#   2. `git archive <ref>` the seed sources and data into a mktemp dir; symlink node_modules of the root,
#      packages/db, packages/shared, packages/domain to the old repo's. Nothing is written under <old>.
#   3. Recreate scratch database fms_seeddump_<profile> in this repo's compose `db` service and migrate it.
#   4. Record the anchor (UTC), then run the TS seed with a clean environment: DATABASE_URL = the scratch
#      database, REDIS_URL empty (the seed then skips clearing Redis), FMS_ROOT = the extract (so the old
#      repo's .env is never read).
#   5. Count rows per table, pg_dump --data-only, prepend the header, gzip -9 -n to db/fixtures/<profile>.sql.gz.
#   6. Drop the scratch database and print the fixture size.
#
# The old demo stack (Postgres 5433, Redis 6380) must never be touched: the scratch port is read from
# `docker compose port` and refused if it is 5433, and the seed env is checked before the seed runs.
set -euo pipefail

usage() {
	echo "Usage: $0 <path-to-perspective-fms> <bka|wbn|mbma> [ref, default dev]" >&2
	exit 1
}

[ $# -ge 2 ] || usage
old=$1
profile=$2
ref=${3:-dev}

case "$profile" in
bka | wbn | mbma) shift_mode=days ;; # every profile is seed-time relative (controller ruling), see seed.Load
*)
	echo "Profil '$profile' tidak dikenal. Pilih bka, wbn, atau mbma." >&2
	exit 1
	;;
esac

node_version=$(node --version)
case "$node_version" in
v24.*) ;;
*)
	echo "Butuh Node 24, yang terpasang $node_version." >&2
	exit 1
	;;
esac

if ! git -C "$old" diff --quiet "$ref" -- packages/shared packages/domain pnpm-lock.yaml; then
	echo "packages/shared, packages/domain atau pnpm-lock.yaml di $old beda dengan $ref." >&2
	echo "Seed memakai node_modules repo lama, jadi isinya harus sama dengan $ref. Tidak ada yang dibuat." >&2
	exit 1
fi

root=$(cd "$(dirname "$0")/../.." && pwd)
cd "$root"
# compose must resolve to this repo's project (fms-be), never another one through the environment
unset COMPOSE_PROJECT_NAME COMPOSE_FILE

db_addr=$(docker compose port db 5432)
db_port=${db_addr##*:}
case "$db_port" in
'' | 5433)
	echo "Port Postgres compose fms-be tidak valid: '$db_addr'." >&2
	exit 1
	;;
esac
scratch=fms_seeddump_$profile
scratch_url="postgres://fms:fms_dev_pw@127.0.0.1:$db_port/$scratch?sslmode=disable"
source_sha=$(git -C "$old" rev-parse --short=12 "$ref")
old_abs=$(cd "$old" && pwd)

extract=$(mktemp -d)
work=$(mktemp -d)
git -C "$old" archive "$ref" package.json pnpm-workspace.yaml tsconfig.base.json packages data | tar -x -C "$extract"
ln -s "$old_abs/node_modules" "$extract/node_modules"
for pkg in db shared domain; do
	ln -s "$old_abs/packages/$pkg/node_modules" "$extract/packages/$pkg/node_modules"
done

# The seed runs with only these variables (env -i), so nothing leaks in from this shell or the old .env.
seed_env=(
	"PATH=$PATH"
	"HOME=$HOME"
	"TMPDIR=${TMPDIR:-/tmp}"
	"FMS_ROOT=$extract"
	"DATABASE_URL=$scratch_url"
	"REDIS_URL="
	"SITE_PROFILE=$profile"
	"HISTORY_DAYS=30"
	"SIM_SEED=42"
	"TZ=UTC"
)
echo "Env proses seed (dilihat dari dalam node):"
# shellcheck disable=SC2016 # ${...} below is a JS template literal, not shell
env -i "${seed_env[@]}" node -e '
for (const k of ["FMS_ROOT", "DATABASE_URL", "REDIS_URL", "SITE_PROFILE", "HISTORY_DAYS", "SIM_SEED", "TZ"])
  console.log(`  ${k}=${process.env[k]}`)
const fs = require("node:fs")
console.log(`  .env di FMS_ROOT ada: ${fs.existsSync(process.env.FMS_ROOT + "/.env")}`)
const all = JSON.stringify(process.env)
if (/:5433\b|:6380\b/.test(all) || process.env.REDIS_URL !== "" || fs.existsSync(process.env.FMS_ROOT + "/.env")) {
  console.error("Env seed menyentuh stack demo lama atau memuat .env. Berhenti.")
  process.exit(1)
}'

if [ "${SEEDDUMP_DRY_RUN:-}" = 1 ]; then
	echo "Dry run: tidak ada database yang dibuat. Extract: $extract"
	exit 0
fi

psql_admin() {
	docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -q "$@"
}
drop_scratch() {
	psql_admin -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)"
}
trap drop_scratch EXIT

drop_scratch
psql_admin -c "CREATE DATABASE \"$scratch\" OWNER fms"
DATABASE_URL=$scratch_url go run ./cmd/fmsctl migrate up

anchor=$(date -u +%Y-%m-%dT%H:%M:%SZ)
(cd "$extract" && env -i "${seed_env[@]}" "$old_abs/node_modules/.bin/tsx" packages/db/src/seed/run.ts)

# Row counts for the same tables pg_dump writes COPY blocks for.
# site_basemap and site_overlay are skipped: the seed never touches uploaded site maps (CLAUDE rule).
rows=$(docker compose exec -T db psql -U fms -d "$scratch" -v ON_ERROR_STOP=1 -At -c "
SELECT string_agg(format('public.%s:%s', c.relname,
  (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM public.%I', c.relname), false, true, '')))[1]::text),
  ',' ORDER BY c.relname COLLATE \"C\")
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p')
  AND c.relname NOT IN ('schema_migrations', 'spatial_ref_sys', 'telemetry', 'auth_session', 'site_basemap', 'site_overlay')
  AND c.relname NOT LIKE 'river\_%'")

docker compose exec -T db pg_dump -U fms --data-only --schema=public --no-owner --no-privileges \
	--exclude-table-data=public.schema_migrations --exclude-table-data='public.river_*' \
	--exclude-table-data=public.spatial_ref_sys --exclude-table-data=public.telemetry \
	--exclude-table-data=public.auth_session \
	--exclude-table-data=public.site_basemap --exclude-table-data=public.site_overlay \
	"$scratch" >"$work/dump.sql"

tables=$(grep '^COPY ' "$work/dump.sql" | awk '{print $2}' | LC_ALL=C sort | paste -sd, -)
counted=$(echo "$rows" | tr ',' '\n' | cut -d: -f1 | paste -sd, -)
if [ "$tables" != "$counted" ]; then
	echo "Tabel di dump beda dengan tabel yang dihitung." >&2
	echo "  dump:    $tables" >&2
	echo "  dihitung: $counted" >&2
	exit 1
fi

mkdir -p db/fixtures
out=db/fixtures/$profile.sql.gz
{
	echo "-- fms-fixture=v1"
	echo "-- profile=$profile"
	echo "-- anchor=$anchor"
	echo "-- shift=$shift_mode"
	echo "-- source=$ref@$source_sha"
	echo "-- tables=$tables"
	echo "-- rows=$rows"
	cat "$work/dump.sql"
} | gzip -9 -n >"$out"

drop_scratch
trap - EXIT
echo "Fixture $out: $(wc -c <"$out" | tr -d ' ') byte (gzip)"
