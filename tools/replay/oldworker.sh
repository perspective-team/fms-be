#!/usr/bin/env bash
# Run the old TypeScript worker (perspective-fms apps/worker at <ref>) under the replay clock
# (tools/replay/oldclock.ts). Started by `go run ./cmd/replay run --side old`, which passes the clock
# protocol on fd 3 (commands) and fd 4 (replies).
#
# Usage: DATABASE_URL=<scratch> REDIS_URL=<replay redis> REPLAY_WALL_START_MS=<epoch ms> \
#        tools/replay/oldworker.sh <path-to-perspective-fms> [ref, default dev] [--keep]
#
# Steps:
#   1. Refuse a node that is not v24; an old working tree whose pnpm-lock.yaml or package.json files (root,
#      apps/worker, packages/{db,shared,domain}) differ from <ref> (tracked or untracked); or an installed
#      node_modules/.pnpm/lock.yaml that is not <ref>'s pnpm-lock.yaml. Third-party node_modules come from the
#      old working tree, so they must match <ref>. Like record.sh, package sources are not guarded because
#      @fms/* never loads from the old working tree.
#   2. `git archive <ref>` the worker, packages and data into a mktemp dir. node_modules: the root one links to
#      the old repo's; apps/worker and packages/{db,shared,domain} get their own node_modules dir whose entries
#      link to the old repo's, except @fms/*, which links (absolute) to the packages inside the extract. So every
#      @fms source is <ref>, never the old working tree. Nothing is written under <old>.
#   3. Run node with a clean env (env -i): FMS_ROOT = the extract (the old .env is never read), DATABASE_URL,
#      REDIS_URL, TZ=UTC, LOG_LEVEL=warn, REPLAY_WALL_START_MS. Refused if a database or Redis host is not
#      local, if :5433, :6380 (the old demo stack) or :6390 (fms-be dev Redis) appears in that env, or if the
#      extract has a .env. SIGTERM/SIGINT go on to node; the extract is removed when node exits (--keep keeps it).
#   The worker runs as `node --import tsx --import oldclock.ts` (not the tsx CLI): the tsx CLI starts a second
#   node process with only stdio 0-2, so fd 3 and 4 would not reach the worker. The worker image is not used:
#   the clock preload has to be injected.
set -euo pipefail

usage() {
	echo "Usage: DATABASE_URL=... REDIS_URL=... REPLAY_WALL_START_MS=... $0 <path-to-perspective-fms> [ref] [--keep]" >&2
	exit 1
}

keep=
args=()
for a in "$@"; do
	case "$a" in
	--keep) keep=1 ;;
	-*) usage ;;
	*) args+=("$a") ;;
	esac
done
[ ${#args[@]} -ge 1 ] && [ ${#args[@]} -le 2 ] || usage
old=$(cd "${args[0]}" && pwd)
ref=${args[1]:-dev}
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
# pnpm 12 writes pnpm-lock.yaml as two YAML documents (its own install env, then the project); the installed
# node_modules/.pnpm/lock.yaml is the project document. A lockfile without the env document compares whole.
lock_project='/^---$/ { n++; if (n == 2) { buf = ""; next } } { buf = buf $0 "\n" } END { printf "%s", buf }'
if ! git -C "$old" show "$ref:pnpm-lock.yaml" | awk "$lock_project" | cmp -s - "$old/node_modules/.pnpm/lock.yaml"; then
	echo "refusing: $old/node_modules was not installed from $ref's pnpm-lock.yaml (node_modules/.pnpm/lock.yaml differs)" >&2
	exit 1
fi

root=$(cd "$(dirname "$0")/../.." && pwd)
extract=$(mktemp -d)
cleanup() {
	if [ -z "$keep" ]; then
		rm -r -f "$extract"
	else
		echo "extract kept: $extract" >&2
	fi
}
trap cleanup EXIT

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
const local = ["127.0.0.1", "localhost", "[::1]"]
const hosts = [process.env.DATABASE_URL, process.env.REDIS_URL].map((u) => new URL(u))
const pgHostParam = hosts[0].searchParams.get("host") ?? hosts[0].searchParams.get("hostaddr")
if (hosts.some((u) => !local.includes(u.hostname)) || pgHostParam !== null) {
  console.error("refusing: DATABASE_URL and REDIS_URL must point at this machine")
  process.exit(1)
}
if (/:5433\b|:6380\b|:6390\b/.test(JSON.stringify(process.env)) || fs.existsSync(process.env.FMS_ROOT + "/.env")) {
  console.error("refusing: worker env touches the old demo stack or fms-be dev Redis, or loads a .env")
  process.exit(1)
}'

cd "$extract/apps/worker"
env -i "${run_env[@]}" node --import tsx --import "$root/tools/replay/oldclock.ts" src/main.ts &
pid=$!
trap 'kill -TERM "$pid" 2>/dev/null || true' TERM INT
status=0
wait "$pid" || status=$?
# a trapped signal ends `wait` early: keep waiting until node itself has exited
while kill -0 "$pid" 2>/dev/null; do
	status=0
	wait "$pid" || status=$?
done
# say how node ended: the harness only sees this script's exit status, never node's signal
if [ "$status" -gt 128 ]; then
	echo "oldworker: node ended by signal $((status - 128)) ($(kill -l "$((status - 128))"))" >&2
elif [ "$status" -ne 0 ]; then
	echo "oldworker: node exited with status $status" >&2
fi
exit "$status"
