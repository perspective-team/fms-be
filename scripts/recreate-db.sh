#!/usr/bin/env bash
# Drop and recreate the dev database named in DATABASE_URL, inside the local compose Postgres. Used by `make reset`.
# Refuses any host other than this laptop, so it can never touch a shared or production database.
set -euo pipefail

: "${DATABASE_URL:?DATABASE_URL belum diisi. Salin .env.example ke .env}"

rest=${DATABASE_URL#*@}
host=${rest%%[:/]*}
name=${rest#*/}
name=${name%%\?*}

case "$host" in
127.0.0.1 | localhost) ;;
*)
	echo "make reset hanya untuk database di laptop (127.0.0.1 atau localhost). Host di DATABASE_URL: $host" >&2
	exit 1
	;;
esac
case "$name" in
'' | postgres | template0 | template1 | *[!a-z0-9_]*)
	echo "Nama database '$name' di DATABASE_URL tidak boleh dikosongkan oleh make reset." >&2
	exit 1
	;;
esac

echo "Mengosongkan database $name (data di dalamnya hilang)"
docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 \
	-c "DROP DATABASE IF EXISTS \"$name\" WITH (FORCE)" \
	-c "CREATE DATABASE \"$name\" OWNER fms"
