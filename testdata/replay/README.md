# Replay recordings (format v1)

Written by `tools/replay/record.sh <path-to-perspective-fms> <bka|wbn> [--date D] [--shift DS|NS] [--hours N] [ref]`.
The old TypeScript simulator and `TelemetryInterpreter` (ref `dev`) are the oracle. Never edit these files by hand.

Each recording is two files, `<profile>-<date>-<shift>[-<N>h].{stream,interp}.ndjson.gz`, made with
`gzip -9 -n`, one JSON object per line. Everything runs in memory with `SimEngine` seed 42, `emitIntervalS` 2,
random events and random weather off, `engine.advance(60)` per tick (the `apps/simulator/src/check.ts` loop).
Files over 25 MB are not committed: they live in the GitHub release `replay-2026-12-03`, with a committed
`<file>.sha256` (`shasum -a 256 -c` from this directory). Since the 8 Dec re-record from `dev@09a6923` only
`bka-2026-11-05-DS.interp.ndjson.gz` (27.9 MB) is over the limit; the bka stream and both wbn files are committed.
Status: release published 11 Dec 2026 (prerelease, asset `bka-2026-11-05-DS.interp.ndjson.gz`, SHA-256 checked); `make replay-data` downloads it.
Once published: `gh release download replay-2026-12-03 -R perspective-team/fms-be -D testdata/replay`.
The hash covers the gzip bytes, and Apple and GNU gzip can compress differently, so a re-record on Linux may fail
the check even with identical content.
Used by `internal/interp/replay_test.go` (interp file) and `cmd/replay` (stream file); `cmd/replay run` needs
`make replay-up` first (two replay Redis servers on 127.0.0.1:6391 and :6392).
The CI golden `golden/bka-2026-11-05-DS` was last made 26 Dec 2026 from the old worker at `2258cc9e` (run by hand with
`--old <clone at 2258cc9e> --ref 2258cc9e`, because `make replay-golden` passes neither flag), after the bka fixture was
reseeded at `2258cc9e`: the replay day shift comes from the fixture header, so a reseeded fixture moves every timestamp
and the golden must be made again. Old at `2258cc9e` against Go: 20 tables, 8 event types, 0 diff.

## Stream file

What the simulator publishes, in publish order.

1. Line 1: `{"k":"meta","v":1,"profile","date","shift","seed":42,"emitIntervalS":2,"tickS":60,"hours":<n|null>,"randomEvents":false,"source":"dev@<sha12>","node":"<version>"}`.
   `hours` is null for a full shift.
2. Then per tick (60 s of sim time), in `publisher.ts` flush order:
   - `{"k":"ops","d":"<JSON.stringify(OpsEvent)>"}` for every ops event of the tick, in emit order;
   - `{"k":"tlm","d":"<JSON.stringify(TelemetryV1)>"}` for every telemetry message of the tick, in emit order
     (not sorted by `ts`);
   - `{"k":"clock","simTime":"<ISO ms Z>","speed":1,"paused":false,"weather":"<engine weather>"}`, the
     `sim:clock` hash fields after the tick.

`d` is the exact stream entry body (field `d` of `tlm:raw` / `evt:ops`), as a string, so bytes are kept.

## Interp file

What `TelemetryInterpreter.process` returned for each sample.

1. Line 1, the interpreter inputs (exactly what `interpreterFromWorld(world)` used):
   `{"k":"world","geofences":[GeofenceInput...],"roads":[...],"dumpPoints":[[id,{x,y}]...],"signs":[SpeedSign...],"rules":InterpreterRules,"isPaired":false}`.
   - `geofences`: `geofenceInputsFromFiles()` (with `props`), in index order; no destination boxes.
   - `roads`: the `prepareRoads` input `{id, road, speedLimitKmh, widthM|null, coordinates}`.
   - `dumpPoints`: map entries in insertion order (dumping geofence id to its node point, local XY metres).
   - `rules`: `DEFAULT_INTERPRETER_RULES`.
2. One line per sample, in the order `check.ts` fed the interpreter: per tick, the tick's telemetry stably
   sorted with `a.ts.localeCompare(b.ts)`. Replay in file order; do not re-sort.
   `{"k":"s","i":<n>,"meta":UnitMeta,"out":<Interpretation>|null}`
   - `i`: 0-based index of that telemetry among the stream file's `tlm` lines (whole file).
   - `meta`: the `UnitMeta` passed to `process` (`targets` absent when undefined).
   - `out`: null when `process` returned null (late or duplicate `ts`). Otherwise the `Interpretation` in its
     TS key order without `xy`; `entered` and `zones` are geofence id arrays, `exited` items are
     `{id, enteredAt, exitedAt, maxSpeedKmh}`. Other fields (`cycle`, `cycleClose`, `leftLoaded`,
     `overspeed`, `idle`, `fuel`, ...) are the TS objects as is.
3. Last line, the `check.ts` aggregates:
   `{"k":"check","samples","fleets":[{"id","rit","payload","medianTotalS","medianQueueS","medianLoadS","trucks":[unitId...]}...],"overspeed","idle","suspect":{reason:n},"restricted":{"<name> (<unit>)":n},"ops":{type:n},"fuelByUnit":[[unitId,litres]...]}`.
   `fleets` and `fuelByUnit` keep the TS Map insertion order. Medians are `check.ts` medians (sorted ascending,
   element `floor(n/2)`). `payload` and `fuelByUnit` are float sums in sample order.

## Numbers

Encoded like `tools/vectors/export.ts`: `NaN`, `Infinity`, `-Infinity` and `-0` are the strings `"NaN"`,
`"Infinity"`, `"-Infinity"`, `"-0"`; every other number is the JS `JSON.stringify` output. Times inside
`out` are epoch ms numbers.
