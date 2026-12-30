#!/usr/bin/env bash
# Run one worker per active site of core.site (or only <site>), like the old make dev: each gets its own FMS_SITE and
# FMS_REDIS_DB. Ctrl+C stops them all. Used by `make dev` and `make worker [SITE=<id>]`.
set -euo pipefail

only=${1:-}
sites=$(go run ./cmd/fmsctl site list)
go build -o bin/worker ./cmd/worker

pids=
trap '[ -z "$pids" ] || kill $pids 2>/dev/null || true' EXIT
trap 'exit 130' INT TERM
while IFS=$'\t' read -r id redis state _; do
	if [ "$state" != aktif ] || { [ -n "$only" ] && [ "$only" != "$id" ]; }; then continue; fi
	FMS_SITE=$id FMS_REDIS_DB=${redis#redis } bin/worker &
	pids="$pids $!"
done <<<"$sites"
if [ -z "$pids" ]; then
	echo "Tidak ada site aktif${only:+ bernama $only}. Buat dulu: make site-add SITE=<bka, wbn, atau mbma>" >&2
	exit 1
fi
wait
