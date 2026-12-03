# fms-be Phase 3: Worker Pipeline and Detectors Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `cmd/worker` consumes `tlm:raw` and `evt:ops` exactly like the old `apps/worker`, writes the same derived rows, Redis keys and UI events, and proves it: the pure interpreter and detectors match the old TypeScript sample by sample, and a replay of one recorded shift through the old and the Go worker gives 0 diffs outside approved allow entries.

**Architecture:** Three tracks. Track A (pure, vectors): `detect`, `interp`, the missing `mining` pieces, `jsjson`, inbound message parsing, all proven with vectors from the old TS, plus a recorded shift whose per-sample interpreter output is replayed in Go (this is also the "sim-check matches" gate; no Go simulator). Track B (worker): domain packages for the SQL side effects (`statelog`, `rollup`, `alert`, `breakdown`, `opsession`, `kpi`, `dispatch`), a site context loader, a serial DB writer, then the processor and the runtime (stream loop, timers on an injectable clock, advisory lock). Track C (harness): a recorder (TS) and `cmd/replay`, which drives the old worker and the Go worker through the same recording in fixed chunks with a controlled clock and compares tables, Redis keys and published events.

**Tech Stack:** Go 1.27, pgx v5 + sqlc (`$(TOOL) sqlc`), go-redis v9 on Redis 8, existing `internal/{jsmath,testvec,format,mining,shift,geo,seed,migrate,dbgen,platform/*}`; recorder and old-worker runner: old repo's `tsx` 4.23 on Node 24. No new Go dependencies.

**Spec:** `docs/DESIGN.md` sections 8, 8a, 9, 10, 12a (binding). Research: `.superpowers/sdd/phase-3-research.md` (cited below as R1 to R7). Old code: `git -C <old> show dev:<path>`; "W:" = `apps/worker/src/`, "D:" = `packages/domain/src/`, "S:" = `packages/shared/src/`, "DB:" = `packages/db/src/repo/`.

## Global Constraints

- Old repo `perspective-fms` is read-only, reference ref `dev`. Scripts read it with `git show`, `git archive` and its `node_modules`; they never check out, install or write inside it. Scripts that import `@fms/*` through its `node_modules` refuse to run when `packages/shared`, `packages/domain`, `packages/db` or `pnpm-lock.yaml` differ from the ref (tracked or untracked), like `tools/seeddump/seeddump.sh`.
- No behaviour change. A bug found in the old worker is copied as is and logged in `docs/QUESTIONS.md` (Task 20 writes it; tasks report it).
- No new Go dependencies. River is not used in Phase 3: every old timer reads in-process state (`proc.live`, `proc.now`, the writer queue, `rolling`), so none fits a River job without a behaviour change. All timers stay timers on the worker clock (Task 18).
- Redis names only from `internal/realtime/channels.go` (rule 2). The worker publishes the same channels, keys and payloads as the old one.
- Every JSON the worker writes to Redis (UI events, `cmd:sim`, `live:*`, `worker:state`, `shift:schedule`, `site_profile:job`) goes through `jsjson.Marshal`. Struct field order equals the object literal order at the TS emit site (cite the TS line in a comment on the struct). `Record<string, X>` built at runtime is `jsjson.Object[X]`. Every float field is `jsjson.Num`, every instant `jsjson.Time`.
- Phase 2 exactness rules apply: `jsmath.Round` for `Math.round`, wrap products before add (`float64(a*b) + c`), `slices.SortStableFunc` where TS sorts, insertion order where TS iterates a `Map`/`Set` (slice plus index map), vectors via `testvec` with the Phase 2 comparison policy.
- Pure packages (`jsjson`, `detect`, `interp`, `siteconfig`, plus the existing five) take time as `int64` epoch ms where the TS uses ms numbers; conversion to `time.Time` happens at package edges. Parsed `ts` is truncated to the millisecond (JS `Date.parse`).
- Worker DB access: queries in `db/queries/<package>.sql` through sqlc, dynamic SQL hand-written in `repository.go`, always parameterised; every query runs under a context timeout (rule 8); the old SQL text is copied, only placeholders change.
- The worker processes on one goroutine (stream batches and timer callbacks are serialised), so no package state needs locks. The stream reader runs in its own goroutine and hands over one batch at a time.
- Rules from DESIGN 8a apply (layers, no hardcode, MixedCaps, `make check` green, conventional English commits without Claude attribution).
- Shell rules for every agent: one simple command per call, no `$(...)`, backticks, loops or subshells in tool calls; read files with Read/Grep; edit with Edit/Write; no `rm -rf` (use `mktemp -d`). Scripts committed to the repo may use normal shell.
- Never touch the old demo stack (Postgres 5433, Redis 6380). Harness and recorder refuse those ports.
- Parallel-safety: only Task 1 edits `.golangci.yml`; only Task 13 edits `compose.yml`; only Task 18 edits `Makefile`, `Dockerfile`, `.env.example`, `internal/platform/config/config.go`, `cmd/fmsctl`, `internal/seed`; only Task 19 edits `.github/workflows/ci.yml`; only Task 20 edits `docs/*.md`, `CLAUDE.md`, `README.md`. `tools/vectors/export.ts` and `run.sh` are not edited: case files import `@fms/shared` by path (`join(process.env.OLD_REPO, 'packages/shared/src/<file>')`, guarded by `run.sh`). Each task adds only its own `db/queries/<package>.sql`; after `make gen`, `internal/dbgen/models.go`, `db.go` and `querier` files must be unchanged (no schema change in this phase); if they change, stop and report. Each task reports versions, sizes and command outputs in its final message for Task 20.

## Review Focus

- A crash between the DB flush and the `XACK` (the batch is replayed from id `0` on restart): unique-key tables get no duplicates, the `cycle` event is not published again for a conflicting row, and the alert types without a dedupe key (idle, fuel tamper, geofence violation, hm_missing) behave exactly like the old worker (duplicated, logged in QUESTIONS). Test in Task 18.
- Two worker processes on one database: only the advisory-lock holder reads the streams; when it dies the standby takes over and replays the same consumer's pending entries; when the lock connection drops (Postgres restart) the holder stops processing before anything else is written. Test in Task 18.
- Bad stream entries (not JSON, schema failure, trimmed `null` body, `ts` with 6 fraction digits, `ts` more than 15 min ahead of the site clock, unknown ops type): ACKed as bad, logged, never block or crash the loop. Tests in Tasks 6 and 18.
- Postgres down during a batch: the flush retries 1, 2, 4 ... 30 s without ACK and without dropping queued jobs; when the database returns, every derived row of that batch is written once. Tests in Tasks 7 and 18.
- UI event JSON with `-0`, `NaN`, `Infinity`, `<>&`, U+2028, integer-like object keys and DB timestamps with microseconds: bytes identical to JS `JSON.stringify`. Test in Task 1.

---

## Parallel groups

| Wave | Tasks (run together) | Needs |
| --- | --- | --- |
| 1 | 1, 2, 3, 4, 5, 6, 7, 8 | Phase 2 merged |
| 2 | 9, 10, 11, 12, 13 | 1, 2, 3, 4 (9); 1 (10, 11); 1, 4, 5 (12); 2 (13) |
| 3 | 14, 15, 16 | 12 (14); 7, 10, 12 (15); 6, 7, 8, 9, 10, 11, 12 (16) |
| 4 | 17, 18 | 16 (17); 14, 15, 16 (18) |
| 5 | 19 | all above |
| 6 | 20 | all |

Each implementer works in its own worktree. Files of parallel tasks do not overlap (see each Files block). Wave 1 holds no interface dependency between its tasks.

---

### Task 1: `jsjson` and `realtime` core

**Files:**
- Create: `internal/jsjson/jsjson.go`, `internal/jsjson/jsjson_test.go`, `tools/vectors/cases/jsjson.ts`, `testdata/vectors/jsjson.json`, `internal/realtime/channels.go`, `internal/realtime/publish.go`, `internal/realtime/realtime_test.go`, `tools/vectors/cases/channels.ts`, `testdata/vectors/channels.json`
- Modify: `.golangci.yml` (`domain-pure` files add `internal/jsjson`, `internal/detect`, `internal/interp`, `internal/siteconfig`)

**Interfaces:**
- Produces:
  - `jsjson.Marshal(v any) ([]byte, error)`: `encoding/json` encoder with `SetEscapeHTML(false)`, trailing newline removed, ` `/` ` escapes turned back into the raw characters (JS does not escape them). Go's float64 text already follows the ES number-to-string rule, so only the special values below need types.
  - `type Num float64` (`MarshalJSON`: NaN and ±Inf give `null`, `-0` gives `0`, else the float64 encoding); `type Time time.Time` (`MarshalJSON`: `"2006-01-02T15:04:05.000Z"` in UTC, truncated to ms); `func TimeMs(ms int64) Time`.
  - `type Object[V any] struct` (unexported fields) with `Set(key string, v V)` (a repeated key keeps its first position), `Get(key string) (V, bool)`, `Keys() []string`, `MarshalJSON`: JS property order, that is keys that are canonical array indices (`0` to `4294967294`, no leading zero) first in ascending numeric order, then the others in insertion order.
  - `realtime/channels.go`: every name of `S:channels.ts` plus `STREAM_DATA_FIELD` (`S:telemetry.ts:28`) as Go identifiers: `StreamTelemetryRaw`, `StreamOps`, `StreamMaxLenTelemetryRaw`, `StreamMaxLenOps`, `GroupWorker`, `StreamDataField`, `ChannelSimCommand`, `ChannelWorkerCommand`, `ChannelUIEvents`, `ChannelUIUnit(unitID string) string`, `KeyLiveUnit(unitID string) string`, `KeyLivePattern` (`live:*`), `KeyLiveSnapshot`, `KeyLiveKpiShift`, `KeySimClock`, `KeySimState`, `KeyWorkerState`, `KeyTabletSeen(sessionID int64) string`, `KeyTabletPinFails(operatorID string) string`, `KeyAccessVersion`, `KeyShiftSchedule`, `KeyShiftScheduleVersion`, `KeySiteProfileJob`.
  - `realtime/publish.go`: `type Event struct { Type string \`json:"type"\`; Data any \`json:"data"\` }`; `func Publish(ctx context.Context, rdb redis.Cmdable, ev Event, unitID string) error` (marshal once, PUBLISH `ui:events`, then `ui:unit:<id>` when unitID is not empty, same command order as `W:processor.ts:305`); `func PublishSim(ctx context.Context, rdb redis.Cmdable, cmd any) error` (`cmd:sim`).

