/**
 * Shift recorder (format v1, see testdata/replay/README.md). This is the loop of the old
 * apps/simulator/src/check.ts (same SimEngine options, advance(60), same UnitMeta for interp.process),
 * with sinks that also write the stream and interpreter lines, then a `check` trailer.
 *
 * Run only through tools/replay/record.sh: it copies this file into apps/simulator/src of a
 * `git archive` extract of the old repo, so the relative and @fms/* imports below resolve there.
 *
 * Args: --date=YYYY-MM-DD --shift=DS|NS [--hours=N] --out=<dir> --source=<ref@sha12>
 * Writes <out>/stream.ndjson and <out>/interp.ndjson (record.sh gzips them) and prints the
 * check.ts table, computed from the trailer, to stdout.
 */
import { closeSync, openSync, writeSync } from 'node:fs'
import { join } from 'node:path'
import { applySiteProfile } from '@fms/db'
import { DEFAULT_INTERPRETER_RULES, shiftByDate, type XY } from '@fms/domain'
import { type OpsEvent, resolveSiteProfileId, type TelemetryV1, type UnitStatus } from '@fms/shared'
import { loadRootEnv } from '@fms/shared/config'
import { siteFiles } from '@fms/shared/master'
import { SimEngine } from './engine'
import { interpreterFromWorld } from './interpreter-factory'
import { geofenceInputsFromFiles, loadWorld } from './world'

loadRootEnv()
const profile = resolveSiteProfileId(process.env.SITE_PROFILE, null)
applySiteProfile(profile)
const arg = (k: string) => process.argv.find((a) => a.startsWith(`--${k}=`))?.split('=')[1]
const out = arg('out')
const source = arg('source')
if (!out || !source) throw new Error('need --out and --source; run tools/replay/record.sh')
const date = arg('date') ?? '2026-11-05'
const shiftCode = (arg('shift') as 'DS' | 'NS') ?? 'DS'
const hours = arg('hours') === undefined ? null : Number(arg('hours'))
if (hours !== null && !(hours > 0)) throw new Error(`--hours must be > 0, got ${arg('hours')}`)
const SEED = Number(process.env.SIM_SEED ?? 42)

// encode: same as tools/vectors/export.ts (that file runs its own main on import, so it is copied).
function encode(v: unknown): unknown {
  if (typeof v === 'number') {
    if (Number.isNaN(v)) return 'NaN'
    if (v === Infinity) return 'Infinity'
    if (v === -Infinity) return '-Infinity'
    if (Object.is(v, -0)) return '-0'
    return v
  }
  if (v instanceof Date) return v.toISOString()
  if (v instanceof Map) return [...v].map(([k, x]) => [encode(k), encode(x)])
  if (v instanceof Set) return [...v].map(encode)
  if (Array.isArray(v)) return v.map(encode)
  if (v !== null && typeof v === 'object') {
    return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, encode(x)]))
  }
  return v
}

class Lines {
  private readonly fd: number
  private buf: string[] = []
  constructor(path: string) {
    this.fd = openSync(path, 'w')
  }
  add(obj: unknown) {
    this.buf.push(JSON.stringify(obj))
    if (this.buf.length >= 5000) this.flush()
  }
  flush() {
    if (this.buf.length) writeSync(this.fd, `${this.buf.join('\n')}\n`)
    this.buf = []
  }
  close() {
    this.flush()
    closeSync(this.fd)
  }
}

const world = loadWorld()
const shift = shiftByDate(date, shiftCode)
// the interpreter check.ts uses (no --paired); the world line below rebuilds its inputs the same way
const interp = interpreterFromWorld(world)
type Feature = { properties: Record<string, unknown>; geometry: { coordinates: number[][] } }
const roads = (siteFiles.roadNetwork().features as Feature[]).map((f) => ({
  id: f.properties.id as string,
  road: f.properties.road as string,
  speedLimitKmh: f.properties.speed_limit_kmh as number,
  widthM: (f.properties.width_m as number) ?? null,
  coordinates: f.geometry.coordinates,
}))
const dumpPoints: [string, XY][] = []
for (const g of world.geofences.all()) {
  if (g.type === 'dumping' && g.nodeId) dumpPoints.push([g.id, world.nodePt(g.nodeId)])
}

const stream = new Lines(join(out, 'stream.ndjson'))
const interpOut = new Lines(join(out, 'interp.ndjson'))
stream.add({
  k: 'meta',
  v: 1,
  profile,
  date,
  shift: shiftCode,
  seed: SEED,
  emitIntervalS: 2,
  tickS: 60,
  hours,
  randomEvents: false,
  source,
  node: process.version,
})
interpOut.add(
  encode({
    k: 'world',
    geofences: geofenceInputsFromFiles(),
    roads,
    dumpPoints,
    signs: world.speedSigns,
    rules: DEFAULT_INTERPRETER_RULES,
    isPaired: false,
  }),
)

