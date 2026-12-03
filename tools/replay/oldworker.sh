#!/usr/bin/env bash
# Run the old TypeScript worker (perspective-fms apps/worker at <ref>) under the replay clock
# (tools/replay/oldclock.ts). Started by `go run ./cmd/replay run --side old`, which passes the clock
# protocol on fd 3 (commands) and fd 4 (replies).
#
# Usage: DATABASE_URL=<scratch> REDIS_URL=<replay redis> REPLAY_WALL_START_MS=<epoch ms> \
#        tools/replay/oldworker.sh <path-to-perspective-fms> [ref, default dev]
#
# Steps:
#   1. Refuse a node that is not v24, or an old working tree whose pnpm-lock.yaml or package.json files (root,
#      apps/worker, packages/{db,shared,domain}) differ from <ref> (tracked or untracked): third-party
#      node_modules come from the old working tree, so they must match <ref>. Like record.sh, the package
#      sources are not guarded because @fms/* never loads from the old working tree.
#   2. `git archive <ref>` the worker, packages and data into a mktemp dir. node_modules: the root one links to
#      the old repo's; apps/worker and packages/{db,shared,domain} get their own node_modules dir whose entries
#      link to the old repo's, except @fms/*, which links (absolute) to the packages inside the extract. So every
#      @fms source is <ref>, never the old working tree. Nothing is written under <old>.
#   3. exec node with a clean env (env -i): FMS_ROOT = the extract (the old .env is never read), DATABASE_URL,
#      REDIS_URL, TZ=UTC, LOG_LEVEL=warn, REPLAY_WALL_START_MS. Refused if :5433 or :6380 (the old demo stack)
#      appears anywhere in that env or the extract has a .env.
#   The worker runs as `node --import tsx --import oldclock.ts` (not the tsx CLI): the tsx CLI starts a second
#   node process with only stdio 0-2, so fd 3 and 4 would not reach the worker. The worker image is not used:
#   the clock preload has to be injected. The extract stays in $TMPDIR (exec replaces this shell).
set -euo pipefail

usage() {
	echo "Usage: DATABASE_URL=... REDIS_URL=... REPLAY_WALL_START_MS=... $0 <path-to-perspective-fms> [ref]" >&2
	exit 1
}

[ $# -ge 1 ] && [ $# -le 2 ] || usage
old=$(cd "$1" && pwd)
ref=${2:-dev}
: "${DATABASE_URL:?DATABASE_URL belum diisi}" "${REDIS_URL:?REDIS_URL belum diisi}"
: "${REPLAY_WALL_START_MS:?REPLAY_WALL_START_MS belum diisi}"

node_version=$(node --version)
case "$node_version" in
v24.*) ;;
*)
	echo "refusing: need Node 24 (the old app runs on it), got $node_version" >&2
	exit 1
	;;
esac

# Only what decides the linked node_modules: @fms/* sources come from the extract, so edits to package
# sources in the old working tree (another branch may be checked out there) do not reach the worker.
guarded=(pnpm-lock.yaml package.json apps/worker/package.json packages/db/package.json
	packages/shared/package.json packages/domain/package.json)
if ! git -C "$old" diff --quiet "$ref" -- "${guarded[@]}"; then
	echo "refusing: $old ${guarded[*]} differ from $ref (its node_modules is used)" >&2
	exit 1
fi
if [ -n "$(git -C "$old" ls-files --others --exclude-standard -- "${guarded[@]}")" ]; then
	echo "refusing: $old has untracked files in ${guarded[*]}" >&2
	exit 1
fi

root=$(cd "$(dirname "$0")/../.." && pwd)
extract=$(mktemp -d)
git -C "$old" archive "$ref" package.json pnpm-workspace.yaml tsconfig.base.json apps/worker packages data | tar -x -C "$extract"
ln -s "$old/node_modules" "$extract/node_modules"
for dir in apps/worker packages/db packages/shared packages/domain; do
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

run_env=(
	"PATH=$PATH"
	"HOME=$HOME"
	"TMPDIR=${TMPDIR:-/tmp}"
	"FMS_ROOT=$extract"
	"DATABASE_URL=$DATABASE_URL"
	"REDIS_URL=$REDIS_URL"
	"REPLAY_WALL_START_MS=$REPLAY_WALL_START_MS"
	"TZ=UTC"
	"LOG_LEVEL=warn"
)
env -i "${run_env[@]}" node -e '
const fs = require("node:fs")
if (/:5433\b|:6380\b/.test(JSON.stringify(process.env)) || fs.existsSync(process.env.FMS_ROOT + "/.env")) {
  console.error("refusing: worker env touches the old demo stack or loads a .env")
  process.exit(1)
}'

cd "$extract/apps/worker"
exec env -i "${run_env[@]}" node --import tsx --import "$root/tools/replay/oldclock.ts" src/main.ts