- [ ] **Step 1:** `cases/jsjson.ts` records `JSON.stringify(x)` for: numbers `0, -0, 1, -1.5, 0.1+0.2, 1e21, 1e-7, 123e-20, 5e-324, 1.7976931348623157e308, 2**53+2, NaN, Infinity, -Infinity`; `new Date(...)` for `2026-11-05T02:30:00.123Z`, a `Date` built from `1762309800123.9` ms; strings `"<a&b>"`, `"  "`, `"é😀"`, `"\u0000\u001f"`, `"\"\\/"`; objects `{b:1,a:2,"10":3,"2":4,"01":5,"-1":6}` and `{x:undefined,y:null}`; an array with `undefined` and `NaN`. `cases/channels.ts` imports `S:channels.ts` and `S:telemetry.ts` by path and records every value (functions called with `"DT-01"` and `12`). Run `tools/vectors/run.sh <old> jsjson` and `... channels`.
- [ ] **Step 2: Tests.** `jsjson_test.go` `TestVectors` (handlers build the Go equivalent from the case input: `Num`, `Time`, string, `Object[int]` with keys inserted in the TS literal order, a struct with a `*string` that is nil and tagged `omitempty` for `undefined`, `[]Num` with `null` for undefined; bytes compared exactly). `realtime_test.go`: `TestChannelVectors` (each Go name equals the TS value); `TestPublishBothChannels` (with `testenv.Redis`: subscribe to `ui:events` and `ui:unit:DT-01`, publish one event with unitID and one without, receive exactly three messages in order with identical payload bytes).
- [ ] **Step 3:** Run `go test ./internal/jsjson/ ./internal/realtime/`. Expected: FAIL. Implement. Expected: PASS. Run `make check`. Expected: PASS.
- [ ] **Step 4:** Commit `feat(realtime): JS-compatible JSON encoder and Redis names`.

### Task 2: Shift recorder and interpreter oracle

**Files:**
- Create: `tools/replay/record.sh`, `tools/replay/record.ts`, `testdata/replay/bka-2026-11-05-DS.stream.ndjson.gz`, `testdata/replay/bka-2026-11-05-DS.interp.ndjson.gz`, `testdata/replay/wbn-2026-11-05-DS-2h.stream.ndjson.gz`, `testdata/replay/wbn-2026-11-05-DS-2h.interp.ndjson.gz`, `testdata/replay/README.md` (format only, English, for implementers)

**Interfaces:**
- Produces the recording format v1 that Tasks 9 and 13 read (gzip `-9 -n`, one JSON object per line):
  - Stream file. Line 1: `{"k":"meta","v":1,"profile","date","shift","seed":42,"emitIntervalS":2,"tickS":60,"hours":<n|null>,"randomEvents":false,"source":"dev@<sha12>","node":"<version>"}`. Then per tick, in publish order (`publisher.ts:37`: ops first, then telemetry): `{"k":"ops","d":"<exact JSON.stringify of the OpsEvent>"}`, `{"k":"tlm","d":"<exact JSON.stringify of the TelemetryV1>"}`, and after them `{"k":"clock","simTime":"<ISO ms Z>","speed":1,"paused":false,"weather":"<engine weather>"}` (the hash fields `publisher.clock` writes).
  - Interp file. Line 1: `{"k":"world","geofences":[GeofenceInput...],"roads":[RoadSegmentGeo input as passed to prepareRoads],"dumpPoints":[[id,{x,y}]...],"signs":[SpeedSign...],"rules":InterpreterRules,"isPaired":false}` (exactly what `interpreterFromWorld(world)` used). Then one line per sample in the order `check.ts` feeds the interpreter (per tick, stable sort by `ts` string): `{"k":"s","i":<0-based index of that tlm among the stream file's tlm lines>,"meta":UnitMeta,"out":<Interpretation>|null}` where `out` drops `xy`, writes `zones` and `entered` as id arrays and `exited` as `{id,enteredAt,exitedAt,maxSpeedKmh}`; numbers encoded as `tools/vectors/export.ts` does (`"-0"`, `"NaN"`). Last line: `{"k":"check", ...}` holding the numbers `check.ts` prints (per fleet rit, payload, median total/queue/load seconds, trucks; overspeed, idle, suspect, restricted, ops counts, fuel per unit).
- `record.sh <old> <bka|wbn> [--date 2026-11-05] [--shift DS] [--hours N] [ref, default dev]`: guards as Global Constraints plus Node 24; `git archive <ref> package.json pnpm-workspace.yaml tsconfig.base.json apps/simulator packages data` into `mktemp -d`, symlinks `node_modules` of the root, `apps/simulator`, `packages/{db,shared,domain}`; runs `record.ts` with `env -i` (`FMS_ROOT=<extract>`, `SITE_PROFILE=<p>`, `SIM_SEED=42`, `TZ=UTC`, empty `DATABASE_URL` and `REDIS_URL`; refuses `:5433`/`:6380` anywhere in the env like seeddump).
- `record.ts` is the `apps/simulator/src/check.ts` loop (same `SimEngine` options, `engine.advance(60)`, same meta derivation for `interp.process`), with sinks that also write the stream lines, then the `check` trailer. `--hours` stops after that many simulated hours.

- [ ] **Step 1:** Write the scripts. Run `tools/replay/record.sh /Users/nexiomacbookpro/Desktop/Tools/Perspective/perspective-fms bka`. Expected: both bka files written; `zcat <stream> | grep -c '"k":"tlm"'` equals the sample count `check.ts` prints; old repo `git status` unchanged before and after.
- [ ] **Step 2: Oracle check.** In the extract, run the old `check.ts` for the same date and shift (`SITE_PROFILE=bka`) and confirm its printed table equals the numbers in the `check` trailer line. Expected: identical.
- [ ] **Step 3:** Run with `wbn --hours 2`. Report every file size. Size rule as Phase 2 Task 4 step 4: each file at most 25 MB is committed; a larger one goes to the GitHub release asset `replay-2026-12-03` with a committed `<file>.sha256`, the file name added to `.gitignore`, and Task 18 adds `make replay-data` to download and verify it. Report which path was taken.
- [ ] **Step 4:** Commit `feat(replay): deterministic shift recorder with interpreter oracle`.

### Task 3: `detect` (overspeed, idle, cycle)

**Files:**
- Create: `tools/vectors/cases/detectors.ts`, `testdata/vectors/detectors.json`, `internal/detect/overspeed.go`, `internal/detect/idle.go`, `internal/detect/cycle.go`, `internal/detect/detect_test.go`

**Interfaces:**
- Consumes: `mining.OverspeedRules`, `mining.DefaultOverspeedRules`, `mining.OverspeedSeverity`, `mining.Severity`, `jsmath.Round`.
- Produces (port of `D:detectors.ts`; JSON tags equal the TS property names):
  - `type SpeedSample struct { TS int64; SpeedKmh, LimitKmh float64; LimitRef *string; Lon, Lat float64 }`; `type LonLat struct { Lon, Lat float64 }` tags `lon,lat`; `type OverspeedEvent struct { StartedAt, EndedAt int64; DurationS, MaxSpeedKmh, AvgSpeedKmh, SpeedLimitKmh float64; Severity mining.Severity; ZoneRef *string; Peak LonLat; Path [][2]float64 }`; `type Overspeed struct`; `func NewOverspeed(r mining.OverspeedRules) *Overspeed`; methods `Update(s SpeedSample) *OverspeedEvent`, `Close(endTS int64) *OverspeedEvent`, `Active() bool`.
  - `type IdleRules struct { MinMinutes, MaxSpeedKmh float64 }` tags `min_minutes,max_speed_kmh`; `type IdleSample struct { TS int64; SpeedKmh float64; Ignition, Excluded bool }`; `type IdleKind string` (`idle_start`, `idle_end`); `type IdleSignal struct { Kind IdleKind; Since int64; Seconds *float64 }` (Seconds nil for start); `func NewIdle(r IdleRules) *Idle`; `Update(s IdleSample) *IdleSignal`; `IdleSince() *int64`.
  - `type CycleRules struct { MinLoadDwellS, MinDumpDwellS, MaxCycleMin float64; SuspectIf *[]string }` tags `min_load_dwell_s,min_dump_dwell_s,max_cycle_min,suspect_if` (SuspectIf only rides into worker:state, nil for the defaults); `var DefaultCycleRules = CycleRules{60, 25, 120, nil}`; `type ZoneRef struct { ID string; MaterialCode *string; LoaderUnitID LoaderRef; Paired bool; Target *bool }` (LoaderRef: absent, null or an id, like the TS refs); `type CycleSample struct { TS int64; SpeedKmh, StepM float64; LoadZone, DumpZone, LoadQueueZone, DumpQueueZone *ZoneRef; AtLoader, AtDumpPoint bool; Payload *float64; OffDuty bool }`; `type CycleActivity string` (the eight TS values); `type CycleRecord`, `type CycleClose`, `type LeftLoaded` with the TS fields (`*int64`/`*float64` where TS allows null); `type CycleOutput struct { Record *CycleRecord; Close *CycleClose; LeftLoaded *LeftLoaded }`; `type Cycle struct { Loaded bool; Activity CycleActivity; ... }`; `func NewCycle(r CycleRules) *Cycle`; `Update(s CycleSample) CycleOutput`; `Snapshot() CycleState`; `Restore(s CycleState)`.
  - `type CycleState struct`: every field of the TS class in declaration order with the TS names as JSON tags, `rules` included (`{...this}` spreads it); `Restore` keeps the tracker's own rules (as `Object.assign(this, state, { rules })`) and leaves fields absent in an older snapshot at their zero values.
  - Unexported constants `stopKmh = 3`, `foreignStopS = 20`.

