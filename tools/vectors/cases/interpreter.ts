// TelemetryInterpreter and prepareRoads (packages/domain/src/interpreter.ts).
// Every "interp" case builds one interpreter from its constructor inputs and runs a list of ops; the
// output is what each op returned (process results in the replay interp-file encoding, see
// testdata/replay/README.md) plus the final snapshot(). "test ..." cases replay the old
// interpreter.test.ts; "gen ..." cases are seeded.
import type { Ctx } from '../export.ts';

type Any = Record<string, unknown>;
type Rng = () => number;
type XY = { x: number; y: number };

const T0 = Date.parse('2026-11-13T00:00:00Z');

// Sample as stored in the vector (Go Sample): ts in epoch ms, optional fields left out.
type Sample = {
  ts: number;
  lon: number;
  lat: number;
  speedKmh: number;
  headingDeg: number;
  ignition: boolean;
  fuelInLph?: number;
  fuelOutLph?: number;
  fuelTotalL?: number;
  payload?: number;
};

type Op =
  | { process: { unitId: string; sample: Sample; meta: Any } }
  | { roadLimit: { p: XY; heading: number | null } }
  | { setSpeedSigns: Any[] }
  | { setRules: Any }
  | { restore: true };

type InterpIn = {
  origin: [number, number];
  geofences: Any[];
  roads?: Any[];
  roadsFixture?: string;
  roadPatch?: Record<string, number>;
  dumpPoints: [string, XY][];
  rules?: Any;
  ops: Op[];
};

/** The interp-file `out` encoding of tools/replay/record.ts. */
function outOf(r: Any | null): unknown {
  if (!r) return null;
  const g = (x: Any) => x.id;
  return {
    ts: r.ts,
    stepM: r.stepM,
    entered: (r.entered as Any[]).map(g),
    exited: (r.exited as Any[]).map((x) => ({
      id: (x.geofence as Any).id,
      enteredAt: x.enteredAt,
      exitedAt: x.exitedAt,
      maxSpeedKmh: x.maxSpeedKmh,
    })),
    zones: (r.zones as Any[]).map(g),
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
  };
}

function tlmOf(unitId: string, s: Sample): Any {
  const t: Any = {
    v: 1,
    source: 'sim',
    deviceId: unitId,
    unitId,
    ts: new Date(s.ts).toISOString(),
    lat: s.lat,
    lon: s.lon,
    speedKmh: s.speedKmh,
    headingDeg: s.headingDeg,
    gpsFix: 'ok',
    ignition: s.ignition,
  };
  for (const k of ['fuelInLph', 'fuelOutLph', 'fuelTotalL', 'payload'] as const) if (s[k] !== undefined) t[k] = s[k];
  return t;
}

