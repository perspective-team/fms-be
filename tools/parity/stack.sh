#!/usr/bin/env bash
# The parity stack: old web (Docker image from build-old.sh) on 127.0.0.1:3291, the new api on 127.0.0.1:3292, a
# Redis for each (6393 old, 6394 new) and the databases fms_parity_ms_old and fms_parity_ms_new on the compose Postgres,
# both with the site bka only (schemas core and bka, Redis number 1).
# No worker and no simulator (decision D-P4-6): both sides start from the same fixture, the same --now and a paused
# sim:clock, so their answers can be compared. Only one agent at a time uses this stack.
#
# Usage: tools/parity/stack.sh up | reset | down      (run from the repo root through make parity-up, parity-reset, parity-down)
#   up     check the guards, create the two databases with the site bka when they do not exist, start the Redis servers
#          and old-web (named, with --no-deps: a bare `--profile parity up` would also recreate db and redis from a
#          worktree), build and start
#          the api in the background (pid file tmp/parity/api.pid, log tmp/parity/api.log)
#   reset  needs PARITY_NOW (RFC 3339). Drop and make both databases again, add the site bka and seed it
#          (`fmsctl site add bka --now`), load parity/accounts.sql, copy parity/site-maps fresh into both site maps
#          folders (tmp/parity/site-maps/bka, tmp/parity/site-maps-old/bka), flush both Redis servers, HSET sim:clock
#          (paused) and load parity/live-fixture.json in Redis number 1, then restart old-web and the api so no cache
#          outlives the data.
#   down   stop the api and remove old-web and the two Redis servers (the databases stay)
#
# Guards: refuses a host that is not this laptop, the ports 5433, 6380, 3200 (old demo stack) and 6390 (fms-be dev
# Redis), and a database other than fms_parity_ms_old or fms_parity_ms_new, in every URL it is about to use.
set -euo pipefail

cd "$(dirname "$0")/../.."
state=tmp/parity
api_bin=$state/api
api_pid=$state/api.pid
api_log=$state/api.log
secret_file=$state/.env
# Site maps (uploads/, tiles/): parity/site-maps is the fixture. Each side gets its own copy, because an upload writes
# parts under uploads/<id> and the ids are the same on both sides, so one shared folder would show the old side's parts
# to the new side. Both see their copy at the same path, the SITE_MAPS_DIR of both: the new api reads it on this laptop,
# old-web has its copy bind-mounted at that path.
site_maps_fixture=parity/site-maps
site_maps_dir=$PWD/$state/site-maps
old_site_maps=$PWD/$state/site-maps-old

db_port=${DB_PORT:-5442}
old_redis_port=${PARITY_OLD_REDIS_PORT:-6393}
new_redis_port=${PARITY_NEW_REDIS_PORT:-6394}
old_web_port=${PARITY_OLD_WEB_PORT:-3291}
new_api_port=${PARITY_NEW_API_PORT:-3292}
site=bka
site_redis=1 # core.site.redis_db: the first free number of a fresh database
old_db=fms_parity_ms_old
new_db=fms_parity_ms_new
db_password=fms_dev_pw # accounts are server-wide: the same as .env.example, or the dev stack could not log in any more
old_db_url="postgres://fms:fms_dev_pw@127.0.0.1:$db_port/$old_db?sslmode=disable"
new_db_url="postgres://fms:fms_dev_pw@127.0.0.1:$db_port/$new_db?sslmode=disable"
old_redis_url=redis://127.0.0.1:$old_redis_port
new_redis_url=redis://127.0.0.1:$new_redis_port
old_web_url=http://127.0.0.1:$old_web_port
new_api_url=http://127.0.0.1:$new_api_port

fail() {
	echo "refusing: $*" >&2
	exit 1
}

