# fms-be Phase 2: Data and Pure Domain Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The fms-be database gets TimescaleDB, River tables and sqlc code generation, `fmsctl seed --profile bka|wbn` loads fixtures dumped from the TypeScript seed, and the pure packages `format`, `mining`, `shift` and `geo` reproduce the old `packages/domain` exactly, proven by test vectors exported from the old TypeScript code.

**Architecture:** Two independent tracks. Track A (data): one additive migration for TimescaleDB, River migrations inside `migrate.Up`, sqlc config with type overrides, a dev script that runs the old TS seed and dumps SQL fixtures, and a Go loader behind `fmsctl seed`. Track B (domain): a vector exporter (tsx, run with the old repo's `node_modules`) writes `testdata/vectors/<module>.json`; Go table tests in each package replay every case. The old TS code is the oracle; Go never regenerates data or invents expected values.

**Tech Stack:** Go 1.27 (stdlib `uuid`), pgx v5, sqlc v1.31.1 (`$(TOOL) sqlc`), dbmate v2, River (`github.com/riverqueue/river`, `rivermigrate`, `riverdriver/riverpgxv5`), TimescaleDB 2.32 on `timescale/timescaledb-ha:pg18.7-ts2.32.2`; exporter: old repo's `tsx` 4.23 on Node 24.

**Spec:** `docs/DESIGN.md` sections 8, 8a, 9, 10, 12a (binding). Research notes: `.superpowers/sdd/phase-2-research.md`.

## Global Constraints

- Old repo `perspective-fms` is read-only. Scripts read it only with `git show`, `git archive` and its `node_modules`; they never check out, install, or write inside it. Reference ref is `dev`.
- Old migrations in `db/migrations` are never edited or squashed. New migrations are additive and named `<ts>_fmsbe_<name>.sql`.
- No behaviour change: telemetry retention stays the old worker's hourly `DELETE` (Phase 3); `v_unit_last_position` stays.
- New Go dependencies: River only (Task 2). Domain packages (`jsmath`, `format`, `mining`, `shift`, `geo`) import only stdlib and each other as listed in their Interfaces; no globals, no `init()` state. The old setters `setSiteTimeZone`, `setShiftSchedule`, `setLocaleResolver`, `setDisplayTimeZone` become parameters (`*time.Location`, `shift.Calendar`, `i18n.Locale`).
- Float exactness:
  - JS `Math.round` is `jsmath.Round` (ties toward +Inf, `-0` kept), never `math.Round`.
  - Every product that is added to or subtracted from something is wrapped, `float64(a*b) + c`, so the arm64 compiler cannot fuse it into an FMA (Go spec, "Floating-point operators"). Run domain tests on arm64 (the Macs) and amd64 (CI).
  - `Math.hypot` is `jsmath.Hypot`. JS `%` on floats is `math.Mod`.
  - Package-level float constants that JS computes at runtime (`earthRadius / 1000`) are computed from a `var`, not a Go untyped constant.
  - Where TS calls `.sort`, use `slices.SortStableFunc`. Where TS iterates a `Map`/`Set`, keep insertion order (slice plus index map).
- Vector comparison policy (in `testvec`): exact bit equality by default; `Rel 1e-12` only for values that pass through `cos`, `sin`, `atan2`, `asin` or `tan`; `Abs 0.1 m` (`1e-4` km, `1e-6` deg) only for turf spherical outputs (`distance`, `length`, `nearestPointOnLine`, `pointAtKm`). Strings, ids, codes, booleans, ints and times are always exact. A case that fails only because a value sits within tolerance of a threshold is logged in `docs/QUESTIONS.md`, never loosened.
- Times: the domain takes `time.Time`; every exported `shift` function truncates its inputs to the millisecond first (JS `Date` precision, DB values are microseconds). Dates are `YYYY-MM-DD` strings.
- Rules from DESIGN 8a apply (layers, no hardcode, MixedCaps, `make check` green, conventional English commits without Claude attribution).
- Shell rules for every agent: one simple command per call, no `$(...)`, backticks, loops or subshells in tool calls; read files with Read/Grep; edit with Edit/Write; no `rm -rf` (use `mktemp -d`). Scripts committed to the repo may use normal shell.
- Parallel-safety: tasks do not edit `docs/*.md`, `CLAUDE.md` or `README.md`; Task 14 does all docs. Only Tasks 3 and 5 edit `Makefile`. Only Task 2 edits `go.mod`. Only Task 6 edits `.golangci.yml`. Each task reports versions, sizes and command outputs in its final message for Task 14 to log.

## Review Focus

- `tools/seeddump` run while the old demo is up: the TS seed must not clear the old demo's Redis or touch its database (it reads the old `.env`). Expected: `REDIS_URL` forced empty and `DATABASE_URL` pointing at a scratch database in the fms-be compose stack. Test in Task 4.
- A fixture that names a table outside the seeded set (`spatial_ref_sys`, `schema_migrations`, `river_*`, any non-`public` table), or a bad row in the middle: loading must fail and leave the database exactly as before (one transaction). Test in Task 5.
- bka fixture loaded on a different day, including just before and just after the anchor's time of day: every timestamp and date moves by the same whole number of days, so rows stay in their shift; unique constraints on dates do not fire during the move. Test in Task 5.
- Equal-cost routes in the road graph: Dijkstra must pick the same edges as JS (first-inserted node wins ties). Test in Task 12 (all node pairs of the site network).
- Times with microseconds and instants exactly at a shift start or end (±1 ms): same shift as JS. Test in Task 9.

---

## Parallel groups

| Wave | Tasks (run together) | Needs |
| --- | --- | --- |
| 1 | Task 1, Task 6 | Phase 0 and 1 merged |
| 2 | Task 2, Task 7, Task 8, Task 9, Task 10 | Task 1 (for 2); Task 6 (for 7 to 10) |
| 3 | Task 3, Task 4, Task 11, Task 12, Task 13 | Task 2 (3, 4); Task 9 (11); Task 10 (12); Tasks 7 and 10 (13) |
| 4 | Task 5 | Tasks 3, 4 |
| 5 | Task 14 | all |

Each implementer works in its own worktree. Files of parallel tasks do not overlap (see each Files block).

---

### Task 1: TimescaleDB migration for `telemetry`

**Files:**
- Create: `db/migrations/20261203000000_fmsbe_timescaledb.sql`, `internal/migrate/migratetest/migratetest.go`, `internal/migrate/timescale_test.go`
- Modify: `internal/migrate/migrate_test.go` (use `migratetest.FreshDB`), `scripts/check-migrations.sh` (skip `*_fmsbe_*` in the EXTRA check)

**Interfaces:**
- Consumes: `migrate.Up(ctx, databaseURL)`, `testenv.DB(t)`.
- Produces: `migratetest.FreshDB(t *testing.T) string` (throwaway database URL, dropped on cleanup; moved from `migrate_test.go`), `migratetest.Migrated(t *testing.T) *pgxpool.Pool` (fresh database after `migrate.Up`).

- [ ] **Step 1: Write the failing tests** in `timescale_test.go` against `migratetest.Migrated(t)`:
  - `TestTelemetryIsHypertable`: `SELECT count(*) FROM timescaledb_information.hypertables WHERE hypertable_name='telemetry'` is 1; the dimension is `ts` with interval 1 day.
  - `TestTelemetryColumnstoreSettings`: `timescaledb_information.hypertable_columnstore_settings` (or `compression_settings` if the first view is absent in 2.32) gives segmentby `unit_id`, orderby `ts DESC`; `timescaledb_information.jobs` has exactly one columnstore policy job for `telemetry` whose config `compress_after` is `7 days`.
  - `TestTelemetryOldQueriesStillWork`: insert a `unit` row and two telemetry rows (one 10 days old); `CALL convert_to_columnstore(<chunk of the old row>)`; the worker insert `INSERT ... ON CONFLICT (unit_id, ts) DO NOTHING` of both rows again leaves 2 rows; `v_unit_last_position` returns the newest row; `DELETE FROM telemetry WHERE ts < now() - interval '3 days'` removes the old one.
- [ ] **Step 2:** Run `go test ./internal/migrate/ -run Telemetry`. Expected: FAIL (no hypertable).
- [ ] **Step 3: Write the migration.** Up:

```sql
CREATE EXTENSION IF NOT EXISTS timescaledb;
SELECT create_hypertable('telemetry', by_range('ts', INTERVAL '1 day'),
  create_default_indexes => false, migrate_data => true);
ALTER TABLE telemetry SET (timescaledb.enable_columnstore = true,
  timescaledb.segmentby = 'unit_id', timescaledb.orderby = 'ts DESC');
CALL add_columnstore_policy('telemetry', after => INTERVAL '7 days');
```

  Why: 1-day chunks because the old retention deletes after `TELEMETRY_RETENTION_DAYS` (default 3), so whole chunks age out; no default index because `PRIMARY KEY (unit_id, ts)` and `telemetry_ts_brin` already exist; `migrate_data` because cutover converts a restored live database. Down: `CALL remove_columnstore_policy('telemetry', if_exists => true);` and `ALTER TABLE telemetry SET (timescaledb.enable_columnstore = false);` with a comment that the hypertable conversion itself is one-way. If dbmate's transaction rejects the `CALL`, add `transaction:false` to the `-- migrate:up` line and say so in the report.
- [ ] **Step 4:** Move `freshDB` into `migratetest.FreshDB`, add `Migrated`, make `migrate_test.go` use it. Update `scripts/check-migrations.sh` so files matching `*_fmsbe_*` are not reported as EXTRA. Run `scripts/check-migrations.sh /Users/nexiomacbookpro/Desktop/Tools/Perspective/perspective-fms`. Expected: `OK: 41 migrations match dev`.
- [ ] **Step 5:** Run `go test -race ./internal/migrate/...`. Expected: PASS, `TestUpOnEmptyDB` now sees 42 files. Run `make check`. Expected: PASS.
- [ ] **Step 6:** Commit `feat(db): telemetry hypertable with columnstore policy`.

### Task 2: River migrations in `migrate.Up`

Depends on Task 1.

**Files:**
- Modify: `internal/migrate/migrate.go`, `go.mod`, `go.sum`
- Create: `internal/migrate/river_test.go`

**Interfaces:**
- Consumes: `database.Open(ctx, url) (*pgxpool.Pool, error)`, `migratetest.FreshDB`.
- Produces: `migrate.Up(ctx, databaseURL)` (unchanged signature) now runs dbmate, then `rivermigrate.New(riverpgxv5.New(pool), nil).Migrate(ctx, rivermigrate.DirectionUp, nil)` in the `public` schema. `fmsctl migrate up` needs no change.

- [ ] **Step 1:** Test `TestUpCreatesRiverTables`: after `migrate.Up` on `FreshDB`, `to_regclass('public.river_job')` is not null and `river_migration` has at least one row; a second `Up` leaves the `river_migration` row count unchanged.
- [ ] **Step 2:** Run `go test ./internal/migrate/ -run River`. Expected: FAIL.
- [ ] **Step 3:** `go get` the latest River release (`river`, `riverdriver/riverpgxv5`), implement. The pool is opened with the caller's `ctx` and closed before return. `TestUpAndStatusReturnWhenContextEndsDuringHungConnect` must stay green.
- [ ] **Step 4:** Run `go test -race ./internal/migrate/...` and `make check`. Expected: PASS. Report the River version and license (MIT) for the rule 9 log.
- [ ] **Step 5:** Commit `feat(db): apply River migrations in migrate up`.

### Task 3: sqlc config, type overrides, `make gen`

Depends on Task 2. Runs in parallel with Task 4.

**Files:**
- Create: `sqlc.yaml`, `db/queries/operator_session.sql`, `db/queries/telemetry.sql`, `internal/dbgen/` (generated), `internal/dbgen/dbgen_test.go`, `internal/platform/pgnum/pgnum.go`, `internal/platform/pgnum/pgnum_test.go`
- Modify: `Makefile` (`gen`, new `gen-check`, `check: gen-check fmt-check lint test vuln`), `.github/workflows/ci.yml` (run `make gen-check` in the check job)

**Interfaces:**
- Consumes: `migratetest.Migrated` (Task 1), `testenv.DB`.
- Produces:
  - `pgnum.Real` (`type Real float64`) for Postgres `real`: implements `ScanFloat64(pgtype.Float8) error`, which stores the float64 of the shortest `float32` text (`strconv.ParseFloat(strconv.FormatFloat(float64(float32(v)),'g',-1,32),64)`), and `Float64Value()`. Reason: the old driver reads `real` as text, `12.3` stays `12.3`; pgx binary would give `12.300000190734863`.
  - `pgnum.Date` (`type Date string`, `YYYY-MM-DD`): implements `ScanDate(pgtype.Date) error` and `DateValue() (pgtype.Date, error)`. Reason: the old driver returns `date` as that string; pgx cannot scan binary `date` into `string`.
  - sqlc overrides (`sql_package: pgx/v5`, `emit_pointers_for_null_types: true`, package `dbgen`, out `internal/dbgen`, schema `db/migrations`, queries `db/queries`): `numeric` to `float64` (nullable `*float64`); `float4` to `pgnum.Real` (`*pgnum.Real`); `date` to `pgnum.Date` (`*pgnum.Date`); `timestamptz` to `time.Time` (`*time.Time`); `uuid` to stdlib `uuid.UUID` (import path `uuid`); `jsonb` to `encoding/json.RawMessage`; column override `shift_schedule.effective_from` to `pgtype.Timestamptz` (it holds `-infinity`). No `geometry` override: queries select `ST_AsGeoJSON(geom)::text` or `ST_X(geom)::float8 AS lon, ST_Y(geom)::float8 AS lat`.
  - Queries (also the first ones Phase 4 uses): `-- name: OperatorSessionByID :one` selecting `id, unit_id, operator_id, shift_date, shift_code, login_at, logout_at, hm_login, hm_logout, p2h FROM operator_session WHERE id = $1`; `-- name: UnitLastPositions :many` selecting `unit_id, ts, ST_X(geom)::float8 AS lon, ST_Y(geom)::float8 AS lat, speed_kmh, heading_deg FROM v_unit_last_position ORDER BY unit_id`.
  - `make gen` = `$(TOOL) sqlc generate`; `make gen-check` = `make gen` then `git diff --exit-code -- internal/dbgen` with an Indonesian hint `Kode sqlc belum di-generate. Jalankan: make gen` on failure.

- [ ] **Step 1:** Tests in `pgnum_test.go` (real DB via `testenv.DB`): `SELECT 12.3::real` into `pgnum.Real` equals `float64(12.3)` exactly; `NULL::real` into `*pgnum.Real` is nil; `'2026-11-05'::date` into `pgnum.Date` is `"2026-11-05"` and round-trips as a parameter; `SELECT $1::uuid` with `uuid.MustParse("0190a5f0-0000-7000-8000-000000000001")` scans back equal (if pgx cannot handle the stdlib type, add `pgnum.UUID` with `UUIDScanner`/`UUIDValuer` and point the override at it).
- [ ] **Step 2:** Test `TestGeneratedTypes` in `dbgen_test.go` against `migratetest.Migrated`: insert a unit, operator, an `operator_session` with `hm_login 12345.6`, `logout_at NULL`, `p2h '{"a":1}'`, and a telemetry row with `speed_kmh 12.3`; `OperatorSessionByID` returns `ShiftDate == "2026-11-05"`, `*HmLogin == 12345.6`, `LogoutAt == nil`, `P2h` equal to `{"a":1}`; `UnitLastPositions` returns `SpeedKmh == 12.3` and lon/lat equal to the inserted point.
- [ ] **Step 3:** Run `go test ./internal/platform/pgnum/ ./internal/dbgen/`. Expected: FAIL.
- [ ] **Step 4:** Implement `pgnum`, write `sqlc.yaml` and the two query files, run `make gen`. If sqlc rejects a statement in a migration, list the migration files explicitly under `schema:` and leave out only files that do not change any table, view or column shape (read them to confirm), each with a one-line comment why. Never edit a migration.
- [ ] **Step 5:** Run `go test -race ./internal/platform/pgnum/ ./internal/dbgen/`, then `make check`. Expected: PASS. Edit one generated file by hand, run `make gen-check`. Expected: exit 1 with the hint. Restore it.
- [ ] **Step 6:** Commit `feat(db): sqlc setup with type overrides and gen check`.

### Task 4: Seed fixtures dumped from the TypeScript seed

Depends on Task 2. Runs in parallel with Task 3.

**Files:**
- Create: `tools/seeddump/seeddump.sh`, `db/fixtures/bka.sql.gz`, `db/fixtures/wbn.sql.gz`

**Interfaces:**
- Produces: fixture format v1 that Task 5 reads. Gzipped (`gzip -9 -n`) plain `pg_dump --data-only` output, prefixed by header lines, each `-- key=value`, before any other line:

```
-- fms-fixture=v1
-- profile=bka
-- anchor=2026-12-03T04:05:06Z
-- shift=days
-- source=dev@<12-char sha>
-- tables=public.alert,public.alert_activity,...
-- rows=public.alert:123,public.alert_activity:456,...
```

  `shift=days` for `bka` (generated history relative to now), `shift=none` for `wbn` (real dates). `tables` lists every table with a `COPY` block plus nothing else; `rows` holds `count(*)` per table taken from the scratch database right after the seed.

- [ ] **Step 1: Write `tools/seeddump/seeddump.sh <path-to-perspective-fms> <bka|wbn> [ref, default dev]`**, with usage and the steps below in its header comment:
  1. Refuse a profile other than `bka`/`wbn`. Refuse when `git -C <old> diff --quiet <ref> -- packages/shared packages/domain pnpm-lock.yaml` fails (the TS seed imports `@fms/shared` and `@fms/domain` through the old working tree's `node_modules`, so they must equal the ref) or when `node --version` is not v24.
  2. `mktemp -d` extract: `git -C <old> archive <ref> package.json pnpm-workspace.yaml packages data | tar -x -C <extract>`; symlink `node_modules` of the root, `packages/db`, `packages/shared`, `packages/domain` to the old repo's.
  3. Recreate scratch database `fms_seeddump_<profile>` in the fms-be compose `db` service; `DATABASE_URL=<scratch> go run ./cmd/fmsctl migrate up`.
  4. Record `anchor` (`date -u`), then run the TS seed from the extract: `FMS_ROOT=<extract> DATABASE_URL=<scratch> REDIS_URL= SITE_PROFILE=<profile> HISTORY_DAYS=30 SIM_SEED=42 TZ=UTC <old>/node_modules/.bin/tsx packages/db/src/seed/run.ts`. `REDIS_URL=` is required: the seed loads the old `.env` but keeps variables already set, and an empty value makes it skip clearing Redis.
  5. Row counts per table, then `docker compose exec -T db pg_dump --data-only --schema=public --no-owner --no-privileges --exclude-table-data=public.schema_migrations --exclude-table-data='public.river_*' --exclude-table-data=public.spatial_ref_sys --exclude-table-data=public.telemetry <scratch>`; prepend the header; gzip to `db/fixtures/<profile>.sql.gz`.
  6. Drop the scratch database; print the fixture size.
- [ ] **Step 2: Guard test (Review Focus).** Read the script and confirm: no command writes under `<old>`; `REDIS_URL` is set empty on the seed command; `DATABASE_URL` points at `fms_seeddump_<profile>` on the fms-be compose port. Run it with profile `xyz`. Expected: exit 1, nothing created. Find the last commit that touched shared with `git -C <old> log -n 1 --format=%h -- packages/shared` and run the script with ref `<that sha>~1`. Expected: exit 1 with the diff message and no database created.
- [ ] **Step 3:** Run `tools/seeddump/seeddump.sh /Users/nexiomacbookpro/Desktop/Tools/Perspective/perspective-fms bka` and the same for `wbn`. Expected: both files exist, header complete, `zcat ... | grep -c '^COPY public.spatial_ref_sys'` is 0. Old repo `git status` unchanged before and after.
- [ ] **Step 4: Size decision.** If each file is at most 25 MB, commit them directly (GitHub warns at 50 MB; plain files need no extra tooling on laptops, CI or the server). If `wbn` is larger, do not commit it: upload it as a GitHub release asset `seed-fixtures-2026-12-03`, commit `db/fixtures/wbn.sql.gz.sha256`, and add `db/fixtures/wbn.sql.gz` to `.gitignore`; Task 5 then adds `make fixtures` (download with `gh release download`, verify the SHA-256). Git LFS is not used: every clone and CI job would need LFS installed, and LFS bandwidth on a private org repo is metered. Report the sizes and which path was taken.
- [ ] **Step 5:** Commit `feat(seed): fixtures dumped from the TypeScript seed` (script plus fixtures or checksum).

### Task 5: `fmsctl seed` loader

Depends on Tasks 3 and 4.

**Files:**
- Create: `internal/seed/seed.go`, `internal/seed/seed_test.go`
- Modify: `cmd/fmsctl/main.go`, `cmd/fmsctl/main_test.go`, `Makefile` (`seed`, `setup` runs `make seed` instead of the "seed belum tersedia" message, `fixtures` only if Task 4 used a release asset), `Dockerfile` (copy `db/fixtures` to `/app/db/fixtures`)

**Interfaces:**
- Consumes: fixture format v1 (Task 4), `migratetest.Migrated`.
- Produces:
  - `type Header struct { Version, Profile, Shift, Source string; Anchor time.Time; Tables []string; Rows map[string]int64 }`
  - `func Load(ctx context.Context, pool *pgxpool.Pool, r io.Reader, now time.Time) (Header, error)` (r is the gunzipped stream)
  - `func ShiftDays(anchor, now time.Time) int` = whole days `floor((now - anchor) / 24h)`, 0 when now is before anchor.
  - CLI: `fmsctl seed [--profile bka|wbn] [--dir db/fixtures] [--now RFC3339]`. Profile default: `site_setting` key `site_profile` in the target database, else `bka`. Profile must match `^[a-z0-9-]+$`. `--now` exists for the parity harness (both databases get the same shift). Prints `Profil site: <p>`, `Data dimuat: <table>=<n> ...` (header order) and `Seed selesai dalam <s> dtk`, like the old seed. Redis live-state clearing of the old seed is not done here (no `internal/realtime` yet); Task 14 logs it in `docs/TODO.md` for Phase 3.
- Load algorithm (one transaction, one pooled connection):
  1. Parse the header; reject version other than v1, or any table that is not `public.<name>` or is `public.spatial_ref_sys`, `public.schema_migrations`, `public.river_*`.
  2. `SET LOCAL TimeZone = 'UTC'`; `SET LOCAL session_replication_role = replica` (FK and user triggers off, so table order does not matter and rows load exactly as dumped; needs a superuser, which the compose and server databases are).
  3. `TRUNCATE <all header tables> RESTART IDENTITY CASCADE` (this also empties `telemetry` through its FK to `unit`, as the old seed does).
  4. Stream lines. `COPY public.t (cols) FROM stdin;` starts a block: `CREATE TEMP TABLE seed_<i> (LIKE public.t) ON COMMIT DROP`, then `PgConn().CopyFrom` of the following lines up to `\.` into `seed_<i> (cols)`. `SELECT pg_catalog.setval(...)` lines are kept for step 6. `SET ...`, `SELECT pg_catalog.set_config(...)`, `\restrict ...`, `\unrestrict ...`, comments and blank lines are skipped (a non-local `SET` would leak into the pool). Anything else is an error.
  5. If `Shift == "days"` and `ShiftDays > 0`: per temp table, one `UPDATE` adding the days to every `timestamp with time zone` column (`+ make_interval(days => n)`) and every `date` column (`+ n`) of that table (from `information_schema.columns`). Moving rows in the temp table avoids transient unique violations in the real table.
  6. `INSERT INTO public.t (cols) OVERRIDING SYSTEM VALUE SELECT cols FROM seed_<i>` per block, then run the `setval` lines.
  7. Commit, then `ANALYZE`. Return the header.

- [ ] **Step 1: Tests in `seed_test.go`** (all on `migratetest.Migrated`):
  - `TestLoadBkaCounts`: load `db/fixtures/bka.sql.gz` with `now = anchor`; for each header table `count(*)` equals `Rows`; load again; counts unchanged (idempotent).
  - `TestLoadBkaShiftsWholeDays` (Review Focus): load with `now = anchor`, read `max(login_at)` and `max(shift_date)` of `operator_session` and `max(started_at)` of `unit_state_log`; load with `now = anchor + 10 days 3 hours` and with `now = anchor + 10 days - 1 minute`; expect `+240h` and `+10` days for the first, `+216h` and `+9` days for the second.
  - `TestLoadWbnNoShift`: load `wbn` with `now = anchor + 30 days`; the same maxima as a load with `now = anchor`. Skipped with `testing.Short()` (large fixture).
  - `TestLoadRejectsForbiddenTables` (Review Focus): a small in-memory fixture whose header lists `public.spatial_ref_sys` returns an error, and a pre-inserted `unit` row is still there.
  - `TestLoadRollsBackOnBadRow` (Review Focus): in-memory fixture with two `COPY` blocks, the second with a malformed row; error returned; rows that existed before are unchanged and nothing from the first block is visible.
  - `TestShiftDays`: `(anchor, anchor+23h59m) = 0`, `(anchor, anchor+24h) = 1`, `(anchor, anchor-1h) = 0`.
- [ ] **Step 2:** `main_test.go`: `run(ctx, []string{"seed","--profile","../x"}, ...)` errors with an Indonesian message naming the allowed format; a profile without a fixture file errors with `fixture tidak ada: db/fixtures/<p>.sql.gz`; `--now notatime` errors.
- [ ] **Step 3:** Run `go test ./internal/seed/ ./cmd/fmsctl/`. Expected: FAIL.
- [ ] **Step 4:** Implement `internal/seed` and the `seed` subcommand (reads `DATABASE_URL` only, like `migrate`). Makefile `seed: ## Isi ulang database dari fixture (PROFILE=bka|wbn)` running `go run ./cmd/fmsctl seed` plus `--profile $(PROFILE)` when set. Dockerfile copies the fixtures.
- [ ] **Step 5:** Run `go test -race ./internal/seed/ ./cmd/fmsctl/`, `make check`, then `make infra migrate seed` and `make seed PROFILE=wbn`. Expected: PASS; both seeds print counts equal to the headers. Report the load times.
- [ ] **Step 6:** Commit `feat(seed): fmsctl seed loads profile fixtures`.

### Task 6: Vector toolchain, `jsmath`, `testvec`

Runs in parallel with Task 1. Blocks Tasks 7 to 13.

**Files:**
- Create: `tools/vectors/run.sh`, `tools/vectors/export.ts`, `tools/vectors/cases/jsmath.ts`, `testdata/vectors/jsmath.json`, `internal/testvec/testvec.go`, `internal/testvec/testvec_test.go`, `internal/jsmath/jsmath.go`, `internal/jsmath/jsmath_test.go`
- Modify: `.golangci.yml` (depguard rule `domain-pure`)

**Interfaces:**
- Produces:
  - `tools/vectors/run.sh <path-to-perspective-fms> <module> [ref, default dev]`: refuses when `git -C <old> diff --quiet <ref> -- packages/domain pnpm-lock.yaml` fails or `node --version` is not v24; runs `TZ=UTC OLD_REPO=<old> OLD_REF=<ref> <old>/node_modules/.bin/tsx tools/vectors/export.ts <module>` from the fms-be root. Usage and the "why Node 24" note (ICU month names) in the header comment.
  - `export.ts <module>`: imports `./cases/<module>.ts`, calls its `build(ctx)` and writes `testdata/vectors/<module>.json` with 2-space indent. `ctx.domain(file)` = dynamic import of `<OLD_REPO>/packages/domain/src/<file>` (resolves `@turf/turf`, `@date-fns/tz` from the old `node_modules`); `ctx.siteFile(name)` = `JSON.parse` of `git -C <OLD_REPO> show <ref>:data/site/<name>`; `ctx.case(fn, name, input, thunk)` records `out` or `{ "throws": message }`; `ctx.rng(seed)` = mulberry32 for generated inputs. Encoding: `Date` to ISO string with ms; `Infinity`, `-Infinity`, `NaN`, `-0` to those strings; `Map` to an array of `[key, value]`; `Set` to an array.
  - File format: `{"meta":{"source":"perspective-fms <ref>@<sha>","node":"<version>","icu":"<version>"},"fixtures":{...},"cases":[{"fn":"...","name":"<test file>:<line> <label>|gen <label>","in":{...},"out":...}]}`. Case names are unique per file.
  - `testvec.Run(t *testing.T, module string, handlers map[string]func(t *testing.T, in, out json.RawMessage))`: one subtest `<fn>/<name>` per case; fails when the file is missing or empty, when a case's `fn` has no handler, or when a handler gets no case. Finds `testdata/` from its own source path (`runtime.Caller`).
  - `testvec.Fixture(t testing.TB, module, name string, v any)`; `type Num float64` (decodes numbers and the four special strings); `Exact(t, field string, want, got float64)` (bit-equal, NaN equals NaN, `-0` differs from `0`), `Rel(t, field, want, got, rel float64)`, `Abs(t, field, want, got, abs float64)`; `Throws(out json.RawMessage) (msg string, ok bool)`.
  - `jsmath.Round(x float64) float64` (JS `Math.round`: `floor(x)`, plus 1 when `x - floor(x) >= 0.5`; result 0 keeps the sign of x); `jsmath.ToFixed(x float64, digits int) string` (JS `toFixed`: exact decimal value of the double, ties to the larger magnitude, `-0` prints `0`; `|x| >= 1e21` prints like JS `String(x)`); `jsmath.Hypot(a, b float64) float64` (V8 `MathHypot` from `src/builtins/math.tq`: abs values, max, return 0 when max is 0, Kahan-compensated sum of `(v/max)^2`, `sqrt(sum) * max`; Inf beats NaN).
  - depguard `domain-pure` for `internal/{jsmath,format,mining,shift,geo}/**`: deny `github.com/jackc`, `github.com/redis`, `github.com/danielgtaylor`, `github.com/riverqueue`, `github.com/perspective-team/fms-be/internal/platform`, `.../internal/dbgen`.

- [ ] **Step 1:** `cases/jsmath.ts` emits: `Math.round` for `0.5, 1.5, 2.5, -0.5, -1.5, -2.5, 0.49999999999999994, -0.49999999999999994, 4503599627370495.5, -0, -0.4, 1e300, NaN, Infinity`; `toFixed(x,1)` for `0.25, 0.35, 0.05, -0.05, -0, 15780.25, 15780.2, 12345.65, 123.45, 1e21` and `toFixed(1.005, 2)`; `Math.hypot` for `(3,4), (0,0), (1e-300,1e-300), (1e300,1e300), (Infinity,NaN), (-3,-4)` plus 500 pairs from `rng(42)` scaled to site meters (`±6000`). Run `tools/vectors/run.sh /Users/nexiomacbookpro/Desktop/Tools/Perspective/perspective-fms jsmath`. Expected: `testdata/vectors/jsmath.json` written; the old repo's `git status` is unchanged.
- [ ] **Step 2:** Tests: `jsmath_test.go` `TestVectors` via `testvec.Run(t, "jsmath", ...)` with handlers `round`, `toFixed`, `hypot`, all `Exact`. `testvec_test.go`: `TestNumDecodesSpecials`, `TestExactSeparatesNegativeZero`, `TestCheckHandlers` (the coverage check is an unexported pure `checkHandlers(fns []string, handlers map[string]...) error` that `Run` calls: an fn without handler and a handler without case each give an error naming it).
- [ ] **Step 3:** Run `go test ./internal/jsmath/ ./internal/testvec/`. Expected: FAIL.
- [ ] **Step 4:** Implement. Run the tests and `make check`. Expected: PASS on the Mac (arm64).
- [ ] **Step 5:** Commit `feat(domain): vector exporter, testvec and JS math helpers`.

### Task 7: `format` (server-side formatting only)

Depends on Task 6. Parallel with 8, 9, 10.

**Files:**
- Create: `tools/vectors/cases/format.ts`, `testdata/vectors/format.json`, `internal/format/format.go`, `internal/format/format_test.go`

**Interfaces:**
- Consumes: `jsmath.Round`, `jsmath.ToFixed`, `i18n.Locale`.
- Produces (only what server code of the old repo calls: Excel/attendance, reports, tablet HM errors, worker alert and dispatch texts, `sta`, `location`, site profile):
  - `const Empty = "-"`; `func TZLabel(tz string) string` (`Asia/Jakarta` WIB, `Asia/Makassar` WITA, `Asia/Jayapura` WIT, else tz).
  - `func Number(l i18n.Locale, n float64, decimals int) string`: NaN or Inf gives `Empty`. Algorithm (ICU, as `Intl.NumberFormat` with min = max = decimals): digits of `strconv.FormatFloat(|n|, 'f', -1, 64)` (shortest round-trip, not the exact binary value), round half away from zero at `decimals` on that decimal string, pad to exactly `decimals`, group the integer part by 3 (`.` for id, `,` for en), decimal separator `,` id / `.` en, prefix `-` when the sign bit is set (so `-0` and `-0.04` at 0 decimals give `-0`).
  - `func LocalUnit(l i18n.Locale, unit string) string` (port of `localUnit`, five replacements, id unchanged).
  - `func Speed(l i18n.Locale, kmh float64) string` (`fmtSpeed`: `Number(Round(kmh),0) + " " + LocalUnit("km/jam")`), `func Km(l i18n.Locale, km float64) string` (`"KM " + Number(Round(km*10)/10, 1)`), `func Distance(l i18n.Locale, meters float64) string` (`< 1000`: `Number(Round(m/10)*10) + " m"`, else `Number(m/1000, 1) + " km"`), `func Sta(m float64) string` (`STA k+mmm` with `max(0, Round(m))`), `func HmInput(n float64) string` (`ToFixed(n,1)` with `,`).
  - `func Time(l i18n.Locale, loc *time.Location, t time.Time) string` (id `10.42`, en `10:42`, 24 h); `func Date(l i18n.Locale, loc *time.Location, t time.Time) string` (`5 Nov 2026`; month short names taken from the vectors: id `Jan Feb Mar Apr Mei Jun Jul Agu Sep Okt Nov Des`, en-GB as exported, for example `Sept`). `loc` is the display zone; choosing display vs site zone is the caller's job (old `displayTimeZone()`).
  - Not ported (UI only): `fmtQty`, `fmtRatio`, `fmtPct`, `fmtMinutes`, `fmtDuration`, `fmtTimeSec`, `fmtDateShort`, `fmtWeekday*`, `fmtClock`, `fmtList`, `fmtDateTime*`, `parseHm`, `staOffsets`.

- [ ] **Step 1:** `cases/format.ts` (sets `setLocaleResolver`, `setSiteTimeZone`, `setDisplayTimeZone` per case): every `format.test.ts` call of a ported function; `fmtNumber` for `0, -0, 1, 1234, 12345, 12500, 1234567.891, 0.5, 1.5, 2.5, -2.5, 1.005, 0.045, -0.04, 999.995, 0.1+0.2, 123456789012.345, 1e21, NaN, Infinity` x decimals `0,1,2` x `id,en`; `fmtSpeed` `0, 32.4, 32.5, -0.4, 120`; `fmtKm` `0, 5, 5.05, 5.04999, 12.345, -0.04`; `fmtDistance` `0, 4, 5, 595, 600, 994.9, 995, 999.9, 1000, 1234, 1250, 10050`; `formatSta` `-3, 0, 0.5, 999.5, 1249.5, 1250, 100000`; `fmtHmInput` `0, 0.05, 15780.2, 15780.25, 12345.65, 1e6`; `fmtTime`/`fmtDate` for `2026-MM-15T02:30:00Z` (every month), `2026-11-04T16:00:00Z`, `2026-12-31T15:59:59.999Z` x zones `Asia/Makassar, Asia/Jayapura, Asia/Jakarta` x `id,en`; `tzLabel` for the three zones and `UTC`. Run `tools/vectors/run.sh <old> format`.
- [ ] **Step 2:** `format_test.go` `TestVectors` with handlers `fmtNumber, fmtSpeed, fmtKm, fmtDistance, formatSta, fmtHmInput, fmtTime, fmtDate, tzLabel`; strings compared exactly.
- [ ] **Step 3:** Run `go test ./internal/format/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(format): port server-side number, distance and date formats`.

### Task 8: `mining`

Depends on Task 6. Parallel with 7, 9, 10.

**Files:**
- Create: `tools/vectors/cases/mining.ts`, `testdata/vectors/mining.json`, `internal/mining/timemodel.go`, `fuel.go`, `overspeed.go`, `weather.go`, `reliability.go`, `matchfactor.go`, `report.go`, `mining_test.go`

**Interfaces:**
- Consumes: none besides stdlib (`HourSlotLabels` formats the hour itself: `fmtTime(...).slice(0,2)` equals the zero-padded 24 h hour).
- Produces (JSON tags equal the TS keys so later handlers can return them as is):
  - `type UnitStatus string` with `StatusOperating "operating"`, `StatusDelay "delay"`, `StatusStandby "standby"`, `StatusBreakdown "breakdown"`, `StatusMaintenance "maintenance"`, `StatusOffline "offline"`; `type StatusSeconds map[UnitStatus]float64` (missing key = absent, as `Partial<Record>`).
  - `type TimeModel struct { W, S, R, T, Delay, Offline, EWH, SRain float64; PA, MA, UA, EU *float64 }` tags `W,S,R,T,delay,offline,EWH,SRain,PA,MA,UA,EU`; `func ComputeTimeModel(s StatusSeconds, rainStandbyS float64) TimeModel`; `func SumStatusSeconds(list []StatusSeconds) StatusSeconds`; `const DefaultMaxGapS = 30`; `func EngineSecondsBetween(prevTsMs, tsMs int64, ignition bool, maxGapS float64) float64`.
  - `func FuelRatio(liters, volume float64) *float64`, `func FuelRateLph(usedLiters, engineSeconds float64) *float64`, `func RefuelDeviationPct(refuelLiters, consumedLiters float64) *float64`.
  - `type Severity string` (`minor`, `major`, `critical`); `var OverspeedLabel = map[Severity]string{"minor":"Ringan","major":"Sedang","critical":"Berat"}`; `type OverspeedRules struct { ToleranceKmh float64 \`json:"tolerance_kmh"\`; MinDurationS float64 \`json:"min_duration_s"\`; Severity struct { MinorMaxOverKmh float64 \`json:"minor_max_over_kmh"\`; MajorMaxOverKmh float64 \`json:"major_max_over_kmh"\` } \`json:"severity"\` }`; `var DefaultOverspeedRules` (3, 5, 10, 20); `func OverspeedSeverity(peakKmh, limitKmh float64, r OverspeedRules) Severity`; `type SeverityCounts struct { Minor, Major, Critical float64 }`; `func SafetyScore(c SeverityCounts, workHours float64) *float64`.
  - `func IsRain(condition string) bool`; `type WeatherSpan struct { StartedAt time.Time; EndedAt *time.Time; Condition string }`; `type Window struct { From, To time.Time }`; `func RainWindows(spans []WeatherSpan, from, to time.Time) []Window` (stable sort by From); `func RainSeconds(spans []WeatherSpan, from, to time.Time) float64` (sum in window order of `ms/1000`); `func EffectiveWorkingHours(elapsedS, rainS float64) float64`; `func ProdPerWorkHour(volume, workH float64) float64`.
  - `type RepairSpan struct { ReportedAtMs int64; ResolvedAtMs *int64 }`; `type Reliability struct { Count int; MtbfH, MttrH *float64 }` tags `count,mtbfH,mttrH`; `func UnitReliability(workS float64, repairs []RepairSpan) Reliability` (sum, then `/ len`, then `/ 3_600_000`, in that order).
  - `const JobEff = 0.83`; `var MFBand = [2]float64{0.85, 1.15}`; `func IsOutOfService(st UnitStatus) bool` (`""` is false); `func SplitWorkingTrucks(ids []string, statusOf func(string) UnitStatus) (working, out []string)`; `type FleetLoadParams struct { Trucks, LoadMin, CycleMinNoQueue, Payload float64; Loaders *float64 }` (nil means 1, 0 stays 0); `MatchFactor`, `ProductivityPerHour(p FleetLoadParams, jobEff float64)`, `QueueMinPerCycle`, `LoaderHangMinPerCycle`; `type FleetFigures struct { MF, ProdPerHour, QueueMin, HangMin float64 }` tags `mf,prodPerHour,queueMin,hangMin`; `func Figures(p FleetLoadParams) FleetFigures`; `type FleetSnapshot struct { FleetLoadParams; ID string; MovableTruckIDs []string; TruckModel string; AcceptsTruckModels []string; Material string; Active bool }`; `type RebalanceOptions struct { MaxMove int; MinGainPerHour float64; Band [2]float64 }`, `var DefaultRebalanceOptions = RebalanceOptions{3, 20, MFBand}`; `type RebalanceSuggestion struct { FromFleetID, ToFleetID string; UnitIDs []string; Before, After struct{ From, To FleetFigures }; GainPerHour float64 }` tags `fromFleetId,toFleetId,unitIds,before,after,gainPerHour`; `func SuggestRebalance(fleets []FleetSnapshot, o RebalanceOptions) *RebalanceSuggestion` (keep the `+1e-9` tie rule and the loop order).
  - `type ParetoInput struct { Label string; Key *string; Hours float64 }`; `type ParetoItem struct { Label string; Key *string; Hours, CumPct float64 }` tags `label,key,hours,cumPct`; `func Pareto(items []ParetoInput, max int, otherLabel string) []ParetoItem` (stable sort by hours desc; `max-1 < 0` behaves like JS `slice(0, -1)`); `type Improvement struct { BeforePerDay float64; AfterPerDay, DeltaPct *float64; Better *bool }`; `func ComputeImprovement(baselineH, baselineWindowH, afterH, afterWindowH float64) Improvement`; `func HourSlotLabels(loc *time.Location, shiftStart time.Time, slots int) []string`; `type SlotRow struct { ShiftStart time.Time; Slot int; Volume float64 }`; `func PerHourSlots(rows []SlotRow, shiftStarts []time.Time, slots int, to time.Time) []*float64`.
  - Not ported (no server caller): `timeBucket`, `classifyMatchFactor`, `standardDeviationPct`, `burnedLph`, `isTamperSuspect`. Phase 3 adds what the detectors need.

- [ ] **Step 1:** `cases/mining.ts`: every call of the ported functions in `time-model.test.ts`, `match-factor.test.ts`, `fuel-overspeed.test.ts`, `weather.test.ts`, `unit-reliability.test.ts`, `report.test.ts`, plus: `computeTimeModel({})`, rain larger than standby, negative rain; `safetyScore` with `workHours 0`; `pareto` with `max` 0, 1 and equal hours (order); `improvement` with equal per-day values (better null) and `afterWindowH 0.99`; `perHourSlots` where no slot is done; `hourSlotLabels` for a DS and an NS start in WITA and WIT; `suggestRebalance` on 200 generated fleet sets from `rng(7)` (2 to 5 fleets, mixed models and materials). Run the exporter.
- [ ] **Step 2:** `mining_test.go` `TestVectors` with one handler per ported function name; floats `Exact`.
- [ ] **Step 3:** Run `go test ./internal/mining/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(mining): port time model, fuel, overspeed, weather, match factor and report math`.

### Task 9: `shift` calendar

Depends on Task 6. Parallel with 7, 8, 10. Blocks Task 11.

**Files:**
- Create: `tools/vectors/cases/shift.ts`, `testdata/vectors/shift.json`, `internal/shift/shift.go`, `internal/shift/shift_test.go`

**Interfaces:**
- Produces:
  - `type Code string` (`DS`, `NS`); `var Names = map[Code]string{DS: "Shift Siang", NS: "Shift Malam"}`.
  - `type Info struct { Code Code; Name, ShiftDate string; Start, End time.Time }` tags `code,name,shiftDate,start,end`.
  - `type Version struct { EffectiveFrom time.Time; TransitionStart *time.Time; DSStart, NSStart, DSIshomaStart, NSIshomaStart string }`; `type Schedule []Version` (sorted by `EffectiveFrom`); `var Origin = time.UnixMilli(-8_640_000_000_000_000).UTC()` (old `SCHEDULE_ORIGIN`, DB `-infinity`, wire `null`); `var InitialSchedule = Schedule{{EffectiveFrom: Origin, DSStart: "06:00", NSStart: "18:00", DSIshomaStart: "11:30", NSIshomaStart: "23:30"}}`.
  - `type Calendar struct { Schedule Schedule; Loc *time.Location }` replaces `currentShiftSchedule()` plus `siteTimeZone()`.
  - `func (c Calendar) At(t time.Time) Info` (`shiftAtIn`; no cache), `func (c Calendar) ByDate(shiftDate string, code Code) (Info, error)` (error text `Shift <code> <date> tidak ada di jadwal`), `func (c Calendar) ProductionDay(date string) (start, end time.Time, err error)`, `type Day struct { Date string; Start, End time.Time }`, `func (c Calendar) ProductionDaysBetween(from, to time.Time) ([]Day, error)`, `func (c Calendar) Between(from, to time.Time) []Info`.
  - `type Status struct { Active Version; InTransition, Scheduled *Version }`; `func (s Schedule) StatusAt(now time.Time) Status`; `func (s Schedule) Trim(at time.Time) Schedule`.
  - `type VersionWire struct { EffectiveFrom, TransitionStart *string; DSStart, NSStart, DSIshomaStart, NSIshomaStart string }` tags `effectiveFrom,transitionStart,dsStart,nsStart,dsIshomaStart,nsIshomaStart`, ISO strings with ms; `func (v Version) Wire() VersionWire`; `func (s Schedule) Wire() []VersionWire`.
  - `func SiteDate(t time.Time, loc *time.Location) string`, `func StartOfSiteDay(t time.Time, loc *time.Location) time.Time`, `func PlusDays(date string, days int) string`; unexported `atLocal(loc *time.Location, date, hhmm string, dayOffset int) time.Time` (`time.Date` normalises day overflow like `TZDate`) and `siteMinuteOfDay(t time.Time, loc *time.Location) int` for Task 11.
  - Not ported (no server caller): `previousShift*`, `shiftProgress`, `ishomaWindowFor`, `scheduleFromWire`, `versionFromWire`, `startOfSiteDate`, the global holders and the WeakMap cache.

- [ ] **Step 1:** `cases/shift.ts` (imports `shift.ts` and `shift-fixtures.ts`; calls `setSiteTimeZone` per case): every `shift.test.ts` case (WITA and WIT) and every `shift-schedule.test.ts` `ROWS` and `it.each` row of the ported functions; generated: for schedules `INITIAL, SA, SB, SC, SD` x zones `Asia/Makassar, Asia/Jayapura`, `shiftAtIn` every 37 min from `2026-11-05T00:00:00.000Z` to `2026-11-10T00:00:00.000Z` plus each shift start, end, `transitionStart` and `effectiveFrom` at ±1 ms; `shiftByDateIn` and `productionDayIn` for dates `2026-11-04` to `2026-11-10` and both codes (including throws); `productionDaysBetween` and `shiftsBetween` for 20 windows from `rng(3)` (including `to <= from`); `scheduleStatus` and `trimSchedule` at `NOW_DS`, `NOW_NS` and each transition ±1 ms; `siteDate`, `startOfSiteDay` around local midnight ±1 ms; `plusDays` with `-1, 1, 31, 366` across month, year and `2028-02-28`; `scheduleToWire` of `SA..SD`. Schedules are written as fixtures (`fixtures.INITIAL`, `fixtures.SA` ...) in wire form; cases name them.
- [ ] **Step 2:** `shift_test.go`: `TestVectors` (handlers `shiftAtIn, shiftByDateIn, productionDayIn, productionDaysBetween, shiftsBetween, scheduleStatus, trimSchedule, siteDate, startOfSiteDay, plusDays, scheduleToWire`; times compared with `Equal`), and `TestAtTruncatesToMillis` (Review Focus): with `InitialSchedule` in `Asia/Makassar`, `At(2026-11-05T09:59:59.999999Z)` is DS `2026-11-05` like `At(...59.999Z)`, and `At(2026-11-05T10:00:00.000000Z)` is NS.
- [ ] **Step 3:** Run `go test ./internal/shift/`. Expected: FAIL. Implement (`regularShiftAt` keeps the DS-then-NS, offset 0-then-1 loop with strict `>`). Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(shift): versioned shift calendar ported from the old domain`.

### Task 10: `geo` core

Depends on Task 6. Parallel with 7, 8, 9. Blocks Tasks 12, 13.

**Files:**
- Create: `tools/vectors/cases/geo.ts`, `testdata/vectors/geo.json`, `internal/geo/geo.go`, `internal/geo/geofence.go`, `internal/geo/pip.go`, `internal/geo/pit.go`, `internal/geo/roadsigns.go`, `internal/geo/geo_test.go`

**Interfaces:**
- Consumes: `jsmath.Hypot`.
- Produces:
  - `type LonLat [2]float64`; `type XY struct { X, Y float64 }`; `type Projection struct { Lon0, Lat0 float64; kx, ky float64 }`; `func NewProjection(origin LonLat) Projection` (`ky = 110574`, `kx = 111320 * cos(lat0 * Pi / 180)`); `ToXY(lon, lat float64) XY`; `ToLonLat(x, y float64) LonLat`; `var SiteOrigin = LonLat{116.848748, -0.618634}`.
  - `func Dist(a, b XY) float64` (`jsmath.Hypot`), `func HeadingDeg(a, b XY) float64`, `func PointInRing(p XY, ring []XY) bool`, `func DistToSegment(p, a, b XY) float64`, `type BBox struct { MinX, MinY, MaxX, MaxY float64 }`, `func BBoxOf(pts []XY) BBox`, `func InBBox(p XY, b BBox, pad float64) bool`.
  - `type Polygons [][][]LonLat` (list of polygons, each a list of rings); `func ParsePolygonal(raw json.RawMessage) (Polygons, error)` (GeoJSON `Polygon` or `MultiPolygon`, other types error).
  - `func BooleanPointInPolygon(pt LonLat, polys Polygons) bool`: turf 7.4 with `ignoreBoundary=false` over `point-in-polygon-hao` 1.2.4. Port from `<old>/node_modules/.pnpm/@turf+boolean-point-in-polygon@7.4.0/node_modules/@turf/boolean-point-in-polygon/dist/esm/index.js` and `.../point-in-polygon-hao@1.2.4/node_modules/point-in-polygon-hao/dist/esm/index.js`. `orient2d(u1,u2,v1,v2,0,0)` is only used for its sign: compute `u2*v1 - u1*v2` exactly (float filter as in `robust-predicates@3.0.3` `orient2d.js`, exact `math/big.Float` fallback when below the error bound), sign convention as in that file. Precondition: rings are closed (PostGIS guarantees), so the library's throw is not ported.
  - `type GeofenceType string` (`loading, dumping, checkpoint, speed_zone, restricted, facility, destination`); `type GeofenceInput struct { ID, Name string; Type GeofenceType; SpeedLimitKmh *float64; MaterialCode, LoaderUnitID, NodeID, ParentID *string; IsActive bool; Props map[string]any; Geometry Polygons }`; `type Geofence struct` = the same fields without `Geometry` plus `Polys [][][]XY; BBox BBox`; `type GeofenceIndex struct`; `func NewGeofenceIndex(p Projection, in []GeofenceInput) *GeofenceIndex`; methods `Load(in []GeofenceInput)`, `DestinationOf(parentID string) *Geofence` (last one wins, like `new Map(entries)`), `All() []*Geofence`, `Get(id string) *Geofence`, `Containing(p XY) []*Geofence`, `ZoneLimit(zones []*Geofence) (kmh float64, ref string, ok bool)`.
  - `type PitArea struct { Name string; Geometry Polygons }`; `func PitAt(lon, lat float64, pits []PitArea) (string, bool)`.
  - `type SignDirection string` (`forward, reverse, both`); `type SpeedSign struct { ID, SegmentID string; OffsetM float64; Direction SignDirection; Kmh float64 }`; `func SignLimit(signs []SpeedSign, segmentID string, offsetM float64, dir SignDirection) *SpeedSign`; `func LimitFromText(text string) (int, bool)` (first `\d+`, 5 to 80; overflow is "no limit"); `func SignsBySegment(signs []SpeedSign) map[string][]SpeedSign`.

- [ ] **Step 1:** `cases/geo.ts`: every call in `geofence-index.test.ts`, `pit.test.ts`, `road-signs.test.ts`; generated: fixture `siteGeofences` = `geofences.geojson` mapped to `GeofenceInput` (as the worker's `toGeofenceInputs` does); `booleanPointInPolygon` (turf) for every geofence against its vertices, edge midpoints, centroid and 30 `rng(11)` points in its bbox; `containing` and `zoneLimit` for 400 `rng(12)` site points; `dist`, `headingDeg`, `distToSegment`, `pointInRing`, `bboxOf`/`inBBox` on 300 `rng(13)` inputs; `LocalProjection` `toXY`/`toLonLat` on 50 points; `limitFromText` for `null, "", "40", "km 3 batas 40", "007", "4", "81", "99999999999999999999"`.
- [ ] **Step 2:** `geo_test.go` `TestGeoVectors`; `toXY`, `headingDeg` and outputs derived from the projection use `Rel 1e-12`; everything else exact.
- [ ] **Step 3:** Run `go test ./internal/geo/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(geo): projection, geofence index, point in polygon, pits and speed signs`.

### Task 11: `shift` rules: plan, session, attendance

Depends on Task 9. Parallel with 12, 13.

**Files:**
- Create: `tools/vectors/cases/shift-rules.ts`, `testdata/vectors/shift-rules.json`, `internal/shift/plan.go`, `internal/shift/session.go`, `internal/shift/attendance.go`, `internal/shift/rules_test.go`

**Interfaces:**
- Consumes: `Calendar`, `Schedule.StatusAt`, `SiteDate`, `PlusDays`, `siteMinuteOfDay`, `jsmath.Round`.
- Produces:
  - `const StepMin, MinH, MaxH, TransitionMinH, TransitionMaxH = 15, 8, 16, 6, 18`; `type ChangeInput struct { DSStart, NSStart, DSIshomaStart, NSIshomaStart string }` tags `dsStart,...`; `type PlanErrorCode string` (`format, step, order, length, ishoma_ds, ishoma_ns, unchanged, transition, date`); `var PlanMessages` with the exact Indonesian texts of `SHIFT_PLAN_MESSAGES`; `type Plan struct { OK bool; Version Version; Transition Info; ReplacesScheduled bool; Code PlanErrorCode; Field, Message string }` (`Field ""` = null); `func (c Calendar) PlanChange(now time.Time, in ChangeInput, ishomaWindowMin int) Plan` (the scheduled version is always the last element, so `base = schedule[:len-1]` replaces the identity filter).
  - `const EarlyLoginMin, SessionTimeoutAfterShiftMin, TabletIdleMin, HMGapToleranceH = 60, 120, 30, 1`; `type Crew string` (`A`, `B`); `func CrewOf(code Code) Crew`; `func (c Calendar) InEarlyLoginWindow(at time.Time) bool`; `func (c Calendar) SessionShiftFor(at time.Time, operatorCrew Crew, crewOf func(Code) Crew) Info` (nil = `CrewOf`); `type HMEndCheck struct { OK bool; Code string; Min, GapHours float64; LargeGap bool }`; `func CheckHMEnd(hmEnd float64, hmStart *float64, workSeconds float64) HMEndCheck`; `func SessionTimedOut(shiftEnd, simNow time.Time, lastSeenMs *int64, wallNowMs int64) bool`; `func WorkWindowEnd(reason string, logoutAt time.Time, lastSeenAt *time.Time) time.Time`.
  - `const LateGraceMin = 15`; `type AttendanceStatus string` (`on_time, late, not_yet, absent, off_schedule`); `type AttendanceResult struct { Status AttendanceStatus; LateMin *int; FirstLoginAt *time.Time }`; `func AttendanceOf(scheduled bool, logins []time.Time, shiftStart, shiftEnd, now time.Time) AttendanceResult`; `type AttendanceTag string` (`moved, substitute, off_schedule`); `func TagOf(scheduled bool, scheduledUnitID, usedUnitID *string, spare bool, operatorCrew, shiftCrew Crew) *AttendanceTag` (`""` used unit is falsy like JS).
  - Not ported (tablet UI or simulator): `shiftForLogin`, `shiftOverdue*`, `shiftReminderDue`, `TOAST_*`, `SHIFT_REMINDER_MIN`, `simLoginDelayMs` and the `SIM_*` constants.

- [ ] **Step 1:** `cases/shift-rules.ts`: every case of the ported functions in `shift-plan.test.ts` (including the three `it.each`), `session.test.ts`, `attendance.test.ts`; generated: `planShiftChange` for schedules `INITIAL, SA..SD` x zones WITA, WIT x `now` every 3 h over `2026-11-06` to `2026-11-08` x inputs `INPUT_A, INPUT_B`, the active values (unchanged), `6:00` (format), `06:10` (step), DS after NS (order), `07:00/14:00` (length), ISHOMA outside, a 7 h shift (transition), window 60; `inEarlyLoginWindow` and `sessionShiftFor` (both crews) every 20 min over 2 days; `checkHMEnd` with `hmStart` null, below, equal, `+13.05`, `+13.15` and `workSeconds` 43200.
- [ ] **Step 2:** `rules_test.go` `TestShiftRulesVectors` with handlers for each ported function.
- [ ] **Step 3:** Run `go test ./internal/shift/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(shift): shift change planning, tablet session and attendance rules`.

### Task 12: Road graph and road editing

Depends on Task 10. Parallel with 11, 13.

**Files:**
- Create: `tools/vectors/cases/graph.ts`, `testdata/vectors/graph.json`, `internal/geo/graph.go`, `internal/geo/roadedit.go`, `internal/geo/graph_test.go`

**Interfaces:**
- Consumes: `Projection`, `XY`, `LonLat`, `Dist`, `HeadingDeg`, `jsmath.Round`.
- Produces:
  - `type EdgeInput struct { ID, Road, RoadName, FromNode, ToNode, Kind string; LengthM, SpeedLimitKmh float64; GradePct *float64; TwoWay, Active *bool; Coordinates []LonLat }`; `type NodeInput struct { ID, Kind, Name string; Coordinates LonLat }`; `type Dir string` (`forward`, `reverse`); `type EdgeRef struct { Edge string \`json:"edge"\`; Dir Dir \`json:"dir"\` }`; `type Edge struct { EdgeInput; Pts []XY; GeomLengthM float64 }`; `type PathSeg struct { EdgeID, Road, Kind string; SpeedLimitKmh, GradePct float64 }`; `type Path struct { ID string; Pts []XY; Cum []float64; Segs []PathSeg; LengthM float64; FromNode, ToNode string; Edges []EdgeRef }` (`cornerKmh` is simulator-only, not ported).
  - `type RoadGraph struct` with `Proj Projection`; edges and nodes kept in input order (slice plus index map; a repeated id replaces the value but keeps the first position, like `Map.set`).
  - `func NewRoadGraph(edges []EdgeInput, nodes []NodeInput, proj Projection) *RoadGraph`; methods `Edge(id string) (*Edge, bool)`, `Node(id string) (NodeInput, XY, bool)`, `Edges() []*Edge`, `ShortestEdges(from, to string) ([]EdgeRef, bool)`, `BuildPath(id string, refs []EdgeRef, fromNode, toNode string) (Path, error)`, `RouteVia(stops []string) (Path, bool)`, `NodeSequence(refs []EdgeRef, from string) []string`, `NearestNode(p XY) (id string, distanceM float64, ok bool)`.
  - Dijkstra: the open set iterates in insertion order and takes the first strictly smaller cost; re-adding a node keeps its position (JS `Set`); cost `lengthM / max(5, speed_limit_kmh)`.
  - `type ManeuverKind string` (`left, right, straight, keep_left, keep_right, uturn, arrive`); `type RouteStep struct { AtM float64; Kind ManeuverKind; Road, From string; Lon, Lat float64 }` tags `atM,kind,road,from,lon,lat`; `func RouteManeuvers(g *RoadGraph, edges []EdgeRef, fromNode string) []RouteStep` (uses unexported `pointAt`, `probeAlong`, `forkSide`).
  - `type Snap struct { Kind string; NodeID, EdgeID string; AtM float64; LonLat LonLat }` (`node`, `segment`, `free`); `func SnapEndpoint(g *RoadGraph, ll LonLat, maxM float64) Snap` (default `maxM` 25 at call sites); `func SplitLineAt(coords []LonLat, atM float64, proj Projection) (a, b []LonLat)`; `func SplitEdgeRefs(refs []EdgeRef, oldID, newID string) []EdgeRef`; `func RepairEdgeRefs(g *RoadGraph, refs []EdgeRef, fromNode, toNode string) ([]EdgeRef, bool)`; `type EdgePatch struct { Active, TwoWay *bool }`; `func CutOffBy(g *RoadGraph, edgeID string, patch EdgePatch, nodeIDs []string) []string` (hub `ROM` when listed, else the first id).
  - Not ported (simulator): `route`, `edgeAt`, `nextCorner`, `cornerLimit`, lane offset in `pointAt`, `along.ts`.

- [ ] **Step 1:** `cases/graph.ts`: fixtures `edges` and `nodes` built from `road-network.geojson` and `road-nodes.geojson` exactly as `graph.test.ts` builds them, and `routes` from `routes.json`; every case of the ported functions in `graph.test.ts` and `road-edit.test.ts`; generated: `shortestEdges` for all ordered pairs of fixture nodes (Review Focus), `buildPath` (`lengthM`, `cum`, `edges`) and `routeManeuvers` for every route in `routes.json`, `routeVia` for 30 `rng(21)` stop lists, `nodeSequence` for each route, `nearestNode` and `snapEndpoint` for 300 `rng(22)` points (some within 25 m of nodes and edges), `splitLineAt` for every edge at `0, 1, len/2, len, len+5`, `repairEdgeRefs` after splitting each route's middle edge, `cutOffBy` for every edge with `{active:false}` and `{two_way:false}` over all node ids.
- [ ] **Step 2:** `graph_test.go` `TestGraphVectors`; edge lists, node ids, kinds and roads exact; `lengthM`, `cum`, `atM`, lon/lat `Rel 1e-12`.
- [ ] **Step 3:** Run `go test ./internal/geo/ -run Graph`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(geo): road graph, route maneuvers and road edit helpers`.

### Task 13: STA chainage and the location describer

Depends on Tasks 7 and 10. Parallel with 11, 12.

**Files:**
- Create: `tools/vectors/cases/sta-location.ts`, `testdata/vectors/sta-location.json`, `internal/geo/turf.go`, `internal/geo/sta.go`, `internal/geo/location.go`, `internal/geo/location_test.go`

**Interfaces:**
- Consumes: `Projection`, `Dist`, `BooleanPointInPolygon`, `format.Km`, `format.Distance`, `format.Sta`, `i18n.LocaleID`, `jsmath.Round`.
- Produces:
  - Turf 7.4 hand-ports (source: `<old>/node_modules/.pnpm/@turf+distance@7.4.0`, `@turf+length@7.4.0`, `@turf+nearest-point-on-line@7.4.0`, `@turf+helpers@7.4.0`): `var earthRadius = 6371008.8`; `degreesToRadians` keeps the `% 360`, `radiansToDegrees` keeps `% (2*Pi)`; `func turfDistance(a, b LonLat, factor float64) float64` (haversine; `Math.pow(x,2)` as `x*x`); `func turfLength(line []LonLat, factor float64) float64` (sum in order); `func nearestPointOnLine(line []LonLat, p LonLat, factor float64) (pt LonLat, location, dist float64)` (vector algorithm of 7.4, including the exact-endpoint shortcuts). Factors `meters = earthRadius`, `kilometers = earthRadius / 1000` computed at runtime.
  - `type StaSegment struct { ID, Road, FromNode, ToNode string; Coordinates []LonLat; Active *bool }`; `type ChainItem struct { ID string; Reversed bool; StartM, LengthM float64 }`; `type RoadChain struct { Road, StartNode string; Items []ChainItem }`; `func ChainRoad(segs []StaSegment, proj Projection) []RoadChain` (roads in first-seen order, segments sorted by id); `type StaPoint struct { Road string; M float64; Label string; M100 bool; SegmentID string; Lon, Lat, Rot float64 }` tags `road,m,label,m100,segmentId,lon,lat,rot`; `func StaPoints(segs []StaSegment, step float64, proj Projection) []StaPoint`; `func ChainOffsetAt(segs []StaSegment, segmentID string, offsetM float64, proj Projection) (float64, bool)`. Default projection is `NewProjection(SiteOrigin)`, default step 50 at call sites.
  - `const MainRoad = "HR-01"`; `type RoadSegment struct { ID, Road, RoadName, FromNode, ToNode, Kind string; LengthM, SpeedLimitKmh float64; WidthM *float64; Coordinates []LonLat }`; `type RoadNode struct { ID, Kind, Name string; Coordinates LonLat }`; `type AreaFeature struct { ID, Type, Name string; SpeedLimitKmh *float64; Active *bool; Geometry Polygons }`; `type SiteGeo struct { Segments []RoadSegment; Nodes []RoadNode; Geofences []AreaFeature }`; `type LocationInfo struct { Label string; Km *float64; RoadCode, SegmentID, GeofenceID *string; DistanceToRoadM *float64 }` tags `label,km,roadCode,segmentId,geofenceId,distanceToRoadM`; `func NewLocator(g SiteGeo) (*Locator, error)` (error `Jalan HR-01 tidak ada di data jalan`); methods `Describe(lon, lat float64) LocationInfo`, `PointAtKm(km float64) LonLat`, `MainRoadLengthM() float64`, `NearestSegment(lon, lat float64) (RoadSegment, float64)`. Labels are Indonesian (`format` with `i18n.LocaleID`): the only caller is the worker, which always ran in `id`.

- [ ] **Step 1:** `cases/sta-location.ts`: fixtures `site` (segments, nodes, geofences from the geojson files, mapped as `location.test.ts` does) and `siteSplit` (the split HR-01 variant of `location.test.ts`); every case of `sta.test.ts` and `location.test.ts`; generated: `chainRoad` and `staPoints` for all roads, `chainOffsetAt` for every segment at `0, 10.5, len/2`, `describe` for 400 `rng(31)` site points plus every node and every geofence centroid, `pointAtKm` for `-1, 0 .. mainLen step 0.25, mainLen+1`, direct `turf.distance`, `turf.length` and `nearestPointOnLine` cases (including a point exactly on a vertex).
- [ ] **Step 2:** `location_test.go` `TestStaLocationVectors`: labels, ids, codes, `m`, `m100`, `rot` exact; `distanceToRoadM`, raw km and turf outputs `Abs 0.1 m` (`1e-4` km, `1e-6` deg); `startM`, `lengthM`, lon/lat of STA points `Rel 1e-12`.
- [ ] **Step 3:** Run `go test ./internal/geo/ -run StaLocation`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(geo): STA chainage and location describer with turf ports`.

### Task 14: Docs and phase gate

Depends on all tasks. Done by the controller, sequentially.

**Files:**
- Modify: `CLAUDE.md`, `README.md`, `docs/PLAN.md`, `docs/PROGRESS.md`, `docs/TODO.md`, `docs/QUESTIONS.md`

- [ ] **Step 1:** `CLAUDE.md`: sqlc rules (queries in `db/queries`, `make gen`, overrides table, geometry only as GeoJSON or lon/lat, dynamic SQL hand-written pgx in `repository.go`, still parameterised); domain rules from Global Constraints (vectors, `jsmath`, FMA wrapping, no globals); new migrations named `*_fmsbe_*`.
- [ ] **Step 2:** `README.md` (Indonesian): `make seed`, `make seed PROFILE=wbn`, how to regenerate fixtures (`tools/seeddump/seeddump.sh`) and vectors (`tools/vectors/run.sh`), Node 24 needed only for those two scripts.
- [ ] **Step 3:** `docs/PROGRESS.md`: one report per task in the project format with the command outputs the tasks returned; rule 9 entry for River (version, MIT, reason: job queue named in DESIGN 8). `docs/TODO.md`: Redis live-state clearing in `fmsctl seed` (Phase 3, needs `internal/realtime/channels.go`); `prepareRoads`, detectors and interpreter (Phase 3). `docs/QUESTIONS.md`: the open questions below. `docs/PLAN.md`: link this plan for Phase 2.
- [ ] **Step 4: Gate.** Run `make check`. Expected: PASS. Run `go test -count=1 ./internal/jsmath/ ./internal/format/ ./internal/mining/ ./internal/shift/ ./internal/geo/`. Expected: PASS. Grep `testvec.Run(t, "` across `internal/`: each of `jsmath, format, mining, shift, shift-rules, geo, graph, sta-location` appears, and `testdata/vectors/` holds exactly those 8 files. CI green on the PR.
- [ ] **Step 5:** Commit `docs: phase 2 data and domain`.

---

## Phase gate

Phase 2 is done when every vector case in the 8 files passes on arm64 and amd64, `make check` and CI are green, `make seed` and `make seed PROFILE=wbn` load counts equal to the fixture headers, and `docs/PROGRESS.md` holds the evidence.

## Open questions (Task 14 copies them into `docs/QUESTIONS.md`)

- Q-P2-1: telemetry retention is 3 days in the old worker (`TELEMETRY_RETENTION_DAYS` default), so the 7-day columnstore policy never compresses anything until retention changes (DESIGN Q-5). Fine for parity; revisit with Q-5.
- Q-P2-2: `wbn` keeps real dates (`shift=none`), but its `fleet_assignment.started_at` and `shift_target` rows are made relative to the seed time, so "today's" targets go stale after the dump day. Suggestion: give wbn a per-table shift for only those two tables. Needs Abel.
- Q-P2-3: which ref feeds the wbn fixture: `dev` (current) or `feat/wbn-adt-exc-only` once merged (it changes wbn units, operators and seed code). Regenerating is one command.
- Q-P2-4: exactness through `cos`/`atan2` is `Rel 1e-12`, not bit-equal (V8 fdlibm vs Go `math`). Porting fdlibm would make it bit-equal; not planned unless a vector flips a discrete output.
