// fleet-plan.ts (planSteps, planSpeedKmh, travelMinutes, fleetCycleBase, fleetPlanFigures, toCalibration,
// dominantTruckModel) and the calibration half of loader-replacement.ts (loaderSwapBase, loaderSwapCalibration).
// Old test files: fleet-plan.test.ts and loader-replacement.test.ts. "real" cases use the five seed fleets of
// data/master/fleets.json over the data/site road network (routes.json), the seed equipment models and units, all read
// from <ref> with git show. "gen" cases are generated (seeded PRNG): random route steps, grades and fleet sizes.
// planSteps works on the road network of the graph vector file (fixtures edges and nodes of graph.json), so its input
// is only the edge list.
import { execFileSync } from 'node:child_process';
import type { Ctx } from '../export.ts';

type Ref = { edge: string; dir: 'forward' | 'reverse' };
type Speed = {
  loaded_flat: number;
  loaded_up8: number;
  empty_flat: number;
  empty_up8: number;
  down_loaded_max: number;
  down_empty_max: number;
};
type Step = { lengthM: number; speedLimitKmh: number; gradePct: number };
type Model = {
  id: string;
  payload?: Record<string, number>;
  speed?: Speed;
  passes?: Record<string, number>;
  cycle_s?: number;
  dump_s?: number;
  fuel?: { working_lph: number };
};
type Fleet = {
  id: string;
  load_geofence: string;
  material: string;
  haul_route: string;
  return_route: string;
  initial_trucks: string[];
  calibration: Record<string, unknown>;
};
type Route = { id: string; fleet: string | null; from_node: string; to_node: string; edges: Ref[] };
type Base = {
  passes: number;
  loadMin: number;
  haulLoadedMin: number;
  dumpMin: number;
  returnEmptyMin: number;
  cycleMinNoQueue: number;
  haulKm: number;
};
type Plan = Record<string, unknown>;
type Cal = Record<string, unknown>;
type PlanMod = {
  planSteps: (g: unknown, refs: Ref[]) => Step[];
  planSpeedKmh: (s: Speed, grade: number, loaded: boolean) => number;
  travelMinutes: (steps: Step[], s: Speed, loaded: boolean) => number;
  fleetCycleBase: (p: Record<string, unknown>) => Base;
  fleetPlanFigures: (b: Pick<Base, 'loadMin' | 'cycleMinNoQueue'>, p: Record<string, unknown>) => Plan;
  toCalibration: (b: Base, p: Plan, m: Record<string, unknown>) => Cal;
  dominantTruckModel: (
    m: string[],
    passes: Record<string, number> | null,
    payloads: Record<string, Record<string, number>>,
    material: string,
  ) => string | null;
};
type SwapMod = {
  loaderSwapBase: (cal: Cal, l: { passes: number; loaderCycleS: number }) => Base;
  loaderSwapCalibration: (cal: Cal, l: { passes: number; loaderCycleS: number }, p: Record<string, unknown>) => Cal;
};
type F = { properties: Record<string, unknown>; geometry: { coordinates: unknown } };

const EDGE_KEYS = [
  'id',
  'road',
  'road_name',
  'from_node',
  'to_node',
  'kind',
  'length_m',
  'speed_limit_kmh',
  'grade_pct',
  'two_way',
  'active',
];

function gitJson(path: string): any {
  const repo = process.env.OLD_REPO as string;
  const ref = process.env.OLD_REF ?? 'dev';
  return JSON.parse(
    execFileSync('git', ['-C', repo, 'show', `${ref}:${path}`], { encoding: 'utf8', maxBuffer: 64 << 20 }),
  );
}