- [ ] **Step 1:** `cases/detectors.ts`: every case of `D:detectors.test.ts` as a sequence case (`in`: rules plus the sample list; `out`: per step the returned value, plus `active`/`idleSince`, `activity`, `loaded` after each step, and the final `snapshot()`); generated: 300 overspeed sequences (`rng(41)`, speeds around limits, gaps, `close` calls), 300 idle sequences (`rng(42)`), 500 cycle sequences (`rng(43)`) walking through no zone, load zone (paired and not), destination queue zones, dump zone (paired and not), `target:false` zones, stops and moves, `atLoader`/`atDumpPoint`, `offDuty`, payloads, gaps over `max_cycle_min`; and 100 cycle sequences that snapshot at a random step, `JSON.parse(JSON.stringify(...))` it, restore into a fresh tracker and continue (outputs must equal the uninterrupted run, recorded as such). Run the exporter.
- [ ] **Step 2:** `detect_test.go` `TestVectors` with handlers `overspeed`, `idle`, `cycle`, `cycleRestore`; floats `Exact`; snapshot compared field by field after decoding both sides with `json.Decoder.UseNumber` (no `jsjson` dependency: Task 1 runs in the same wave).
- [ ] **Step 3:** Run `go test ./internal/detect/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(detect): port overspeed, idle and cycle detectors`.

### Task 4: `mining` additions for the worker

**Files:**
- Create: `tools/vectors/cases/mining-worker.ts`, `testdata/vectors/mining-worker.json`, `internal/mining/assignment.go`, `internal/mining/material.go`, `internal/mining/unitclass.go`, `internal/mining/worker_test.go`

**Interfaces:**
- Consumes: `geo.XY`, `geo.Dist`.
- Produces:
  - `unitclass.go` (from `S:domain-enums.ts:39-45`): `var HaulerClasses = []string{"dump_truck", "adt"}`, `var LoaderClasses = []string{"excavator", "wheel_loader"}`, `func IsHauler(cls string) bool`, `func IsLoader(cls string) bool` (`""` is false, like null).
  - `assignment.go`: `const ShiftChangeReason, ReadyReason, NoOperatorReason, ReadyNoOperatorReason = "S04", "S06", "S07", "S14"`; `const ArrivalRadiusM, ArrivalMaxKmh = 30, 5`; `type StatusPair struct { Status UnitStatus; ReasonCode *string }`; `func StatusAfterRepair(tabletSession, noOperator bool) StatusPair`; `func ArrivedAt(pos, target geo.XY, spdKmh float64) bool`.
  - `material.go`: `func UnitLabel(unit string) string`; `type PayloadRow struct { ModelID, MaterialCode string; Payload float64 }`; `type PayloadSource string` (`exact`, `model_first`, `none`); `type NominalPayload struct { Payload float64; Source PayloadSource }`; `func NominalPayloadFor(rows []PayloadRow, modelID, materialCode string) NominalPayload`; `type MaterialView struct { Code, Kind string; Sort float64; Active bool }`; `func PrimaryWaste(rows []MaterialView) (MaterialView, bool)` (sort by `sort` then code with `<` on strings, stable); `type Target struct { Code string; Value float64 }`; `func ShiftTargetsToEnsure(perShift []Target, materials []MaterialView) []Target` (keeps `perShift` order).

- [ ] **Step 1:** `cases/mining-worker.ts`: every case of these functions in `D:assignment.test.ts` and `D:material.test.ts`; `isHauler`/`isLoader` for every unit class in `S:domain-enums.ts` plus `""`, `null`, `"DUMP_TRUCK"`; `arrivedAt` for 300 `rng(51)` pairs around 30 m and 5 km/h (including exactly 30 and 5); `nominalPayload` and `primaryWaste` on generated rows (`rng(52)`, equal sort values, inactive rows); `shiftTargetsToEnsure` with zero and negative targets and unknown codes. Run the exporter.
- [ ] **Step 2:** `worker_test.go` `TestWorkerVectors`, handlers named as the TS functions.
- [ ] **Step 3:** Run `go test ./internal/mining/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(mining): unit classes, assignment and material rules for the worker`.

### Task 5: `siteconfig` (site.json, master initial status, rule overrides)

**Files:**
- Create: `tools/sitedata/sync.sh`, `internal/siteconfig/data/` (copied files), `internal/siteconfig/siteconfig.go`, `internal/siteconfig/rules.go`, `internal/siteconfig/siteconfig_test.go`, `tools/vectors/cases/siteconfig.ts`, `testdata/vectors/siteconfig.json`

**Interfaces:**
- Produces:
  - `tools/sitedata/sync.sh <old> [ref, default dev] [--check]`: copies with `git show <ref>:<path>` exactly the files `loadSiteConfig` and `masterFiles.units()` read for each profile (`S:config.ts:67-90`, `S:site-profile.ts:17-20`, `S:master.ts:226-257`) into `internal/siteconfig/data/<same relative path>`; `--check` exits 1 when a copy differs from the ref (same idea as `scripts/check-migrations.sh`). Profile ids only `bka`, `wbn`.
  - `type Config struct`: the parsed `siteConfigSchema` fields the worker reads, with the zod defaults applied: `Site` (name, timezone), `Rules`, `Targets struct { PerShift []Target }` with `type Target struct { Code string; Value float64 }` (file key order kept; own type because Task 4 runs in the same wave; `kpi` converts to `mining.Target`). `type Rules struct` (own plain structs, no `detect` import): `Overspeed mining.OverspeedRules`, `Idle IdleRules` (`MinMinutes, MaxSpeedKmh float64; ExcludedGeofenceTypes []string`), `Queue QueueRules` (`RadiusM, MaxSpeedKmh`), `Ritase *CycleRules` (`MinLoadDwellS, MinDumpDwellS, MaxCycleMin`), `Offline struct { TimeoutS float64 }`, `Fuel` (`tamper_return_ratio`, `refuel_reconciliation_pct` and the other keys of the schema) and every other key of `SiteRules`, JSON tags equal the file keys.
  - `func Load(profile string) (Config, error)` from the embedded files (`go:embed data`); unknown profile errors `profil site tidak dikenal: <p>`.
  - `func InitialStatus(profile string) (map[string]UnitInitial, error)`; `type UnitInitial struct { Status string; ReasonCode *string }` (missing entry means `operating`, null reason, decided by the caller as `W:context.ts:205`).
  - `func MergeRules(base Rules, overrides json.RawMessage) (Rules, error)` (port of `S:site-settings.ts:52` `mergeRules`); `func MergeTargets(base []Target, overrides json.RawMessage) ([]Target, error)` (`{ ...baseTargets, ...s.targets }` order: base keys first, new keys appended).

