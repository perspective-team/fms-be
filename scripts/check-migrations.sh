#!/usr/bin/env bash
# Compare db/migrations and db/core with the committed migrations of the old repo (parity reference).
# Usage: scripts/check-migrations.sh <path-to-perspective-fms> [ref, default dev]
set -euo pipefail

src="${1:?usage: scripts/check-migrations.sh <path-to-perspective-fms> [ref]}"
ref="${2:-dev}"
root="$(cd "$(dirname "$0")/.." && pwd)"

fail=0
count=0
check() { # check <folder in the old repo> <folder here>
dir="$1"
here="$2"
for name in $(git -C "$src" ls-tree --name-only "$ref" "$dir/" | xargs -n1 basename); do
  count=$((count + 1))
  if [ ! -f "$here/$name" ]; then
    echo "MISSING  $name"
    fail=1
  elif ! git -C "$src" show "$ref:$dir/$name" | cmp -s - "$here/$name"; then
    echo "DIFFERS  $name"
    fail=1
  fi
done

for f in "$here"/*.sql; do
  name="$(basename "$f")"
  case "$name" in [0-9]*_fmsbe_*) continue ;; esac # fms-be only migrations have no counterpart in the old repo
  git -C "$src" cat-file -e "$ref:$dir/$name" 2>/dev/null || { echo "EXTRA    $name (not in $ref)"; fail=1; }
done
}
check infra/db/migrations "$root/db/migrations"
check infra/db/core "$root/db/core"

[ "$fail" -eq 0 ] && echo "OK: $count migrations match $ref of $src"
exit "$fail"
