#!/usr/bin/env bash
# Copy the site data files the worker reads from the old repo (perspective-fms) into internal/siteconfig/data.
#
# Usage: tools/sitedata/sync.sh <path-to-perspective-fms> [ref, default dev] [--check]
#   --check  copy nothing; exit 1 when a copy differs from <ref> (same idea as scripts/check-migrations.sh).
#
# Files: exactly what loadSiteConfig (shared/config.ts) and masterFiles.units() (shared/master.ts) read, per
# profile dir of SITE_PROFILE_DIRS (shared/site-profile.ts): site.json and units.json (plus commodity-profiles.json for
# the API's profile list). Profiles: bka, wbn only.
# Plus data/master/breakdown-categories.json for the API (internal/master/data), the master files of Master Data and the
# map layout (site-layout.geojson: internal/siteconfig/data for GET /api/map/layout, internal/dispatch/data for the pit
# name of the Dispatch board).
# A profile file missing in <ref> is not copied (the old loader then falls back to the bka file; siteconfig.Load does too).
# Destination: the old path without its leading "data/" (data/master/site.json -> internal/siteconfig/data/master/site.json).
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
dirs=(data/master data/profiles/wbn) # bka, wbn
names=(site.json units.json commodity-profiles.json) # commodity-profiles.json: the label of the site profile list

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

for d in "${dirs[@]}"; do
	for n in "${names[@]}"; do
		sync_one "$d/$n" "$dest/${d#data/}/$n"
	done
done

# Read by the API (GET /api/map/layout): the map layer file of each profile (siteFiles.layout()). The wbn profile has
# its own; a profile without one uses the bka file.
sync_one data/site/site-layout.geojson "$dest/site/site-layout.geojson"
sync_one data/profiles/wbn/site/site-layout.geojson "$dest/profiles/wbn/site/site-layout.geojson"

# Read by the API, not by the worker: the tablet's breakdown categories (masterFiles.breakdownCategories(); the wbn
# profile has no copy, so both profiles use this one). Destination is inside the package that embeds it.
sync_one data/master/breakdown-categories.json "$root/internal/master/data/breakdown-categories.json"

# Also read by the API: the built-in sets of Master Data (masterFiles.operators(), delayCodes(), quickMessages()), per
# profile. bka is data/master, copied flat; wbn is data/profiles/wbn, copied to data/wbn. A file the wbn profile does
# not have (delay-codes.json) is not copied; internal/master falls back to the bka copy like profilePath.
for n in operators.json delay-codes.json quick-messages.json; do
	sync_one "data/master/$n" "$root/internal/master/data/$n"
	sync_one "data/profiles/wbn/$n" "$root/internal/master/data/wbn/$n"
done

# Also read by the API: the pit layer of the map layout (siteFiles.layout(), the pit name on the Dispatch board). bka is
# data/site, copied flat into internal/dispatch/data; wbn is data/profiles/wbn/site, copied to data/wbn.
sync_one data/site/site-layout.geojson "$root/internal/dispatch/data/site-layout.geojson"
sync_one data/profiles/wbn/site/site-layout.geojson "$root/internal/dispatch/data/wbn/site-layout.geojson"

# Also read by the API: the seed fleets (masterFiles.fleets(), only the ids: Setting fleet cannot delete a seed fleet).
# bka is data/master, copied flat into internal/fleet/data; wbn is data/profiles/wbn, copied to data/wbn.
sync_one data/master/fleets.json "$root/internal/fleet/data/fleets.json"
sync_one data/profiles/wbn/fleets.json "$root/internal/fleet/data/wbn/fleets.json"

# Also read by the API: the Demo Panel (masterFiles.demoScenarios(), fleets(), units(), quickMessages() and
# siteFiles.routes(), geofences() of M:demo/demo.service.ts). bka copied flat into internal/demo/data, wbn to data/wbn.
for n in demo-scenarios.json fleets.json units.json quick-messages.json; do
	sync_one "data/master/$n" "$root/internal/demo/data/$n"
	sync_one "data/profiles/wbn/$n" "$root/internal/demo/data/wbn/$n"
done
for n in routes.json geofences.geojson; do
	sync_one "data/site/$n" "$root/internal/demo/data/$n"
	sync_one "data/profiles/wbn/site/$n" "$root/internal/demo/data/wbn/$n"
done

if [ "$fail" -eq 0 ]; then
	if [ "$check" -eq 1 ]; then
		echo "OK: $count site data files match $ref of $old"
	else
		echo "copied $count site data files from $ref of $old"
	fi
fi
exit "$fail"
