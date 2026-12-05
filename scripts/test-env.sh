#!/usr/bin/env bash
# Test slot N (1..9) for parallel go test runs: database fms_test_sN in the compose Postgres and its own Redis
# container fms-be-test-redis-N on 127.0.0.1:64N0 (pub/sub is server-wide, so a database number is not enough).
# Safe to rerun: an existing database and container are reused, missing ones are created, a stopped one is started.
# Prints the two lines to paste or eval:
#   export TEST_DATABASE_URL=...
#   export TEST_REDIS_URL=...
#
# Usage: scripts/test-env.sh <1-9>        (needs make infra)
set -euo pipefail

n=${1:-}
case "$n" in
[1-9]) ;;
*)
	echo "Pakai: scripts/test-env.sh <1-9>" >&2
	exit 1
	;;
esac
name=fms_test_s$n
container=fms-be-test-redis-$n
port=64${n}0
redis_image=redis:8.4-alpine

psql_admin() { docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -At "$@"; }

if ! docker compose exec -T db pg_isready -U fms -d postgres >/dev/null 2>&1; then
	echo "Postgres belum jalan. Jalankan: make infra" >&2
	exit 1
fi
if [ "$(psql_admin -c "SELECT 1 FROM pg_database WHERE datname = '$name'")" != 1 ]; then
	echo "Membuat database $name" >&2
	psql_admin -c "CREATE DATABASE \"$name\" OWNER fms" >/dev/null
fi

state=$(docker inspect -f '{{.State.Running}}' "$container" 2>/dev/null || true)
case "$state" in
true) ;;
false)
	echo "Menyalakan $container" >&2
	docker start "$container" >/dev/null
	;;
*)
	echo "Membuat $container di 127.0.0.1:$port" >&2
	docker run -d --name "$container" --restart unless-stopped -p "127.0.0.1:$port:6379" "$redis_image" >/dev/null
	;;
esac
for _ in $(seq 1 30); do
	if docker exec "$container" redis-cli ping >/dev/null 2>&1; then
		echo "export TEST_DATABASE_URL=postgres://fms:fms_dev_pw@127.0.0.1:${DB_PORT:-5442}/$name?sslmode=disable"
		echo "export TEST_REDIS_URL=redis://127.0.0.1:$port/15"
		exit 0
	fi
	sleep 1
done
echo "$container tidak menjawab ping dalam 30 detik" >&2
exit 1
