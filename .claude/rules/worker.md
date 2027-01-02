---
paths:
  - "internal/{worker,dbwriter,statelog,rollup,alert,breakdown,opsession,sitectx,kpi,dispatch,realtime,replay,ingest}/**"
  - "cmd/{worker,replay,ingest}/**"
  - "tools/replay/**"
  - "testdata/replay/**"
  - "parity/worker-allow.yaml"
---

# Worker (Phase 3)


The Go worker is a port of `apps/worker` of the old repo. It reads the Redis streams `tlm:raw` and `evt:ops`, derives everything (cycles, overspeed, idle, fuel, alerts, KPI, dispatch suggestions) and writes Postgres and Redis. Where each part lives:

| Package | What lives there |
| --- | --- |
| `internal/detect`, `internal/interp` | pure detectors (overspeed, idle, cycle) and the telemetry interpreter (see Domain packages) |
| `internal/realtime` | Redis names (`channels.go`), the publisher, and parsers for telemetry, ops events and `cmd:worker` that behave like zod |
| `internal/dbwriter` | the one serial writer: queued jobs in transactions, telemetry and fuel batches, `Defer` |
| `internal/statelog`, `internal/rollup` | unit state log switch; daily and hourly trail rollups, retention |
| `internal/alert`, `internal/breakdown` | alert and breakdown SQL writes (worker side). The api side of breakdown is in the Phase 4 API table; the control room alert routes (`handler.go`, `routes.go`, `service.go`, `list_repository.go`, `dto.go`, `schema.go`) and `breakdown/alert_flow.go` (`ForAlerts()`) are in the wave 3 table |
| `internal/opsession` | simulated and timed-out operator sessions |
| `internal/sitectx` | site context loader (units, fleets, materials, roads, geofences, rules) with in-place reloads; also `ShiftSchedule` (shift schedule loader used by `internal/worker/schedule.go` and the api) |
| `internal/kpi` | live shift KPI |
| `internal/dispatch` | order tracking and rebalance suggestions (worker side). Catch-up C3 (unit assign in the worker): `worker.go`, `worker_repository.go`, SQL `db/queries/dispatch_worker.sql`; tank level smoothing (`SmoothFuelLevel`, `FuelLevelView`, `FuelLowPct`) is in `internal/mining/fuel_level.go`. Accepting an order closes the ones it replaces (`closeReplaced`, not published); a `dump_now` stays open until its load is dumped (`OnDumped`, before `OnCycle`) or the truck loads again at a front |
| `internal/worker` | processor core, telemetry, ops events (`ops_*.go`), and the runtime: `run.go` loop, `stream.go`, `timers.go`, `clock.go`, `lock.go`, `schedule.go`. C3 also touched `state.go` (`worker:state`). `cycles.go`: after a valid trip dumped at a request material processor, `urgent.CloseIfTargetMet` (`internal/urgent`, SQL `db/queries/urgent.sql`) switches it off once its target is met, reloads geofences and publishes `site_changed` geofence after the commit. The `cycle` event carries the shift and the counts of `opsession.TabletRitase` (`operatorRit` shift, `operatorDayRit` and `unitDayRit` production day; null for a suspect trip). A valid trip of a closed shift, or one the control room already added, is stored `suspect` (`shift_closed`, `duplicate`) under `shiftclose.Lock`. Trips count when `status <> 'suspect'` (`manual` is a corrected trip) |
| `internal/replay` | harness library: recording reader, feeder, old-worker clock control, capture, snapshot, diff, live fixture (`livefixture.go`: the `live:*` keys of the golden snapshot, moved by whole days to the shift that contains `now`) |
| `internal/ingest` | McEasy GPS webhook: signature check, location event to `realtime` telemetry, unit lookup over all active sites (IMEI, hull number, plate), 2 s buffer, `XADD` to `tlm:raw` of the Redis number of the site. Vectors `ingest` and `gps-units` |
| `cmd/ingest` | the receiver binary, one process for all sites; reads units again every 15 s over read-only pools; never logs the secret or the token |
| `cmd/worker` | the worker binary (`--clock wall\|manual`) |
| `cmd/replay` | `run`, `diff` and `live-fixture` of the replay gate |

Rules for worker code:

