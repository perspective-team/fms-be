// fleet-draft.ts (validateFleetDraft, truckFit). Old test file: fleet-draft.test.ts ("test" cases copy its drafts and
// contexts); "gen" cases draw a draft and a context from the same seed data with a seeded PRNG: random loader, material,
// dump, trucks, name, active flag, editing id, truck statuses and edited load areas.
import type { Ctx } from '../export.ts';

type Status = 'operating' | 'breakdown' | 'offline' | 'maintenance' | 'standby' | 'idle' | 'charging' | null;
type Draft = {
  name: string;
  loaderUnitId: string | null;
  materialCode: string | null;
  dumpGeofenceId: string | null;
  truckIds: string[];
  isActive: boolean;
};
type LoadArea = { id: string; nodeId: string | null; isActive: boolean } | null;
type DraftCtx = {
  editingId: string | null;
  fleets: { id: string; name: string; isActive: boolean; loaderUnitId: string; loadGeofenceId: string | null }[];
  loaders: { unitId: string; passes: Record<string, number>; loadArea: LoadArea }[];
  dumps: { id: string; nodeId: string | null; materialCode: string | null; isActive: boolean }[];
  materials: { code: string; isActive: boolean }[];
  trucks: {
    unitId: string;
    modelId: string;
    fleetId: string | null;
    status: Status;
    payloads: Record<string, number>;
  }[];
};
type Mod = {
  validateFleetDraft: (d: Draft, c: DraftCtx) => unknown[];
  truckFit: (t: { modelId: string; payloads: Record<string, number> }, passes: Record<string, number>, m: string) => string;
};

const PASSES: Record<string, Record<string, number>> = {
  'EX-01': { 'HD785-7': 5 },
  'EX-02': { 'HD465-7R': 5, 'HD785-7': 8 },
  'EX-03': { 'FMX440-8x4': 8, 'HD465-7R': 6 },
  'EX-04': { 'HD465-7R': 5, 'HD785-7': 8 },
  'EX-05': { 'FMX440-8x4': 8, 'HD465-7R': 6 },
};
const PAYLOADS: Record<string, Record<string, number>> = {
  'HD785-7': { OB: 40 },
  'HD465-7R': { OB: 24 },
  'FMX440-8x4': { COAL: 30 },
};

function baseCtx(over: Partial<DraftCtx> = {}): DraftCtx {
  const fleet = (n: number, isActive = true) => ({
    id: `F${n}`,
    name: `Fleet EX-0${n}`,
    isActive,
    loaderUnitId: `EX-0${n}`,
    loadGeofenceId: `GF-LZ-0${n}` as string | null,
  });
  const truck = (unitId: string, modelId: string, fleetId: string | null) => ({
    unitId,
    modelId,
    fleetId,
    status: 'operating' as Status,
    payloads: PAYLOADS[modelId] ?? {},
  });
  return {
    editingId: null,
    fleets: [fleet(1), fleet(2), fleet(3), fleet(4), fleet(5, false)],
    loaders: [1, 2, 3, 4, 5].map((n) => ({
      unitId: `EX-0${n}`,
      passes: PASSES[`EX-0${n}`] ?? {},
      loadArea: { id: `GF-LZ-0${n}`, nodeId: `LP0${n}`, isActive: true } as LoadArea,
    })),
    dumps: [
      { id: 'GF-DZ-T1', nodeId: 'DP_T1', materialCode: 'OB', isActive: true },
      { id: 'GF-DZ-T2', nodeId: 'DP_T2', materialCode: 'OB', isActive: true },
      { id: 'GF-DZ-B1', nodeId: 'DP_B1', materialCode: 'OB', isActive: true },
      { id: 'GF-DZ-ROM', nodeId: 'ROM', materialCode: 'COAL', isActive: true },
      { id: 'GF-DZ-X', nodeId: null, materialCode: null, isActive: true },
      { id: 'GF-DZ-LP5', nodeId: 'LP05', materialCode: null, isActive: true },
    ],
    materials: [
      { code: 'OB', isActive: true },
      { code: 'COAL', isActive: true },
    ],
    trucks: [
      truck('DT-101', 'HD785-7', 'F1'),
      truck('DT-201', 'HD465-7R', 'F2'),
      truck('DT-204', 'HD465-7R', 'F2'),
      truck('DT-305', 'FMX440-8x4', null),
      truck('DT-306', 'FMX440-8x4', null),
    ],
    ...over,
  };
}