- [ ] **Step 1:** Write `sync.sh`, run it, then `sync.sh <old> --check`. Expected: exit 0; old repo `git status` unchanged.
- [ ] **Step 2:** `cases/siteconfig.ts`: `loadSiteConfig('bka')` from the guarded working tree; for `wbn`, parse the `git show <ref>:` file content with the same schema `loadSiteConfig` uses (the working tree's profile data is not guarded); `masterFiles.units()` initial map for both the same way; every case of `mergeRules` in the shared tests plus 100 `rng(61)` override objects (partial nested keys, nulls, unknown keys). Run the exporter.
- [ ] **Step 3:** `siteconfig_test.go`: `TestVectors` (handlers `loadSiteConfig`, `initialStatus`, `mergeRules`; compare after `json.Marshal` of the Go value and decoding both sides with `UseNumber`, key order included for `PerShift`); `TestUnknownProfile`.
- [ ] **Step 4:** Run `go test ./internal/siteconfig/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 5:** Commit `feat(siteconfig): embedded site config, initial status and rule overrides`.

### Task 6: Inbound messages (telemetry, ops, worker command)

**Files:**
- Create: `internal/realtime/telemetry.go`, `internal/realtime/ops.go`, `internal/realtime/command.go`, `internal/realtime/messages_test.go`, `tools/vectors/cases/messages.ts`, `testdata/vectors/messages.json`

**Interfaces:**
- Produces:
  - `type Telemetry struct` with the fields of `S:telemetry.ts:4-24` in schema order (JSON tags as TS, optional fields as pointers with `omitempty`) plus `TSMs int64 \`json:"-"\``; `func ParseTelemetry(raw []byte) (Telemetry, error)`: zod `telemetryV1Schema.safeParse` semantics (unknown keys stripped, ranges, enums, `ts` ISO with offset); `TSMs` = JS `Date.parse(ts)` (ms, extra fraction digits truncated).
  - `type Ops interface { OpsType() string; TSMs() int64 }`; one struct per type of `S:events.ts:13-104` (`OpsStatusSet`, `OpsBreakdownReported`, ... `OpsRoadChanged`), fields in schema order; `func ParseOps(raw []byte) (Ops, error)` (discriminated union; an unknown `type` is an error, as zod).
  - `type WorkerCommand struct` per `workerCommandSchema` (`S:site-profile.ts:72`); `func ParseWorkerCommand(raw []byte) (WorkerCommand, error)`.

- [ ] **Step 1:** `cases/messages.ts`: `safeParse` result (`{ok, data}` or `{ok:false}`) plus `Date.parse(ts)` for: every valid example in the shared and worker tests (`W:entries.test.ts`, `W:ops-dedupe.test.ts`, `W:processor*.test.ts`); 400 generated telemetry objects (`rng(71)`: each field valid, missing, wrong type, out of range by the smallest step, `ts` with `Z`, `+08:00`, `+0800`, no offset, 0/3/6/9 fraction digits, leap second, `2026-02-30`); for each ops type one valid object and one per required field missing; unknown type; worker commands valid and invalid. Run the exporter.
- [ ] **Step 2:** `messages_test.go` `TestMessageVectors` (ok-ness equal; parsed values equal after `json.Marshal` of the Go struct and decoding both sides with `UseNumber`, except `TSMs` compared to the recorded `Date.parse`).
- [ ] **Step 3:** Run `go test ./internal/realtime/ -run Message`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 4:** Commit `feat(realtime): parse telemetry, ops events and worker commands like zod`.

### Task 7: `dbwriter` (serial job queue, telemetry and fuel batches)

**Files:**
- Create: `internal/dbwriter/writer.go`, `internal/dbwriter/writer_test.go`, `db/queries/dbwriter.sql`, `internal/dbgen/dbwriter.sql.go` (generated)

**Interfaces:**
- Consumes: `dbgen`, `migratetest.Migrated`.
- Produces (port of `W:writer.ts`):
  - `type Job func(ctx context.Context, db dbgen.DBTX) error`; `type TelemetryRow struct { UnitID string; TS time.Time; Lon, Lat, SpeedKmh, HeadingDeg float64; Ignition bool; FuelLph, Payload, Hm *float64 }` (columns of the old `addTelemetry` row); `type FuelAgg struct { InL, OutL, UsedL, EngineS, IdleS, IdleFuelL, WorkingS, DistanceM float64 }`.
  - `func New(pool *pgxpool.Pool, log *slog.Logger) *Writer`; methods `Enqueue(name string, job Job)`, `AddTelemetry(r TelemetryRow)`, `AddFuel(unitID string, hourStartMs int64, d FuelAgg)` (sums per unit and hour in memory, insertion order kept), `Flush(ctx context.Context, force bool) error` (runs queued jobs in enqueue order, then telemetry in batches of 2000 with `ON CONFLICT (unit_id, ts) DO NOTHING`, then fuel with the additive upsert of `W:writer.ts:156`; a failed job stays at the head of the queue and nothing after it runs), `Backlog() int`, `Stats() map[string]JobStat` (reset by the caller).
  - `func IsTransient(err error) bool` (same classes as `W:writer.ts:14`: connection refused/reset, admin shutdown, too many connections, timeouts, read only).

- [ ] **Step 1: Tests** (`migratetest.Migrated`, one unit row inserted): `TestFlushRunsJobsInOrder` (three jobs append to a slice; order 1,2,3); `TestTelemetryBatchIdempotent` (4500 rows flushed twice: 4500 rows in the table); `TestFuelAdditive` (two `AddFuel` for the same hour, flush, again one, flush: the row equals the sum of the three, floats `Exact` against the same additions in Go); `TestFailedJobKeepsQueue` (Review Focus: job 2 fails with a transient error the first time; `Flush` returns the error, job 3 has not run, `Backlog()==2`; second `Flush` runs 2 then 3 once each); `TestIsTransient` for each class plus a unique violation (false).
- [ ] **Step 2:** Run `go test ./internal/dbwriter/`. Expected: FAIL. Implement (queries in `db/queries/dbwriter.sql`, `make gen`). Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(worker): serial DB writer with telemetry and fuel batches`.

### Task 8: `statelog` and `rollup`

**Files:**
- Create: `internal/statelog/repository.go`, `internal/statelog/statelog_test.go`, `db/queries/statelog.sql`, `internal/rollup/rollup.go`, `internal/rollup/repository.go`, `internal/rollup/rollup_test.go`, `db/queries/rollup.sql`, generated `internal/dbgen/statelog.sql.go`, `internal/dbgen/rollup.sql.go`

**Interfaces:**
- Consumes: `shift.Calendar`, `dbgen`, `migratetest.Migrated`, `seed.Load`.
- Produces:
  - `statelog`: `type Entry struct { UnitID string; StartedAt time.Time; Status mining.UnitStatus; Activity, ReasonCode, Source, OperatorID, ShiftDate, ShiftCode *string ... }` (all columns written at `W:processor.ts:363-374`); `func Switch(ctx context.Context, db dbgen.DBTX, e Entry) error` (in one transaction: `UPDATE ... SET ended_at` where `started_at < at` and open, then `INSERT ... ON CONFLICT (unit_id, started_at) DO UPDATE`, text copied); `type OpenLog struct` and `func OpenLogs(ctx, db) ([]OpenLog, error)` (`W:processor.ts:222`).
  - `rollup`: `func RefreshStateDaily(ctx context.Context, pool *pgxpool.Pool, cal shift.Calendar, now time.Time) (int, error)` (`DB:state-daily.ts:24`, DELETE range plus INSERT in one transaction); `func RefreshTrailHourly(ctx, pool, now time.Time) (int, error)` (`DB:trail.ts:54`); `func Retention(ctx, pool, simNow time.Time, telemetryDays int) (Retained, error)` (`W:main.ts` `retention`: `DELETE FROM telemetry WHERE ts < simNow - days`, `DELETE FROM audit_log WHERE action IN ('login','logout','login_failed') AND ts < now() - make_interval(days => 90)`, `ANALYZE`; the hourly DELETE stays, per Phase 2); `type Retained struct { Telemetry, AuthLog int64 }`; `const AuthLogRetentionDays = 90`.

- [ ] **Step 1: Tests:** `TestSwitchClosesAndOpens` (two switches for one unit: first row gets `ended_at`, second open); `TestSwitchIdempotent` (same entry twice: one row, values of the second); `TestSwitchNeverClosesLater` (switch at t, then at t-1 min: the later row is not closed, matching the `started_at < at` guard); `TestRefreshStateDailyBka` (load `db/fixtures/bka.sql.gz` with `now = anchor`, run with `now = anchor`: the returned day count and `count(*)`, `sum(seconds)` per status equal the values right after the fixture load, because the fixture was produced by the same function; run twice: unchanged); `TestRefreshTrailHourlyIdempotent`; `TestRetention` (telemetry 4 days and 2 days old relative to `simNow`, audit rows 91 and 89 days old by `now()`, a non-auth audit row 200 days old: only the first, the 91-day auth row are deleted).
- [ ] **Step 2:** Run `go test ./internal/statelog/ ./internal/rollup/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(worker): unit state log writes, daily and trail rollups, retention`.

### Task 9: `interp` (telemetry interpreter)

Depends on Tasks 2, 3, 4.

**Files:**
- Create: `tools/vectors/cases/interpreter.ts`, `testdata/vectors/interpreter.json`, `internal/interp/interp.go`, `internal/interp/roads.go`, `internal/interp/snapshot.go`, `internal/interp/interp_test.go`, `internal/interp/replay_test.go`

**Interfaces:**
- Consumes: `detect.*`, `jsjson.Object`, `geo.Projection`, `geo.XY`, `geo.GeofenceIndex`, `geo.Geofence`, `geo.BBoxOf`, `geo.InBBox`, `geo.Dist`, `geo.DistToSegment`, `geo.HeadingDeg`, `geo.SpeedSign`, `geo.SignLimit`, `geo.SignsBySegment`, `mining.IsHauler`, `mining.IsLoader`, `mining.UnitStatus`, `mining.DefaultOverspeedRules`, `realtime.Telemetry` is NOT imported (pure): the input is `Sample`.
- Produces (port of `D:interpreter.ts`):
  - `type RoadInput struct { ID, Road string; SpeedLimitKmh float64; WidthM *float64; Coordinates []geo.LonLat }`; `type RoadSegmentGeo struct { ID, Road string; SpeedLimitKmh, WidthM float64; Pts []geo.XY; BBox geo.BBox }`; `func PrepareRoads(p geo.Projection, in []RoadInput) []RoadSegmentGeo` (width default 20).
  - `type Targets struct { LoadGeofenceID, DumpGeofenceID *string }`; `type UnitMeta struct { ID, Cls string; FleetID *string; OpStatus mining.UnitStatus; Targets *Targets }` (`OpStatus ""` = undefined).
  - `type Rules struct { Overspeed mining.OverspeedRules; Idle IdleRules; Queue QueueRules; Ritase detect.CycleRules }` with `type IdleRules struct { detect.IdleRules; ExcludedGeofenceTypes []string }`, `type QueueRules struct { RadiusM, MaxSpeedKmh float64 }`; `var DefaultRules` (`D:interpreter.ts:94`).
  - `type Sample struct { TS int64; Lon, Lat, SpeedKmh, HeadingDeg float64; Ignition bool; FuelInLph, FuelOutLph, FuelTotalL, Payload *float64 }`.
  - `type FuelDelta`, `type ZoneExit struct { Geofence *geo.Geofence; EnteredAt, ExitedAt int64; MaxSpeedKmh float64 }`, `type AutoStatus struct { Status mining.UnitStatus; Reason *string }`, `type Interpretation` with every TS field (`XY geo.XY`, `Zones`, `Entered []*geo.Geofence`, `LimitKmh *float64`, `Cycle *detect.CycleRecord`, ...).
  - `type RoadLimit struct { Kmh float64; Ref, SegmentID string }`.
  - `type PointLookup interface { Get(id string) (geo.XY, bool) }` (the site context's dump-point map satisfies it and is shared by reference, like the TS `Map`).
  - `type Interpreter struct`; `func New(p geo.Projection, gf *geo.GeofenceIndex, roads []RoadSegmentGeo, dumpPoints PointLookup, r Rules) *Interpreter`; methods `SetRoads`, `SetRules`, `SetSpeedSigns(signs []geo.SpeedSign)`, `LastTs(unitID string) int64`, `RoadLimit(p geo.XY, headingDeg *float64) *RoadLimit`, `Process(s Sample, unitID string, meta UnitMeta) *Interpretation` (nil when `ts <= lastTs`), `Snapshot() State`, `Restore(State)`.
  - `type State struct { Units jsjson.Object[UnitState]; LoaderPos []LoaderPos }` matching `snapshot()` (`D:interpreter.ts:483`); `UnitState` tags `lastTs,lastXY,lastTotal,zones,cycle,inLoadArea`; `type LoaderPos struct { ID string; XY geo.XY }` marshals as the 2-element array `[id, {x, y}]`. Overspeed and idle detector internals are not in the snapshot (copied behaviour).
  - Unexported `atLoaderM = 32`, `atDumpM = 32`, `maxGapS = 30`.

- [ ] **Step 1:** `cases/interpreter.ts`: every case of `D:interpreter.test.ts` (constructor inputs as fixtures, sample sequences, per-step output in the interp-file encoding of Task 2, final `snapshot()`); `prepareRoads` and `roadLimit` for 400 `rng(81)` points with and without heading over the site roads and signs; a restore case: process half of a generated sequence, `snapshot`, JSON round trip, `restore` into a new interpreter, continue. Run the exporter.
- [ ] **Step 2:** `interp_test.go` `TestVectors`. `replay_test.go` `TestReplayBka` (and `TestReplayWbn`, skipped with `testing.Short()`): read the stream and interp files of Task 2 (from `testdata/replay`, or skip with the `make replay-data` hint when a release-asset file is missing), build the interpreter from the `world` line, feed each `s` line's referenced tlm with its `meta`, compare the Go output to `out` field by field (`xy` skipped, ids, activity, status, booleans, ints exact; floats `Exact` except `Rel 1e-12` for values derived from the projection: `stepM`, `fuel.distanceM`), and report the first 20 diffs with line numbers. `TestSimCheck`: aggregate the Go outputs exactly as `check.ts` does and compare to the `check` trailer; print the table with `-v`.
- [ ] **Step 3:** Run `go test ./internal/interp/`. Expected: FAIL. Implement. Expected: PASS on arm64. `make check` PASS.
- [ ] **Step 4:** Commit `feat(interp): port the telemetry interpreter with replay vectors`.

### Task 10: `alert` and `breakdown` (worker writes)

Depends on Task 1.

**Files:**
- Create: `internal/alert/alert.go`, `internal/alert/repository.go`, `internal/alert/alert_test.go`, `db/queries/alert.sql`, `internal/breakdown/breakdown.go`, `internal/breakdown/repository.go`, `internal/breakdown/breakdown_test.go`, `db/queries/breakdown.sql`, generated dbgen files

**Interfaces:**
- Consumes: `jsjson.Num`, `jsjson.Time`, `dbgen.DBTX`.
- Produces:
  - `type Lite struct` = `AlertLite` (`S:ui-events.ts:118`) in the field order of `toAlertLite` (`DB:alerts.ts:37`); `type New struct` = `NewAlert` fields (`DB:alerts.ts`); `func Insert(ctx context.Context, db dbgen.DBTX, a New) (Lite, error)` (alert row plus `alert_activity` row, RETURNING as `DB:alerts.ts:57`); `func InsertOnce(ctx, db, a New) (*Lite, error)` (`:76`, nil when a row with the same type, unit and `created_at` exists); `func ResolveByRef(ctx, db, refTable string, refID int64, at time.Time, actor string) ([]Lite, error)` (`:83`); `func ResolveOpen(ctx, db, unitID, alertType string, at time.Time, note string) ([]Lite, error)` (`:102`, actor is always `system`; corrected after Task 10 to match the TS). Multi-row RETURNING is ordered by id (old order was physical, unreachable in the worker; replay allow entry if it ever shows). Parameter names follow the TS signatures; read them there.
  - `breakdown`: `type New struct` (`DB:breakdowns.ts:19` input); `func Insert(ctx, db, b New) (*int64, error)` (`ON CONFLICT (unit_id) WHERE status <> 'resolved' DO NOTHING`, nil on conflict); `func LatestOpenID(ctx, db, unitID string) (*int64, error)`; `func Resolve(ctx, db, ...) error` (`:38`, same parameters as TS).

- [ ] **Step 1: Tests** (`migratetest.Migrated` plus minimal unit/operator rows): `TestInsertReturnsLite` (marshalled `Lite` equals a JSON literal built from the TS `toAlertLite` order, with `created_at` microseconds truncated to `.123Z`); `TestInsertOnce` (second call nil, one row); `TestResolveByRef` and `TestResolveOpen` (only matching open rows resolved, activity rows added, returned in the TS `ORDER BY`); `TestBreakdownOpenUnique` (second insert while open returns nil; after `Resolve`, a new insert succeeds).
- [ ] **Step 2:** Run `go test ./internal/alert/ ./internal/breakdown/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(alert): alert and breakdown writes used by the worker`.

### Task 11: `opsession` (operator sessions in the worker)

Depends on Task 1.

**Files:**
- Create: `internal/opsession/opsession.go`, `internal/opsession/repository.go`, `internal/opsession/attribution.go`, `internal/opsession/opsession_test.go`, `db/queries/opsession.sql`, generated dbgen file

**Interfaces:**
- Consumes: `shift.Calendar`, `shift.SessionTimedOut`, `shift.CrewOf`, `realtime.KeyTabletSeen`, `jsjson`.
- Produces (ports of `W:sessions.ts` and the `DB:sessions.ts` helpers the worker calls):
  - `type OpenSession struct` (`OpenSessionRow`), `type Summary struct` (`SessionSummary`), `type TimedOut struct { Session OpenSession; Summary Summary }`, `type OperatorChanged struct` (`S:ui-events.ts:134`, emit order of `W:processor.ts`).
  - `func OpenSim(ctx, db, ...) (OpenSession, error)`, `func CloseSim(ctx, db, ...) error`, `func CloseEndedSim(ctx, db, now time.Time) ([]OpenSession, error)`, `func CloseWithSummary(ctx, db, ...) (Summary, error)`, `func SessionSummary(ctx, db, p SummaryParams) (Summary, error)`, `func CloseTimedOut(ctx context.Context, db *pgxpool.Pool, rdb redis.Cmdable, cal shift.Calendar, simNow time.Time, wallNowMs int64) ([]TimedOut, error)` (reads `tablet:seen:<id>` with `parseTabletSeen` semantics: old plain-number values count as absent).
  - Pure: `type Attribution struct` (`SessionAttribution`), `func LoggedInOperator(...) *string` (`W:sessions.ts:24`), `func ApplySessionEvent(...)` (`:35`). Exact parameters as in TS.

- [ ] **Step 1: Tests:** port every case of `W:sessions.test.ts` (25 cases; DB-backed ones on `migratetest.Migrated`, Redis ones on `testenv.Redis` with a key prefix per test), plus `TestTabletSeenOldFormat` (`"1762309800000"` is treated as absent).
- [ ] **Step 2:** Run `go test ./internal/opsession/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(opsession): simulated and timed-out operator sessions`.

### Task 12: `sitectx` (worker site context)

Depends on Tasks 4, 5.

**Files:**
- Create: `internal/sitectx/sitectx.go`, `internal/sitectx/repository.go`, `internal/sitectx/sitectx_test.go`, `db/queries/sitectx.sql`, generated dbgen file

**Interfaces:**
- Consumes: `siteconfig.Load`, `siteconfig.MergeRules`, `siteconfig.MergeTargets`, `siteconfig.InitialStatus`, `geo.*` (`NewGeofenceIndex`, `GeofenceInput`, `NewLocator`, `SiteGeo`, `ParsePolygonal`, `SpeedSign`), `mining.NominalPayloadFor`, `mining.PrimaryWaste`. No `interp` import (Task 9 runs in the same wave); the processor converts.
- Produces (port of `W:context.ts`, without the interpreter, which the processor owns):
  - `type UnitInfo struct`, `type FleetInfo struct`, `type MaterialInfo struct` (fields of `W:context.ts:41-67`); `type RoadRow struct` (`RoadSegmentRow` fields the worker reads, `IsActive` included); `type UnitStatusView struct { ID string; Status mining.UnitStatus }` (used by `kpi` and the processor).
  - `type Ctx struct { Profile string; Cfg siteconfig.Config; BaseRules siteconfig.Rules; BaseTargets []siteconfig.Target; Proj geo.Projection; Units *Ordered[UnitInfo]; Fleets *Ordered[FleetInfo]; Materials *Ordered[MaterialInfo]; Payloads []mining.PayloadRow; GeofenceRows []GeofenceRow; Geofences *geo.GeofenceIndex; Roads []RoadRow; Signs []geo.SpeedSign; Locator *geo.Locator; Nodes *Ordered[geo.XY]; DumpPoints *Ordered[geo.XY] }`; `type Ordered[V any]` (insertion-ordered map: `Get(id) (V, bool)`, `Set`, `Delete`, `Each`, `Len`, `Clear`).
  - `func Load(ctx context.Context, db dbgen.DBTX, profile string) (*Ctx, error)`; methods `ReloadUnits`, `ReloadRoads`, `ReloadGeofences`, `ReloadMaterials`, `ReloadRules` (each `(ctx, db) error`, mutating in place like TS so holders see the change); `PayloadFor(modelID, materialCode string, log *slog.Logger) float64` (warn once per pair until `ReloadMaterials`); `DefaultMaterialCode() string`.
  - `func ActiveProfile(ctx, db, env string) (string, error)` (port of `DB:site-profile.ts:38` `activateSiteProfile`: `site_setting` key, then env, default `bka`).

- [ ] **Step 1: Tests:** port `W:context.test.ts` (8 cases); `TestLoadBka` (bka fixture: unit, fleet, material counts equal table counts of active rows; `DumpPoints` holds exactly the dumping geofences with a node; `Locator.Describe` of the first node equals its label from `testdata/vectors/sta-location.json`); `TestReloadKeepsIdentity` (pointer to `Units` unchanged after `ReloadUnits`, a deactivated unit is gone); `TestPayloadForWarnsOnce`.
- [ ] **Step 2:** Run `go test ./internal/sitectx/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(worker): site context loader with in-place reloads`.

### Task 13: Replay harness (`cmd/replay`) and old-worker runner

Depends on Task 2. Runs in parallel with the Go worker tasks; its "new" side starts working once Task 18 lands.

**Files:**
- Create: `tools/replay/oldworker.sh`, `tools/replay/oldclock.ts`, `cmd/replay/main.go`, `internal/replay/recording.go`, `internal/replay/feed.go`, `internal/replay/clockctl.go`, `internal/replay/capture.go`, `internal/replay/snapshot.go`, `internal/replay/diff.go`, `internal/replay/replay_test.go`, `parity/worker-allow.yaml`
- Modify: `compose.yml` (profile `replay`: services `redis-replay-old` on `127.0.0.1:${REPLAY_OLD_REDIS_PORT:-6391}` and `redis-replay-new` on `6392`, image as `redis`, no volume). Two Redis servers are needed because pub/sub is not scoped by database number.

**Interfaces:**
- Consumes: recording format v1 (Task 2), `seed.Load` via `fmsctl seed --profile <p> --now <t>`, `realtime` names.
- Produces:
  - Clock protocol (both workers): the child reads commands on fd 3 and replies on fd 4, one line each. Start: env `REPLAY_WALL_START_MS` fixes the wall clock. `advance <ms>`: move wall time forward, fire every due interval callback in due-time order (ties in registration order, like Node), then reply `ok <wallMs>`. The Go worker implements it in Task 18 (`--clock manual`).
  - `oldclock.ts` (preloaded with `tsx --import`): replaces `Date.now`, argument-less `new Date()`, `setInterval` and `clearInterval` with the controlled clock; `setTimeout` stays real (backoff, shutdown). Under 120 lines, no dependency.
  - `oldworker.sh <old> [ref]`: guards as Global Constraints; `git archive <ref> package.json pnpm-workspace.yaml tsconfig.base.json apps/worker packages data` into `mktemp -d`, `node_modules` symlinks (root, `apps/worker`, `packages/{db,shared,domain}`); `exec env -i ... <old>/node_modules/.bin/tsx --import <fms-be>/tools/replay/oldclock.ts apps/worker/src/main.ts` with `FMS_ROOT=<extract>`, `DATABASE_URL` (old scratch), `REDIS_URL` (`redis-replay-old`), `TZ=UTC`, `LOG_LEVEL=warn`, `REPLAY_WALL_START_MS`; refuses 5433/6380. The worker image is not used: the clock preload has to be injected.
  - `cmd/replay run --side old|new --recording <stream file> --out <dir> [--chunk 500] [--until <ISO>]`:
    1. Shift days: `d = max(0, ceil((fixtureAnchor - firstClock) / 24h) + 1)`; every JSON string value in tlm and ops that is an RFC 3339 instant moves by `d * 24h`, every `YYYY-MM-DD` value by `d` days; clock lines too. Both sides use the same `d`.
    2. Recreate scratch database `fms_replay_<side>` in the compose `db`, `fmsctl migrate up`, `fmsctl seed --profile <p> --now <first shifted clock>`; `FLUSHALL` on that side's replay Redis; set `sim:clock` to the first clock.
    3. Start the worker (`oldworker.sh` or `go run ./cmd/worker --clock manual`) with fd 3/4 pipes; `PSUBSCRIBE ui:* cmd:*` on a separate connection before start; record every message as `{"seq","channel","payload"}` to `<out>/events.ndjson` (payload kept as the raw string).
    4. Per chunk (consecutive stream entries, at most `--chunk`, clock lines not counted): `HSET sim:clock` with the clock line of the tick holding the chunk's last entry; XADD the chunk inside one `MULTI` to `evt:ops`/`tlm:raw` in recorded order (field `d`); wait until `XINFO GROUPS` shows `pending 0` and `lag 0` on both streams; for `old`, then wait for quiescence (3 consecutive polls 50 ms apart with no non-idle `pg_stat_activity` row of `application_name = 'fms-worker'` and no growth of `total_commands_processed` beyond the harness's own polls); send `advance <clock - wall>`; wait `ok`; for `old`, quiescence again.
    5. At the end: snapshot to `<out>`: each compared table as `COPY (SELECT <columns> FROM <t> ORDER BY <natural key>) TO STDOUT` with `TimeZone=UTC`; telemetry as per-unit row count plus SHA-256 of its sorted rows; Redis `live:*`, `live:kpi:shift`, `worker:state`, `shift:schedule`, `site_profile:job` values; stop the worker (SIGTERM, 10 s).
  - Compared tables (natural keys, R7): `unit_state_log (unit_id, started_at)`, `cycle (unit_id, dump_end_at)`, `overspeed_event (unit_id, started_at)`, `geofence_event (unit_id, geofence_id, entered_at)`, `refuel_event (unit_id, ts)`, `fuel_hourly (unit_id, hour_start)`, `alert (type, unit_id, created_at, id)`, `alert_activity (alert_id, ts, id)`, `breakdown (unit_id, reported_at)`, `operator_session (unit_id, login_at)`, `dispatch_order (id)`, `dispatch_suggestion (created_at, id)`, `fleet_assignment (unit_id, started_at)`, `shift_target (shift_date, shift_code, material_code)`, `unit_state_daily`, `trail_hourly`, `weather_log (started_at)`, `audit_log` (only rows the worker writes, if any; the 90-day DELETE uses `now()`, so near-boundary rows are an allow entry). Ids are compared exactly: both workers insert in the same order from the same seed, so serial ids must match; an id allow entry needs a reason.
  - `cmd/replay diff <oldDir> <newDir> [--allow parity/worker-allow.yaml] [--report <md>]`: tables row by row; events per position: raw bytes equal, or, when an allow entry names that event type and JSON path, both payloads decoded with `json.Decoder.UseNumber` in key order, allowed paths replaced, and compared again (key order and number text still count); Redis values the same way; `worker:state` compared as decoded JSON where an absent key equals `null` (TS `undefined` vs Go nil). Exit 1 on any diff not allowed. Report lists counts per table and event type.
  - `parity/worker-allow.yaml`: `tables: [{table, column, reason}]`, `events: [{type, path, reason}]`, `redis: [{key, path, reason}]`; starts with only the `now()`-filled columns found by `SELECT table_name, column_name FROM information_schema.columns WHERE column_default LIKE '%now()%'` for the compared tables that the worker does not set, each with a reason; every later entry is approved by Abel (DESIGN 9.3).

- [ ] **Step 1: Unit tests** (`replay_test.go`): `TestShiftDays` (anchor before, after, equal to first clock); `TestShiftValues` (instant with offset keeps its offset text form, date strings move, other strings and numbers untouched, nested objects); `TestChunking` (clock lines never split, chunk clock is the tick of the last entry, `--until` stops); `TestDiffEvents` (byte-equal pass; different key order fails even when values are equal; allowed path differs passes; number `1.0` vs `1` fails); `TestDiffTables` and `TestAllowUnmatchedWarns`.
- [ ] **Step 2:** Run `go test ./internal/replay/`. Expected: FAIL. Implement. Expected: PASS.
- [ ] **Step 3: Old side smoke.** `make replay-up` (= `docker compose --profile replay up -d --wait redis-replay-old redis-replay-new`; always name the services, an unnamed `up` from a worktree recreates the shared db container), then `go run ./cmd/replay run --side old --recording testdata/replay/bka-2026-11-05-DS.stream.ndjson.gz --out parity/out/replay/old-1h --until <first clock + 1h>` twice into two folders, then `go run ./cmd/replay diff` on the two. Expected: 0 diffs (the old side is deterministic under the harness). If not, fix the harness, never the comparison. Report run time, row counts, event counts.
- [ ] **Step 4:** `make check` PASS. Commit `feat(replay): worker replay harness with controlled clock`.

### Task 14: `kpi`

Depends on Task 12.

**Files:**
- Create: `internal/kpi/kpi.go`, `internal/kpi/repository.go`, `internal/kpi/kpi_test.go`, `db/queries/kpi.sql`, generated dbgen file

**Interfaces:**
- Consumes: `sitectx.Ctx`, `shift.Calendar`, `mining` (`ComputeTimeModel`, `EffectiveWorkingHours`, `Figures`, `FuelRatio`, `IsOutOfService`, `ProdPerWorkHour`, `SplitWorkingTrucks`, `ShiftTargetsToEnsure`, `UnitLabel`, `HaulerClasses`, `LoaderClasses`), `shift.StartOfSiteDay`, `jsjson`.
- Produces (port of `W:kpi.ts` and `DB:settings.ts:46` `ensureShiftTargets`, `DB:weather.ts:22` `rainTime`):
  - `type Shift struct` = `KpiShift` (`S:ui-events.ts:84`) in the return-literal order of `W:kpi.ts`; `production` and `fuelRatio` are `jsjson.Object`; `type FleetLive struct` in its literal order.
  - `type Computer struct` (holds the `targetShift` key that the TS keeps as a module global); `func (c *Computer) Compute(ctx context.Context, db dbgen.DBTX, sc *sitectx.Ctx, cal shift.Calendar, units []sitectx.UnitStatusView, now time.Time) (Shift, error)` (`units` in processor order); `func (c *Computer) ResetTargetShift()`.

- [ ] **Step 1: Tests:** port `W:kpi.test.ts` (3 cases); `TestComputeBkaFixture` (bka fixture loaded with `now = anchor`, units from `unit` rows with status `operating`, `now = anchor`: `production` keys in material order, `ritase` equals `count(*)` of non-suspect cycles of the shift, `updatedAt` ends with `.000Z` or the ms of `now`; marshal twice gives equal bytes); `TestEnsureTargetsOncePerShift` (two calls in one shift run one insert; `ResetTargetShift` makes the next call insert again).
- [ ] **Step 2:** Run `go test ./internal/kpi/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS. Byte parity with the old KPI is proven in Task 19.
- [ ] **Step 3:** Commit `feat(kpi): live shift KPI`.

### Task 15: `dispatch` (worker side)

Depends on Tasks 7, 10, 12.

**Files:**
- Create: `internal/dispatch/worker.go`, `internal/dispatch/repository.go`, `internal/dispatch/worker_test.go`, `db/queries/dispatch.sql`, generated dbgen file

**Interfaces:**
- Consumes: `sitectx.Ctx`, `dbwriter.Writer`, `alert.Insert`, `mining.SuggestRebalance`, `mining.FleetSnapshot`, `mining.ArrivedAt`, `mining.UnitLabel`, `realtime.Event`.
- Produces (port of `W:dispatch.ts`):
  - `type PublishFunc func(ev realtime.Event, unitID string)`; `type StatusFunc func(unitID string) mining.UnitStatus`.
  - `type Worker struct`; `func NewWorker(sc *sitectx.Ctx, pool *pgxpool.Pool, w *dbwriter.Writer, publish PublishFunc, statusOf StatusFunc, log *slog.Logger) *Worker`; methods `Init(ctx) error`, `OnOrderAcked(orderID int64, unitID string, tsMs int64, operatorID *string)`, `TrackArrival(unitID string, orderID int64, target geo.XY)`, `OnPosition(unitID string, pos geo.XY, spdKmh float64, tsMs int64) bool`, `OnCycle(unitID string, fleetID *string, tsMs int64)`, `OnFacility(unitID, facility string, tsMs int64)`, `ReloadFleets(ctx) error`, `Snapshots() []mining.FleetSnapshot`, `Evaluate(nowMs int64)` (60 s sim-time throttle on `lastEval`), `ResetFromDB(ctx) error`, `ForceEvaluate()`. Event payloads (`order_updated`, `suggestion`) as structs in the TS literal order.

- [ ] **Step 1: Tests:** port `W:dispatch.test.ts` (5, DB-backed) and `W:dispatch-snapshot.test.ts` (3); `TestEvaluateThrottle` (two `Evaluate` 59 s apart: one suggestion pass; 60 s: two); `TestEventsThroughPublish` (captured `PublishFunc` calls in order with marshalled payloads).
- [ ] **Step 2:** Run `go test ./internal/dispatch/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(dispatch): order tracking and rebalance suggestions in the worker`.

### Task 16: Worker processor: core and telemetry path

Depends on Tasks 6, 7, 8, 9, 10, 11, 12. Runs in parallel with 14 and 15 through the `Dispatcher` interface.

**Files:**
- Create: `internal/worker/processor.go`, `internal/worker/telemetry.go`, `internal/worker/zones.go`, `internal/worker/cycles.go`, `internal/worker/offline.go`, `internal/worker/live.go`, `internal/worker/state.go`, `internal/worker/ops.go`, `internal/worker/processor_test.go`, `internal/worker/telemetry_test.go`, `internal/worker/live_test.go`, `db/queries/worker.sql`, generated dbgen file

**Interfaces:**
- Consumes: everything listed in Tasks 6 to 12 by name; `format.Speed`, `format.Number`.
- Produces (port of `W:processor.ts` without `applyOps` bodies, `W:live-delta.ts`):
  - `type Dispatcher interface` with the `dispatch.Worker` methods the processor calls (`OnOrderAcked`, `TrackArrival`, `OnPosition`, `OnCycle`, `OnFacility`, `ReloadFleets`, `ResetFromDB`, `ForceEvaluate`).
  - `type LiveUnit struct` (`W:processor.ts:62`, JSON tags as TS, used in `worker:state`); `type State struct { Units []LiveUnit; Interpreter interp.State; SeenOps []string }` tags `units,interpreter,seenOps` (`ProcessorState`, `:125`).
  - `type Processor struct { Live bool; Now int64; ... }`; `func NewProcessor(sc *sitectx.Ctx, pool *pgxpool.Pool, rdb redis.Cmdable, w *dbwriter.Writer, cal *shift.Calendar, opt Options) *Processor` with `type Options struct { SaveIntervalS float64; Log *slog.Logger }`; methods `Init(ctx, saved *State) error`, `SetDispatcher(d Dispatcher)`, `Snapshot() State`, `Publish(ev realtime.Event, unitID string)` (no-op unless `Live`, publishes inside a writer job or directly exactly where TS does), `HandleTelemetry(t realtime.Telemetry)`, `HandleOps(ctx, e realtime.Ops) error`, `CheckOffline(simNowMs int64)`, `LiteUnits(shiftKey string) []UnitLite`, `LiveUnits(shiftKey string, lite []UnitLite) []UnitLive`, `LoadRitase(ctx, shiftDate, shiftCode string) error`, `OnSimSessionsClosed(list []opsession.OpenSession)`, `OnSessionsTimedOut(ctx, list []opsession.TimedOut, at time.Time) error`, `UnitStatuses() []sitectx.UnitStatusView`.
  - `func RulesFrom(c siteconfig.Config) interp.Rules` (`W:context.ts:93`), `func RoadInputs(rows []sitectx.RoadRow) []interp.RoadInput` (active rows only, `W:context.ts:221`); the processor owns the `interp.Interpreter`, built from the site context with `sc.DumpPoints` as its `PointLookup`, and rebuilds roads/rules on the reload events.
  - `type UnitLite struct`, `type UnitLive struct` (`S:ui-events.ts:5`, `:39`; field order of the literals at `W:processor.ts:1187` and `:1225`); `func ChangedUnits(list []UnitLite, sent map[string]UnitLite) []UnitLite` and `const StillDeg = 3e-5` (`W:live-delta.ts`).
  - `func OpsDedupeExtra(e realtime.Ops) string` (`W:processor.ts:142`).
  - `ops.go` in this task: `HandleOps` with `alreadySeen` (cap 5000, insertion order, persisted), the reload events (`geofence_changed`, `road_changed`, `rules_changed`, `units_changed`, `materials_changed`, `fleet_changed`, `shift_schedule_changed`, `demo_reset`, `suggestion_evaluate`) that bypass dedupe, and a `switch` whose remaining cases Task 17 fills; types not handled yet fall to the default branch (ignored, like `order_created`).
  - Transitions (`effective`, `transition`, `splitAtShift`, `operatorFor`) call `statelog.Switch` through writer jobs; cycle insert `ON CONFLICT (unit_id, dump_end_at) DO NOTHING RETURNING id` publishes `cycle` only for a new row; overspeed, idle (cooldown 1 h, `since >= opSince`), fuel tamper, left-dump-loaded (`InsertOnce`, cooldown 10 min), fatigue (`InsertOnce`), geofence events and restricted entry, offline and recovery, telemetry trail every `SaveIntervalS`, fuel via `AddFuel`, breakdown engine seconds; texts exactly as TS (`format.Speed`, `jsmath.ToFixed`).

- [ ] **Step 1: Tests:** port `W:processor.test.ts` (12), `W:processor-materials.test.ts` (7), `W:processor-shift.test.ts` (2), `W:live-delta.test.ts` (3), `W:ops-dedupe.test.ts` (2) with real Postgres and Redis instead of mocks (same assertions); add `TestLateSampleIgnored` (ts equal to or before the unit's last ts: no row, no event, `Now` unchanged); `TestCycleEventOnlyOnce` (the same dump end twice through a restored state: one row, one `cycle` event); `TestSnapshotRoundTrip` (`Snapshot` marshalled, decoded into `State`, `Init` of a new processor, `Snapshot` again: identical bytes).
- [ ] **Step 2:** Run `go test ./internal/worker/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(worker): processor core and telemetry derivations`.

### Task 17: Worker processor: ops path

Depends on Task 16.

**Files:**
- Create: `internal/worker/ops_status.go`, `internal/worker/ops_breakdown.go`, `internal/worker/ops_fuel.go`, `internal/worker/ops_session.go`, `internal/worker/ops_misc.go`, `internal/worker/ops_test.go`
- Modify: `internal/worker/ops.go` (only the `switch` cases)

**Interfaces:**
- Consumes: Task 16 `Processor`, `alert.*`, `breakdown.*`, `opsession.*`, `mining.StatusAfterRepair`, `mining.RefuelDeviationPct`.
- Produces: the `applyOps` branches of `W:processor.ts:772-1160`: `status_set`, `breakdown_reported`, `breakdown_updated` (engine seconds, repair status via `StatusAfterRepair`), `order_acked`, `fleet_assigned`, `refuel_recorded` (`onRefuel`, `refuel_event ON CONFLICT (unit_id, ts) DO NOTHING`, fuel_anomaly when `|dev| > refuel_reconciliation_pct`), `weather_changed`, `operator_session`, `sim_operator_session` (`onSimSession`, `operator_changed`, `cmd:sim {cmd:'tablet'}`), `session_hm_filled`, plus `handleTimedOutSession` and `onSimSessionsClosed` bodies.

- [ ] **Step 1: Tests:** port `W:sessions.test.ts` cases that drive the processor (the ones Task 11 did not cover) and every `applyOps` assertion in `W:processor.test.ts`; add one test per ops type above that checks rows, Redis publishes (bytes) and that a repeated event with the same dedupe key is ignored.
- [ ] **Step 2:** Run `go test ./internal/worker/ -run Ops`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3:** Commit `feat(worker): ops event handling`.

### Task 18: Worker runtime and `cmd/worker`

Depends on Tasks 14, 15, 16. Runs in parallel with Task 17.

**Files:**
- Create: `internal/worker/clock.go`, `internal/worker/lock.go`, `internal/worker/stream.go`, `internal/worker/timers.go`, `internal/worker/run.go`, `internal/worker/schedule.go`, `internal/worker/siteprofile.go`, `internal/worker/runtime_test.go`, `cmd/worker/main.go`, `cmd/worker/main_test.go`
- Modify: `internal/platform/config/config.go` (+test), `.env.example`, `Makefile` (`worker`, `dev` also runs the worker, `replay-data` if Task 2 used a release asset, `replay` = `make replay-up` (named replay services only) then `replay run` old and new and `replay diff`), `Dockerfile` (build and ship `/app/worker`), `internal/seed/seed.go` and `cmd/fmsctl/main.go` (Redis clearing after seed)

**Interfaces:**
- Consumes: everything above; `realtime.ParseTelemetry`, `realtime.ParseOps`, `realtime.ParseWorkerCommand`, `rollup.*`, `opsession.CloseEndedSim`, `opsession.CloseTimedOut`, `kpi.Computer`, `dispatch.NewWorker`, `seed.Load`.
- Produces:
  - Config (env, defaults as `W:config.ts`): `TELEMETRY_RETENTION_DAYS` (3), `TELEMETRY_SAVE_INTERVAL_S` (5), `WORKER_CONSUMER` (`worker-1`), `WORKER_LOCK_RETRY` (5s).
  - `type Clock interface { NowMs() int64; Every(d time.Duration, name string, fn func(ctx context.Context)) }`; `func NewWallClock() Clock`; `func NewManualClock(startMs int64, cmd io.Reader, reply io.Writer) Clock` (Task 13 protocol; callbacks run on the worker goroutine; ties in registration order).
  - `func AcquireLock(ctx context.Context, databaseURL string, retry time.Duration, log *slog.Logger) (lost <-chan struct{}, release func(), err error)`: dedicated `pgx.Conn`, `pg_try_advisory_lock(<const workerLockKey>)` in a loop (log `standby` once), a goroutine pings the connection and closes `lost` on failure; `run` cancels everything when `lost` closes and exits 1.
  - Stream loop (`W:main.ts:306-424`): `ensureGroups` (XGROUP CREATE `$` MKSTREAM, BUSYGROUP ignored), reader goroutine with `readID` `0` then `>`, `COUNT 2000 BLOCK 1000` on both streams, `parseEntries` (bad entries ACKed; sort by ts, ops before tlm at equal ts, stable), future drop (`siteClock + 15 min`), `Live = readID == ">" && total < 1000` (on the switch to live: one KPI tick and one rollup), apply, flush with retry (1, 2, 4 ... 30 s, forever while running), one `MULTI` with `SET worker:state` and XACK per stream in chunks of 1000, `XTRIM MINID ~ <last id>` per stream, progress log every 15 s and the `XLEN` warning, NOGROUP recreates groups and sets `readID = ">"`.
  - Clocks: `simNow = max(sim:clock simTime if valid else wall, proc.Now)`, `siteClock = max(simTime or 0, wall)`.
  - Timers in this registration order: 1 s units/live keys (runs when `Now != 0`), 5 s offline, 60 s sessions, 10 s dispatch evaluate, 10 s KPI, 5 min rollup (`rolling` guard, live only), 1 h retention (also once at start).
  - `schedule.go`: `LoadScheduleIntoProcess(ctx, db, rdb, notifySim bool) (shift.Schedule, error)` (`W:shift-schedule.ts`: load, truncate versions to ms and map `-infinity` to `shift.Origin` (Phase 4 TODO rule), SET `shift:schedule`, PUBLISH `cmd:sim {cmd:'shift_schedule'}`).
  - `siteprofile.go`: `cmd:worker` subscriber; the same `site_profile:job` writes and step sequence as `W:site-profile.ts`, with the TS seed child replaced by `seed.Load` of `db/fixtures/<profile>.sql.gz` (`now = simNow`) between the `master` and `history` steps; then flush and exit (Docker restarts the process). Step timing differs (one transaction), logged as an allow entry in Task 19.
  - Startup order of `W:main.ts:59-97`; shutdown: stop timers and loop, flush writer, close Redis and DB; no state save at shutdown.
  - `fmsctl seed`: after a successful load, delete `tlm:raw`, `evt:ops`, `sim:state`, `sim:clock`, `worker:state`, `shift:schedule` and every `live:*` key, then `INCR access:version` and `shift:schedule:version` (`packages/db/src/seed/run.ts:101-123`); Redis errors only warn (old behaviour); skipped when `REDIS_URL` is empty.

- [ ] **Step 1: Tests** (`runtime_test.go`, real Postgres and Redis, manual clock): `TestManualClockOrder` (timers 1 s, 5 s, 10 s registered in old order; `advance 10000` fires them in due order with ties by registration); `TestBadEntriesAcked` (Review Focus: not JSON, schema failure, `null` body via XTRIM, 6-digit fraction ts accepted, ts 16 min ahead dropped, unknown ops type: all ACKed, `pending 0`, good entries processed); `TestPendingReplayAfterCrash` (Review Focus: run a batch with a writer hook that cancels the context after the DB flush and before the MULTI; restart: the batch is re-read from `0`, unique tables unchanged, no second `cycle` event, idle alert duplicated like old, state equals a run without crash otherwise); `TestFlushRetryNoAck` (Review Focus: Postgres connection closed with `pg_terminate_backend` for the worker's pool during a flush; no XACK until a later flush succeeds; rows written once); `TestStandbyTakeover` (Review Focus: two `run` instances on one database; second logs standby and reads nothing; cancel the first after it read but before ACK; second takes the lock within `WORKER_LOCK_RETRY` and replays the pending entries with the same consumer name); `TestLockLostStops` (terminate the lock connection: `run` returns an error before its next batch); `TestSimNowFallback` (no `sim:clock`: wall clock; garbage `simTime`: wall clock; `proc.Now` ahead: `proc.Now`). `cmd/worker/main_test.go`: bad `--clock` value errors; `--clock manual` without fds 3/4 errors with a clear message. `cmd/fmsctl`/`internal/seed` test: seed clears the listed keys and increments both counters on `testenv.Redis`.
- [ ] **Step 2:** Run `go test -race ./internal/worker/ ./cmd/worker/ ./internal/seed/ ./cmd/fmsctl/`. Expected: FAIL. Implement. Expected: PASS. `make check` PASS.
- [ ] **Step 3: Smoke.** `make infra migrate seed`, start `go run ./cmd/worker`, start the old simulator image or the `perspective-fms-simulator` image pointed at the fms-be compose Redis (port 6390, never 6380) for 2 minutes. Expected: `live:snapshot` has every active unit, `unit_state_log` and `telemetry` grow, no error logs. Report the commands used.
- [ ] **Step 4:** Commit `feat(worker): stream loop, timers, advisory lock and cmd/worker`.

### Task 19: Replay parity gate

Depends on all tasks above. Done by the controller with fix agents per owning package.

**Files:**
- Modify: `parity/worker-allow.yaml`, `.github/workflows/ci.yml` (job `worker-replay`), packages that need fixes (each fix with its own regression test in the owning package)
- Create: `testdata/replay/golden/bka-2026-11-05-DS/` (old-side output of `cmd/replay run`, gzipped files; size rule of Task 2)

- [ ] **Step 1:** `make replay` for bka, full shift. Expected at the end: `0 diffs`. For each diff: name the owning package, write a failing test there that reproduces it, fix, rerun. Never widen `worker-allow.yaml` without a reason line and Abel's approval (DESIGN 9.3). A diff caused by an old-worker bug is copied, not fixed, and logged for QUESTIONS.
- [ ] **Step 2:** Same for wbn (2 h recording). Expected: `0 diffs`.
- [ ] **Step 3: Crash replay case.** Run the Go side with `--crash-after-flush <chunk n>` (harness kills the worker between flush and ACK once, restarts it) and diff against the clean Go run. Expected: only the documented differences (no repeated `cycle` event is expected, duplicated no-dedupe alerts are expected), each listed in the report.
- [ ] **Step 4:** Commit the old-side output as golden; CI job `worker-replay` runs `replay run --side new` for the first 2 hours of bka and `replay diff` against the golden (runs without the old repo). Expected: CI green.
- [ ] **Step 5:** Commit `test(worker): replay parity gate against the old worker`.

### Task 20: Docs and phase gate

Depends on all tasks. Done by the controller.

**Files:**
- Modify: `CLAUDE.md`, `README.md`, `docs/PLAN.md`, `docs/PROGRESS.md`, `docs/TODO.md`, `docs/QUESTIONS.md`

- [ ] **Step 1:** `CLAUDE.md`: worker rules (single goroutine, clock interface, names from `channels.go`, all Redis JSON through `jsjson`, struct order = TS literal order); new domain packages and what lives where; how to re-record (`tools/replay/record.sh`) and run `make replay`.
- [ ] **Step 2:** `README.md` (Indonesian): `make dev` now runs the worker; `make replay`; Node 24 needed only for recording and the old-worker side.
- [ ] **Step 3:** `docs/PROGRESS.md`: one report per task with the outputs they returned, the replay report summary, the River decision (not used in Phase 3, reason). `docs/TODO.md`: remove the three Phase 3 items done (Redis clearing, detectors and interpreter, replay `--now`); mark `GeofenceIndex.Load` concurrency as solved by the single worker goroutine; add what tasks deferred. `docs/QUESTIONS.md`: old-worker bugs copied, the open questions below. `docs/PLAN.md`: link this plan.
- [ ] **Step 4: Gate.** `make check` PASS; `go test -count=1 ./internal/detect/ ./internal/interp/ ./internal/jsjson/ ./internal/realtime/ ./internal/mining/ ./internal/siteconfig/` PASS (includes `TestReplayBka` and `TestSimCheck`); `make replay` 0 diffs for bka and wbn; CI green including `worker-replay`.
- [ ] **Step 5:** Commit `docs: phase 3 worker`.

---

## Phase gate

Phase 3 is done when the vector files `jsjson, channels, detectors, mining-worker, siteconfig, messages, interpreter` and the recorded bka (and wbn 2 h) interpreter replay pass on arm64 and amd64 (`TestSimCheck` reproduces the old `sim-check` numbers), `make replay` shows 0 diffs outside approved allow entries for bka and wbn, the crash replay shows only documented differences, `make check` and CI are green, and `docs/PROGRESS.md` holds the evidence.

## Open questions (Task 20 copies them into `docs/QUESTIONS.md`)

- Q-P3-1: the recording is 2026-11-05 DS (as decided), but the bka fixture history ends at its anchor (3 Dec), so the harness moves the recording forward by whole days to start after the anchor (Task 13). Alternative: record the day after the anchor directly. Suggestion: keep the shift (one recording serves the interpreter vectors, sim-check and the worker replay).
- Q-P3-2: the old checkout is on `feat/wbn-adt-exc-only`. Recorder, old-worker runner and vector scripts refuse to run unless `packages/{shared,domain,db}` and `pnpm-lock.yaml` equal `dev`. Abel to switch the old checkout to `dev` before Wave 1, or name another ref.
- Q-P3-3: the site profile switch in Go loads the fixture instead of running the TS history generator (DESIGN 12a); the progress steps are the same but `master`/`history` pass in one transaction. Fine for the demo? Needs Abel.
- Q-P3-4: alerts without a dedupe key (idle, fuel tamper, geofence violation, hm_missing) are duplicated when a batch is replayed after a crash. Copied from the old worker; fix after parity on Abel's decision.
- Q-P3-5: wbn is recorded for 2 hours only (size). Full shift for wbn needed before PoC?