- One goroutine does all processing. Processor, interpreter, `sitectx.Ctx`, `dispatch.Worker` and `kpi.Computer` are not safe for concurrent use and have no locks. Timers run on the same loop through the clock. This also means `geo.GeofenceIndex.Load` never races a reader. The one exception is `offLoop` (`internal/worker/timers.go`): on the wall clock the rollup and retention DB work (seconds on a full DB) runs in its own goroutine touching only the pool and the logger, with state read before and `rolling` cleared back on the loop through `r.bg`; the manual clock runs it inline.
- Time comes from the `Clock` interface (`NowMs`, `Every`) in `internal/worker/clock.go`, never from `time.Now` or `time.AfterFunc`. Production uses the wall clock; replay uses the manual clock (`--clock manual`, commands on fd 3, replies on fd 4).
- Redis channel, stream and key names come only from `internal/realtime/channels.go`. Both programs publish through `realtime.ForSite`, so pub/sub channels are `<site>:<channel>`; a subscriber uses `realtime.SiteChannel`.
- All JSON written to Redis (events, `worker:state`, `live:*`) goes through `jsjson`. Payload structs list fields in the same order as the TS object literal; fractions, `-0`, NaN, times and dynamic-key objects use `jsjson.Num`, `Time`, `Object`; every published type has a `jsjson.CheckType` test.
- A publish that the old worker did inside a writer job goes through `dbwriter.Defer(ctx, fn)`: it runs once after the commit and is dropped on rollback (the old worker did not use transactions, so its events always followed committed data). Timers publish directly, like the old ones.
- Writer jobs get a `pgx.Tx`, must be idempotent (`ON CONFLICT`) and must not catch SQL errors. Only `*repository.go` files import `dbgen`.
- Exactly one worker per site is active: it holds a Postgres advisory lock keyed on the site schema, so workers of two sites run side by side (new, the old worker had none); a second one stays on standby. After the lock is lost nothing is written or ACKed.
- Old behaviour is copied, including bugs. Each one becomes a `question` issue (skill `catat`; the older ones are listed in `docs/QUESTIONS.md`); fixes wait for Abel after parity.
- Tests: all packages that touch the test database or Redis run with `-p 1` (`make test` does this; with plain `go test` pass `-p 1` yourself), because packages share one Redis db and see each other's `PUBLISH` and `XADD` (this made `TestCreateBreakdown*` flake). `internal/worker` runtime tests use Redis DB 14, `cmd/replay` tests DB 13, everything else DB 15, so never run two copies of the same package against one Redis at once. Redis pub/sub is server-wide, not per DB number, so parallel agents each use their own slot: run `make test-env N=<n>` (n = 1 to 9) and pass the two printed values to make as arguments: `make check TEST_DATABASE_URL=... TEST_REDIS_URL=...`. Do not use `env X=... make check`: the Makefile has `-include .env` plus `export`, so a value in `.env` overrides the environment, and `make` arguments override `.env`. The default `.env` (from `.env.example`) points `TEST_REDIS_URL` at the dev Redis `127.0.0.1:6390`, which the parity side-effect tests (`internal/parity`, `replay.CheckLocalAddr`) refuse, so a plain `make check` with the default `.env` fails in `internal/parity`. Those tests also need a second slot (`TEST_DATABASE_URL_B`, `TEST_REDIS_URL_B`) and skip when the `_B` values are missing, but they fail on a dev port in slot A first.

### Replay gate (old worker against Go worker)

`cmd/replay` feeds one recorded shift to the old TypeScript worker and to the Go worker with a controlled clock, then diffs 20 tables, 8 event types and the Redis keys. Expected values are never typed by hand.

- Re-record (needs Node 24 and the old repo): `tools/replay/record.sh <old repo> bka` and `tools/replay/record.sh <old repo> wbn --hours 2` write `testdata/replay/<profile>-<date>-<shift>.{stream,interp}.ndjson.gz` from `git archive dev`. Format: `testdata/replay/README.md`. Files over 25 MB are not in git; `make replay-data` downloads them from the GitHub release `replay-2026-12-03` and checks `.sha256`. Today only `bka-2026-11-05-DS.interp.ndjson.gz` is over 25 MB.
- Run: `make replay-up` (only the two replay Redis servers, 127.0.0.1:6391 old and :6392 new), then `make replay` (old side, new side, diff, report in `parity/out/replay/report.md`). Variables: `RECORDING=<stream file>`, `UNTIL=<ISO time>` (stops early, compared with the recorded clock), `REPLAY_OUT=<dir>`. A full bka shift takes about 2 h per side. Both sides use scratch databases `fms_replay_old` and `fms_replay_new` on the compose Postgres and refuse non-local hosts and the ports 5433, 6380, 6390.
- Never run a bare `docker compose --profile replay up` (from another worktree it recreates the shared db and redis); `make replay-up` names the two services.
- `make replay-golden`: old side on the first 2 h of bka, gzipped per file into `testdata/replay/golden/bka-2026-11-05-DS` (nothing over 25 MB, needs the old repo). CI job `worker-replay` runs only the Go side for the same window and diffs against it, so it needs no Node. Keep `GOLDEN_UNTIL` in the Makefile equal to `--until` in `.github/workflows/ci.yml`. Regenerate the golden when the fixture anchor changes. After regenerating the golden, regenerate `parity/live-fixture.json` with `PARITY_NOW=2026-12-03T02:00:00Z tools/parity/live-fixture.sh` (the Makefile default `PARITY_NOW`) and commit it.
- The `otherTables` safety net of the snapshot skips River tables, `schema_migrations` and the api-only `auth_session`. The golden was last regenerated on 31 Dec (old `6c092b5`); the skip is still needed because the old worker's database has no such table.
- Allowed differences live in `parity/worker-allow.yaml`. Every entry needs a reason and Abel's approval. Start list: `audit_log.ts` and `dispatch_order.created_at` (now()-filled columns the worker does not set).
- Crash replay: `go run ./cmd/replay run --side new ... --crash-after-flush 100` kills the Go worker after the flush of the 100th non-empty batch and before the XACK, restarts it once and replays the pending batch. Compare it with a clean Go run; only the differences listed in `docs/PROGRESS.md` (fuel_hourly counted twice, identity gaps, one extra KPI and `cmd:sim` after restart) are expected.
- Sim-check numbers: `go test -count=1 ./internal/interp/` runs `TestReplayBka`, `TestReplayWbn` and `TestSimCheck` over the recordings (under `-race`, as in `make check`, only the first 150 000 bka samples run and wbn and sim-check are skipped, so the full check needs the plain command; a missing recording is skipped with a hint, not failed).
