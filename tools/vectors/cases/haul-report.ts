// Internal/external hauling report (haul-report.ts): plan per hour, plan in a range, split of trucks over groups.
// "test" cases copy haul-report.test.ts; "gen" cases cross schedule changes, zones, windows and half hours.
import type { Ctx } from '../export.ts';

// biome-ignore lint/suspicious/noExplicitAny: old domain functions are untyped here
type Any = Record<string, any>;

const W = 'Asia/Makassar';
const J = 'Asia/Jayapura';
const H = 3_600_000;

export async function build(ctx: Ctx): Promise<void> {
  const h = (await ctx.domain('haul-report.ts')) as Any;
  const f = (await ctx.domain('shift.ts')) as Any;
  const fx = (await ctx.domain('shift-fixtures.ts')) as Any;
  const { setSiteTimeZone } = (await ctx.domain('format.ts')) as Any;

  const SCHEDS: Record<string, readonly unknown[]> = { INITIAL: f.INITIAL_SCHEDULE, SA: fx.SA, SC: fx.SC, SD: fx.SD };
  for (const [name, x] of Object.entries(SCHEDS)) ctx.fixture(name, f.scheduleToWire(x));
  // a fresh array per call: shiftAtIn caches per schedule array
  const sched = (name: string) => [...(SCHEDS[name] as readonly unknown[])];
  const c = (fn: string, name: string, input: unknown, thunk: () => unknown) => ctx.case(fn, `${fn} ${name}`, input, thunk);

  type Plan = { group: string; month: string; productionTon: number; fuelL: number | null; fuelRatio: number | null; ewhH: number | null };
  const plan = (month: string, productionTon: number, extra: Partial<Plan> = {}): Plan => ({
    group: 'internal', month, productionTon, fuelL: 31_000, fuelRatio: 0.07, ewhH: 310, ...extra,
  });
  const all = [
    plan('2026-10', 12_345.67),
    plan('2026-11', 30_000, { fuelL: 30_000, fuelRatio: 0.05 }),
    plan('2026-12', 682_000, { fuelRatio: 0.1 }),
  ];
  const holes = [plan('2026-11', 30_000, { fuelRatio: null, ewhH: null }), plan('2026-12', 1, { fuelL: 0 })];

  const range = (name: string, s: string, tz: string, from: Date, to: Date, windowMin = 120, plans: Plan[] = all): void => {
    const input = { schedule: s, tz, from, to, windowMin, plans };
    c('plan', `${name} ${s} ${tz}`, input, () => {
      setSiteTimeZone(tz);
      try {
        const slots = h.planSlots(sched(s), from, to, windowMin);
        const metric = (m: string) => h.planIn(plans, m, slots, from, to);
        return {
          slots,
          shares: slots.map((x: unknown) => h.slotShareIn(x, from, to)),
          productionTon: metric('productionTon'),
          fuelL: metric('fuelL'),
          ewhH: metric('ewhH'),
          fuelRatio: h.planFuelRatio(plans, slots, from, to),
        };
      } finally {
        setSiteTimeZone(W);
      }
    });
  };
  const day = f.productionDayIn(f.INITIAL_SCHEDULE, '2026-12-24');
  const cross = [f.productionDayIn(f.INITIAL_SCHEDULE, '2026-11-30').start, f.productionDayIn(f.INITIAL_SCHEDULE, '2026-12-01').end];
  range('test satu hari', 'INITIAL', W, day.start, day.end);
  range('test jam berjalan', 'INITIAL', W, day.start, new Date(day.start.getTime() + H / 2));
  range('test rentang kosong', 'INITIAL', W, day.start, day.start);
  range('test lintas bulan', 'INITIAL', W, cross[0], cross[1]);
  range('test bulan tanpa plan', 'INITIAL', W, cross[0], cross[1], 120, all.slice(2));
  range('test plan bolong', 'INITIAL', W, cross[0], cross[1], 120, holes);
  range('gen tanpa jendela', 'INITIAL', W, day.start, day.end, 0);
  range('gen jendela 45 menit', 'INITIAL', W, day.start, day.end, 45);
  range('gen jendela 60 menit', 'INITIAL', J, day.start, day.end, 60);
  range('gen satu bulan', 'INITIAL', W, f.productionDayIn(f.INITIAL_SCHEDULE, '2026-12-01').start, f.productionDayIn(f.INITIAL_SCHEDULE, '2026-12-31').end);
  for (const s of ['SA', 'SC', 'SD'])
    for (const tz of [W, J])
      range('gen ganti jadwal', s, tz, new Date('2026-11-05T01:20:30.123Z'), new Date('2026-11-10T13:45:00Z'));

  const units = [
    { unitId: 'A', group: 'external' }, { unitId: 'B', group: 'internal' }, { unitId: 'C', group: null },
    { unitId: 'D', group: 'internal' },
  ];
  const trips = [
    { unitId: 'A', group: 'internal', distanceM: 30_000 }, { unitId: 'A', group: 'external', distanceM: 10_000 },
    { unitId: 'C', group: 'internal', distanceM: 0 }, { unitId: 'D', group: null, distanceM: 5_000 },
    { unitId: 'X', group: 'internal', distanceM: 1 }, { unitId: 'C', group: 'external', distanceM: 0.3 },
    { unitId: 'C', group: null, distanceM: 7 },
  ];
  for (const group of ['internal', 'external'])
    for (const [name, t] of [['tanpa ritase', []], ['jarak', trips.slice(0, 2)], ['campur', trips]] as const)
      c('haulWeights', `${name} ${group}`, { group, trips: t, units }, () => h.haulWeights(group, t, units));
}
