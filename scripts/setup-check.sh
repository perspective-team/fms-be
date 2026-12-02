#!/usr/bin/env bash
# Fresh-clone check for `make setup`. Run by hand or in CI, after `make infra` (it reuses that
# Postgres and Redis instead of starting a second stack, and it never stops Docker).
# It clones the committed HEAD, so commit your changes first.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
tmp=$(mktemp -d "${TMPDIR:-/tmp}/fms-setup-check.XXXXXX")
clone="$tmp/repo"

cleanup() {
	# only ever delete the directory this script created
	case "$tmp" in
	*/fms-setup-check.*) rm -rf -- "$tmp" ;;
	esac
}
trap cleanup EXIT

fail() {
	echo "GAGAL: $*" >&2
	exit 1
}

health=$(docker compose -f "$root/compose.yml" ps --format '{{.Service}}={{.Health}}')
case "$health" in
*db=healthy*redis=healthy* | *redis=healthy*db=healthy*) ;;
*) fail "Postgres dan Redis belum sehat. Jalankan make infra dulu." ;;
esac

git clone --quiet "$root" "$clone"
echo "clone: $(git -C "$clone" rev-parse --short HEAD)"

# make exits 2 whenever a recipe fails, so only "not zero" is checked.
echo "1/3 Docker mati: harus berhenti dengan pesan jelas"
set +e
out=$(cd "$clone" && DOCKER_HOST=unix:///tmp/fms-no-docker.sock make setup 2>&1)
code=$?
set -e
[ "$code" -ne 0 ] || fail "make setup lulus padahal Docker mati"
case "$out" in
*"Docker belum jalan"*) ;;
*) fail "pesan Docker belum jalan tidak ada. Output: $out" ;;
esac
[ ! -e "$clone/.env" ] || fail ".env dibuat padahal Docker mati"

echo "2/3 Docker nyala: harus selesai sampai langkah terakhir"
# SETUP_SKIP_INFRA_UP reuses the running stack: a second `compose up` from another folder would recreate its containers.
out=$(cd "$clone" && SETUP_SKIP_INFRA_UP=1 make setup 2>&1) || fail "make setup gagal. Output: $out"
case "$out" in
*"Siap. Jalankan: make dev"*) ;;
*) fail "pesan penutup tidak ada. Output: $out" ;;
esac
[ -f "$clone/.env" ] || fail ".env tidak dibuat dari .env.example"
[ "$(git -C "$clone" config core.hooksPath)" = ".githooks" ] || fail "git hook belum dipasang"

echo "3/3 .env yang sudah ada tidak boleh ditimpa"
echo "FMS_SETUP_CHECK_MARKER=tetap-ada" >>"$clone/.env"
out=$(cd "$clone" && SETUP_SKIP_INFRA_UP=1 make setup 2>&1) || fail "make setup kedua gagal. Output: $out"
grep -q '^FMS_SETUP_CHECK_MARKER=tetap-ada$' "$clone/.env" || fail ".env ditimpa"

echo "OK: make setup lulus di clone baru"