const fleetById = new Map(world.fleets.map((f) => [f.id, f]))
const unitCls = new Map(world.units.map((u) => [u.id, u.class]))
type FleetAgg = { rit: number; payload: number; total: number[]; queue: number[]; load: number[]; trucks: Set<string> }
const agg = new Map<string, FleetAgg>()
const suspect: Record<string, number> = {}
let overspeed = 0
const restricted: Record<string, number> = {}
let idle = 0
const ops: Record<string, number> = {}
const opStatus = new Map<string, UnitStatus>()
const buffer: TelemetryV1[] = []
const opsBuffer: OpsEvent[] = []
const fuelByUnit = new Map<string, number>()

const engine = new SimEngine(
  world,
  {
    telemetry: (m) => buffer.push(m),
    ops: (e: OpsEvent) => {
      opsBuffer.push(e)
      ops[e.type] = (ops[e.type] ?? 0) + 1
      if (e.type === 'status_set') opStatus.set(e.unitId, e.status)
      if (e.type === 'breakdown_reported') opStatus.set(e.unitId, 'breakdown')
    },
  },
  { seed: SEED, emitIntervalS: 2, randomEvents: false, randomWeather: false },
  shift.start.getTime(),
)

const totalS = (shift.end.getTime() - shift.start.getTime()) / 1000
const stopS = hours === null ? totalS : Math.min(totalS, hours * 3600)
let samples = 0
let tlmIndex = 0
for (let s = 0; s < stopS; s += 60) {
  engine.advance(60)
  // publish order (publisher.ts flush): ops first, then telemetry, both in emit order, then the clock
  for (const e of opsBuffer) stream.add({ k: 'ops', d: JSON.stringify(e) })
  for (const m of buffer) stream.add({ k: 'tlm', d: JSON.stringify(m) })
  stream.add({
    k: 'clock',
    simTime: new Date(engine.simTime).toISOString(),
    speed: 1,
    paused: false,
    weather: engine.weather,
  })
  opsBuffer.length = 0
  // same comparator as check.ts on the same emit order (Array.prototype.sort is stable)
  const order = buffer.map((m, j) => ({ m, i: tlmIndex + j }))
  tlmIndex += buffer.length
  order.sort((a, b) => a.m.ts.localeCompare(b.m.ts))
  for (const { m, i } of order) {
    samples++
    const u = engine.units.get(m.unitId)
    const f = u?.fleetId ? fleetById.get(u.fleetId) : undefined
    const meta = {
      id: m.unitId,
      cls: unitCls.get(m.unitId) ?? 'dump_truck',
      fleetId: u?.fleetId ?? null,
      opStatus: opStatus.get(m.unitId) ?? 'operating',
      targets: f ? { loadGeofenceId: f.loadGeofenceId, dumpGeofenceId: f.dumpGeofenceId } : undefined,
    }
    const r = interp.process(m, meta)
    interpOut.add({
      k: 's',
      i,
      meta: encode(meta),
      out: r
        ? encode({
            ts: r.ts,
            stepM: r.stepM,
            entered: r.entered.map((g) => g.id),
            exited: r.exited.map((x) => ({
              id: x.geofence.id,
              enteredAt: x.enteredAt,
              exitedAt: x.exitedAt,
              maxSpeedKmh: x.maxSpeedKmh,
            })),
            zones: r.zones.map((g) => g.id),
            activity: r.activity,
            autoStatus: r.autoStatus,
            loaded: r.loaded,
            limitKmh: r.limitKmh,
            limitRef: r.limitRef,
            roadId: r.roadId,
            cycle: r.cycle,
            cycleClose: r.cycleClose,
            leftLoaded: r.leftLoaded,
            overspeed: r.overspeed,
            overspeedActive: r.overspeedActive,
            idle: r.idle,
            fuel: r.fuel,
          })
        : null,
    })
    // from here on: check.ts aggregation, unchanged
    if (!r) continue
    for (const g of r.entered)
      if (g.type === 'restricted') {
        const k = `${g.name} (${m.unitId})`
        restricted[k] = (restricted[k] ?? 0) + 1
      }
    if (r.fuel) fuelByUnit.set(m.unitId, (fuelByUnit.get(m.unitId) ?? 0) + r.fuel.usedL)
    if (r.overspeed) overspeed++
    if (r.idle?.kind === 'idle_start') idle++
    if (r.leftLoaded) suspect.left_dump_loaded = (suspect.left_dump_loaded ?? 0) + 1
    if (r.cycle) {
      if (r.cycle.status !== 'valid') {
        suspect[r.cycle.suspectReason ?? '?'] = (suspect[r.cycle.suspectReason ?? '?'] ?? 0) + 1
        continue
      }
      const fid = u?.fleetId ?? '?'
      const a = agg.get(fid) ?? { rit: 0, payload: 0, total: [], queue: [], load: [], trucks: new Set() }
      a.rit++
      a.payload += r.cycle.measuredPayload ?? 0
      if (r.cycle.queueLoadS != null) a.queue.push(r.cycle.queueLoadS)
      if (r.cycle.loadS != null) a.load.push(r.cycle.loadS)
      a.trucks.add(m.unitId)
      agg.set(fid, a)
    }
    if (r.cycleClose) {
      const fid = u?.fleetId ?? '?'
      agg.get(fid)?.total.push(r.cycleClose.totalS)
    }
  }
  buffer.length = 0
}

