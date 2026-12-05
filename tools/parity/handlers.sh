#!/usr/bin/env bash
# Regenerate parity/handlers.yaml: every HTTP handler of the old backend (one per exported method of an
# app/api route file, ref dev), with whether it needs a session, reads a body or has a required query value.
#
# Usage: tools/parity/handlers.sh <path-to-perspective-fms> [ref, default dev] > parity/handlers.yaml
# Reads the old repo only through `git archive`; nothing is written inside it. Needs Node 24.
set -euo pipefail

[ $# -ge 1 ] || { echo "Usage: $0 <path-to-perspective-fms> [ref]" >&2; exit 1; }
old=$(cd "$1" && pwd)
ref=${2:-dev}
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git -C "$old" archive "$ref" apps/web/src | tar -x -C "$tmp"
node "$here/handlers.mjs" "$tmp"
