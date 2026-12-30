#!/usr/bin/env bash
# Start the basemap converter of one site (container fms-be-mapconv-<site>): `make mapconv SITE=<id>`. It gets the
# account of that site only, never the core account or the superuser, and sits on the network without internet.
set -euo pipefail

site=${1:-}
[[ $site =~ ^[a-z][a-z0-9]{1,15}$ ]] || { echo "Pakai: make mapconv SITE=<bka, wbn, atau mbma>" >&2; exit 1; }
row=$(go run ./cmd/fmsctl site list | awk -F'\t' -v id="$site" '$1 == id')
[ -n "$row" ] || { echo "Site $site belum terdaftar. Jalankan: make site-add SITE=$site" >&2; exit 1; }
redis=$(cut -f2 <<<"$row")
key=FMS_DB_PASSWORD_$(printf '%s' "$site" | tr '[:lower:]' '[:upper:]')
[ -n "${!key:-}" ] || { echo "$key belum diisi di .env" >&2; exit 1; }

mkdir -p "data/local/site-maps/$site"
name=fms-be-mapconv-$site
docker rm -f "$name" >/dev/null 2>&1 || true
export FMS_SITE=$site FMS_REDIS_DB=${redis#redis }
# -e KEY without a value: the password is not in the process list
docker compose --profile mapconv run -d --no-deps --name "$name" -e FMS_SITE -e FMS_REDIS_DB -e "$key" mapconv
