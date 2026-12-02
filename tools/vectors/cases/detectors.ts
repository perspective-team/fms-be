// Detectors: OverspeedDetector, IdleDetector, CycleTracker (packages/domain/src/detectors.ts).
// Every case is a sequence: the input is the rules plus the samples, the output is what each step
// returned plus the detector state the worker reads after it. "test ..." cases replay the old
// detectors.test.ts; "gen ..." cases are seeded random walks.
import type { Ctx } from '../export.ts';

type Any = Record<string, unknown>;
type Cls = new (rules?: unknown) => Any;
type Rng = () => number;

const T0 = Date.parse('2026-11-05T02:00:00Z');
const s = (sec: number): number => T0 + sec * 1000;
const pick = <T>(r: Rng, xs: T[]): T => xs[Math.floor(r() * xs.length)] as T;
const round1 = (x: number): number => Math.round(x * 10) / 10;

// Zones are a fixture; cycle samples name them by key so the vector file stays small.
const ZONES: Record<string, Any> = {
  LZ: { id: 'GF-LZ-02', materialCode: 'OB', loaderUnitId: 'EX-02' },
  OTHER: { id: 'GF-LZ-01', materialCode: 'OB', loaderUnitId: 'EX-01' },
  LZ_NOLOADER: { id: 'GF-LZ-03', materialCode: null, loaderUnitId: null },
  LZ_PF: { id: 'GF-LZ-06', materialCode: 'OB', loaderUnitId: 'EX-06', paired: false, target: false },
  DZ: { id: 'GF-DZ-B1', materialCode: 'OB' },
  DZ_NOMAT: { id: 'GF-DZ-C1', materialCode: null },
  WF: { id: 'GF-LZ-02', materialCode: 'OB', loaderUnitId: 'EX-02', paired: true, target: true },
  WF_OTHER: { id: 'GF-LZ-01', materialCode: 'OB', loaderUnitId: 'EX-02', paired: true, target: false },
  WF_U: { id: 'GF-LZ-04', materialCode: 'COAL', loaderUnitId: 'EX-04', paired: true },
  WP: { id: 'GF-DZ-B1', materialCode: 'OB', paired: true, target: true },
  WP_OTHER: { id: 'GF-DZ-T1', materialCode: 'OB', paired: true, target: false },
  WP_U: { id: 'GF-DZ-C2', materialCode: null, paired: true },
};
const LOADS = ['LZ', 'OTHER', 'LZ_NOLOADER', 'LZ_PF', 'WF', 'WF_OTHER', 'WF_U'];
const DUMPS = ['DZ', 'DZ_NOMAT', 'WP', 'WP_OTHER', 'WP_U'];
const LOAD_QUEUES = ['WF', 'WF_OTHER', 'WF_U'];
const DUMP_QUEUES = ['WP', 'WP_OTHER', 'WP_U'];

// Cycle sample as stored in the vector: zone keys instead of objects, false/null fields left out.
type CIn = {
  ts: number;
  speedKmh: number;
  stepM: number;
  loadZone?: string;
  dumpZone?: string;
  loadQueueZone?: string;
  dumpQueueZone?: string;
  atLoader?: boolean;
  atDumpPoint?: boolean;
  payload?: number;
  offDuty?: boolean;
};

function sample(c: CIn): Any {
  const z = (k: string | undefined): Any | null => (k === undefined ? null : (ZONES[k] as Any));
  const out: Any = {
    ts: c.ts,
    speedKmh: c.speedKmh,
    stepM: c.stepM,
    loadZone: z(c.loadZone),
    dumpZone: z(c.dumpZone),
    atLoader: c.atLoader ?? false,
    atDumpPoint: c.atDumpPoint ?? false,
    payload: c.payload ?? null,
  };
  // the old tests leave these undefined; the interpreter passes null or a zone
  if (c.loadQueueZone !== undefined) out.loadQueueZone = z(c.loadQueueZone);
  if (c.dumpQueueZone !== undefined) out.dumpQueueZone = z(c.dumpQueueZone);
  if (c.offDuty !== undefined) out.offDuty = c.offDuty;
  return out;
}

