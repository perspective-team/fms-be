#!/usr/bin/env bash
# Export test vectors from the old TypeScript domain (the oracle) to testdata/vectors/<module>.json.
#
# Usage (from anywhere): tools/vectors/run.sh <path-to-perspective-fms> <module> [ref, default dev]
#   example: tools/vectors/run.sh ../perspective-fms jsmath
#
# The old repo is read-only: this script never installs, writes or checks out anything there.
# Domain sources are imported from its working tree, so the script refuses to run unless
# packages/domain and pnpm-lock.yaml in that tree are identical to <ref>.
#
# Why Node 24: the old app runs on Node 24 LTS, and Intl output (month names, number
# separators) comes from the ICU bundled with Node. Another major can ship other ICU data
# and silently change the vectors.
set -euo pipefail

if [ "$#" -lt 2 ] || [ "$#" -gt 3 ]; then
  echo "usage: $0 <path-to-perspective-fms> <module> [ref, default dev]" >&2
  exit 2
fi

old="$(cd "$1" && pwd)"
module="$2"
ref="${3:-dev}"

# Everything the exporter can read from the old working tree: domain and shared sources, the
# lockfile, and the default-profile data that @fms/shared's config loader reads (FMS_ROOT below).
# Other data (data/profiles) is not guarded: case files must read it from <ref> with git show
# (like ctx.siteFile) and pass it in, never select a non-default site profile.
guarded=(packages/domain packages/shared pnpm-lock.yaml data/master data/site)
# These case files also import apps/web/src/lib (nav, live filter, fit check, i18n, fleet-setting; period also reports/period.ts): guard it too and give tsx
# the app's tsconfig so the "@/" alias resolves. Other modules keep running without it.
case "$module" in
  access | live-filter | fit-check | i18n-data | fleet-text)
    guarded+=(apps/web/src/lib apps/web/tsconfig.json)
    export TSX_TSCONFIG_PATH="$old/apps/web/tsconfig.json"
    ;;
  period)
    guarded+=(apps/web/src/lib apps/web/src/server/modules/reports/period.ts apps/web/tsconfig.json)
    export TSX_TSCONFIG_PATH="$old/apps/web/tsconfig.json"
    ;;
  unit-period)
    guarded+=(apps/web/src/lib apps/web/src/server/modules/reports/period.ts apps/web/src/server/modules/units/unit-period.ts apps/web/src/server/modules/units/track.schema.ts apps/web/tsconfig.json)
    export TSX_TSCONFIG_PATH="$old/apps/web/tsconfig.json"
    ;;
  ingest)
    guarded+=(apps/worker/src/ingest apps/worker/package.json)
    ;;
  gps-units)
    guarded+=(packages/db/src/seed/gps-units.ts packages/db/package.json)
    ;;
  dxf)
    # the case reads dxf-import.ts from <ref> with git show and runs it over the dxf-parser of apps/web/node_modules
    guarded+=(apps/web/src/server/modules/roads apps/web/package.json)
    ;;
esac
if ! git -C "$old" diff --quiet "$ref" -- "${guarded[@]}"; then
  echo "refusing: $old differs from $ref in one of: ${guarded[*]}" >&2
  exit 1
fi
if [ -n "$(git -C "$old" ls-files --others --exclude-standard -- "${guarded[@]}")" ]; then
  echo "refusing: $old has untracked files in one of: ${guarded[*]}" >&2
  exit 1
fi

node_version="$(node --version)"
case "$node_version" in
  v24.*) ;;
  *)
    echo "refusing: need Node 24 (ICU data must match the old app), got $node_version" >&2
    exit 1
    ;;
esac

cd "$(dirname "$0")/../.."
TZ=UTC FMS_ROOT="$old" OLD_REPO="$old" OLD_REF="$ref" "$old/node_modules/.bin/tsx" tools/vectors/export.ts "$module"
