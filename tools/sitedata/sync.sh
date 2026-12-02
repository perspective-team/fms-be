#!/usr/bin/env bash
# Copy the site data files the worker reads from the old repo (perspective-fms) into internal/siteconfig/data.
#
# Usage: tools/sitedata/sync.sh <path-to-perspective-fms> [ref, default dev] [--check]
#   --check  copy nothing; exit 1 when a copy differs from <ref> (same idea as scripts/check-migrations.sh).
#
# Files: exactly what loadSiteConfig (shared/config.ts) and masterFiles.units() (shared/master.ts) read, per
# profile dir of SITE_PROFILE_DIRS (shared/site-profile.ts): site.json and units.json. Profiles: bka, wbn only.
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
names=(site.json units.json)

fail=0
count=0
for d in "${dirs[@]}"; do
	for n in "${names[@]}"; do
		src=$d/$n
		out=$dest/${src#data/}
		if ! git -C "$old" cat-file -e "$ref:$src" 2>/dev/null; then
			if [ -e "$out" ]; then
				echo "EXTRA    $src (not in $ref)"
				fail=1
			fi
			continue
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
	done
done

if [ "$fail" -eq 0 ]; then
	if [ "$check" -eq 1 ]; then
		echo "OK: $count site data files match $ref of $old"
	else
		echo "copied $count site data files from $ref of $old"
	fi
fi
exit "$fail"
