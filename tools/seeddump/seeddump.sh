#!/usr/bin/env bash
# Dump the old TypeScript seed (perspective-fms) into a fixture that `fmsctl seed` loads (format v1).
#
# Usage: tools/seeddump/seeddump.sh <path-to-perspective-fms> <bka|wbn|mbma> [ref, default dev]
#   SEEDDUMP_DRY_RUN=1  print the environment the seed process would see, then stop (nothing created).
#   SEEDDUMP_ANCHOR     clock of the seed, UTC (default: today 09:39:00Z, late in the day shift like every fixture so far).
#
# Steps:
#   1. Refuse a profile other than bka/wbn/mbma, a node that is not v24, or an old working tree whose
#      packages/shared, packages/domain or pnpm-lock.yaml differ from <ref> (the seed imports @fms/shared
#      and @fms/domain through the old repo's node_modules, so those must equal <ref>).
#   2. `git archive <ref>` the seed sources and data into a mktemp dir; symlink node_modules of the root,
#      packages/db, packages/shared, packages/domain to the old repo's. Nothing is written under <old>.
#   3. Recreate scratch database fms_seeddump_<profile> in this repo's compose `db` service and add the site to it.
#   4. Run the TS seed at the anchor (clock.mjs) with a clean environment: FMS_DB_* = the scratch database, REDIS_URL
#      empty (the seed then skips clearing Redis), FMS_ROOT = the extract (so the old repo's .env is never read).
#      Then move what the database stamped with its own now() to the anchor too.
#   5. Count rows per table, pg_dump --data-only of the site schema (written as `public.`, the format), prepend the
#      header, gzip -9 -n to db/fixtures/<profile>.sql.gz. Accounts, roles and access live in core: not in a fixture.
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
db_pw=${FMS_DB_PASSWORD_CORE:-fms_dev_pw} # roles are shared by every database of the server: keep the one of .env
site_key=FMS_DB_PASSWORD_$(printf '%s' "$profile" | tr '[:lower:]' '[:upper:]')
site_pw=${!site_key:-fms_dev_pw}
anchor=${SEEDDUMP_ANCHOR:-$(date -u +%Y-%m-%dT09:39:00Z)}
anchor_ms=$(node -e 'const t = Date.parse(process.argv[1]); if (!/Z$/.test(process.argv[1]) || !t) process.exit(1); console.log(`${t}`)' "$anchor") ||
	{ echo "SEEDDUMP_ANCHOR '$anchor' harus waktu UTC seperti 2026-12-30T09:39:00Z." >&2; exit 1; }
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
	"FMS_DB_HOST=127.0.0.1"
	"FMS_DB_PORT=$db_port"
	"FMS_DB_NAME=$scratch"
	"FMS_DB_PASSWORD_CORE=$db_pw"
	"$site_key=$site_pw"
	"FMS_SITE=$profile"
	"REDIS_URL="
	"SITE_PROFILE=$profile"
	"HISTORY_DAYS=30"
	"SIM_SEED=42"
	"TZ=UTC"
	"SEEDDUMP_OFFSET_MS=$((anchor_ms - $(date +%s)000))"
)
echo "Env proses seed (dilihat dari dalam node):"
# shellcheck disable=SC2016 # ${...} below is a JS template literal, not shell
env -i "${seed_env[@]}" node -e '
for (const k of ["FMS_ROOT", "FMS_DB_HOST", "FMS_DB_PORT", "FMS_DB_NAME", "FMS_SITE", "REDIS_URL", "SITE_PROFILE", "HISTORY_DAYS", "SIM_SEED", "TZ"])
  console.log(`  ${k}=${process.env[k]}`)
const fs = require("node:fs")
console.log(`  .env di FMS_ROOT ada: ${fs.existsSync(process.env.FMS_ROOT + "/.env")}`)
const all = JSON.stringify(process.env)
if (process.env.FMS_DB_PORT === "5433" || /:5433\b|:6380\b/.test(all) || process.env.REDIS_URL !== "" || fs.existsSync(process.env.FMS_ROOT + "/.env")) {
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
env "DATABASE_URL=$scratch_url" "FMS_DB_PASSWORD_CORE=$db_pw" "$site_key=$site_pw" go run ./cmd/fmsctl site add "$profile" --no-seed

began=$(date -u +%Y-%m-%dT%H:%M:%SZ)
(cd "$extract" && env -i "${seed_env[@]}" "NODE_OPTIONS=--import file://$root/tools/seeddump/clock.mjs" \
	"$old_abs/node_modules/.bin/tsx" packages/db/src/seed/run.ts)

# now() in SQL (column defaults, updated_at) is the real clock: rows stamped during the run move to the anchor
docker compose exec -T db psql -U fms -d "$scratch" -v ON_ERROR_STOP=1 -q <<SQL
SET session_replication_role = replica;
DO \$\$
DECLARE c record;
BEGIN
  FOR c IN SELECT table_name, column_name FROM information_schema.columns JOIN information_schema.tables USING (table_schema, table_name)
    WHERE table_schema = '$profile' AND table_type = 'BASE TABLE' AND data_type = 'timestamp with time zone' AND is_generated = 'NEVER'
      AND table_name <> 'schema_migrations'
  LOOP
    EXECUTE format('UPDATE $profile.%1\$I SET %2\$I = ''$anchor'' WHERE %2\$I BETWEEN ''$began'' AND now()', c.table_name, c.column_name);
  END LOOP;
END \$\$;
SQL

# Row counts for the same tables pg_dump writes COPY blocks for.
# site_basemap and site_overlay are skipped: the seed never touches uploaded site maps (CLAUDE rule).
rows=$(docker compose exec -T db psql -U fms -d "$scratch" -v ON_ERROR_STOP=1 -At -c "
SELECT string_agg(format('public.%s:%s', c.relname,
  (xpath('/row/n/text()', query_to_xml(format('SELECT count(*) AS n FROM $profile.%I', c.relname), false, true, '')))[1]::text),
  ',' ORDER BY c.relname COLLATE \"C\")
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = '$profile' AND c.relkind IN ('r', 'p')
  AND c.relname NOT IN ('schema_migrations', 'telemetry', 'auth_session', 'site_basemap', 'site_overlay')")

# only COPY and setval lines of pg_dump start like this; no data line can (tabs separate the columns)
docker compose exec -T db pg_dump -U fms --data-only --schema="$profile" --no-owner --no-privileges \
	--exclude-table-data="$profile.schema_migrations" --exclude-table-data="$profile.telemetry" \
	--exclude-table-data="$profile.auth_session" \
	--exclude-table-data="$profile.site_basemap" --exclude-table-data="$profile.site_overlay" \
	"$scratch" | sed -E "s/^COPY $profile\.([a-z0-9_]+ \(.*\) FROM stdin;)\$/COPY public.\1/; s/^(SELECT pg_catalog\.setval\(')$profile\./\1public./" >"$work/dump.sql"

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
