#!/usr/bin/env bash
# Write parity/live-fixture.json: {key: value} for live:snapshot, live:kpi:shift and live:unit:*, taken from the Redis
# snapshot of the replay golden and moved by whole days onto the shift that contains PARITY_NOW (replay.ShiftJSON).
# The file is generated and committed, never edited by hand. Both parity Redis servers get it (make parity-reset):
# no worker runs there, so nothing else would fill the live keys.
#
# Usage: PARITY_NOW=2026-12-03T02:00:00Z tools/parity/live-fixture.sh [--check]
#   --check  write nothing; exit 1 when the committed file differs from what PARITY_NOW would give
#   GOLDEN   golden folder, default testdata/replay/golden/bka-2026-11-05-DS (same as the Makefile)
set -euo pipefail

: "${PARITY_NOW:?PARITY_NOW belum diisi, contoh 2026-12-03T02:00:00Z (make parity-reset mengisinya)}"
golden=${GOLDEN:-testdata/replay/golden/bka-2026-11-05-DS}
out=parity/live-fixture.json
cd "$(dirname "$0")/../.."

case "${1:-}" in
'') go run ./cmd/replay live-fixture --golden "$golden" --now "$PARITY_NOW" --out "$out" ;;
--check)
	tmp=$(mktemp)
	trap 'rm -f "$tmp"' EXIT
	go run ./cmd/replay live-fixture --golden "$golden" --now "$PARITY_NOW" --out "$tmp" >/dev/null
	cmp -s "$tmp" "$out" || {
		echo "$out tidak cocok dengan PARITY_NOW=$PARITY_NOW. Jalankan: PARITY_NOW=$PARITY_NOW tools/parity/live-fixture.sh" >&2
		exit 1
	}
	;;
*)
	echo "Pakai: PARITY_NOW=<ISO> $0 [--check]" >&2
	exit 1
	;;
esac
