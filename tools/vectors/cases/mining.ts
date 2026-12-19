// Mining math: time model, fuel, overspeed, weather, reliability, match factor, report.
// "test ..." cases copy the calls of the old *.test.ts files; "gen ..." cases add edges and generated sets.
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

const H = 3600;
const at = (h: number, m = 0): Date => new Date(Date.UTC(2026, 10, 8, h, m));

export async function build(ctx: Ctx): Promise<void> {
  const tm = await ctx.domain('time-model.ts');
  const fuel = await ctx.domain('fuel.ts');
  const os = await ctx.domain('overspeed.ts');
  const wx = await ctx.domain('weather.ts');
  const rel = await ctx.domain('unit-reliability.ts');
  const mf = await ctx.domain('match-factor.ts');
  const rep = await ctx.domain('report.ts');
  const fmt = await ctx.domain('format.ts');
  // Case names must be unique across the file, so each one is prefixed with its function.
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  add('constants', 'gen', {}, () => ({
    JOB_EFF: mf.JOB_EFF,
    MF_BAND: mf.MF_BAND,
    OVERSPEED_LABEL: os.OVERSPEED_LABEL,
    DEFAULT_OVERSPEED_RULES: os.DEFAULT_OVERSPEED_RULES,
  }));

  // time-model
  const ctm = fn(tm, 'computeTimeModel');
  const tmCase = (name: string, s: Record<string, number>, rainStandbyS?: number): void =>
    add('computeTimeModel', name, { s, rainStandbyS: rainStandbyS ?? null }, () =>
      rainStandbyS === undefined ? ctm(s) : ctm(s, rainStandbyS),
    );
  const full = { operating: 7 * H, delay: 1 * H, standby: 2 * H, breakdown: 0.5 * H, maintenance: 0.5 * H };
  const s2 = { operating: 7 * H, delay: 1 * H, standby: 2 * H, breakdown: 1 * H };
  tmCase('test rumus', full);
  tmCase('test hujan dry', s2);
  tmCase('test hujan wet', s2, 1.5 * H);
  tmCase('test hujan lebih dari standby', s2, 9 * H);
  tmCase('test hujan negatif', s2, -5);
  tmCase('test offline', { operating: 100, offline: 900 });
  tmCase('test kosong', {});
  tmCase('gen kosong hujan', {}, 100);
  tmCase('gen hanya standby hujan penuh', { standby: 600 }, 600);
  tmCase('gen pecahan', { operating: 0.1, delay: 0.2, standby: 0.3, breakdown: 0.7, maintenance: 0.11, offline: 3 }, 0.05);

  const sss = fn(tm, 'sumStatusSeconds');
  const sumCase = (name: string, list: Record<string, number>[]): void =>
    add('sumStatusSeconds', name, { list }, () => sss(list));
  sumCase('test jumlah', [{ operating: 1 }, { operating: 2, standby: 3 }]);
  sumCase('gen kosong', []);
  sumCase('gen pecahan', [{ delay: 0.1, offline: 5 }, { delay: 0.2 }, { maintenance: 1, delay: 0.3 }, {}]);

  const esb = fn(tm, 'engineSecondsBetween');
  const esbCase = (name: string, prevTs: number, ts: number, ignition: boolean, maxGapS?: number): void =>
    add('engineSecondsBetween', name, { prevTs, ts, ignition, maxGapS: maxGapS ?? null }, () =>
      maxGapS === undefined ? esb(prevTs, ts, ignition) : esb(prevTs, ts, ignition, maxGapS),
    );
  esbCase('test hidup', 1_000, 6_000, true);
  esbCase('test mati', 1_000, 6_000, false);
  esbCase('test belum ada sampel', 0, 6_000, true);
  esbCase('test duplikat', 6_000, 6_000, true);
  esbCase('test telat', 6_000, 1_000, true);
  esbCase('test putus', 1_000, 32_000, true);
  esbCase('gen pas 30 detik', 1_000, 31_000, true);
  esbCase('gen pecahan ms', 1_000, 1_333, true);
  esbCase('gen prev negatif', -5, 1_000, true);
  esbCase('gen maxGap 60', 1_000, 32_000, true, 60);
  esbCase('gen maxGap 0', 1_000, 2_000, true, 0);
  esbCase('gen epoch nyata', 1_793_000_000_123, 1_793_000_005_456, true);

  // fuel
  const two = (fnName: string, m: Mod, cases: [string, number, number][], keys: [string, string]): void => {
    for (const [name, a, b] of cases) {
      add(fnName, name, { [keys[0]]: a, [keys[1]]: b }, () => fn(m, fnName)(a, b));
    }
  };
  two('refuelDeviationPct', fuel, [
    ['test SCN-03', 640, 520],
    ['gen isi 0', 0, 10],
    ['gen isi negatif', -5, 10],
    ['gen terbakar lebih', 100, 130],
    ['gen pecahan', 0.3, 0.1],
  ], ['refuelLiters', 'consumedLiters']);
  two('fuelRatio', fuel, [
    ['test ratio', 468, 600],
    ['test volume 0', 10, 0],
    ['gen volume negatif', 10, -1],
    ['gen pecahan', 0.1, 0.3],
  ], ['liters', 'volume']);
  two('fuelRateLph', fuel, [
    ['test rate', 26, 1800],
    ['gen mesin 0', 26, 0],
    ['gen pecahan', 0.7, 13],
  ], ['usedLiters', 'engineSeconds']);

  // overspeed
  const osv = fn(os, 'overspeedSeverity');
  const sevCase = (name: string, peakKmh: number, limitKmh: number, rules?: unknown): void =>
    add('overspeedSeverity', name, { peakKmh, limitKmh, rules: rules ?? null }, () =>
      rules === undefined ? osv(peakKmh, limitKmh) : osv(peakKmh, limitKmh, rules),
    );
  sevCase('test 48', 48, 40);
  sevCase('test 50', 50, 40);
  sevCase('test 52', 52, 40);
  sevCase('test 61', 61, 40);
  sevCase('gen pas 60', 60, 40);
  sevCase('gen 60.1', 60.1, 40);
  sevCase('gen di bawah batas', 30, 40);
  sevCase('gen aturan lain', 46, 40, {
    tolerance_kmh: 2,
    min_duration_s: 3,
    severity: { minor_max_over_kmh: 5, major_max_over_kmh: 8 },
  });
  sevCase('gen aturan lain berat', 49, 40, {
    tolerance_kmh: 2,
    min_duration_s: 3,
    severity: { minor_max_over_kmh: 5, major_max_over_kmh: 8 },
  });

  const ss = fn(os, 'safetyScore');
  const ssCase = (name: string, counts: Record<string, number>, workHours: number): void =>
    add('safetyScore', name, { counts, workHours }, () => ss(counts, workHours));
  ssCase('test 89', { minor: 1, major: 1, critical: 0 }, 100);
  ssCase('test 0', { minor: 0, major: 0, critical: 10 }, 100);
  ssCase('test jam 0', { minor: 0, major: 0, critical: 0 }, 0);
  ssCase('gen jam 0 ada pelanggaran', { minor: 2, major: 0, critical: 0 }, 0);
  ssCase('gen jam negatif', { minor: 0, major: 0, critical: 0 }, -1);
  ssCase('gen pecahan', { minor: 3, major: 1, critical: 1 }, 333.3);
  ssCase('gen nol pelanggaran', { minor: 0, major: 0, critical: 0 }, 12);

  // weather
  for (const c of ['hujan_ringan', 'hujan_lebat', 'berawan', 'cerah', '', 'Hujan', 'hujan']) {
    add('isRain', `test ${c || 'kosong'}`, { condition: c }, () => fn(wx, 'isRain')(c));
  }
  type Span = { startedAt: Date; endedAt: Date | null; condition: string };
  const spansA: Span[] = [
    { startedAt: at(21), endedAt: at(23), condition: 'hujan_lebat' },
    { startedAt: at(23), endedAt: at(23, 30), condition: 'cerah' },
    { startedAt: at(23, 30), endedAt: null, condition: 'hujan_ringan' },
  ];
  const spansB: Span[] = [spansA[2] as Span, spansA[0] as Span, spansA[1] as Span];
  const outside: Span[] = [{ startedAt: at(1), endedAt: at(2), condition: 'hujan_lebat' }];
  const overlap: Span[] = [
    { startedAt: at(22, 10), endedAt: at(22, 40), condition: 'hujan_lebat' },
    { startedAt: new Date(at(22, 10).getTime() + 1), endedAt: at(22, 20), condition: 'hujan_ringan' },
    { startedAt: at(22, 10), endedAt: at(22, 15), condition: 'hujan_ringan' },
    { startedAt: at(23), endedAt: at(22, 30), condition: 'hujan_ringan' },
    { startedAt: at(22, 50), endedAt: at(22, 50), condition: 'hujan_ringan' },
    { startedAt: new Date(at(22).getTime() + 333), endedAt: new Date(at(22).getTime() + 1_000), condition: 'hujan' },
  ];
  const wxCases: [string, Span[], Date, Date][] = [
    ['test potong batas', spansA, at(22), at(24)],
    ['test urut waktu', spansB, at(22), at(24)],
    ['test di luar rentang', outside, at(3), at(4)],
    ['gen tumpang tindih', overlap, at(22), at(24)],
    ['gen kosong', [], at(22), at(24)],
    ['gen rentang terbalik', spansA, at(24), at(22)],
  ];
  for (const [name, spans, from, to] of wxCases) {
    add('rainWindows', name, { spans, from, to }, () => fn(wx, 'rainWindows')(spans, from, to));
    add('rainSeconds', name, { spans, from, to }, () => fn(wx, 'rainSeconds')(spans, from, to));
  }
  two('effectiveWorkingHours', wx, [
    ['test 4.5', 6 * H, 1.5 * H],
    ['test tidak negatif', H, 2 * H],
    ['gen pecahan', 1000, 1],
  ], ['elapsedS', 'rainS']);
  two('prodPerWorkHour', wx, [
    ['test 2000', 9000, 4.5],
    ['test penyebut minimal', 100, 0],
    ['gen di bawah minimal', 100, 0.05],
    ['gen pas minimal', 7, 0.1],
    ['gen negatif', 100, -3],
  ], ['volume', 'workH']);

  // unit reliability
  type Rep = { reportedAt: number; resolvedAt: number | null };
  const relCases: [string, number, Rep[]][] = [
    ['test satu selesai', 18000, [{ reportedAt: 0, resolvedAt: 5_400_000 }]],
    ['test belum selesai', 36000, [{ reportedAt: 0, resolvedAt: 3_600_000 }, { reportedAt: 10_000_000, resolvedAt: null }]],
    ['test tanpa breakdown', 36000, []],
    ['test semua terbuka', 36000, [{ reportedAt: 0, resolvedAt: null }]],
    ['test jam kerja 0', 0, [{ reportedAt: 0, resolvedAt: 60_000 }]],
    ['test data rusak', 3600, [{ reportedAt: 100, resolvedAt: 50 }]],
    ['gen tiga pecahan', 10000, [
      { reportedAt: 1_793_000_000_000, resolvedAt: 1_793_000_100_001 },
      { reportedAt: 1_793_000_000_000, resolvedAt: 1_793_000_000_007 },
      { reportedAt: 1_793_000_000_000, resolvedAt: 1_793_000_333_333 },
    ]],
  ];
  for (const [name, workS, repairs] of relCases) {
    add('unitReliability', name, { workS, repairs }, () => fn(rel, 'unitReliability')(workS, repairs));
  }

  // match factor
  const F1 = { trucks: 7, loadMin: 3.1, cycleMinNoQueue: 23.2, payload: 40 };
  const F2 = { trucks: 9, loadMin: 2.8, cycleMinNoQueue: 18.7, payload: 24 };
  const F3 = { trucks: 4, loadMin: 4.0, cycleMinNoQueue: 28.6, payload: 30 };
  const F4 = { trucks: 4, loadMin: 2.8, cycleMinNoQueue: 24.2, payload: 24 };
  const params: [string, Record<string, number>][] = [
    ['F1', F1], ['F2', F2], ['F3', F3], ['F4', F4],
    ['F4 trucks 0', { ...F4, trucks: 0 }],
    ['F2 loaders 2', { ...F2, loaders: 2 }],
    ['F2 loaders 0', { ...F2, loaders: 0 }],
    ['F1 cycle 0', { ...F1, cycleMinNoQueue: 0 }],
    ['F1 loadMin 0', { ...F1, loadMin: 0 }],
    ['F1 trucks negatif', { ...F1, trucks: -1 }],
    ['F3 pas MF 1', { trucks: 5, loadMin: 4, cycleMinNoQueue: 20, payload: 30 }],
  ];
  for (const [name, p] of params) {
    for (const f of ['matchFactor', 'productivityPerHour', 'queueMinPerCycle', 'loaderHangMinPerCycle', 'fleetFigures']) {
      const input = f === 'productivityPerHour' ? { p, jobEff: null } : { p };
      add(f, `test ${name}`, input, () => fn(mf, f)(p));
    }
  }
  add('productivityPerHour', 'gen jobEff 0.75 F1', { p: F1, jobEff: 0.75 }, () =>
    fn(mf, 'productivityPerHour')(F1, 0.75),
  );
  add('productivityPerHour', 'gen jobEff 0.75 F2', { p: F2, jobEff: 0.75 }, () =>
    fn(mf, 'productivityPerHour')(F2, 0.75),
  );

  for (const st of ['operating', 'delay', 'standby', 'breakdown', 'maintenance', 'offline', '']) {
    add('isOutOfService', `test ${st || 'kosong'}`, { st }, () => fn(mf, 'isOutOfService')(st));
  }

  const split = (name: string, ids: string[], statuses: Record<string, string>): void =>
    add('splitWorkingTrucks', name, { ids, statuses }, () =>
      fn(mf, 'splitWorkingTrucks')(ids, (id: string) => statuses[id]),
    );
  split('test urutan', ['f', 'b', 'a', 'c', 'd', 'e', 'x'], {
    a: 'operating', b: 'breakdown', c: 'maintenance', d: 'offline', e: 'delay', f: 'standby',
  });
  const f2Ids = ['DT-201', 'DT-202', 'DT-203', 'DT-204', 'DT-205', 'DT-206', 'DT-207', 'DT-208', 'DT-209'];
  const f2Status = Object.fromEntries(f2Ids.map((id) => [id, id === 'DT-204' ? 'breakdown' : 'operating']));
  split('test DT-204 breakdown', f2Ids, f2Status);
  split('gen kosong', [], {});

  // suggestRebalance
  const sr = fn(mf, 'suggestRebalance');
  const srCase = (name: string, fleets: unknown[], opts?: Record<string, unknown>): void =>
    add('suggestRebalance', name, { fleets, opts: opts ?? null }, () =>
      opts === undefined ? sr(fleets) : sr(fleets, opts),
    );
  const base = { active: true, material: 'OB', loaders: 1 };
  const fleets = [
    { ...base, ...F1, id: 'F1', truckModel: 'HD785-7', acceptsTruckModels: ['HD785-7'], movableTruckIds: [] },
    {
      ...base, ...F2, id: 'F2', truckModel: 'HD465-7R', acceptsTruckModels: ['HD465-7R', 'HD785-7'],
      movableTruckIds: ['DT-208', 'DT-209', 'DT-207'],
    },
    {
      ...base, ...F3, id: 'F3', material: 'COAL', truckModel: 'FMX440-8x4',
      acceptsTruckModels: ['FMX440-8x4', 'HD465-7R'], movableTruckIds: [],
    },
    {
      ...base, ...F4, id: 'F4', truckModel: 'HD465-7R', acceptsTruckModels: ['HD465-7R', 'HD785-7'],
      movableTruckIds: [],
    },
  ];
  srCase('test SCN-05', fleets);
  srCase('test seimbang', fleets.map((f) => ({ ...f, trucks: Math.round(f.cycleMinNoQueue / f.loadMin) })));
  srCase('test material beda', fleets.filter((f) => f.id !== 'F4'));
  const split2 = fn(mf, 'splitWorkingTrucks')(f2Ids, (id: string) => f2Status[id]) as { working: string[] };
  srCase(
    'test DT-204 breakdown',
    fleets.map((f) =>
      f.id === 'F2' ? { ...f, trucks: split2.working.length, movableTruckIds: [...split2.working].reverse() } : f,
    ),
  );
  srCase('gen SCN-05 maxMove 1', fleets, { maxMove: 1 });
  srCase('gen SCN-05 minGain 200', fleets, { minGainPerHour: 200 });
  srCase('gen SCN-05 band sempit', fleets, { band: [0.95, 1.05], maxMove: 5, minGainPerHour: 0 });

  const models = ['HD785-7', 'HD465-7R', 'FMX440-8x4'];
  const materials = ['OB', 'COAL'];
  const r = ctx.rng(7);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  const round1 = (x: number): number => Math.round(x * 10) / 10;
  for (let i = 0; i < 200; i++) {
    const n = 2 + Math.floor(r() * 4);
    const set = Array.from({ length: n }, (_, j) => {
      const truckModel = pick(models);
      const accepts = models.filter((m) => m === truckModel || r() < 0.5);
      const trucks = Math.floor(r() * 13);
      const movable = Array.from({ length: Math.floor(r() * 5) }, (_, k) => `G${i}-${j}-${k}`);
      const loaderRoll = r();
      const f: Record<string, unknown> = {
        id: `G${j}`,
        trucks,
        loadMin: round1(2 + r() * 2.5),
        cycleMinNoQueue: round1(15 + r() * 15),
        payload: pick([24, 30, 40, 27.5]),
        truckModel,
        acceptsTruckModels: accepts,
        material: pick(materials),
        active: r() < 0.9,
        movableTruckIds: movable,
      };
      if (loaderRoll < 0.6) f.loaders = 1;
      else if (loaderRoll < 0.8) f.loaders = 2;
      else if (loaderRoll < 0.85) f.loaders = 0;
      return f;
    });
    const optRoll = r();
    const opts =
      optRoll < 0.7
        ? undefined
        : { maxMove: 1 + Math.floor(r() * 5), minGainPerHour: Math.floor(r() * 40), band: [0.85, 1.15] };
    srCase(`gen rng7 #${i}`, set, opts);
  }
  // fleets keyed on a front (dev cb54d43): acceptsTruckModels null = no excavator, any truck model may move there
  const fronts = fleets.map((f) => ({ ...f, acceptsTruckModels: null }));
  srCase('front SCN-05', fronts);
  srCase('front F1 takes HD465', fronts.map((f) => (f.id === 'F1' ? { ...f, trucks: 1 } : f)));
  srCase('front mixed', fleets.map((f) => (f.id === 'F4' ? { ...f, acceptsTruckModels: null } : f)));
  const r9 = ctx.rng(9);
  const pick9 = <T>(xs: readonly T[]): T => xs[Math.floor(r9() * xs.length)] as T;
  for (let i = 0; i < 60; i++) {
    const n = 2 + Math.floor(r9() * 4);
    const set = Array.from({ length: n }, (_, j) => {
      const truckModel = pick9(models);
      const accepts = r9() < 0.6 ? null : models.filter((m) => m === truckModel || r9() < 0.5);
      return {
        id: `H${j}`,
        trucks: Math.floor(r9() * 13),
        loadMin: round1(2 + r9() * 2.5),
        cycleMinNoQueue: round1(15 + r9() * 15),
        payload: pick9([24, 30, 40, 27.5]),
        truckModel,
        acceptsTruckModels: accepts,
        material: pick9(materials),
        active: r9() < 0.9,
        movableTruckIds: Array.from({ length: Math.floor(r9() * 5) }, (_, k) => `H${i}-${j}-${k}`),
      };
    });
    srCase(`gen front rng9 #${i}`, set);
  }

  // report
  type PIn = { label: string; key?: string; hours: number };
  const par = (name: string, items: PIn[], max: number, otherLabel = 'Lainnya'): void =>
    add('pareto', name, { items, max, otherLabel }, () => fn(rep, 'pareto')(items, max, otherLabel));
  par('test urut', [{ label: 'b', hours: 1 }, { label: 'a', hours: 3 }], 5);
  const five = [
    { label: 'a', hours: 5 }, { label: 'b', hours: 4 }, { label: 'c', hours: 1 }, { label: 'd', hours: 2 },
    { label: 'z', hours: 0 },
  ];
  par('test gabung', five, 3);
  par('test kosong', [], 5, 'x');
  const keyed = [
    { label: 'a', key: 'dc:D01', hours: 5 }, { label: 'b', key: 'bd:B01', hours: 4 },
    { label: 'c', key: 'dc:S06', hours: 1 },
  ];
  par('test kunci', keyed, 2);
  par('gen max 0', keyed, 0);
  par('gen max 1', keyed, 1);
  par('gen max -1', keyed, -1);
  par('gen max -5', keyed, -5);
  par('gen max pas', keyed, 3);
  par('gen jam sama urutan', [
    { label: 'p', hours: 2 }, { label: 'q', key: 'dc:Q', hours: 3 }, { label: 'r', hours: 2 },
    { label: 's', hours: 3 }, { label: 't', hours: 2 },
  ], 4);
  par('gen negatif dibuang', [{ label: 'a', hours: -1 }, { label: 'b', hours: 0.1 }, { label: 'c', hours: 0.2 }], 5);
  par('gen pecahan', [
    { label: 'a', hours: 0.1 }, { label: 'b', hours: 0.2 }, { label: 'c', hours: 0.3 }, { label: 'd', hours: 0.7 },
  ], 3);

  const imp = (name: string, a: number, b: number, c: number, d: number): void =>
    add('improvement', name, { baselineH: a, baselineWindowH: b, afterH: c, afterWindowH: d }, () =>
      fn(rep, 'improvement')(a, b, c, d),
    );
  imp('test membaik', 6, 12, 4, 24);
  imp('test memburuk', 1, 24, 2, 24);
  imp('test sama', 1, 24, 1, 24);
  imp('test jendela kurang 1 jam', 5, 24, 0, 0.5);
  imp('test baseline 0', 0, 24, 2, 24);
  imp('gen jendela 0.99', 5, 24, 1, 0.99);
  imp('gen jendela pas 1', 5, 24, 1, 1);
  imp('gen baseline jendela 0', 5, 0, 1, 24);
  imp('gen sama per hari', 2, 12, 4, 24);
  imp('gen pecahan', 0.1, 7, 0.3, 13);

  const setTz = fn(fmt, 'setSiteTimeZone');
  const labels = (name: string, tz: string, shiftStart: Date, slots: number): void => {
    setTz(tz);
    add('hourSlotLabels', name, { tz, shiftStart, slots }, () => fn(rep, 'hourSlotLabels')(shiftStart, slots));
  };
  labels('test WITA', 'Asia/Makassar', new Date('2026-11-06T22:00:00Z'), 3);
  labels('gen WITA DS', 'Asia/Makassar', new Date('2026-11-06T22:00:00Z'), 12);
  labels('gen WITA NS', 'Asia/Makassar', new Date('2026-11-07T10:00:00Z'), 12);
  labels('gen WIT DS', 'Asia/Jayapura', new Date('2026-11-06T21:00:00Z'), 12);
  labels('gen WIT NS', 'Asia/Jayapura', new Date('2026-11-07T09:00:00Z'), 12);
  labels('gen WIT setengah jam', 'Asia/Jayapura', new Date('2026-11-07T09:30:00Z'), 3);
  labels('gen 0 slot', 'Asia/Makassar', new Date('2026-11-06T22:00:00Z'), 0);
  setTz('Asia/Makassar');

  const s1 = new Date('2026-11-06T22:00:00Z');
  const s2d = new Date('2026-11-07T22:00:00Z');
  const hh = (start: Date, n: number): Date => new Date(start.getTime() + n * 3_600_000);
  const rows = [
    { shiftStart: s1, slot: 0, volume: 600 },
    { shiftStart: s2d, slot: 0, volume: 400 },
    { shiftStart: s1, slot: 1, volume: 500 },
    { shiftStart: s2d, slot: 1, volume: 90 },
  ];
  type Row = (typeof rows)[number];
  const phs = (name: string, rs: Row[], starts: Date[], slots: number, to: Date): void =>
    add('perHourSlots', name, { rows: rs, shiftStarts: starts, slots, to }, () =>
      fn(rep, 'perHourSlots')(rs, starts, slots, to),
    );
  phs('test rata-rata', rows, [s1, s2d], 3, hh(s2d, 1.5));
  phs('test hanya shift 2', rows.filter((x) => x.shiftStart === s2d), [s2d], 3, hh(s2d, 1.5));
  phs('gen belum ada slot selesai', rows, [s1, s2d], 3, s1);
  phs('gen 0 slot', rows, [s1], 0, hh(s2d, 5));
  phs('gen pas batas', rows, [s1, s2d], 2, hh(s2d, 1));
  phs('gen slot di luar', [...rows, { shiftStart: s1, slot: 7, volume: 3 }, { shiftStart: s1, slot: 0, volume: 0.1 }], [s1], 3, hh(s2d, 9));
}