// Builder like the old tests' step(n, patch): one sample per 2 s, base = moving empty.
type Patch = Omit<Partial<CIn>, 'ts'>;
function builder(t0 = 0) {
  const list: CIn[] = [];
  let t = t0;
  return {
    list,
    now: () => t,
    step(n: number, patch: Patch) {
      for (let i = 0; i < n; i += 2) {
        list.push({ speedKmh: 30, stepM: 16, ...patch, ts: s(t) });
        t += 2;
      }
    },
    one(ts: number, patch: Patch) {
      list.push({ speedKmh: 30, stepM: 16, ...patch, ts });
    },
  };
}

export async function build(ctx: Ctx): Promise<void> {
  const d = await ctx.domain('detectors.ts');
  const Overspeed = d.OverspeedDetector as Cls;
  const Idle = d.IdleDetector as Cls;
  const Cycle = d.CycleTracker as Cls;
  // Case names must be unique across the file, so each one is prefixed with its function.
  const caseOf = (fn: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(fn, `${fn}: ${name}`, input, thunk);
  ctx.fixture('zones', ZONES);
  ctx.fixture('DEFAULT_CYCLE_RULES', d.DEFAULT_CYCLE_RULES);

  // ---------------------------------------------------------------- overspeed
  type OsOp = { update: Any } | { close: number };
  const osCase = (name: string, rules: Any | null, ops: OsOp[]): void =>
    caseOf('overspeed', name, { rules, ops }, () => {
      const det = new Overspeed(rules ?? undefined);
      const update = det.update as (x: Any) => unknown;
      const close = det.close as (x: number) => unknown;
      return ops.map((op) => {
        const ret = 'close' in op ? close.call(det, op.close) : update.call(det, op.update);
        return { ret, active: det.active };
      });
    });
  const sp = (ts: number, speedKmh: number, limitKmh: number, limitRef: string | null, lon = 0, lat = 0): OsOp => ({
    update: { ts, speedKmh, limitKmh, limitRef, lon, lat },
  });

  {
    const ops: OsOp[] = [];
    for (let t = 0; t <= 20; t += 1) {
      const speed = t >= 4 && t <= 13 ? (t === 8 ? 52 : 49) : 36;
      ops.push(sp(s(t), speed, 40, 'E08', 116.85, -0.62));
    }
    osCase('test SCN-02 52 km/jam 9 detik batas 40', null, ops);
  }
  {
    const ops: OsOp[] = [];
    for (let t = 0; t < 30; t++) ops.push(sp(s(t), t < 3 ? 50 : 42, 40, null));
    osCase('test di bawah toleransi atau terlalu singkat', null, ops);
  }
  osCase('gen close tanpa event', null, [{ close: s(0) }, sp(s(1), 10, 40, null), { close: s(2) }]);
  osCase('gen close paksa lebih awal dari last', null, [
    sp(s(0), 60, 40, 'A'),
    sp(s(6), 61, 40, 'A'),
    { close: s(3) },
  ]);
  osCase('gen setengah detik dibulatkan', null, [
    sp(s(0), 60, 40, 'A'),
    sp(s(4.5), 60, 40, 'A'),
    sp(s(5), 30, 40, 'A'),
    sp(s(10), 60, 40, null),
    sp(s(14.499), 60, 40, null),
    sp(s(15), 30, 40, null),
  ]);
  osCase('gen puncak ganti batas dan ref', { tolerance_kmh: 0, min_duration_s: 0, severity: { minor_max_over_kmh: 5, major_max_over_kmh: 15 } }, [
    sp(s(0), 45, 40, 'A', 1, 2),
    sp(s(1), 80, 60, 'B', 3, 4),
    sp(s(2), 80, 30, 'C', 5, 6),
    sp(s(3), 70, 30, 'C', 7, 8),
    sp(s(4), 10, 30, 'C'),
  ]);
  osCase('gen NaN dan Infinity', { tolerance_kmh: 3, min_duration_s: 0, severity: { minor_max_over_kmh: 10, major_max_over_kmh: 20 } }, [
    sp(s(0), 60, 40, 'A'),
    sp(s(1), Number.NaN, 40, 'A'),
    sp(s(2), Infinity, 40, 'A'),
    sp(s(3), 50, 40, 'A'),
    sp(s(4), 50, Number.NaN, 'A'),
    sp(s(5), 50, -Infinity, 'A'),
    sp(s(6), -0, 40, 'A'),
    { close: s(7) },
  ]);
  {
    const r = ctx.rng(41);
    for (let i = 0; i < 300; i++) {
      const rules =
        r() < 0.3
          ? null
          : {
              tolerance_kmh: pick(r, [0, 3, 5]),
              min_duration_s: pick(r, [0, 3, 5, 10]),
              severity: { minor_max_over_kmh: pick(r, [5, 10]), major_max_over_kmh: pick(r, [15, 20]) },
            };
      let limit = pick(r, [20, 30, 40, 60]);
      let ref = pick(r, ['E08', 'Z-01', null]);
      let ts = T0 + Math.floor(r() * 1000);
      const ops: OsOp[] = [];
      const n = 12 + Math.floor(r() * 30);
      for (let k = 0; k < n; k++) {
        if (r() < 0.07) {
          ops.push({ close: ts + pick(r, [-3000, 0, 2500]) });
          continue;
        }
        ts += pick(r, [1000, 1000, 500, 2000, 1234, 0]);
        if (r() < 0.1) limit = pick(r, [20, 30, 40, 60]);
        if (r() < 0.1) ref = pick(r, ['E08', 'Z-01', null]);
        const x = r();
        const speed = x < 0.01 ? Number.NaN : x < 0.015 ? Infinity : round1(limit + r() * 24 - 8);
        ops.push(sp(ts, speed, limit, ref, round1(116.8 + r()), round1(-0.6 - r())));
      }
      osCase(`gen acak ${i}`, rules, ops);
    }
  }

  // --------------------------------------------------------------------- idle
  const idleCase = (name: string, rules: Any | null, samples: Any[]): void =>
    caseOf('idle', name, { rules, samples }, () => {
      const det = new Idle(rules ?? undefined);
      const update = det.update as (x: Any) => unknown;
      return samples.map((x) => ({ ret: update.call(det, x), idleSince: det.idleSince }));
    });
  {
    const list: Any[] = [];
    for (let t = 0; t <= 600; t += 10)
      list.push({ ts: s(t), speedKmh: t > 420 ? 20 : 0, ignition: true, excluded: false });
    idleCase('test mulai 5 menit selesai saat jalan', null, list);
  }
  {
    const list: Any[] = [];
    for (let t = 0; t <= 900; t += 10) list.push({ ts: s(t), speedKmh: 0, ignition: true, excluded: true });
    idleCase('test di area kerja tidak idle', null, list);
  }
  idleCase('gen batas pas dan NaN', { min_minutes: 1, max_speed_kmh: 1 }, [
    { ts: s(0), speedKmh: 0.99, ignition: true, excluded: false },
    { ts: s(60), speedKmh: 0, ignition: true, excluded: false },
    { ts: s(61), speedKmh: 1, ignition: true, excluded: false },
    { ts: s(62), speedKmh: 0, ignition: true, excluded: false },
    { ts: s(100), speedKmh: Number.NaN, ignition: true, excluded: false },
    { ts: s(101), speedKmh: -Infinity, ignition: true, excluded: false },
    { ts: s(162), speedKmh: 0, ignition: true, excluded: false },
    { ts: s(163), speedKmh: 0, ignition: false, excluded: false },
  ]);
  {
    const r = ctx.rng(42);
    for (let i = 0; i < 300; i++) {
      const rules = r() < 0.3 ? null : { min_minutes: pick(r, [0.5, 1, 2]), max_speed_kmh: pick(r, [0.5, 1, 3]) };
      const gap = pick(r, [10000, 2000, 30000, 1500, 60000]);
      let ts = T0 + Math.floor(r() * 1000);
      const list: Any[] = [];
      const n = 15 + Math.floor(r() * 35);
      while (list.length < n) {
        const mode = pick(r, ['idle', 'idle', 'move', 'off', 'excluded']);
        const run = 1 + Math.floor(r() * 25);
        for (let k = 0; k < run && list.length < n; k++) {
          ts += r() < 0.05 ? 0 : gap;
          const x = r();
          const speed =
            x < 0.01 ? Number.NaN : mode === 'move' ? pick(r, [5, 20, 1, 3]) : pick(r, [0, 0, 0.4, 0.99, 0.5]);
          list.push({ ts, speedKmh: speed, ignition: mode !== 'off', excluded: mode === 'excluded' });
        }
      }
      idleCase(`gen acak ${i}`, rules, list);
    }
  }

  // -------------------------------------------------------------------- cycle
  const run = (tr: Any, list: CIn[]): unknown[] => {
    const update = tr.update as (x: Any) => unknown;
    return list.map((c) => [update.call(tr, sample(c)), tr.activity, tr.loaded]);
  };
  const snap = (tr: Any): unknown => (tr.snapshot as () => unknown).call(tr);
  const cycleCase = (name: string, rules: Any | null, samples: CIn[], restore: Any | null = null): void =>
    caseOf('cycle', name, { rules, restore, samples }, () => {
      const tr = new Cycle(rules ?? undefined);
      if (restore) (tr.restore as (x: Any) => void).call(tr, restore);
      const steps = run(tr, samples);
      return { steps, snapshot: snap(tr) };
    });
  // Snapshot after `at` samples, JSON round trip, restore into a fresh tracker, continue.
  const restoreCase = (name: string, rules: Any | null, samples: CIn[], at: number): void =>
    caseOf('cycleRestore', name, { rules, at, samples }, () => {
      const whole = new Cycle(rules ?? undefined);
      const steps = run(whole, samples);
      const first = new Cycle(rules ?? undefined);
      const a = run(first, samples.slice(0, at));
      const mid = JSON.parse(JSON.stringify(snap(first))) as Any;
      const second = new Cycle(rules ?? undefined);
      (second.restore as (x: Any) => void).call(second, mid);
      const b = run(second, samples.slice(at));
      if (JSON.stringify([...a, ...b]) !== JSON.stringify(steps)) throw new Error('restore changed the outputs');
      if (JSON.stringify(snap(second)) !== JSON.stringify(snap(whole))) throw new Error('restore changed the state');
      return { mid, steps, snapshot: snap(whole) };
    });

  // old test: runCycle (antri 120, muat 170, angkut 500, buang 60, kembali 400)
  const runCycle = (b: ReturnType<typeof builder>): void => {
    b.step(120, { loadZone: 'LZ', speedKmh: 0, stepM: 0 });
    b.step(170, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    b.step(500, { speedKmh: 25, stepM: 14, payload: 41.2 });
    b.step(60, { dumpZone: 'DZ', speedKmh: 0, stepM: 0, atDumpPoint: true });
    b.step(400, { speedKmh: 35, stepM: 19 });
  };
  {
    const b = builder();
    runCycle(b);
    b.one(s(b.now()), { loadZone: 'LZ', speedKmh: 0, stepM: 0 });
    cycleCase('test ritase valid lalu ditutup', null, b.list);
  }
  {
    const b = builder();
    b.one(s(0), { loadZone: 'LZ', speedKmh: 0, stepM: 0 });
    b.one(s(2), { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    cycleCase('test aktivitas mengikuti fase', null, b.list);
  }
  {
    const b = builder();
    b.step(60, { dumpZone: 'DZ', speedKmh: 0, stepM: 0, atDumpPoint: true });
    b.one(s(62), {});
    cycleCase('test buang tanpa muat', null, b.list);
  }
  {
    const b = builder();
    runCycle(b);
    const c = builder(2000);
    c.step(200, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    c.one(s(2202), {});
    const e = builder(2204);
    e.step(56, { loadZone: 'OTHER', speedKmh: 20, stepM: 11 });
    e.one(s(2262), {});
    cycleCase('test bermuatan lewat area muat lain', null, [...b.list, ...c.list, ...e.list]);
  }
  {
    const b = builder();
    b.step(200, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    b.one(s(200), {});
    const c = builder(202);
    c.step(18, { dumpZone: 'DZ' });
    c.one(s(220), {});
    const e = builder(222);
    e.step(10, { dumpZone: 'DZ', speedKmh: 0, stepM: 0, atDumpPoint: true });
    e.one(s(232), {});
    cycleCase('test C-2 jalur lama', null, [...b.list, ...c.list, ...e.list]);
  }
  {
    const b = builder();
    b.step(30, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    b.one(s(32), {});
    cycleCase('test dwell muat terlalu singkat', null, b.list);
  }
  {
    const b = builder();
    b.step(200, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    b.one(s(202), {});
    restoreCase('test snapshot dan restore', null, b.list, b.list.length);
  }

  // 2 kotak
  const fullLoop = (b: ReturnType<typeof builder>): void => {
    b.step(90, { loadQueueZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(150, { loadZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(10, { loadQueueZone: 'WF', speedKmh: 15, stepM: 8 });
    b.step(500, { speedKmh: 25, stepM: 14, payload: 41.2 });
    b.step(60, { dumpQueueZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(10, { dumpQueueZone: 'WP', speedKmh: 15, stepM: 8 });
    b.step(400, { speedKmh: 35, stepM: 19 });
  };
  const loadPaired = (b: ReturnType<typeof builder>): void => {
    b.step(90, { loadQueueZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(150, { loadZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(10, { loadQueueZone: 'WF', speedKmh: 15, stepM: 8 });
  };
  {
    const b = builder();
    fullLoop(b);
    cycleCase('test 2 kotak putaran penuh', null, b.list);
  }
  {
    const b = builder();
    fullLoop(b);
    b.one(s(b.now()), { loadQueueZone: 'WF', speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak tiba lagi di D front', null, b.list);
  }
  {
    const b = builder();
    b.step(90, { loadQueueZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(150, { loadZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(2, { loadQueueZone: 'WF', speedKmh: 15, stepM: 8 });
    cycleCase('test 2 kotak dwell di W tanpa excavator', null, b.list);
  }
  {
    const b = builder();
    fullLoop(b);
    b.step(60, { loadQueueZone: 'WF_OTHER', speedKmh: 25, stepM: 14 });
    b.step(10, { speedKmh: 25, stepM: 14 });
    b.one(s(b.now()), { loadQueueZone: 'WF', speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak lewat D fleet lain', null, b.list);
  }
  {
    const b = builder();
    b.step(30, { loadQueueZone: 'WF_OTHER', speedKmh: 0, stepM: 0 });
    cycleCase('test 2 kotak berhenti di D fleet lain', null, b.list);
  }
  {
    const b = builder();
    fullLoop(b);
    b.step(6, { loadQueueZone: 'WF_OTHER', speedKmh: 0, stepM: 0 });
    b.step(10, { loadQueueZone: 'WF_OTHER', speedKmh: 20, stepM: 11 });
    b.step(10, { speedKmh: 25, stepM: 14 });
    cycleCase('test 2 kotak berhenti sebentar di D fleet lain', null, b.list);
  }
  {
    const b = builder();
    loadPaired(b);
    for (let i = 0; i < 15; i++) {
      b.step(4, { dumpZone: 'WP_OTHER', speedKmh: 0, stepM: 0 });
      b.step(4, { dumpZone: 'WP_OTHER', speedKmh: 10, stepM: 6 });
    }
    b.step(100, { speedKmh: 25, stepM: 14 });
    b.step(60, { dumpQueueZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(4, { speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak berhenti-jalan di W processor lain', null, b.list);
  }
  {
    const b = builder();
    loadPaired(b);
    b.step(100, { speedKmh: 25, stepM: 14 });
    b.step(10, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(2, { dumpQueueZone: 'WP', speedKmh: 15, stepM: 8 });
    b.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(2, { dumpQueueZone: 'WP', speedKmh: 15, stepM: 8 });
    cycleCase('test 2 kotak C-2', null, b.list);
  }
  {
    const b = builder();
    b.step(10, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(2, { speedKmh: 20, stepM: 11 });
    loadPaired(b);
    b.step(10, { dumpZone: 'WP_OTHER', speedKmh: 0, stepM: 0 });
    b.step(2, { speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak C-2 kosong atau fleet lain', null, b.list);
  }
  {
    const b = builder();
    loadPaired(b);
    b.step(120, { dumpZone: 'WP_OTHER', speedKmh: 0, stepM: 0 });
    b.step(4, { speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak berhenti lama di W processor lain', null, b.list);
  }
  {
    const b = builder();
    loadPaired(b);
    b.step(500, { speedKmh: 25, stepM: 14 });
    b.step(60, { dumpQueueZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(4, { dumpQueueZone: 'WP', speedKmh: 15, stepM: 8 });
    cycleCase('test 2 kotak keluar lewat D', null, b.list);
  }
  {
    const b = builder();
    fullLoop(b);
    b.step(60, { loadZone: 'WF_OTHER', speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak lewat W front lain', null, b.list);
  }
  {
    const b = builder();
    b.step(60, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(4, { speedKmh: 20, stepM: 11 });
    b.step(60, { dumpZone: 'WP', speedKmh: 0, stepM: 0, atDumpPoint: true });
    b.step(4, { speedKmh: 20, stepM: 11 });
    cycleCase('test 2 kotak buang tanpa muat', null, b.list);
  }
  {
    // restore snapshot lama tanpa field berpasangan
    const old = new Cycle();
    const ob = builder();
    ob.step(40, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true });
    run(old, ob.list);
    const snapOld = JSON.parse(JSON.stringify(snap(old))) as Any;
    for (const k of ['loadPaired', 'inLoadW', 'dumpPaired', 'inDumpW']) delete snapOld[k];
    const b = builder(40);
    b.step(150, { loadZone: 'WF', speedKmh: 0, stepM: 0 });
    b.step(10, { loadQueueZone: 'WF', speedKmh: 15, stepM: 8 });
    b.step(500, { speedKmh: 25, stepM: 14 });
    b.step(60, { dumpQueueZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b.step(10, { dumpQueueZone: 'WP', speedKmh: 15, stepM: 8 });
    cycleCase('test restore snapshot lama', null, b.list, snapOld);

    // restore keeps the tracker's own rules, not the snapshot's
    const other = { ...snapOld, rules: { min_load_dwell_s: 1, min_dump_dwell_s: 1, max_cycle_min: 1 } };
    cycleCase('gen restore abaikan rules snapshot', null, b.list, other);
    // dumpPaired snapshot path: inDump from the old path, then paired samples
    const od = new Cycle();
    const db = builder();
    loadPaired(db);
    db.step(10, { dumpZone: 'DZ', speedKmh: 0, stepM: 0, atDumpPoint: true });
    run(od, db.list);
    const snapDump = JSON.parse(JSON.stringify(snap(od))) as Any;
    for (const k of ['loadPaired', 'inLoadW', 'dumpPaired', 'inDumpW']) delete snapDump[k];
    const b2 = builder(262);
    b2.step(40, { dumpZone: 'WP', speedKmh: 0, stepM: 0 });
    b2.step(4, { speedKmh: 20, stepM: 11 });
    cycleCase('gen restore snapshot lama di area buang', null, b2.list, snapDump);
  }
  {
    const b = builder();
    b.step(10, { loadZone: 'LZ', speedKmh: 0, stepM: 0, atLoader: true, payload: Number.NaN });
    b.step(10, { speedKmh: Number.NaN, stepM: Number.NaN, payload: Infinity });
    b.step(4, { loadZone: 'LZ', speedKmh: -Infinity, stepM: Infinity, atLoader: true });
    cycleCase('gen NaN dan Infinity', { min_load_dwell_s: 2, min_dump_dwell_s: 2, max_cycle_min: 1 }, b.list);
  }

  // Random walk: mostly the next phase of a canonical loop (paired or old path), sometimes any zone mix.
  const LEGACY: Patch[] = [
    {},
    { loadZone: 'LZ' },
    { loadZone: 'LZ', atLoader: true },
    {},
    { dumpZone: 'DZ' },
    { dumpZone: 'DZ', atDumpPoint: true },
  ];
  const PAIRED: Patch[] = [
    {},
    { loadQueueZone: 'WF' },
    { loadZone: 'WF' },
    { loadZone: 'WF', atLoader: true },
    { loadQueueZone: 'WF' },
    {},
    { dumpQueueZone: 'WP' },
    { dumpZone: 'WP' },
    { dumpZone: 'WP', atDumpPoint: true },
    { dumpQueueZone: 'WP' },
  ];
  const genCycle = (r: Rng, special: boolean): { rules: Any | null; samples: CIn[] } => {
    const rules =
      r() < 0.3
        ? null
        : {
            min_load_dwell_s: pick(r, [10, 20, 30, 60]),
            min_dump_dwell_s: pick(r, [5, 10, 25]),
            max_cycle_min: pick(r, [2, 5, 30, 120]),
          };
    const loop = r() < 0.5 ? PAIRED : LEGACY;
    const gapMs = pick(r, [2000, 2000, 5000, 1234, 10000]);
    const need = Math.ceil(((rules?.min_load_dwell_s as number | undefined) ?? 60) / (gapMs / 1000));
    const maxCycleMs = ((rules?.max_cycle_min as number | undefined) ?? 120) * 60_000;
    const cap = 12 + Math.floor(r() * 36);
    let ts = T0 + Math.floor(r() * 1000);
    let phase = 0;
    const list: CIn[] = [];
    while (list.length < cap) {
      let patch: Patch;
      if (r() < 0.65) {
        patch = loop[phase % loop.length] as Patch;
        phase++;
      } else {
        patch = {};
        if (r() < 0.4) patch.loadZone = pick(r, LOADS);
        if (r() < 0.4) patch.dumpZone = pick(r, DUMPS);
        if (r() < 0.3) patch.loadQueueZone = pick(r, LOAD_QUEUES);
        if (r() < 0.3) patch.dumpQueueZone = pick(r, DUMP_QUEUES);
        if (r() < 0.3) patch.atLoader = true;
        if (r() < 0.3) patch.atDumpPoint = true;
      }
      const stopped = r() < 0.6;
      const n = 1 + Math.floor(r() * need * 1.8);
      for (let k = 0; k < n && list.length < cap; k++) {
        const g = r();
        ts += g < 0.03 ? maxCycleMs + 1234 : g < 0.06 ? 0 : g < 0.07 ? -1000 : gapMs;
        const speedKmh = stopped ? pick(r, [0, 0, 1.5, 2.99]) : pick(r, [3, 15, 25, 40]);
        const c: CIn = { ts, speedKmh, stepM: stopped ? 0 : round1((speedKmh * gapMs) / 3600), ...patch };
        if (r() < 0.4) c.payload = round1(30 + r() * 15);
        const o = r();
        if (o < 0.08) c.offDuty = true;
        else if (o < 0.12) c.offDuty = false;
        if (special) {
          const x = r();
          if (x < 0.01) c.stepM = Number.NaN;
          else if (x < 0.02) c.payload = Number.NaN;
          else if (x < 0.03) c.speedKmh = Number.NaN;
          else if (x < 0.035) c.stepM = Infinity;
        }
        list.push(c);
      }
    }
    return { rules, samples: list };
  };
  {
    const r = ctx.rng(43);
    for (let i = 0; i < 500; i++) {
      const g = genCycle(r, true);
      cycleCase(`gen acak ${i}`, g.rules, g.samples);
    }
  }
  {
    // JSON turns NaN into null, so restore sequences stay finite.
    const r = ctx.rng(44);
    for (let i = 0; i < 100; i++) {
      const g = genCycle(r, false);
      restoreCase(`gen acak restore ${i}`, g.rules, g.samples, Math.floor(r() * (g.samples.length + 1)));
    }
  }
}
