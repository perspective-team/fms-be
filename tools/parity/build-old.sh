#!/usr/bin/env bash
# Build the old web image (perspective-fms apps/web at <ref>) for the parity stack, from `git archive <ref>`.
# Nothing is checked out, installed or written inside the old repo. Tags fms-parity-old-web:<short sha> and
# fms-parity-old-web:current; the build is skipped when the tag for that sha already exists.
#
# Usage: tools/parity/build-old.sh <path-to-perspective-fms> [ref, default dev]
# A cold build takes several minutes (pnpm install and next build).
set -euo pipefail

[ $# -ge 1 ] && [ $# -le 2 ] || {
	echo "Pakai: $0 <path-to-perspective-fms> [ref]" >&2
	exit 1
}
old=$(cd "$1" && pwd)
ref=${2:-dev}
git -C "$old" rev-parse --git-dir >/dev/null 2>&1 || {
	echo "refusing: $old bukan repo git" >&2
	exit 1
}
sha=$(git -C "$old" rev-parse --short "$ref^{commit}")
image=fms-parity-old-web

if docker image inspect "$image:$sha" >/dev/null 2>&1; then
	echo "Image $image:$sha sudah ada, build dilewati"
else
	git -C "$old" archive "$ref" | docker build -f apps/web/Dockerfile -t "$image:$sha" -
fi
docker tag "$image:$sha" "$image:current"
echo "$image:current = $image:$sha ($ref)"