const baseDraft = (over: Partial<Draft> = {}): Draft => ({
  name: 'Fleet Baru',
  loaderUnitId: 'EX-05',
  materialCode: 'COAL',
  dumpGeofenceId: 'GF-DZ-ROM',
  truckIds: ['DT-305', 'DT-306'],
  isActive: true,
  ...over,
});

export async function build(ctx: Ctx): Promise<void> {
  const mod = (await ctx.domain('fleet-draft.ts')) as unknown as Mod;
  const add = (name: string, d: Draft, c: DraftCtx) =>
    ctx.case('validateFleetDraft', name, { draft: d, ctx: c }, () => mod.validateFleetDraft(d, c));

  // fleet-draft.test.ts, in order
  add('test passes', baseDraft(), baseCtx());
  add('test loader in use', baseDraft({ loaderUnitId: 'EX-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: [] }), baseCtx());
  add(
    'test loader in use, editing own fleet',
    baseDraft({ name: 'Fleet EX-02', loaderUnitId: 'EX-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: [] }),
    baseCtx({ editingId: 'F2' }),
  );
  const c1 = baseCtx();
  (c1.fleets.find((f) => f.id === 'F5') as { isActive: boolean }).isActive = true;
  add('test inactive fleet turned active uses EX-05', baseDraft(), c1);
  const c2 = baseCtx();
  (c2.loaders.find((l) => l.unitId === 'EX-05') as { loadArea: LoadArea }).loadArea = { id: 'GF-LZ-01', nodeId: 'LP01', isActive: true };
  add('test same load area counts as used', baseDraft({ dumpGeofenceId: 'GF-DZ-ROM' }), c2);
  const c3 = baseCtx();
  (c3.loaders.find((l) => l.unitId === 'EX-05') as { loadArea: LoadArea }).loadArea = null;
  add('test loader without load area', baseDraft(), c3);
  const c4 = baseCtx();
  (c4.loaders.find((l) => l.unitId === 'EX-05') as { loadArea: LoadArea }).loadArea = { id: 'GF-LZ-05', nodeId: null, isActive: true };
  add('test load area without node', baseDraft(), c4);
  add('test dump without node', baseDraft({ dumpGeofenceId: 'GF-DZ-X' }), baseCtx());
  add('test dump material mismatch', baseDraft({ dumpGeofenceId: 'GF-DZ-B1' }), baseCtx());
  add('test dump same as load', baseDraft({ dumpGeofenceId: 'GF-DZ-LP5' }), baseCtx());
  add('test dump required', baseDraft({ dumpGeofenceId: null }), baseCtx());
  add('test truck model incompatible', baseDraft({ truckIds: ['DT-101'] }), baseCtx());
  add('test truck no payload', baseDraft({ truckIds: ['DT-201'] }), baseCtx());
  const c5 = baseCtx();
  (c5.trucks.find((x) => x.unitId === 'DT-306') as { status: Status }).status = 'breakdown';
  add('test truck breakdown not in a fleet', baseDraft(), c5);
  const c6 = baseCtx({ editingId: 'F2' });
  (c6.trucks.find((x) => x.unitId === 'DT-204') as { status: Status }).status = 'breakdown';
  add(
    'test truck breakdown already in the fleet',
    baseDraft({ name: 'Fleet EX-02', loaderUnitId: 'EX-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: ['DT-201', 'DT-204'] }),
    c6,
  );
  add('test name taken', baseDraft({ name: ' fleet ex-01 ' }), baseCtx());
  add('test name too short', baseDraft({ name: 'ab' }), baseCtx());
  add('test inactive with trucks', baseDraft({ isActive: false }), baseCtx());
  add('test inactive without trucks', baseDraft({ isActive: false, truckIds: [] }), baseCtx());
  add('test loader required', baseDraft({ loaderUnitId: null }), baseCtx());
  add('test material required', baseDraft({ materialCode: null }), baseCtx());
  add('test material inactive', baseDraft(), baseCtx({ materials: [{ code: 'COAL', isActive: false }] }));

  // truckFit
  const fit = (name: string, modelId: string, payloads: Record<string, number>, passes: Record<string, number>, m: string) =>
    ctx.case('truckFit', name, { truck: { modelId, payloads }, passes, material: m }, () =>
      mod.truckFit({ modelId, payloads }, passes, m),
    );
  fit('test ok', 'FMX440-8x4', { COAL: 30 }, PASSES['EX-05'] as Record<string, number>, 'COAL');
  fit('test model incompatible', 'HD785-7', { OB: 40 }, PASSES['EX-05'] as Record<string, number>, 'COAL');
  fit('test no payload', 'HD465-7R', { OB: 24 }, PASSES['EX-05'] as Record<string, number>, 'COAL');
  fit('zero passes', 'FMX440-8x4', { COAL: 30 }, { 'FMX440-8x4': 0 }, 'COAL');
  fit('zero payload', 'FMX440-8x4', { COAL: 0 }, PASSES['EX-05'] as Record<string, number>, 'COAL');
  fit('negative payload', 'FMX440-8x4', { COAL: -1 }, PASSES['EX-05'] as Record<string, number>, 'COAL');

  // generated drafts over mutated contexts
  const rng = ctx.rng(20261207);
  const pick = <T>(xs: T[]): T => xs[Math.floor(rng() * xs.length)] as T;
  const names = ['Fleet Baru', ' fleet ex-01 ', 'ab', '   ', '', 'Fleet EX-02', 'FLEET EX-05', 'Fleet Uji', 'x'.repeat(61)];
  const loaders: (string | null)[] = [null, 'EX-01', 'EX-02', 'EX-03', 'EX-04', 'EX-05', 'EX-99'];
  const materials: (string | null)[] = [null, 'OB', 'COAL', 'XX'];
  const dumps: (string | null)[] = [null, 'GF-DZ-T1', 'GF-DZ-T2', 'GF-DZ-B1', 'GF-DZ-ROM', 'GF-DZ-X', 'GF-DZ-LP5', 'GF-DZ-NOPE'];
  const truckPool = ['DT-101', 'DT-201', 'DT-204', 'DT-305', 'DT-306', 'DT-999'];
  const statuses: Status[] = ['operating', 'operating', 'breakdown', 'offline', 'maintenance', 'standby', null];
  for (let i = 0; i < 400; i++) {
    const c = baseCtx({ editingId: pick<string | null>([null, null, 'F1', 'F2', 'F3', 'F5']) });
    for (const t of c.trucks) t.status = pick(statuses);
    for (const f of c.fleets) if (rng() < 0.2) f.isActive = !f.isActive;
    for (const l of c.loaders) {
      const r = rng();
      if (r < 0.1) l.loadArea = null;
      else if (r < 0.2 && l.loadArea) l.loadArea = { ...l.loadArea, nodeId: null };
      else if (r < 0.3 && l.loadArea) l.loadArea = { ...l.loadArea, isActive: false };
      else if (r < 0.4 && l.loadArea) l.loadArea = { ...l.loadArea, id: 'GF-LZ-01' };
    }
    for (const m of c.materials) if (rng() < 0.1) m.isActive = false;
    for (const d of c.dumps) if (rng() < 0.1) d.isActive = false;
    const truckIds = truckPool.filter(() => rng() < 0.35);
    add(
      `gen ${i}`,
      {
        name: pick(names),
        loaderUnitId: pick(loaders),
        materialCode: pick(materials),
        dumpGeofenceId: pick(dumps),
        truckIds,
        isActive: rng() < 0.7,
      },
      c,
    );
  }
}
