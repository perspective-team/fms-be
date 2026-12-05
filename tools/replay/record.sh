#!/usr/bin/env bash
# Record one simulated shift of the old TypeScript simulator plus the interpreter output per sample
# (format v1, see testdata/replay/README.md) into testdata/replay/.
#
# Usage: tools/replay/record.sh <path-to-perspective-fms> <bka|wbn> [--date 2026-11-05] [--shift DS]
#        [--hours N] [ref, default dev]
#   example: tools/replay/record.sh ../perspective-fms bka
#
# Steps:
#   1. Refuse a profile other than bka/wbn, a node that is not v24, an old pnpm-lock.yaml that differs
#      from <ref> (tracked or untracked), or an installed node_modules/.pnpm/lock.yaml that is not <ref>'s:
#      node_modules comes from the old working tree, so it must match <ref>.
#   2. `git archive <ref>` the simulator, packages and data into a mktemp dir. node_modules: the root one is
#      a symlink to the old repo's; each package dir gets its own node_modules dir whose entries link to the
#      old repo's, except @fms/*, which links to the packages inside the extract. So every @fms source is
#      <ref>, never the old working tree (which may hold another branch). Nothing is written under <old>.
#   3. Copy record.ts into the extract's apps/simulator/src and run it with a clean env (env -i): FMS_ROOT =
#      the extract (the old .env is never read), SITE_PROFILE, SIM_SEED=42, TZ=UTC, empty DATABASE_URL and
#      REDIS_URL. Refused if :5433 or :6380 (the old demo stack) appears anywhere in that env.
#   4. gzip -9 -n both files into testdata/replay/<profile>-<date>-<shift>[-<N>h].{stream,interp}.ndjson.gz
#      and print their sizes. The extract dir is printed so check.ts can be run there for the oracle check.
set -euo pipefail

usage() {
	echo "Usage: $0 <path-to-perspective-fms> <bka|wbn> [--date YYYY-MM-DD] [--shift DS|NS] [--hours N] [ref]" >&2
	exit 1
}

[ $# -ge 2 ] || usage
old=$(cd "$1" && pwd)
profile=$2
shift 2
date=2026-11-05
shift_code=DS
hours=
ref=dev
while [ $# -gt 0 ]; do
	case "$1" in
	--date) date=${2:?}; shift 2 ;;
	--shift) shift_code=${2:?}; shift 2 ;;
	--hours) hours=${2:?}; shift 2 ;;
	-*) usage ;;
	*) ref=$1; shift ;;
	esac
done

case "$profile" in
bka | wbn) ;;
*)
	echo "refusing: profile '$profile' unknown, use bka or wbn" >&2
	exit 1
	;;
esac
case "$shift_code" in
DS | NS) ;;
*) usage ;;
esac
case "$date" in
[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]) ;;
*) usage ;;
esac
case "$hours" in
'' | [1-9] | [1-9][0-9]) ;;
*) usage ;;
esac

node_version=$(node --version)
case "$node_version" in
v24.*) ;;
*)
	echo "refusing: need Node 24 (the old app runs on it), got $node_version" >&2
	exit 1
	;;
esac

if ! git -C "$old" diff --quiet "$ref" -- pnpm-lock.yaml; then
	echo "refusing: $old/pnpm-lock.yaml differs from $ref (its node_modules is used)" >&2
	exit 1
fi
if [ -n "$(git -C "$old" ls-files --others --exclude-standard -- pnpm-lock.yaml)" ]; then
	echo "refusing: $old/pnpm-lock.yaml is untracked" >&2
	exit 1
fi
# The installed node_modules/.pnpm/lock.yaml must be <ref>'s lockfile (pnpm 12: its project document, the one
# after the install-env document; a lockfile without that document compares whole). Same check as oldworker.sh.
lock_project='/^---$/ { n++; if (n == 2) { buf = ""; next } } { buf = buf $0 "\n" } END { printf "%s", buf }'
if ! git -C "$old" show "$ref:pnpm-lock.yaml" | awk "$lock_project" | cmp -s - "$old/node_modules/.pnpm/lock.yaml"; then
	echo "refusing: $old/node_modules was not installed from $ref's pnpm-lock.yaml (node_modules/.pnpm/lock.yaml differs)" >&2
	exit 1
fi

root=$(cd "$(dirname "$0")/../.." && pwd)
source_sha=$(git -C "$old" rev-parse --short=12 "$ref")

extract=$(mktemp -d)
work=$(mktemp -d)
git -C "$old" archive "$ref" package.json pnpm-workspace.yaml tsconfig.base.json apps/simulator packages data | tar -x -C "$extract"
ln -s "$old/node_modules" "$extract/node_modules"
for dir in apps/simulator packages/db packages/shared packages/domain; do
	mkdir -p "$extract/$dir/node_modules"
	for entry in "$old/$dir/node_modules"/* "$old/$dir/node_modules"/.bin; do
		[ -e "$entry" ] || continue
		name=$(basename "$entry")
		[ "$name" = @fms ] && continue
		ln -s "$entry" "$extract/$dir/node_modules/$name"
	done
	if [ -d "$old/$dir/node_modules/@fms" ]; then
		mkdir -p "$extract/$dir/node_modules/@fms"
		for link in "$old/$dir/node_modules/@fms"/*; do
			name=$(basename "$link")
			ln -s "$extract/packages/$name" "$extract/$dir/node_modules/@fms/$name"
		done
	fi
done
cp "$root/tools/replay/record.ts" "$extract/apps/simulator/src/record.ts"

rec_env=(
	"PATH=$PATH"
	"HOME=$HOME"
	"TMPDIR=${TMPDIR:-/tmp}"
	"FMS_ROOT=$extract"
	"DATABASE_URL="
	"REDIS_URL="
	"SITE_PROFILE=$profile"
	"SIM_SEED=42"
	"TZ=UTC"
)
env -i "${rec_env[@]}" node -e '
const fs = require("node:fs")
const all = JSON.stringify(process.env)
if (/:5433\b|:6380\b/.test(all) || process.env.DATABASE_URL !== "" || process.env.REDIS_URL !== "" ||
    fs.existsSync(process.env.FMS_ROOT + "/.env")) {
  console.error("refusing: recorder env touches the old demo stack or loads a .env")
  process.exit(1)
}'

args=("--date=$date" "--shift=$shift_code" "--out=$work" "--source=$ref@$source_sha")
name=$profile-$date-$shift_code
if [ -n "$hours" ]; then
	args+=("--hours=$hours")
	name=$name-${hours}h
fi
(cd "$extract/apps/simulator" && env -i "${rec_env[@]}" "$old/node_modules/.bin/tsx" src/record.ts "${args[@]}")

mkdir -p "$root/testdata/replay"
for kind in stream interp; do
	out=$root/testdata/replay/$name.$kind.ndjson.gz
	gzip -9 -n <"$work/$kind.ndjson" >"$out"
	echo "$out: $(wc -c <"$out" | tr -d ' ') byte (gzip), $(wc -c <"$work/$kind.ndjson" | tr -d ' ') byte raw"
done
echo "extract (for the check.ts oracle run): $extract"
