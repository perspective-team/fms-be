#!/usr/bin/env bash
# Build the old mapconv image (perspective-fms worker image, run with dist/mapconv.js) from `git archive <ref>` of the
# old repo. Nothing is checked out, installed or written inside the old repo. Tags fms-mapconv:<short sha> and
# fms-mapconv:current (the default MAPCONV_IMAGE of compose.yml); the build is skipped when the sha tag already exists.
# A server pins the GHCR worker image by digest instead (see compose.yml and README).
#
# Usage: tools/mapconv/build.sh <path-to-perspective-fms> [ref, default dev]
# A cold build takes several minutes (pnpm install, esbuild, apk add gdal).
set -euo pipefail

[ $# -ge 1 ] && [ $# -le 2 ] || {
	echo "Pakai: $0 <path-to-perspective-fms> [ref]" >&2
	exit 1
}
old=$(cd "$1" && pwd)
ref=${2:-dev}
case $ref in -*) echo "refusing: ref $ref" >&2; exit 1 ;; esac
git -C "$old" rev-parse --git-dir >/dev/null 2>&1 || {
	echo "refusing: $old bukan repo git" >&2
	exit 1
}
sha=$(git -C "$old" rev-parse --short "$ref^{commit}")
image=fms-mapconv

if docker image inspect "$image:$sha" >/dev/null 2>&1; then
	echo "Image $image:$sha sudah ada, build dilewati"
else
	git -C "$old" archive "$ref" | docker build -f apps/worker/Dockerfile -t "$image:$sha" -
fi
docker tag "$image:$sha" "$image:current"
echo "$image:current = $image:$sha ($ref)"
