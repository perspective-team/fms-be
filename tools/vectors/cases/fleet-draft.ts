// fleet-draft.ts (validateFleetDraft, truckFit). Old test file: fleet-draft.test.ts ("test" cases copy its drafts and
// contexts; dev cb54d43, fleets keyed on a loading front); "gen" cases draw a draft and a context from the same seed data
// with a seeded PRNG: random front, material, dump, trucks, name, active flag, editing id, truck statuses and edited fronts.
import type { Ctx } from '../export.ts';

type Status = 'operating' | 'breakdown' | 'offline' | 'maintenance' | 'standby' | 'idle' | 'charging' | null;
type Draft = {
  name: string;
  loadGeofenceId: string | null;
  materialCode: string | null;
  dumpGeofenceId: string | null;
  truckIds: string[];
  isActive: boolean;
};
type Front = { id: string; nodeId: string | null; isActive: boolean };
type Move = { unitId: string; fleetId: string | null };
type DraftCtx = {
  editingId: string | null;
  maxTrucks: number;
  moves: Move[];
  fleets: { id: string; name: string; isActive: boolean; loadGeofenceId: string }[];
  fronts: Front[];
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
  fleetOverLimit: (p: { fleetId: string | null; inFleet: string[]; asked: string[]; moves: Move[]; max: number }) => string[] | null;
  truckFit: (t: { modelId: string; payloads: Record<string, number> }, passes: Record<string, number> | null, m: string) => string;
};