/** check.ts `avg`: the upper median. */
const median = (xs: number[]) => {
  if (!xs.length) return 0
  const s = [...xs].sort((a, b) => a - b)
  return s[Math.floor(s.length / 2)] as number
}
type CheckFleet = {
  id: string
  rit: number
  payload: number
  medianTotalS: number
  medianQueueS: number
  medianLoadS: number
  trucks: string[]
}
const check = {
  k: 'check' as const,
  samples,
  fleets: [...agg].map(
    ([id, a]): CheckFleet => ({
      id,
      rit: a.rit,
      payload: a.payload,
      medianTotalS: median(a.total),
      medianQueueS: median(a.queue),
      medianLoadS: median(a.load),
      trucks: [...a.trucks],
    }),
  ),
  overspeed,
  idle,
  suspect,
  restricted,
  ops,
  fuelByUnit: [...fuelByUnit],
}
interpOut.add(encode(check))
stream.close()
interpOut.close()

// The check.ts table, computed only from the trailer, so a diff with check.ts proves the trailer.
const fleetAgg = new Map(check.fleets.map((f) => [f.id, f]))
const fuel = new Map(check.fuelByUnit)
const pct = (a: number, b: number) => (b ? ((a - b) / b) * 100 : 0)
const fmt = (n: number, d = 1) => n.toFixed(d).padStart(7)
const verdict = (dev: number) => {
  const ok = Math.abs(dev) <= 10
  return `${dev >= 0 ? '+' : ''}${dev.toFixed(0)}%${ok ? '' : ' !'}`
}
console.info(`\nsim:check ${shift.shiftDate} ${shift.code}: ${samples} sampel\n`)
console.info('Fleet  Truk  Rit/truk (kal)        CT mnt (kal)          Antri mnt (kal)  Produksi/shift (kal)')
for (const f of world.fleets) {
  const a = fleetAgg.get(f.id)
  const c = f.calibration
  if (!a || c.trucks === 0) {
    console.info(`${f.id.padEnd(6)} ${String(c.trucks).padStart(4)}  (tidak aktif)`)
    continue
  }
  const trucks = c.trucks
  const ritPer = a.rit / trucks
  const ct = a.medianTotalS / 60
  const ctCal = c.cycle_time_min_no_queue + (c.queue_min_per_cycle_est as number)
  const q = a.medianQueueS / 60
  const perShift = (c.per_shift_est as number) ?? 0
  console.info(
    `${f.id.padEnd(6)} ${String(trucks).padStart(4)} ${fmt(ritPer)} (${fmt(c.ritase_per_truck_per_shift as number)}) ${verdict(pct(ritPer, c.ritase_per_truck_per_shift as number)).padEnd(6)}` +
      ` ${fmt(ct)} (${fmt(ctCal)}) ${verdict(pct(ct, ctCal)).padEnd(6)}` +
      ` ${fmt(q)} (${fmt(c.queue_min_per_cycle_est as number)})` +
      ` ${fmt(a.payload, 0)} (${fmt(perShift, 0)}) ${verdict(pct(a.payload, perShift))}`,
  )
}
const sumPayload = (material: string) =>
  check.fleets
    .filter((a) => world.fleets.find((f) => f.id === a.id)?.material === material)
    .reduce((s, a) => s + a.payload, 0)
for (const f of world.fleets) {
  const a = fleetAgg.get(f.id)
  if (!a) continue
  const liter = [...a.trucks, f.loaderId].reduce((s, id) => s + (fuel.get(id) ?? 0), 0)
  const cal = (f.calibration as { fuel_ratio_est?: number | null }).fuel_ratio_est
  console.info(`Fuel ratio ${f.id}: ${(liter / a.payload).toFixed(2)} (kal ${cal ?? '-'})`)
}
console.info(
  `\nTotal OB ${sumPayload('OB').toFixed(0)} BCM (target spec ~11.600), batubara ${sumPayload('COAL').toFixed(0)} ton (~1.980)`,
)
console.info(`Overspeed ${overspeed} (target 2 sampai 6), idle ${idle}, suspect ${JSON.stringify(suspect)}`)
console.info(`Masuk area terlarang: ${JSON.stringify(restricted)}`)
console.info(`Event ops: ${JSON.stringify(ops)}`)