# guard_url <label> <url> [required database name]: local host, no forbidden port, and the right database.
guard_url() {
	local label=$1 url=$2 want_db=${3:-} rest hostport host port name
	rest=${url#*://}
	rest=${rest#*@}
	hostport=${rest%%[/?]*}
	host=${hostport%%:*}
	port=${hostport##*:}
	[ "$host" = 127.0.0.1 ] || [ "$host" = localhost ] || fail "$label host '$host' bukan komputer ini"
	case "$port" in
	5433 | 6380 | 6390 | 3200) fail "$label memakai port $port (demo lama atau Redis dev fms-be)" ;;
	esac
	if [ -n "$want_db" ]; then
		name=${rest#*/}
		name=${name%%\?*}
		[ "$name" = "$want_db" ] || fail "$label database '$name', harus $want_db"
	fi
}
guard_url "database lama" "$old_db_url" fms_parity_ms_old
guard_url "database baru" "$new_db_url" fms_parity_ms_new
guard_url "redis lama" "$old_redis_url"
guard_url "redis baru" "$new_redis_url"
guard_url "web lama" "$old_web_url"
guard_url "api baru" "$new_api_url"

# compose substitutes these into the parity services (compose.yml)
export PARITY_OLD_REDIS_PORT=$old_redis_port PARITY_NEW_REDIS_PORT=$new_redis_port PARITY_OLD_WEB_PORT=$old_web_port \
	PARITY_SITE_MAPS_DIR=$site_maps_dir PARITY_OLD_SITE_MAPS=$old_site_maps
compose() { docker compose --profile parity "$@"; }

# site_maps <fresh|keep>: make both copies of the site maps fixture. fresh empties them first (reset); keep only fills
# a copy that does not exist yet (up). The folders themselves stay, so the bind mount of a running old-web stays valid.
site_maps() {
	local d
	for d in "$site_maps_dir" "$old_site_maps"; do
		case "$d" in
		"$PWD/$state"/site-maps*) ;;
		*) fail "folder peta $d di luar $state" ;;
		esac
		if [ "$1" = keep ] && [ -d "$d" ]; then
			continue
		fi
		mkdir -p "$d"
		find "$d" -mindepth 1 -delete
		mkdir -p "$d/$site"
		cp -R "$site_maps_fixture/." "$d/$site/"
	done
}

parity_services=(redis-parity-old redis-parity-new old-web)

load_secret() {
	if [ -z "${PARITY_SESSION_SECRET:-}" ]; then
		mkdir -p "$state"
		[ -f "$secret_file" ] || echo "PARITY_SESSION_SECRET=$(openssl rand -hex 32)" >"$secret_file"
		set -a
		# shellcheck disable=SC1090 # written by this script above
		. "$secret_file"
		set +a
	fi
	[ ${#PARITY_SESSION_SECRET} -ge 32 ] || fail "PARITY_SESSION_SECRET harus minimal 32 karakter"
	export PARITY_SESSION_SECRET
}

require_db() {
	docker compose exec -T db pg_isready -U fms -d postgres >/dev/null 2>&1 || fail "Postgres belum jalan. Jalankan: make infra"
}

create_dbs() {
	local name
	for name in "$old_db" "$new_db"; do
		if [ "$(docker compose exec -T db psql -U fms -d postgres -At -c "SELECT 1 FROM pg_database WHERE datname = '$name'")" != 1 ]; then
			echo "Membuat database $name"
			docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"$name\" OWNER fms" >/dev/null
		fi
		# Old queries without ORDER BY (statusSecondsByUnit) return tied rows in plan order. pgx switches a prepared
		# statement to a generic plan after 5 runs, which reorders them mid-run (Task 23, reports-stats-mtd). Custom
		# plans on both sides keep the order a function of the data. Applies to connections opened after this.
		docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -c "ALTER DATABASE \"$name\" SET plan_cache_mode = force_custom_plan" >/dev/null
		# A parallel plan (picked or not depending on load, e.g. make check on the same Postgres) changes row order, and
		# with it float sums and tied rows (reports-overview-30d, reports-stats-30d on 10 Dec). Serial plans keep it stable.
		docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -c "ALTER DATABASE \"$name\" SET max_parallel_workers_per_gather = 0" >/dev/null
		# ANALYZE samples 300 x target rows at random, so the two databases got other row estimates, another hash
		# aggregate size and other tied row order (25 Dec, reports-stats-mtd, reports-overview-mtd). A sample bigger than
		# every table reads all rows: the same statistics on both sides (cmd_reset analyzes right after the seed).
		docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -c "ALTER DATABASE \"$name\" SET default_statistics_target = 10000" >/dev/null
	done
}

# fmsctl <database url> <redis url> <args...>: a clean environment, so DATABASE_URL and the like from .env never leak in.
fmsctl() {
	local db=$1 redis=$2
	shift 2
	env -i PATH="$PATH" HOME="$HOME" DATABASE_URL="$db" REDIS_URL="$redis" DEVELOPER_PASSWORD= \
		FMS_DB_PASSWORD_CORE=$db_password FMS_DB_PASSWORD_BKA=$db_password go run ./cmd/fmsctl "$@"
}

redis_cli() { local svc=$1; shift; compose exec -T "$svc" redis-cli "$@"; }

stop_api() {
	local pid
	[ -f "$api_pid" ] || return 0
	pid=$(cat "$api_pid")
	# only a process that is our binary: a stale pid file must never kill an unrelated process that reused the number
	if kill -0 "$pid" 2>/dev/null && ps -p "$pid" -o command= | grep -q "$api_bin"; then
		kill -TERM "$pid"
		for _ in $(seq 1 30); do
			kill -0 "$pid" 2>/dev/null || break
			sleep 0.5
		done
		kill -0 "$pid" 2>/dev/null && kill -KILL "$pid"
	fi
	rm -f "$api_pid"
}

start_api() {
	stop_api
	# an api of another worktree on the same port would answer the health check and every case (seen at Task 23)
	if curl -fs -o /dev/null --max-time 2 "$new_api_url/api/health"; then
		fail "port $new_api_port sudah dipakai proses lain (cek: lsof -nP -iTCP:$new_api_port -sTCP:LISTEN)"
	fi
	mkdir -p "$state"
	go build -o "$api_bin" ./cmd/api
	# nohup + a clean env: the api reads only what is listed here (no .env, no dev DATABASE_URL)
	env -i PATH="$PATH" HOME="$HOME" HTTP_ADDR="127.0.0.1:$new_api_port" DATABASE_URL="$new_db_url" REDIS_URL="$new_redis_url" \
		FMS_DB_PASSWORD_CORE=$db_password FMS_DB_PASSWORD_BKA=$db_password LEGACY_TABLET_SITE=$site \
		SITE_MAPS_DIR="$site_maps_dir" LOG_LEVEL=info COOKIE_SECURE=false TRUST_PROXY=false DEMO_PANEL_ENABLED=true \
		nohup "$PWD/$api_bin" >"$api_log" 2>&1 &
	echo $! >"$api_pid"
}

wait_health() {
	local url=$1 label=$2
	for _ in $(seq 1 60); do
		if curl -fsS -o /dev/null "$url/api/health"; then
			echo "$label sehat: $url/api/health"
			return 0
		fi
		sleep 1
	done
	echo "$label tidak sehat di $url/api/health (log api: $api_log)" >&2
	exit 1
}

cmd_up() {
	require_db
	load_secret
	docker image inspect fms-parity-old-web:current >/dev/null 2>&1 || fail "image fms-parity-old-web:current belum ada. Jalankan: make parity-build-old"
	create_dbs
	compose up -d --wait --no-deps redis-parity-old redis-parity-new
	fmsctl "$old_db_url" "$old_redis_url" site add "$site" --no-seed
	fmsctl "$new_db_url" "$new_redis_url" site add "$site" --no-seed
	site_maps keep
	compose up -d --wait --no-deps old-web
	start_api
	wait_health "$old_web_url" "web lama"
	wait_health "$new_api_url" "api baru"
}

cmd_reset() {
	: "${PARITY_NOW:?PARITY_NOW belum diisi (make parity-reset mengisinya)}"
	case "$PARITY_NOW" in
	[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z) ;;
	*) fail "PARITY_NOW '$PARITY_NOW' harus RFC 3339 UTC, contoh 2026-12-03T02:00:00Z" ;;
	esac
	require_db
	load_secret
	tools/parity/live-fixture.sh --check
	stop_api
	compose up -d --wait --no-deps redis-parity-old redis-parity-new
	local svc db
	for svc in redis-parity-old redis-parity-new; do
		redis_cli "$svc" FLUSHALL >/dev/null
	done
	# nothing of an earlier run may stay (sessions, base maps, saved roles), so both databases start from zero
	for db in "$old_db" "$new_db"; do
		docker compose exec -T db psql -U fms -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"$db\" WITH (FORCE)" >/dev/null
	done
	create_dbs
	fmsctl "$old_db_url" "$old_redis_url" site add "$site" --now "$PARITY_NOW" --yes
	fmsctl "$new_db_url" "$new_redis_url" site add "$site" --now "$PARITY_NOW" --yes
	for db in "$old_db" "$new_db"; do
		docker compose exec -T db psql -U fms -d "$db" -v ON_ERROR_STOP=1 -1 <parity/accounts.sql >/dev/null
		# full-sample statistics now (create_dbs), not whenever autovacuum gets to each database
		docker compose exec -T db psql -U fms -d "$db" -v ON_ERROR_STOP=1 -c "ANALYZE" >/dev/null
	done
	site_maps fresh
	for svc in redis-parity-old redis-parity-new; do
		redis_cli "$svc" -n "$site_redis" HSET sim:clock simTime "$PARITY_NOW" speed 1 paused 1 >/dev/null
		# one SET per key in RESP, so any value (quotes, unicode) goes through byte for byte
		jq -j 'to_entries[] | "*3\r\n$3\r\nSET\r\n$\(.key | utf8bytelength)\r\n\(.key)\r\n$\(.value | utf8bytelength)\r\n\(.value)\r\n"' \
			parity/live-fixture.json | redis_cli "$svc" -n "$site_redis" --pipe >/dev/null
		echo "$svc: sim:clock $PARITY_NOW (paused), $(redis_cli "$svc" -n "$site_redis" DBSIZE) key"
	done
	# the old app and the api cache site data and the access list: restart them so they read the fresh database
	compose up -d --wait --no-deps --force-recreate old-web
	start_api
	wait_health "$old_web_url" "web lama"
	wait_health "$new_api_url" "api baru"
}

cmd_down() {
	stop_api
	compose rm -s -f "${parity_services[@]}"
}

case "${1:-}" in
up) cmd_up ;;
reset) cmd_reset ;;
down) cmd_down ;;
*)
	echo "Pakai: $0 up|reset|down" >&2
	exit 1
	;;
esac