export async function build(ctx: Ctx): Promise<void> {
  // biome-ignore lint/suspicious/noExplicitAny: the old modules are imported untyped
  const I = (await ctx.domain('interpreter.ts')) as any;
  // biome-ignore lint/suspicious/noExplicitAny: idem
  const G = (await ctx.domain('geo.ts')) as any;
  // biome-ignore lint/suspicious/noExplicitAny: idem
  const GFI = (await ctx.domain('geofence-index.ts')) as any;

  ctx.fixture('DEFAULT_INTERPRETER_RULES', I.DEFAULT_INTERPRETER_RULES);

  // ---------- site roads (prepareRoads input of the old test and the simulator)
  type F = { properties: Any; geometry: { coordinates: number[][] } };
  const siteRoads = (ctx.siteFile('road-network.geojson') as { features: F[] }).features.map((f) => ({
    id: f.properties.id as string,
    road: f.properties.road as string,
    speedLimitKmh: f.properties.speed_limit_kmh as number,
    widthM: (f.properties.width_m as number | null) ?? null,
    coordinates: f.geometry.coordinates,
  }));
  ctx.fixture('siteRoads', siteRoads);
  const roadFixtures: Record<string, Any[]> = { siteRoads };

  const sp = new G.LocalProjection(G.SITE_ORIGIN);
  const siteOrigin = [...G.SITE_ORIGIN] as [number, number];

  ctx.case('prepareRoads', 'test prepareRoads site', { origin: siteOrigin, fixture: 'siteRoads' }, () =>
    I.prepareRoads(sp, siteRoads),
  );
  const tinyRoads = [
    { id: 'R1', road: 'HR', speedLimitKmh: 40, widthM: null, coordinates: [[117.02, -0.62], [117.021, -0.62]] },
    { id: 'R2', road: 'HR', speedLimitKmh: 30, widthM: 12, coordinates: [[117.02, -0.62]] },
    { id: 'R3', road: 'HR', speedLimitKmh: 30, widthM: 0, coordinates: [] },
  ];
  ctx.case('prepareRoads', 'gen prepareRoads null width, one point, empty', { origin: [117.02, -0.62], roads: tinyRoads }, () =>
    I.prepareRoads(new G.LocalProjection([117.02, -0.62]), tinyRoads),
  );

  // ---------- interpreter runner
  function runInterp(name: string, input: InterpIn): void {
    ctx.case('interp', name, input, () => {
      const proj = new G.LocalProjection(input.origin);
      const make = () => {
        const base = input.roadsFixture ? (roadFixtures[input.roadsFixture] as Any[]) : (input.roads ?? []);
        const roads = (I.prepareRoads(proj, base) as Any[]).map((r) =>
          input.roadPatch && input.roadPatch[r.id as string] !== undefined
            ? { ...r, speedLimitKmh: input.roadPatch[r.id as string] }
            : r,
        );
        const idx = new GFI.GeofenceIndex(proj, input.geofences);
        return input.rules
          ? new I.TelemetryInterpreter(proj, idx, roads, new Map(input.dumpPoints), input.rules)
          : new I.TelemetryInterpreter(proj, idx, roads, new Map(input.dumpPoints));
      };
      let interp = make();
      let signs: Any[] | null = null;
      let rules: Any | null = null;
      const steps: unknown[] = [];
      for (const op of input.ops) {
        if ('process' in op) {
          steps.push(outOf(interp.process(tlmOf(op.process.unitId, op.process.sample), op.process.meta)));
        } else if ('roadLimit' in op) {
          steps.push(interp.roadLimit(op.roadLimit.p, op.roadLimit.heading ?? undefined));
        } else if ('setSpeedSigns' in op) {
          signs = op.setSpeedSigns;
          interp.setSpeedSigns(signs);
          steps.push(null);
        } else if ('setRules' in op) {
          rules = op.setRules;
          interp.setRules(rules);
          steps.push(null);
        } else {
          // worker restart: snapshot, JSON round trip, a new interpreter (same inputs) restores it
          const snap = JSON.parse(JSON.stringify(interp.snapshot()));
          interp = make();
          if (signs) interp.setSpeedSigns(signs);
          if (rules) interp.setRules(rules);
          // restore keeps references to the zone objects of `snap` and mutates them later: record a copy
          steps.push(JSON.parse(JSON.stringify(snap)));
          interp.restore(snap);
        }
      }
      return { steps, snapshot: interp.snapshot() };
    });
  }

  // ---------- interpreter.test.ts geometry
  const tp = new G.LocalProjection([117.02, -0.62]);
  const tOrigin: [number, number] = [117.02, -0.62];
  function box(id: string, type: string, x0: number, y0: number, x1: number, y1: number, extra: Any = {}): Any {
    const ring = [
      [x0, y0],
      [x1, y0],
      [x1, y1],
      [x0, y1],
      [x0, y0],
    ].map(([x, y]) => tp.toLonLat(x, y));
    return {
      id,
      name: id,
      type,
      speedLimitKmh: null,
      materialCode: 'OB',
      loaderUnitId: null,
      nodeId: null,
      isActive: true,
      geometry: { type: 'Polygon', coordinates: [ring] },
      ...extra,
    };
  }
  const W_F = box('GF-LZ-01', 'loading', 0, 0, 100, 100, { loaderUnitId: 'EX-01' });
  const D_F = box('GF-DS-LZ-01', 'destination', 0, -30, 100, 0, { parentId: 'GF-LZ-01' });
  const W_P = box('GF-DZ-T1', 'dumping', 2000, 0, 2100, 100);
  const D_P = box('GF-DS-DZ-T1', 'destination', 2000, -30, 2100, 0, { parentId: 'GF-DZ-T1' });
  const DUMP_T1: [string, XY][] = [['GF-DZ-T1', { x: 2050, y: 50 }]];

  const smp = (x: number, y: number, speedKmh: number, sec: number, extra: Partial<Sample> = {}): Sample => {
    const [lon, lat] = tp.toLonLat(x, y);
    return { ts: T0 + sec * 1000, lon, lat, speedKmh, headingDeg: 0, ignition: true, ...extra };
  };
  const proc = (unitId: string, sample: Sample, meta: Any): Op => ({ process: { unitId, sample, meta } });
  const EX = { id: 'EX-01', cls: 'excavator', fleetId: null };
  const truck = (extra: Any = {}): Any => ({ id: 'DT-1', cls: 'dump_truck', fleetId: 'F1', opStatus: 'operating', ...extra });
  const setupOps = (): Op[] => [proc('EX-01', smp(50, 50, 0, 0), EX)];
  const testIn = (geofences: Any[], ops: Op[]): InterpIn => ({
    origin: tOrigin,
    geofences,
    roads: [],
    dumpPoints: DUMP_T1,
    ops: [...setupOps(), ...ops],
  });
  const ALL = [W_F, D_F, W_P, D_P];

  {
    const ops: Op[] = [proc('DT-1', smp(50, -60, 20, 2), truck())];
    for (let s = 4; s <= 20; s += 2) ops.push(proc('DT-1', smp(50, -15, 0, s), truck()));
    runInterp('test D dipetakan ke parent queue_load D01', testIn(ALL, ops));
  }
  {
    const meta = truck({ targets: { loadGeofenceId: 'GF-LZ-X', dumpGeofenceId: null } });
    const ops: Op[] = [proc('DT-1', smp(10, -15, 25, 2), meta)];
    for (let s = 4; s <= 10; s += 2) ops.push(proc('DT-1', smp(10 + (s - 2) * 7, -15, 25, s), meta));
    runInterp('test targets fleet lain jalan bukan antri', testIn(ALL, ops));
  }
  {
    const ops: Op[] = [];
    for (let s = 2; s <= 20; s += 2) ops.push(proc('DT-1', smp(92, 92, 0, s), truck()));
    ops.push(proc('EX-01', smp(50, 50, 0, 21), EX));
    ops.push(proc('DT-1', smp(55, 55, 0, 22), truck()));
    ops.push(proc('EX-01', smp(50, 50, 0, 23), EX));
    runInterp('test excavator loading hanya kalau truk atLoader', testIn(ALL, ops));
  }
  {
    const ops: Op[] = [];
    for (let s = 2; s <= 400; s += 2) ops.push(proc('DT-1', smp(2050, -15, 0, s), truck()));
    runInterp('test idle tidak dihitung di dalam D', testIn(ALL, ops));
  }
  {
    const ops: Op[] = [];
    for (let s = 2; s <= 20; s += 2) ops.push(proc('DT-1', smp(50, -70, 0, s), truck()));
    runInterp('test area tanpa D tetap pakai radius antri', testIn([W_F, W_P], ops));
    runInterp('test area dengan D radius antri tidak dipakai', testIn(ALL, ops));
  }
  for (const cls of ['dump_truck', 'adt', 'water_truck']) {
    const meta = truck({ cls });
    const ops: Op[] = [];
    let s = 0;
    const step = (x: number, y: number, kmh: number) => {
      s += 2;
      ops.push(proc('DT-1', smp(x, y, kmh, s), meta));
    };
    for (let i = 0; i < 50; i++) step(55, 55, 0);
    for (let x = 150; x < 2000; x += 30) step(x, 50, 50);
    for (let i = 0; i < 30; i++) step(2050, 50, 0);
    for (let x = 2150; x < 2400; x += 30) step(x, 50, 40);
    runInterp(`test trip ${cls}`, testIn([W_F, W_P], ops));
  }
  // loaded truck starts dumping but leaves before min_dump_dwell_s (leftLoaded), unpaired and paired
  for (const [name, gfs] of [
    ['unpaired', [W_F, W_P]],
    ['paired', ALL],
  ] as const) {
    const ops: Op[] = [];
    let s = 0;
    const step = (x: number, y: number, kmh: number, payload?: number) => {
      s += 2;
      ops.push(proc('DT-1', smp(x, y, kmh, s, payload === undefined ? {} : { payload }), truck()));
    };
    for (let i = 0; i < 50; i++) step(55, 55, 0, i * 0.8);
    for (let x = 150; x < 2000; x += 30) step(x, 50, 50, 38.5);
    for (let i = 0; i < 6; i++) step(2050, 50, 0);
    for (let x = 2150; x < 2400; x += 30) step(x, 50, 40);
    runInterp(`gen leftLoaded ${name}`, testIn([...gfs], ops));
  }

  // ---------- speed signs (site roads, SITE_ORIGIN)
  const roads = I.prepareRoads(sp, siteRoads) as { id: string; speedLimitKmh: number; pts: XY[] }[];
  const e02 = roads.find((r) => r.id === 'E02') as (typeof roads)[number];
  const cum = [0];
  for (let i = 1; i < e02.pts.length; i++) cum.push((cum[i - 1] as number) + G.dist(e02.pts[i - 1], e02.pts[i]));
  const lenE02 = cum[cum.length - 1] as number;
  const at = (frac: number) => {
    const d = frac * lenE02;
    let i = 1;
    while (i < cum.length - 1 && (cum[i] as number) < d) i++;
    const a = e02.pts[i - 1] as XY;
    const b = e02.pts[i] as XY;
    const t = (d - (cum[i - 1] as number)) / ((cum[i] as number) - (cum[i - 1] as number));
    return { xy: { x: a.x + (b.x - a.x) * t, y: a.y + (b.y - a.y) * t }, heading: G.headingDeg(a, b) as number };
  };
  const sign = (kmh: number) => ({ id: 'RS-T1', segmentId: 'E02', offsetM: lenE02 * 0.5, direction: 'forward', kmh });
  const siteIn = (geofences: Any[], ops: Op[], roadPatch?: Record<string, number>): InterpIn => ({
    origin: siteOrigin,
    geofences,
    roadsFixture: 'siteRoads',
    ...(roadPatch ? { roadPatch } : {}),
    dumpPoints: [],
    ops,
  });
  const siteSmp = (xy: XY, heading: number, speedKmh: number, sec: number): Sample => {
    const [lon, lat] = sp.toLonLat(xy.x, xy.y);
    return { ts: T0 + sec * 1000, lon, lat, speedKmh, headingDeg: heading, ignition: true };
  };
  {
    const p = at(0.75);
    const q = at(0.25);
    runInterp(
      'test rambu searah dan sebelum rambu',
      siteIn([], [
        { setSpeedSigns: [sign(15)] },
        { roadLimit: { p: p.xy, heading: p.heading } },
        { roadLimit: { p: q.xy, heading: q.heading } },
        { roadLimit: { p: p.xy, heading: null } },
        proc('DT-1', siteSmp(p.xy, p.heading, 10, 1), truck()),
      ]),
    );
    runInterp(
      'test rambu searah tidak berlaku arah balik',
      siteIn([], [{ setSpeedSigns: [sign(15)] }, { roadLimit: { p: p.xy, heading: (p.heading + 180) % 360 } }]),
    );
    runInterp(
      'test rambu menggantikan batas ruas',
      siteIn([], [{ setSpeedSigns: [sign(40)] }, { roadLimit: { p: p.xy, heading: p.heading } }], { E02: 30 }),
    );
    const ring = [
      [-30, -30],
      [30, -30],
      [30, 30],
      [-30, 30],
      [-30, -30],
    ].map(([dx, dy]) => sp.toLonLat(p.xy.x + (dx as number), p.xy.y + (dy as number)));
    const zone = {
      id: 'GF-SZ-T',
      name: 'zona',
      type: 'speed_zone',
      speedLimitKmh: 10,
      materialCode: null,
      loaderUnitId: null,
      nodeId: null,
      isActive: true,
      geometry: { type: 'Polygon', coordinates: [ring] },
    };
    runInterp(
      'test zona speed lebih ketat menang',
      siteIn([zone], [{ setSpeedSigns: [sign(15)] }, proc('DT-1', siteSmp(p.xy, p.heading, 5, 1), truck())]),
    );
    const ops: Op[] = [{ setSpeedSigns: [sign(15)] }];
    for (let s = 0; s <= 31; s++) {
      const r = at(0.6 + s * 0.005);
      ops.push(proc('DT-1', siteSmp(r.xy, r.heading, s < 31 ? 25 : 5, s), truck()));
    }
    runInterp('test overspeed tercatat dengan ref rambu', siteIn([], ops));
  }

  // ---------- roadLimit: 400 rng(81) points over the site roads, with and without heading
  {
    const r = ctx.rng(81);
    const dirs = ['forward', 'reverse', 'both'];
    const signs: Any[] = [];
    for (let k = 0; k < 40; k++) {
      const seg = roads[Math.floor(r() * roads.length)] as (typeof roads)[number];
      let len = 0;
      for (let i = 1; i < seg.pts.length; i++) len += G.dist(seg.pts[i - 1], seg.pts[i]);
      signs.push({
        id: `RS-${k}`,
        segmentId: seg.id,
        offsetM: Math.round(r() * len * 10) / 10,
        direction: dirs[Math.floor(r() * 3)],
        kmh: 10 + 5 * Math.floor(r() * 8),
      });
    }
    const ops: Op[] = [{ setSpeedSigns: signs }];
    for (let n = 0; n < 400; n++) {
      const seg = roads[Math.floor(r() * roads.length)] as (typeof roads)[number];
      const i = 1 + Math.floor(r() * Math.max(1, seg.pts.length - 1));
      const a = seg.pts[Math.min(i - 1, seg.pts.length - 1)] as XY;
      const b = seg.pts[Math.min(i, seg.pts.length - 1)] as XY;
      const t = r();
      const off = (r() - 0.5) * 80; // some points fall off the road
      const p = { x: a.x + (b.x - a.x) * t + off, y: a.y + (b.y - a.y) * t - off * 0.5 };
      const along = G.headingDeg(a, b) as number;
      const h = r() < 0.5 ? along : r() < 0.5 ? (along + 180) % 360 : Math.round(r() * 3600) / 10;
      ops.push({ roadLimit: { p, heading: h } });
      ops.push({ roadLimit: { p, heading: null } });
    }
    runInterp('gen roadLimit site', siteIn([], ops));
  }

  // ---------- generated multi-unit sequence (every class, paired and unpaired areas, gaps, duplicates)
  const W_F2 = box('GF-LZ-02', 'loading', 500, 500, 600, 600, { loaderUnitId: 'EX-02', materialCode: 'COAL', speedLimitKmh: 15 });
  const W_P2 = box('GF-DZ-C1', 'dumping', 1500, 500, 1600, 600, { materialCode: null });
  const SZ = box('GF-SZ-1', 'speed_zone', 800, -50, 1200, 150, { speedLimitKmh: 20, materialCode: null });
  const RZ = box('GF-RZ-1', 'restricted', 3000, 0, 3100, 100, { materialCode: null });
  const FZ = box('GF-FZ-1', 'facility', -500, 0, -400, 100, { materialCode: null, speedLimitKmh: 10 });
  const W_F3 = box('GF-LZ-03', 'loading', 300, -300, 400, -200, { loaderUnitId: 'EX-03', isActive: false });
  const genGeofences = [W_F, D_F, W_P, D_P, W_F2, W_P2, SZ, RZ, FZ, W_F3];
  const lonlat = (x: number, y: number) => tp.toLonLat(x, y);
  const genRoads = [
    { id: 'G1', road: 'HR-1', speedLimitKmh: 40, widthM: 20, coordinates: [lonlat(100, 50), lonlat(1000, 50), lonlat(2000, 50)] },
    { id: 'G2', road: 'HR-2', speedLimitKmh: 30, widthM: null, coordinates: [lonlat(600, 550), lonlat(1500, 550)] },
    { id: 'G3', road: 'HR-3', speedLimitKmh: 25, widthM: 10, coordinates: [lonlat(2100, 50), lonlat(3050, 50), lonlat(3500, 50)] },
  ];
  const genSigns = [
    { id: 'RS-1', segmentId: 'G1', offsetM: 500, direction: 'forward', kmh: 25 },
    { id: 'RS-2', segmentId: 'G1', offsetM: 1500, direction: 'both', kmh: 35 },
    { id: 'RS-3', segmentId: 'G2', offsetM: 300, direction: 'reverse', kmh: 20 },
  ];

  type Wp = { x: number; y: number; kmh: number; dwell?: number };
  // positions every 2 s along waypoints (dwell = stopped samples at the waypoint)
  function track(wps: Wp[], rnd: Rng): { x: number; y: number; kmh: number }[] {
    const out: { x: number; y: number; kmh: number }[] = [];
    for (let k = 0; k < wps.length; k++) {
      const w = wps[k] as Wp;
      for (let d = 0; d < (w.dwell ?? 0); d++)
        out.push({ x: w.x + (rnd() - 0.5) * 2, y: w.y + (rnd() - 0.5) * 2, kmh: rnd() < 0.8 ? 0 : 2 });
      const n = wps[k + 1];
      if (!n) continue;
      const len = Math.hypot(n.x - w.x, n.y - w.y);
      const stepM = (n.kmh / 3.6) * 2;
      const steps = Math.max(1, Math.ceil(len / stepM));
      for (let j = 1; j <= steps; j++)
        out.push({ x: w.x + ((n.x - w.x) * j) / steps, y: w.y + ((n.y - w.y) * j) / steps, kmh: n.kmh + (rnd() - 0.5) * 4 });
    }
    return out;
  }

  function genOps(seed: number): Op[] {
    const rnd = ctx.rng(seed);
    const pairedTrip: Wp[] = [
      { x: 50, y: -60, kmh: 20 },
      { x: 50, y: -15, kmh: 10, dwell: 12 },
      { x: 55, y: 55, kmh: 8, dwell: 40 },
      { x: 100, y: 50, kmh: 15 },
      { x: 1000, y: 50, kmh: 48 },
      { x: 2000, y: -15, kmh: 30, dwell: 10 },
      { x: 2050, y: 50, kmh: 8, dwell: 20 },
      { x: 2100, y: 50, kmh: 15 },
      { x: 2000, y: 50, kmh: 30 },
      { x: 100, y: 50, kmh: 45 },
      { x: 50, y: -15, kmh: 20, dwell: 5 },
    ];
    const unpairedTrip: Wp[] = [
      { x: 550, y: 400, kmh: 20, dwell: 6 },
      { x: 553, y: 553, kmh: 6, dwell: 40 },
      { x: 600, y: 550, kmh: 15 },
      { x: 1500, y: 550, kmh: 40 },
      { x: 1550, y: 550, kmh: 8, dwell: 20 },
      { x: 1650, y: 550, kmh: 15 },
      { x: 1500, y: 550, kmh: 25 },
      { x: 600, y: 550, kmh: 38 },
      { x: 550, y: 450, kmh: 10, dwell: 8 },
    ];
    const foreignTrip: Wp[] = [
      { x: 2200, y: 50, kmh: 30 },
      { x: 2050, y: -15, kmh: 20, dwell: 15 },
      { x: 2050, y: 50, kmh: 6, dwell: 15 },
      { x: 2050, y: 150, kmh: 20 },
      { x: 50, y: -15, kmh: 50, dwell: 15 },
      { x: 50, y: 50, kmh: 8, dwell: 30 },
      { x: 50, y: 150, kmh: 20 },
    ];
    const speeder: Wp[] = [
      { x: 100, y: 50, kmh: 20 },
      { x: 2000, y: 50, kmh: 60 },
      { x: 3050, y: 50, kmh: 45, dwell: 10 },
      { x: 3500, y: 50, kmh: 40 },
      { x: -450, y: 50, kmh: 55, dwell: 200 },
    ];
    const units: { id: string; meta: () => Any; path: { x: number; y: number; kmh: number }[]; fuel: boolean }[] = [];
    let dt2Status: string = 'operating';
    units.push({
      id: 'DT-1',
      meta: () => ({ id: 'DT-1', cls: 'dump_truck', fleetId: 'F1', targets: { loadGeofenceId: 'GF-LZ-01', dumpGeofenceId: 'GF-DZ-T1' } }),
      path: [...track(pairedTrip, rnd), ...track(pairedTrip, rnd)],
      fuel: true,
    });
    units.push({
      id: 'DT-2',
      meta: () => ({ id: 'DT-2', cls: 'adt', fleetId: 'F2', opStatus: dt2Status }),
      path: [...track(unpairedTrip, rnd), ...track(unpairedTrip, rnd)],
      fuel: true,
    });
    units.push({
      id: 'DT-3',
      meta: () => ({
        id: 'DT-3',
        cls: 'dump_truck',
        fleetId: 'F3',
        opStatus: 'operating',
        targets: { loadGeofenceId: 'GF-LZ-02', dumpGeofenceId: 'GF-DZ-C1' },
      }),
      path: track(foreignTrip, rnd),
      fuel: false,
    });
    units.push({
      id: 'EX-01',
      meta: () => ({ id: 'EX-01', cls: 'excavator', fleetId: null, opStatus: 'operating' }),
      path: track([{ x: 50, y: 50, kmh: 0, dwell: 300 }, { x: 60, y: 60, kmh: 2, dwell: 200 }], rnd),
      fuel: true,
    });
    units.push({
      id: 'EX-02',
      meta: () => ({ id: 'EX-02', cls: 'wheel_loader', fleetId: null }),
      path: track([{ x: 550, y: 560, kmh: 0, dwell: 500 }], rnd),
      fuel: false,
    });
    units.push({
      id: 'WT-1',
      meta: () => ({ id: 'WT-1', cls: 'water_truck', fleetId: null, opStatus: 'operating' }),
      path: track(speeder, rnd),
      fuel: true,
    });
    units.push({
      id: 'DZ-1',
      meta: () => ({ id: 'DZ-1', cls: 'dozer', fleetId: null, opStatus: 'standby' }),
      path: track([{ x: 3050, y: 50, kmh: 0, dwell: 250 }, { x: 3200, y: 80, kmh: 5, dwell: 250 }], rnd),
      fuel: true,
    });
    units.push({
      id: 'GS-1',
      meta: () => ({ id: 'GS-1', cls: 'genset', fleetId: null, opStatus: 'operating' }),
      path: track([{ x: -450, y: 50, kmh: 0, dwell: 500 }], rnd),
      fuel: false,
    });
    units.push({
      id: 'TL-1',
      meta: () => ({ id: 'TL-1', cls: 'tower_light', fleetId: null }),
      path: track([{ x: 1000, y: 0, kmh: 0, dwell: 500 }], rnd),
      fuel: false,
    });
    const ops: Op[] = [{ setSpeedSigns: genSigns }];
    const total: Record<string, number> = {};
    const sec: Record<string, number> = {};
    const prevTs: Record<string, number> = {};
    const maxLen = Math.max(...units.map((u) => u.path.length));
    for (let n = 0; n < maxLen; n++) {
      if (n === 150) dt2Status = 'standby';
      if (n === 260) dt2Status = 'delay';
      if (n === 320) dt2Status = 'breakdown';
      if (n === 380) dt2Status = 'operating';
      if (n === 200)
        ops.push({
          setRules: {
            ...I.DEFAULT_INTERPRETER_RULES,
            queue: { radius_m: 200, max_speed_kmh: 5 },
            idle: { min_minutes: 2, max_speed_kmh: 2, excluded_geofence_types: ['loading'] },
          },
        });
      for (const u of units) {
        const pos = u.path[n];
        if (!pos) continue;
        // 2 s steps; sometimes a 40 s or 150 s gap, sometimes a duplicate or late sample
        const roll = rnd();
        let s = (sec[u.id] ?? 0) + 2;
        if (roll < 0.01) s += 148;
        else if (roll < 0.03) s += 38;
        const late = roll > 0.985 && prevTs[u.id] !== undefined;
        if (!late) sec[u.id] = s;
        const ts = late ? (prevTs[u.id] as number) - (roll > 0.993 ? 0 : 1000) : T0 + s * 1000;
        if (!late) prevTs[u.id] = ts;
        const [lon, lat] = tp.toLonLat(pos.x, pos.y);
        const sample: Sample = {
          ts,
          lon,
          lat,
          speedKmh: Math.max(0, Math.round(pos.kmh * 10) / 10),
          headingDeg: Math.floor(rnd() * 360),
          ignition: u.id === 'TL-1' ? n % 120 < 60 : rnd() > 0.04,
        };
        if (u.fuel) {
          sample.fuelInLph = Math.round(rnd() * 600) / 10;
          sample.fuelOutLph = Math.round(rnd() * 300) / 10;
          if (rnd() < 0.8) {
            const j = rnd();
            total[u.id] = (total[u.id] ?? 1000) + (j < 0.03 ? 15 : j < 0.06 ? -2 : Math.round(rnd() * 100) / 1000);
            sample.fuelTotalL = total[u.id];
          }
        }
        if (u.id.startsWith('DT') && rnd() < 0.5) sample.payload = Math.round(rnd() * 600) / 10;
        ops.push(proc(u.id, sample, u.meta()));
      }
    }
    return ops;
  }

  const genIn = (ops: Op[]): InterpIn => ({
    origin: tOrigin,
    geofences: genGeofences,
    roads: genRoads,
    dumpPoints: [
      ['GF-DZ-T1', { x: 2050, y: 50 }],
      ['GF-DZ-C1', { x: 1550, y: 550 }],
    ],
    ops,
  });
  runInterp('gen sequence', genIn(genOps(91)));
  {
    const ops = genOps(91);
    const half = Math.floor(ops.length / 2);
    runInterp('gen sequence restore', genIn([...ops.slice(0, half), { restore: true }, ...ops.slice(half)]));
  }
  {
    // restore with custom rules passed to the constructor
    const ops = genOps(92);
    const half = Math.floor(ops.length / 3);
    runInterp('gen sequence custom rules restore', {
      ...genIn([...ops.slice(0, half), { restore: true }, ...ops.slice(half)]),
      rules: {
        overspeed: { tolerance_kmh: 1, min_duration_s: 2, severity: { minor_max_over_kmh: 5, major_max_over_kmh: 12 } },
        idle: { min_minutes: 1, max_speed_kmh: 1, excluded_geofence_types: ['dumping'] },
        queue: { radius_m: 120, max_speed_kmh: 3 },
        ritase: { min_load_dwell_s: 30, min_dump_dwell_s: 10, max_cycle_min: 10 },
      },
    });
  }
}