export async function build(root: Ctx): Promise<void> {
  // case names must be unique over the whole file: prefix each with its function
  const ctx = { ...root, case: (fn: string, name: string, input: unknown, thunk: () => unknown) => root.case(fn, `${fn}: ${name}`, input, thunk) };
  const plan =(await ctx.domain('fleet-plan.ts')) as unknown as PlanMod;
  const swap = (await ctx.domain('loader-replacement.ts')) as unknown as SwapMod;
  const graph = (await ctx.domain('graph.ts')) as { RoadGraph: new (e: unknown, n: unknown) => unknown };

  const edges = (ctx.siteFile('road-network.geojson') as { features: F[] }).features.map((f) => {
    const e: Record<string, unknown> = {};
    for (const k of EDGE_KEYS) if (k in f.properties) e[k] = f.properties[k];
    e.coordinates = f.geometry.coordinates;
    return e;
  });
  const nodes = (ctx.siteFile('road-nodes.geojson') as { features: F[] }).features.map((f) => ({
    id: f.properties.id,
    kind: f.properties.kind,
    name: f.properties.name,
    coordinates: f.geometry.coordinates,
  }));
  const g = new graph.RoadGraph(edges, nodes);

  const routes = (ctx.siteFile('routes.json') as { routes: Route[] }).routes;
  const route = (id: string) => routes.find((r) => r.id === id) as Route;
  const fleets = gitJson('data/master/fleets.json').fleets as Fleet[];
  const models = new Map((gitJson('data/master/equipment-models.json').models as Model[]).map((m) => [m.id, m]));
  // load time per truck is set on the loading front (Site Editor), not taken from an excavator (dev cb54d43)
  const loadMinOf = new Map(
    (ctx.siteFile('geofences.geojson') as { features: F[] }).features.map((f) => [
      String(f.properties.id),
      f.properties.load_min as number | undefined,
    ]),
  );
  const rng = ctx.rng(20261209);
  const pick = <T>(xs: T[]): T => xs[Math.floor(rng() * xs.length)] as T;
  const between = (lo: number, hi: number, d = 1): number => Number((lo + rng() * (hi - lo)).toFixed(d));

  // ---- planSteps: the ten fleet routes, then the same routes reversed (reverse refs flip the grade), then a bad edge.
  for (const r of routes.filter((x) => x.fleet)) {
    ctx.case('planSteps', `real ${r.id}`, { edges: r.edges }, () => plan.planSteps(g, r.edges));
    const back: Ref[] = [...r.edges]
      .reverse()
      .map((e) => ({ edge: e.edge, dir: e.dir === 'forward' ? 'reverse' : 'forward' }));
    ctx.case('planSteps', `real ${r.id} reversed`, { edges: back }, () => plan.planSteps(g, back));
  }
  ctx.case('planSteps', 'empty route', { edges: [] }, () => plan.planSteps(g, []));
  const bad: Ref[] = [{ edge: 'E-NOPE', dir: 'forward' }];
  ctx.case('planSteps', 'unknown edge throws', { edges: bad }, () => plan.planSteps(g, bad));

  // ---- planSpeedKmh and travelMinutes over the seed truck models
  // dump trucks only: other classes (grader, water truck, ...) have another speed spec
  const truckModels = [...models.values()].filter((m) => m.speed && 'loaded_flat' in m.speed && m.payload);
  const grades = [-20, -12, -5, -1.6, -1.5, -1.4, 0, 1.4, 1.5, 1.6, 3, 4.5, 8, 9.9, 10, 10.1, 14, 25];
  for (const m of truckModels)
    for (const gr of grades)
      for (const loaded of [true, false])
        ctx.case('planSpeedKmh', `${m.id} grade ${gr} ${loaded ? 'loaded' : 'empty'}`, { speeds: m.speed, gradePct: gr, loaded }, () =>
          plan.planSpeedKmh(m.speed as Speed, gr, loaded),
        );
  const slow: Speed = { loaded_flat: 10, loaded_up8: 2, empty_flat: 9, empty_up8: 1, down_loaded_max: 5, down_empty_max: 4 };
  for (const gr of [-9, 0, 6, 12])
    ctx.case('planSpeedKmh', `floor at 8, grade ${gr}`, { speeds: slow, gradePct: gr, loaded: true }, () =>
      plan.planSpeedKmh(slow, gr, true),
    );

  for (const m of truckModels)
    for (const r of routes.filter((x) => x.fleet))
      for (const loaded of [true, false]) {
        const steps = plan.planSteps(g, r.edges);
        ctx.case('travelMinutes', `real ${m.id} ${r.id} ${loaded ? 'loaded' : 'empty'}`, { steps, speeds: m.speed, loaded }, () =>
          plan.travelMinutes(steps, m.speed as Speed, loaded),
        );
      }
  ctx.case('travelMinutes', 'no steps is 0', { steps: [], speeds: truckModels[0]?.speed, loaded: true }, () =>
    plan.travelMinutes([], truckModels[0]?.speed as Speed, true),
  );
  for (let i = 0; i < 40; i++) {
    const steps: Step[] = Array.from({ length: 1 + Math.floor(rng() * 8) }, () => ({
      lengthM: between(20, 1800, 2),
      speedLimitKmh: pick([10, 15, 20, 25, 30, 40, 50, 60]),
      gradePct: between(-12, 14),
    }));
    const m = pick(truckModels);
    const loaded = rng() < 0.5;
    ctx.case('travelMinutes', `gen ${i}`, { steps, speeds: m.speed, loaded }, () =>
      plan.travelMinutes(steps, m.speed as Speed, loaded),
    );
  }

  // ---- fleetCycleBase / fleetPlanFigures / toCalibration over the seed fleets
  type Seed = { f: Fleet; base: Base; truckModel: string; payload: number; truckLph: number; loaderLph: number };
  const seeds: Seed[] = [];
  for (const f of fleets) {
    const truckModel = String(f.calibration.truck_model);
    const tm = models.get(truckModel) as Model;
    const input = {
      loadMin: loadMinOf.get(f.load_geofence) as number,
      truckDumpS: tm.dump_s ?? 0,
      speeds: tm.speed,
      haul: plan.planSteps(g, route(f.haul_route).edges),
      ret: plan.planSteps(g, route(f.return_route).edges),
    };
    let base: Base | undefined;
    ctx.case('fleetCycleBase', `real ${f.id}`, input, () => {
      base = plan.fleetCycleBase(input);
      return base;
    });
    seeds.push({
      f,
      base: base as Base,
      truckModel,
      payload: tm.payload?.[f.material] ?? 0,
      truckLph: tm.fuel?.working_lph ?? 0,
      loaderLph: 0,
    });
  }
  for (let i = 0; i < 40; i++) {
    const m = pick(truckModels);
    const steps = (n: number): Step[] =>
      Array.from({ length: n }, () => ({
        lengthM: between(20, 1800, 2),
        speedLimitKmh: pick([10, 15, 20, 25, 30, 40, 50, 60]),
        gradePct: between(-12, 14),
      }));
    const input: Record<string, unknown> = {
      loadMin: between(1.5, 6, 2),
      truckDumpS: pick([45, 60, 75]),
      speeds: m.speed,
      haul: steps(1 + Math.floor(rng() * 7)),
      ret: steps(Math.floor(rng() * 7)),
    };
    // passes is only kept for the history of old calibrations; most fleets leave it out (0)
    if (rng() < 0.3) input.passes = pick([3, 4, 5, 6, 8]);
    ctx.case('fleetCycleBase', `gen ${i}`, input, () => plan.fleetCycleBase(input));
  }

  for (const s of seeds) {
    for (const trucks of [0, 1, 3, 4, 7, 9, 12, 20]) {
      const p = { trucks, payload: s.payload, truckWorkingLph: s.truckLph, loaderWorkingLph: s.loaderLph };
      const input = { base: { loadMin: s.base.loadMin, cycleMinNoQueue: s.base.cycleMinNoQueue }, p };
      ctx.case('fleetPlanFigures', `real ${s.f.id} trucks ${trucks}`, input, () =>
        plan.fleetPlanFigures(input.base, p),
      );
      let figures: Plan = {};
      const meta = { truckModel: s.truckModel, unitLabel: String(s.f.calibration.unit), note: 'uji' };
      const tcIn = { base: s.base, plan: (figures = plan.fleetPlanFigures(input.base, p)), meta };
      ctx.case('toCalibration', `real ${s.f.id} trucks ${trucks}`, tcIn, () => plan.toCalibration(s.base, figures, meta));
    }
  }
  const s0 = seeds[0] as Seed;
  ctx.case(
    'fleetPlanFigures',
    'hours 8',
    { base: s0.base, p: { trucks: 5, payload: 40, truckWorkingLph: 52, loaderWorkingLph: 48, hours: 8 } },
    () => plan.fleetPlanFigures(s0.base, { trucks: 5, payload: 40, truckWorkingLph: 52, loaderWorkingLph: 48, hours: 8 }),
  );
  ctx.case('fleetPlanFigures', 'negative trucks count as 0', { base: s0.base, p: { trucks: -3, payload: 40, truckWorkingLph: 52, loaderWorkingLph: 48 } }, () =>
    plan.fleetPlanFigures(s0.base, { trucks: -3, payload: 40, truckWorkingLph: 52, loaderWorkingLph: 48 }),
  );
  ctx.case('fleetPlanFigures', 'no payload', { base: s0.base, p: { trucks: 4, payload: 0, truckWorkingLph: 52, loaderWorkingLph: 48 } }, () =>
    plan.fleetPlanFigures(s0.base, { trucks: 4, payload: 0, truckWorkingLph: 52, loaderWorkingLph: 48 }),
  );
  for (let i = 0; i < 60; i++) {
    const base = { loadMin: between(1.5, 6, 3), cycleMinNoQueue: between(10, 40, 3) };
    const p = {
      trucks: Math.floor(rng() * 14),
      payload: pick([0, 24, 30, 40, 55.5]),
      truckWorkingLph: pick([0, 40, 52, 61.5]),
      loaderWorkingLph: pick([0, 48, 90]),
    };
    ctx.case('fleetPlanFigures', `gen ${i}`, { base, p }, () => plan.fleetPlanFigures(base, p));
    const fullBase: Base = {
      passes: pick([4, 5, 6, 8]),
      loadMin: base.loadMin,
      haulLoadedMin: between(4, 15, 3),
      dumpMin: between(0.8, 2, 3),
      returnEmptyMin: between(3, 13, 3),
      cycleMinNoQueue: base.cycleMinNoQueue,
      haulKm: between(0.5, 7, 4),
    };
    const figures = plan.fleetPlanFigures(base, p);
    const meta = { truckModel: pick(['HD785-7', 'HD465-7R', 'FMX440-8x4']), unitLabel: pick(['BCM', 'ton']), note: `gen ${i}` };
    ctx.case('toCalibration', `gen ${i}`, { base: fullBase, plan: figures, meta }, () =>
      plan.toCalibration(fullBase, figures, meta),
    );
  }

  // ---- dominantTruckModel: fleet-plan.test.ts, then ties and ordering
  const passesOf = (id: string) => (models.get(id) as Model).passes as Record<string, number>;
  const payloads = Object.fromEntries(
    [...models.values()].filter((m) => m.payload).map((m) => [m.id, m.payload as Record<string, number>]),
  );
  const dom = (name: string, truckModels: string[], passes: Record<string, number> | null, material: string) =>
    ctx.case('dominantTruckModel', name, { truckModels, passes, payloads, material }, () =>
      plan.dominantTruckModel(truckModels, passes, payloads, material),
    );
  dom('test no trucks COAL PC850', [], passesOf('PC850-8'), 'COAL');
  dom('test no trucks OB PC850', [], passesOf('PC850-8'), 'OB');
  dom('test majority', ['HD785-7', 'HD465-7R', 'HD465-7R'], passesOf('PC1250-8'), 'OB');
  dom('test none fits', [], passesOf('PC1250-8'), 'COAL');
  dom('tie takes the smaller code', ['HD785-7', 'HD465-7R'], passesOf('PC1250-8'), 'OB');
  dom('tie of three', ['HD785-7', 'FMX440-8x4', 'HD465-7R'], {}, 'OB');
  dom('single truck', ['FMX440-8x4'], {}, 'COAL');
  dom('no passes', [], {}, 'OB');
  dom('passes order decides', [], { 'FMX440-8x4': 8, 'HD465-7R': 6 }, 'OB');
  dom('passes order decides 2', [], { 'HD465-7R': 6, 'FMX440-8x4': 8 }, 'COAL');
  // fleet keyed on a front (no excavator): the first model by code with a payload for the material
  dom('test front COAL', [], null, 'COAL');
  dom('test front OB', [], null, 'OB');
  dom('front unknown material', [], null, 'XX');
  dom('front majority still counts', ['HD785-7', 'HD785-7', 'HD465-7R'], null, 'OB');

  // ---- loaderSwapBase / loaderSwapCalibration: the F2 calibration of loader-replacement.test.ts, the seed ones, generated
  const CAL_F2: Cal = {
    truck_model: 'HD465-7R',
    trucks: 9,
    passes_per_truck: 5,
    haul_km: 2.34,
    load_min: 2.8,
    haul_loaded_min: 8.2,
    dump_min: 1.2,
    return_empty_min: 6.5,
    cycle_time_min_no_queue: 18.7,
    match_factor: 1.36,
    queue_min_per_cycle_est: 6.8,
    loader_hang_min_per_truck_cycle_est: 0,
    productivity_per_hour: 422,
    unit: 'BCM',
    per_shift_est: 4010,
    ritase_per_truck_per_shift: 18.6,
    fuel_ratio_est: 0.92,
    note: 'seed',
  };
  const cals: [string, Cal][] = [['test F2', CAL_F2], ...fleets.map((f): [string, Cal] => [`seed ${f.id}`, f.calibration])];
  for (const [name, cal] of cals) {
    for (const l of [
      { passes: 6, loaderCycleS: 26 },
      { passes: 5, loaderCycleS: 28 },
      { passes: 8, loaderCycleS: 30 },
    ]) {
      ctx.case('loaderSwapBase', `${name} passes ${l.passes}`, { cal, loader: l }, () => swap.loaderSwapBase(cal, l));
      const p = { trucks: Number(cal.trucks) || 4, payload: 24, truckWorkingLph: 52, loaderWorkingLph: 48, note: 'ganti' };
      ctx.case('loaderSwapCalibration', `${name} passes ${l.passes}`, { cal, loader: l, p }, () =>
        swap.loaderSwapCalibration(cal, l, p),
      );
    }
  }
  for (let i = 0; i < 30; i++) {
    const [, cal] = pick(cals);
    const l = { passes: pick([3, 4, 5, 6, 8]), loaderCycleS: between(20, 34, 1) };
    const p = {
      trucks: Math.floor(rng() * 12),
      payload: pick([0, 24, 30, 40]),
      truckWorkingLph: pick([0, 52]),
      loaderWorkingLph: pick([0, 48]),
      note: `gen ${i}`,
    };
    ctx.case('loaderSwapCalibration', `gen ${i}`, { cal, loader: l, p }, () => swap.loaderSwapCalibration(cal, l, p));
  }
}
