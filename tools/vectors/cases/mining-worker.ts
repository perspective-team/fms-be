// Mining rules the worker needs: unit classes (@fms/shared domain-enums.ts), assignment.ts, material.ts.
// "test ..." cases copy the calls of the old *.test.ts files; "gen ..." cases add edges and generated sets.
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

export async function build(ctx: Ctx): Promise<void> {
  const enums = (await import(
    pathToFileURL(join(process.env.OLD_REPO as string, 'packages/shared/src/domain-enums.ts')).href
  )) as Mod;
  const asg = await ctx.domain('assignment.ts');
  const mat = await ctx.domain('material.ts');
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  add('constants', 'gen', {}, () => ({
    HAULER_CLASSES: enums.HAULER_CLASSES,
    LOADER_CLASSES: enums.LOADER_CLASSES,
    SHIFT_CHANGE_REASON: asg.SHIFT_CHANGE_REASON,
    READY_REASON: asg.READY_REASON,
    NO_OPERATOR_REASON: asg.NO_OPERATOR_REASON,
    READY_NO_OPERATOR_REASON: asg.READY_NO_OPERATOR_REASON,
    ARRIVAL_RADIUS_M: asg.ARRIVAL_RADIUS_M,
    ARRIVAL_MAX_KMH: asg.ARRIVAL_MAX_KMH,
  }));

  // unit classes
  const classes = [...(enums.UNIT_CLASSES as string[]), '', null, 'DUMP_TRUCK', 'Excavator', ' adt'];
  for (const cls of classes) {
    const label = cls === null ? 'null' : cls === '' ? 'kosong' : JSON.stringify(cls);
    add('isHauler', `gen ${label}`, { cls }, () => fn(enums, 'isHauler')(cls));
    add('isLoader', `gen ${label}`, { cls }, () => fn(enums, 'isLoader')(cls));
  }

  // statusAfterRepair
  for (const tabletSession of [true, false]) {
    for (const noOperator of [true, false]) {
      add('statusAfterRepair', `test tablet ${tabletSession} noOp ${noOperator}`, { tabletSession, noOperator }, () =>
        fn(asg, 'statusAfterRepair')({ tabletSession, noOperator }),
      );
    }
  }

  // arrivedAt
  type XY = { x: number; y: number };
  const arr = (name: string, pos: XY, target: XY, spdKmh: number): void =>
    add('arrivedAt', name, { pos, target, spdKmh }, () => fn(asg, 'arrivedAt')({ pos, target, spdKmh }));
  const o = { x: 0, y: 0 };
  arr('test pas 30 m 5 kmh', { x: 30, y: 0 }, o, 5);
  arr('test 31 m', { x: 31, y: 0 }, o, 0);
  arr('test 6 kmh', { x: 10, y: 0 }, o, 6);
  arr('gen 18-24 segitiga 30', { x: 18, y: 24 }, o, 4.999);
  arr('gen 5.0001 kmh', { x: 0, y: 0 }, o, 5.0001);
  arr('gen kecepatan negatif', { x: 0, y: 29.9999 }, o, -1);
  arr('gen kecepatan NaN', { x: 0, y: 0 }, o, Number.NaN);
  const r51 = ctx.rng(51);
  for (let i = 0; i < 300; i++) {
    const target = { x: Math.round((r51() - 0.5) * 4000 * 100) / 100, y: Math.round((r51() - 0.5) * 4000 * 100) / 100 };
    const ang = r51() * 2 * Math.PI;
    const dRoll = r51();
    const d = dRoll < 0.15 ? 30 : 30 + (r51() - 0.5) * 2;
    const pos = { x: target.x + d * Math.cos(ang), y: target.y + d * Math.sin(ang) };
    const sRoll = r51();
    const spd = sRoll < 0.15 ? 5 : sRoll < 0.2 ? 0 : 5 + (r51() - 0.5) * 2;
    arr(`gen rng51 #${i}`, pos, target, spd);
  }

  // unitLabel
  for (const u of ['TON', 'BCM', 'WMT', '', 'ton', 'XYZ']) {
    add('unitLabel', `test ${u || 'kosong'}`, { unit: u }, () => fn(mat, 'unitLabel')(u));
  }

  // nominalPayload
  type PRow = { modelId: string; materialCode: string; payload: number };
  const np = (name: string, rows: PRow[], modelId: string, materialCode: string): void =>
    add('nominalPayload', name, { rows, modelId, materialCode }, () =>
      fn(mat, 'nominalPayload')(rows, modelId, materialCode),
    );
  const pRows: PRow[] = [
    { modelId: 'HD785-7', materialCode: 'OB', payload: 40 },
    { modelId: 'HD465-7R', materialCode: 'OB', payload: 24 },
    { modelId: 'FMX440-8x4', materialCode: 'COAL', payload: 30 },
  ];
  np('test pasangan persis', pRows, 'HD785-7', 'OB');
  np('test payload pertama model', pRows, 'HD785-7', 'COAL');
  np('test tidak ada', pRows, 'PC2000-8', 'OB');
  np('gen kosong', [], 'HD785-7', 'OB');
  np('gen kode kosong', [{ modelId: '', materialCode: '', payload: 7 }], '', '');
  np('gen payload 0 persis', [{ modelId: 'A', materialCode: 'X', payload: 9 }, { modelId: 'A', materialCode: 'Y', payload: 0 }], 'A', 'Y');
  const models = ['HD785-7', 'HD465-7R', 'A40G', 'PC2000-8'];
  const mats = ['OB', 'COAL', 'ORE', 'LIM'];
  const r52 = ctx.rng(52);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r52() * xs.length)] as T;
  for (let i = 0; i < 100; i++) {
    const rows = Array.from({ length: Math.floor(r52() * 7) }, () => ({
      modelId: pick(models.slice(0, 3)),
      materialCode: pick(mats.slice(0, 3)),
      payload: r52() < 0.2 ? Math.floor(r52() * 60) : Math.round(r52() * 600) / 10,
    }));
    np(`gen rng52 #${i}`, rows, pick(models), pick(mats));
  }

  // primaryWaste: rows carry active, isActive or neither (active ?? isActive ?? true)
  type MRow = { code: string; kind: string; sort: number; active?: boolean; isActive?: boolean };
  const pw = (name: string, rows: MRow[]): void =>
    add('primaryWaste', name, { rows }, () => fn(mat, 'primaryWaste')(rows));
  pw('test lewati nonaktif', [
    { code: 'A', kind: 'waste', sort: 0, active: false },
    { code: 'COAL', kind: 'product', sort: 1 },
    { code: 'OB', kind: 'waste', sort: 2, isActive: true },
  ]);
  pw('test tanpa waste', [{ code: 'COAL', kind: 'product', sort: 1 }]);
  pw('gen kosong', []);
  pw('gen sort sama urut kode', [
    { code: 'OB2', kind: 'waste', sort: 1 },
    { code: 'OB', kind: 'waste', sort: 1 },
    { code: 'ob', kind: 'waste', sort: 1 },
  ]);
  pw('gen sort pecahan dan negatif', [
    { code: 'B', kind: 'waste', sort: 0.5 },
    { code: 'A', kind: 'waste', sort: -1 },
    { code: 'C', kind: 'waste', sort: -0 },
  ]);
  pw('gen active menang atas isActive', [
    { code: 'A', kind: 'waste', sort: 0, active: true, isActive: false },
    { code: 'B', kind: 'waste', sort: -1, active: false, isActive: true },
  ]);
  pw('gen semua nonaktif', [
    { code: 'A', kind: 'waste', sort: 0, isActive: false },
    { code: 'B', kind: 'waste', sort: 1, active: false },
  ]);
  const codes = ['OB', 'OB2', 'LIM', 'COAL', 'ORE', 'SAP'];
  for (let i = 0; i < 100; i++) {
    const rows = Array.from({ length: Math.floor(r52() * 7) }, () => {
      const row: MRow = { code: pick(codes), kind: r52() < 0.7 ? 'waste' : 'product', sort: pick([0, 1, 1, 2, 3, 2.5]) };
      const a = r52();
      if (a < 0.3) row.active = r52() < 0.7;
      else if (a < 0.6) row.isActive = r52() < 0.7;
      return row;
    });
    pw(`gen rng52 #${i}`, rows);
  }

  // shiftTargetsToEnsure
  type MA = { code: string; isActive: boolean };
  const ste = (name: string, perShift: Record<string, number>, materials: MA[]): void =>
    add('shiftTargetsToEnsure', name, { perShift, materials }, () =>
      fn(mat, 'shiftTargetsToEnsure')(perShift, materials),
    );
  ste('test aktif dan target positif', { OB: 12500, COAL: 2000, KAPUR: 1000, LIM: 0, GONE: 5 }, [
    { code: 'OB', isActive: true },
    { code: 'COAL', isActive: true },
    { code: 'KAPUR', isActive: false },
    { code: 'LIM', isActive: true },
  ]);
  ste('gen kosong', {}, []);
  ste('gen negatif dan nol', { OB: -1, COAL: 0, ORE: 0.001, LIM: -0 }, [
    { code: 'OB', isActive: true },
    { code: 'COAL', isActive: true },
    { code: 'ORE', isActive: true },
    { code: 'LIM', isActive: true },
  ]);
  ste('gen kode tidak dikenal', { X: 5, Y: 6 }, [{ code: 'OB', isActive: true }]);
  ste('gen kode ganda di material', { OB: 5 }, [
    { code: 'OB', isActive: false },
    { code: 'OB', isActive: true },
  ]);
  ste('gen NaN dan Infinity', { OB: Number.NaN, COAL: Infinity, ORE: -Infinity }, [
    { code: 'OB', isActive: true },
    { code: 'COAL', isActive: true },
    { code: 'ORE', isActive: true },
  ]);
  // Integer-like keys come first ascending in Object.entries; the JSON input already carries that order.
  ste('gen kunci angka', { b: 1, '2': 3, '1': 4 }, [
    { code: 'b', isActive: true },
    { code: '1', isActive: true },
    { code: '2', isActive: true },
  ]);
  ste('gen urutan sisip',{ ORE: 3, OB: 1, COAL: 2 }, [
    { code: 'COAL', isActive: true },
    { code: 'OB', isActive: true },
    { code: 'ORE', isActive: true },
  ]);

  // tank level (fuel.ts, 72d8a44): smoothFuelLevel, fuelLevelView, FUEL_LOW_PCT
  const fuel = await ctx.domain('fuel.ts');
  add('fuelConstants', 'gen', {}, () => ({ FUEL_LOW_PCT: fuel.FUEL_LOW_PCT }));
  type FL = { l: number; ts: number };
  const T0 = Date.parse('2026-11-05T02:00:00Z');
  const sm = (name: string, prev: FL | null, rawL: number, ts: number, tankL: number): void =>
    add('smoothFuelLevel', name, { prev, rawL, ts, tankL }, () => fn(fuel, 'smoothFuelLevel')(prev, rawL, ts, tankL));
  sm('test sampel pertama', null, 500, T0, 760);
  sm('test duplikat', { l: 500, ts: T0 }, 600, T0, 760);
  sm('test telat', { l: 500, ts: T0 }, 520, T0 - 5000, 760);
  sm('test isi ulang', { l: 190, ts: T0 }, 720, T0 + 1000, 760);
  sm('test jeda panjang', { l: 500, ts: T0 }, 460, T0 + 600_000, 760);
  sm('gen lompat pas 10%', { l: 500, ts: T0 }, 576, T0 + 1000, 760);
  sm('gen lompat sedikit di atas 10%', { l: 500, ts: T0 }, 576.0000001, T0 + 1000, 760);
  sm('gen turun lebih dari 10%', { l: 500, ts: T0 }, 400, T0 + 1000, 760);
  sm('gen 1 ms', { l: 500, ts: T0 }, 510, T0 + 1, 760);
  sm('gen tangki 0', { l: 500, ts: T0 }, 501, T0 + 1000, 0);
  sm('gen tangki negatif', { l: 500, ts: T0 }, 501, T0 + 1000, -760);
  sm('gen bacaan 0', { l: 3, ts: T0 }, 0, T0 + 2000, 760);
  sm('gen jeda sangat panjang', { l: 500, ts: T0 }, 460, T0 + 86_400_000 * 40, 760);
  // chains: the state of each step feeds the next one, like the worker per unit (exact bits over many steps)
  const r53 = ctx.rng(53);
  for (let i = 0; i < 40; i++) {
    const tankL = [760, 1000, 416, 2000][i % 4] as number;
    const samples: { rawL: number; ts: number }[] = [];
    let ts = T0;
    let level = Math.round(r53() * tankL * 10) / 10;
    for (let k = 0; k < 120; k++) {
      const roll = r53();
      ts += roll < 0.05 ? -Math.floor(r53() * 3000) : roll < 0.1 ? 0 : roll < 0.95 ? 1000 : Math.floor(r53() * 900_000);
      level += roll < 0.02 ? tankL * 0.5 : (r53() - 0.55) * tankL * 0.04;
      level = Math.max(0, Math.min(tankL, level));
      samples.push({ rawL: Math.round(level * 10) / 10, ts });
    }
    add('smoothFuelChain', `gen rng53 #${i}`, { tankL, samples }, () => {
      let s: FL | null = null;
      return samples.map((x) => {
        s = fn(fuel, 'smoothFuelLevel')(s, x.rawL, x.ts, tankL) as FL;
        return s;
      });
    });
  }
  const fv = (name: string, l: number, tankL: number | null | undefined): void =>
    add('fuelLevelView', name, { l, tankL: tankL ?? null }, () => fn(fuel, 'fuelLevelView')(l, tankL));
  fv('test 62%', 471.3, 760);
  fv('test negatif', -3, 760);
  fv('test lebih dari tangki', 800, 760);
  fv('test tangki null', 300, null);
  fv('test tangki 0', 300, 0);
  fv('gen tangki negatif', 300, -760);
  fv('gen pas setengah persen', 1, 200);
  fv('gen di bawah setengah persen', 0.99, 200);
  fv('gen liter setengah', 50, 250);
  fv('gen -0', -0, 760);
  for (let i = 0; i < 200; i++) {
    const tankL = [760, 1000, 416, 2000, 333][i % 5] as number;
    const l = r53() < 0.1 ? Math.round(r53() * 100) * tankL / 200 : Math.round((r53() * 1.1 - 0.05) * tankL * 1000) / 1000;
    fv(`gen rng53 #${i}`, l, tankL);
  }
}
