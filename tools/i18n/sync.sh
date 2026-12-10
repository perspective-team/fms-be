#!/usr/bin/env bash
# Write internal/i18n/data/en.json from the old English dictionary (perspective-fms apps/web/src/lib/i18n/en.ts:
# EN, EN_DATA, EN_PATTERNS) and the P2H item labels, so domain tasks never copy strings by hand.
#
# Usage: tools/i18n/sync.sh <path-to-perspective-fms> [ref, default dev] [--check]
#   example: tools/i18n/sync.sh ../perspective-fms
#   --check  write nothing; exit 1 when the committed file differs from what <ref> gives (needs Node 24 too).
#
# The text comes from `git archive <ref>` (only apps/web/src/lib/i18n and p2h.ts), never from the old working
# tree, which can hold another branch. tsx comes from the old repo's node_modules: refused when the old
# pnpm-lock.yaml differs from <ref> or is untracked, because the function sources in the dump depend on its esbuild.
# Node 24 like tools/vectors/run.sh (the old app runs on it). The old repo is never written to.
# (tools/vectors/run.sh and tools/replay/record.sh have these checks inline, not as functions, so they are repeated here.)
set -euo pipefail

usage() {
	echo "Usage: $0 <path-to-perspective-fms> [ref, default dev] [--check]" >&2
	exit 2
}

[ $# -ge 1 ] || usage
old=$(cd "$1" && pwd)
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

case "$(node --version)" in
v24.*) ;;
*)
	echo "refusing: need Node 24, got $(node --version)" >&2
	exit 1
	;;
esac
if ! git -C "$old" diff --quiet "$ref" -- pnpm-lock.yaml; then
	echo "refusing: $old/pnpm-lock.yaml differs from $ref (its node_modules supplies tsx)" >&2
	exit 1
fi
if [ -n "$(git -C "$old" ls-files --others --exclude-standard -- pnpm-lock.yaml)" ]; then
	echo "refusing: $old/pnpm-lock.yaml is untracked" >&2
	exit 1
fi
tsx=$old/node_modules/.bin/tsx
[ -x "$tsx" ] || {
	echo "refusing: $tsx not found, run pnpm install in the old repo first" >&2
	exit 1
}

root=$(cd "$(dirname "$0")/../.." && pwd)
dest=$root/internal/i18n/data/en.json
extract=$(mktemp -d)
trap 'rm -rf "$extract"' EXIT

git -C "$old" archive "$ref" apps/web/src/lib/i18n apps/web/src/lib/p2h.ts | tar -x -C "$extract"
(cd "$root" && TZ=UTC "$tsx" tools/i18n/dump.ts "$extract" >"$extract/en.json")

if [ "$check" -eq 1 ]; then
	if cmp -s "$extract/en.json" "$dest"; then
		echo "OK: $dest matches $ref of $old"
		exit 0
	fi
	echo "DIFFERS: $dest is not what $ref of $old gives; run tools/i18n/sync.sh" >&2
	exit 1
fi
mkdir -p "$(dirname "$dest")"
cp "$extract/en.json" "$dest"
echo "wrote $dest from $ref of $old"