const PASSES_EX05: Record<string, number> = { 'FMX440-8x4': 8, 'HD465-7R': 6 };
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
    loadGeofenceId: `GF-LZ-0${n}`,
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
    maxTrucks: 60,
    moves: [],
    fleets: [fleet(1), fleet(2), fleet(3), fleet(4), fleet(5, false)],
    fronts: [1, 2, 3, 4, 5].map((n) => ({ id: `GF-LZ-0${n}`, nodeId: `LP0${n}` as string | null, isActive: true })),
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
  loadGeofenceId: 'GF-LZ-05',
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
  add('test front in use', baseDraft({ loadGeofenceId: 'GF-LZ-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: [] }), baseCtx());
  add(
    'test front in use, editing own fleet',
    baseDraft({ name: 'Fleet EX-02', loadGeofenceId: 'GF-LZ-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: [] }),
    baseCtx({ editingId: 'F2' }),
  );
  const c1 = baseCtx();
  (c1.fleets.find((f) => f.id === 'F5') as { isActive: boolean }).isActive = true;
  add('test inactive fleet turned active uses GF-LZ-05', baseDraft(), c1);
  add('test inactive draft may use a busy front', baseDraft({ isActive: false, truckIds: [] }), c1);
  const c2 = baseCtx();
  (c2.fronts.find((f) => f.id === 'GF-LZ-05') as Front).isActive = false;
  add('test front inactive', baseDraft(), c2);
  add('test front unknown', baseDraft({ loadGeofenceId: 'GF-LZ-99' }), baseCtx());
  const c3 = baseCtx();
  (c3.fronts.find((f) => f.id === 'GF-LZ-05') as Front).nodeId = null;
  add('test front without node', baseDraft(), c3);
  add('test dump without node', baseDraft({ dumpGeofenceId: 'GF-DZ-X' }), baseCtx());
  add('test dump material mismatch', baseDraft({ dumpGeofenceId: 'GF-DZ-B1' }), baseCtx());
  add('test dump same as load', baseDraft({ dumpGeofenceId: 'GF-DZ-LP5' }), baseCtx());
  add('test dump required', baseDraft({ dumpGeofenceId: null }), baseCtx());
  add('test truck no payload', baseDraft({ truckIds: ['DT-201'] }), baseCtx());
  add('test any model with payload', baseDraft({ materialCode: 'OB', dumpGeofenceId: 'GF-DZ-T1', truckIds: ['DT-101', 'DT-201'] }), baseCtx());
  add('test unknown truck', baseDraft({ truckIds: ['DT-999'] }), baseCtx());
  const c5 = baseCtx();
  (c5.trucks.find((x) => x.unitId === 'DT-306') as { status: Status }).status = 'breakdown';
  add('test truck breakdown not in a fleet', baseDraft(), c5);
  const c6 = baseCtx({ editingId: 'F2' });
  (c6.trucks.find((x) => x.unitId === 'DT-204') as { status: Status }).status = 'breakdown';
  add(
    'test truck breakdown already in the fleet',
    baseDraft({ name: 'Fleet EX-02', loadGeofenceId: 'GF-LZ-02', materialCode: 'OB', dumpGeofenceId: 'GF-DZ-B1', truckIds: ['DT-201', 'DT-204'] }),
    c6,
  );
  add('test name taken', baseDraft({ name: ' fleet ex-01 ' }), baseCtx());
  add('test name too short', baseDraft({ name: 'ab' }), baseCtx());
  add('test inactive with trucks', baseDraft({ isActive: false }), baseCtx());
  add('test inactive without trucks', baseDraft({ isActive: false, truckIds: [] }), baseCtx());
  add('test front required', baseDraft({ loadGeofenceId: null }), baseCtx());
  add('test material required', baseDraft({ materialCode: null }), baseCtx());
  add('test material inactive', baseDraft(), baseCtx({ materials: [{ code: 'COAL', isActive: false }] }));

  // the fleet limit: over without and with a truck on its way, one leaving, a lowered limit, before trucks_need_active
  add('limit over', baseDraft(), baseCtx({ maxTrucks: 1 }));
  add('limit over without material, inactive', baseDraft({ materialCode: null, isActive: false }), baseCtx({ maxTrucks: 1 }));
  const f2 = { name: 'Fleet EX-02', loadGeofenceId: 'GF-LZ-02', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM' };
  const mv = (unitId: string, fleetId: string | null): Move => ({ unitId, fleetId });
  add('limit with one coming', baseDraft({ ...f2, truckIds: ['DT-201', 'DT-305'] }), baseCtx({ editingId: 'F2', maxTrucks: 2, moves: [mv('DT-306', 'F2')] }));
  add('limit with one leaving', baseDraft({ ...f2, truckIds: ['DT-201', 'DT-204', 'DT-305'] }), baseCtx({ editingId: 'F2', maxTrucks: 2, moves: [mv('DT-204', null)] }));
  add('limit lowered, no truck added', baseDraft({ ...f2, truckIds: ['DT-201', 'DT-204'] }), baseCtx({ editingId: 'F2', maxTrucks: 1 }));

  const ids = ['A', 'B', 'C', 'D', 'E'];
  const lrng = ctx.rng(20261230);
  const some = () => ids.filter(() => lrng() < 0.45);
  for (let i = 0; i < 300; i++) {
    const p = {
      fleetId: lrng() < 0.2 ? null : 'F1',
      inFleet: some(),
      asked: [...some(), ...(lrng() < 0.2 ? ['A'] : [])],
      moves: ids.filter(() => lrng() < 0.4).map((id) => mv(id, ['F1', 'F2', null][Math.floor(lrng() * 3)] as string | null)),
      max: 1 + Math.floor(lrng() * 4),
    };
    ctx.case('fleetOverLimit', `limit gen ${i}`, p, () => mod.fleetOverLimit(p));
  }

  // truckFit
  const fit = (name: string, modelId: string, payloads: Record<string, number>, passes: Record<string, number> | null, m: string) =>
    ctx.case('truckFit', name, { truck: { modelId, payloads }, passes, material: m }, () =>
      mod.truckFit({ modelId, payloads }, passes, m),
    );
  fit('test ok', 'FMX440-8x4', { COAL: 30 }, PASSES_EX05, 'COAL');
  fit('test model incompatible', 'HD785-7', { OB: 40 }, PASSES_EX05, 'COAL');
  fit('test no payload', 'HD465-7R', { OB: 24 }, PASSES_EX05, 'COAL');
  fit('test no loader ok', 'HD785-7', { COAL: 40 }, null, 'COAL');
  fit('test no loader no payload', 'HD785-7', { OB: 40 }, null, 'COAL');
  fit('zero passes', 'FMX440-8x4', { COAL: 30 }, { 'FMX440-8x4': 0 }, 'COAL');
  fit('zero payload', 'FMX440-8x4', { COAL: 0 }, PASSES_EX05, 'COAL');
  fit('negative payload', 'FMX440-8x4', { COAL: -1 }, PASSES_EX05, 'COAL');
  fit('no loader zero payload', 'FMX440-8x4', { COAL: 0 }, null, 'COAL');

  // generated drafts over mutated contexts
  const rng = ctx.rng(20261209);
  const pick = <T>(xs: T[]): T => xs[Math.floor(rng() * xs.length)] as T;
  const names = ['Fleet Baru', ' fleet ex-01 ', 'ab', '   ', '', 'Fleet EX-02', 'FLEET EX-05', 'Fleet Uji', 'x'.repeat(61)];
  const fronts: (string | null)[] = [null, 'GF-LZ-01', 'GF-LZ-02', 'GF-LZ-03', 'GF-LZ-04', 'GF-LZ-05', 'GF-LZ-99'];
  const materials: (string | null)[] = [null, 'OB', 'COAL', 'XX'];
  const dumps: (string | null)[] = [null, 'GF-DZ-T1', 'GF-DZ-T2', 'GF-DZ-B1', 'GF-DZ-ROM', 'GF-DZ-X', 'GF-DZ-LP5', 'GF-DZ-NOPE'];
  const truckPool = ['DT-101', 'DT-201', 'DT-204', 'DT-305', 'DT-306', 'DT-999'];
  const statuses: Status[] = ['operating', 'operating', 'breakdown', 'offline', 'maintenance', 'standby', null];
  for (let i = 0; i < 400; i++) {
    const c = baseCtx({ editingId: pick<string | null>([null, null, 'F1', 'F2', 'F3', 'F5']) });
    for (const t of c.trucks) t.status = pick(statuses);
    for (const f of c.fleets) if (rng() < 0.2) f.isActive = !f.isActive;
    for (const g of c.fronts) {
      const r = rng();
      if (r < 0.1) g.nodeId = null;
      else if (r < 0.2) g.isActive = false;
    }
    if (rng() < 0.1) c.fronts = c.fronts.filter((g) => g.id !== 'GF-LZ-05');
    for (const m of c.materials) if (rng() < 0.1) m.isActive = false;
    for (const d of c.dumps) if (rng() < 0.1) d.isActive = false;
    c.maxTrucks = pick([1, 2, 3, 60]);
    c.moves = truckPool.filter(() => rng() < 0.2).map((id) => mv(id, pick<string | null>(['F1', 'F2', 'F5', null])));
    const truckIds = truckPool.filter(() => rng() < 0.35);
    add(
      `gen ${i}`,
      {
        name: pick(names),
        loadGeofenceId: pick(fronts),
        materialCode: pick(materials),
        dumpGeofenceId: pick(dumps),
        truckIds,
        isActive: rng() < 0.7,
      },
      c,
    );
  }
}
