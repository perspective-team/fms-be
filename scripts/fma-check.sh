#!/usr/bin/env bash
# Fail when the arm64 build of our code contains a fused multiply-add (FMADDD, FMSUBD, FNMADDD, FNMSUBD).
# arm64 fuses a*b+c into one instruction and gives other bits than JS; domain code wraps such products
# in float64(...). The assembly listing is about 150 MB, so it goes to a temp file, not a shell variable.
set -euo pipefail
cd "$(dirname "$0")/.."

listing=$(mktemp)
trap 'rm -f "$listing"' EXIT

if ! GOARCH=arm64 go build -a -gcflags=-S ./internal/... ./cmd/... >"$listing" 2>&1; then
	tail -20 "$listing"
	echo "Build arm64 gagal." >&2
	exit 1
fi
if grep -E -m 20 'FMADDD|FMSUBD|FNMADDD|FNMSUBD' "$listing"; then
	echo "Ada FMA di kode arm64. Bungkus perkalian yang ditambah atau dikurang dengan float64(...)." >&2
	exit 1
fi
echo "fma-check: tidak ada FMA"
