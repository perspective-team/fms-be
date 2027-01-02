#!/usr/bin/env bash
# Copy the site data files fms-be embeds from the old repo (perspective-fms).
#
# Usage: tools/sitedata/sync.sh <path-to-perspective-fms> [ref, default dev] [--check]
#   --check  copy nothing; exit 1 when a copy differs from <ref> (same idea as scripts/check-migrations.sh).
#
# Profiles are SITE_PROFILE_DIRS (shared/site-profile.ts): bka (data/master and data/site), wbn and mbma
# (data/profiles/<id> and data/profiles/<id>/site). Only what the API, the worker or Master Data reads is copied. The
# client history of a profile (production.json, hour-meter.json, fuel.json) is not: it reaches fms-be only as rows of
# db/fixtures/<profile>.sql.gz.
# A profile file missing in <ref> is not copied (the old loader then falls back to the bka file; so do the Go loaders).
# Contents come from `git show <ref>:<path>`, never from the old working tree, which can hold another branch.
set -euo pipefail

usage() {
	echo "Usage: $0 <path-to-perspective-fms> [ref, default dev] [--check]" >&2
	exit 2
}

[ $# -ge 1 ] || usage
old=$1
shift
ref=dev
check=0
for a in "$@"; do
	case "$a" in
	--check) check=1 ;;
	-*) usage ;;
	*) ref=$a ;;
	esac
done

root=$(cd "$(dirname "$0")/../.." && pwd)
dest=$root/internal/siteconfig/data
profiles=(wbn mbma) # besides bka

fail=0
count=0

# sync_one <old path> <destination file>: copy it, or with --check compare it.
sync_one() {
	local src=$1 out=$2
	if ! git -C "$old" cat-file -e "$ref:$src" 2>/dev/null; then
		if [ -e "$out" ]; then
			echo "EXTRA    $src (not in $ref)"
			fail=1
		fi
		return
	fi
	count=$((count + 1))
	if [ "$check" -eq 1 ]; then
		if [ ! -f "$out" ]; then
			echo "MISSING  $src"
			fail=1
		elif ! git -C "$old" show "$ref:$src" | cmp -s - "$out"; then
			echo "DIFFERS  $src"
			fail=1
		fi
	else
		mkdir -p "$(dirname "$out")"
		git -C "$old" show "$ref:$src" >"$out"
	fi
}

# sync_all <master|site> <destination of bka> <destination prefix of the others> <destination suffix> <file>...:
# bka to <bka>/<file>, another profile to <prefix>/<id><suffix>/<file>.
sync_all() {
	local kind=$1 bka=$2 prefix=$3 suffix=$4 n p sub=
	shift 4
	[ "$kind" = site ] && sub=/site
	for n in "$@"; do
		sync_one "data/$kind/$n" "$bka/$n"
		for p in "${profiles[@]}"; do
			sync_one "data/profiles/$p$sub/$n" "$prefix/$p$suffix/$n"
		done
	done
}

# internal/siteconfig: site.json and units.json (loadSiteConfig, masterFiles.units()), the label of the profile list,
# and the map files: the layout (GET /api/map/layout, pit names of Dispatch) and the SITE_FILES of GET /api/map/site/{file}
# (site-meta.json is also the site box of the validations). Same folders as the old data/.
sync_all master "$dest/master" "$dest/profiles" "" site.json units.json commodity-profiles.json
sync_all site "$dest/site" "$dest/profiles" /site site-layout.geojson site-meta.json road-nodes.geojson \
	road-network.geojson km-markers.geojson cameras.geojson contours.geojson \
	basemap-dark.webp basemap-dark@2x.webp basemap-light.webp basemap-light@2x.webp

# internal/master: the built-in sets of Master Data (masterFiles.operators(), delayCodes(), quickMessages()) and the
# breakdown categories of the tablet, which no profile overrides (bka file for all).
m=$root/internal/master/data
sync_all master "$m" "$m" "" operators.json delay-codes.json quick-messages.json
sync_one data/master/breakdown-categories.json "$m/breakdown-categories.json"

# internal/fleet: the seed fleets (masterFiles.fleets(), only the ids: Setting fleet cannot delete a seed fleet).
f=$root/internal/fleet/data
sync_all master "$f" "$f" "" fleets.json

# internal/demo: the Demo Panel (masterFiles.demoScenarios(), fleets(), units(), quickMessages() and siteFiles.routes(),
# geofences() of M:demo/demo.service.ts).
d=$root/internal/demo/data
sync_all master "$d" "$d" "" demo-scenarios.json fleets.json units.json quick-messages.json
sync_all site "$d" "$d" "" routes.json geofences.geojson

# internal/seed: the demo accounts and the role access defaults (masterFiles.users()), the same for every site, and the
# equipment models of each profile (masterFiles.equipmentModels(), for SEED_GPS_UNITS).
s=$root/internal/seed/data
sync_one data/master/users.json "$s/users.json"
sync_all master "$s" "$s" "" equipment-models.json

# internal/brand: every brand folder of data/brands (names and logos, GET /api/brand/{file}).
while IFS= read -r src; do
	sync_one "$src" "$root/internal/brand/data/${src#data/brands/}"
done < <(git -C "$old" ls-tree -r --name-only "$ref" data/brands/ | grep -v '/README.md$')

if [ "$fail" -eq 0 ]; then
	if [ "$check" -eq 1 ]; then
		echo "OK: $count site data files match $ref of $old"
	else
		echo "copied $count site data files from $ref of $old"
	fi
fi
exit "$fail"
