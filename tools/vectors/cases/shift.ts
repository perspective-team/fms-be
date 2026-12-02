// Shift calendar (packages/domain/src/shift.ts). "test" cases copy shift.test.ts and
// shift-schedule.test.ts literals; "gen" cases sweep schedules x zones around every boundary.
// Schedules are fixtures in wire form; each case names one and its site zone.
import type { Ctx } from '../export.ts';

type Sched = readonly unknown[];
type Info = { code: string; shiftDate: string; start: Date; end: Date };

const ZONES = ['Asia/Makassar', 'Asia/Jayapura'] as const;
const MIN = 60_000;
const DAY = 86_400_000;

export async function build(ctx: Ctx): Promise<void> {
  const shift = await ctx.domain('shift.ts');
  const fx = await ctx.domain('shift-fixtures.ts');
  const { setSiteTimeZone } = await ctx.domain('format.ts');
  const setTz = setSiteTimeZone as (tz: string) => void;

  // biome-ignore lint/suspicious/noExplicitAny: old domain functions are untyped here
  const f = shift as Record<string, any>;
  const SCHEDS: Record<string, Sched> = {
    INITIAL: f.INITIAL_SCHEDULE,
    SA: fx.SA as Sched,
    SB: fx.SB as Sched,
    SC: fx.SC as Sched,
    SD: fx.SD as Sched,
    // non-zero minutes, uneven DS 11.5 h / NS 12.5 h (WITA); built from wire like the API does
    SE: f.scheduleFromWire([
      f.versionToWire(fx.V0),
      {
        effectiveFrom: '2026-11-07T22:15:00.000Z',
        transitionStart: '2026-11-07T10:00:00.000Z',
        dsStart: '06:15',
        nsStart: '17:45',
        dsIshomaStart: '11:45',
        nsIshomaStart: '23:15',
      },
    ]),
  };
  for (const [name, s] of Object.entries(SCHEDS)) ctx.fixture(name, f.scheduleToWire(s));
  // A fresh array per call: the old shiftAtIn caches per schedule array, the vectors record the uncached result.
  const sched = (name: string): Sched => [...(SCHEDS[name] as Sched)];
  const iso = (ms: number) => new Date(ms).toISOString();
  const wireOrNull = (v: unknown) => (v ? f.versionToWire(v) : null);
  // names are unique across functions, so prefix the function name
  const c = (fn: string, name: string, input: unknown, thunk: () => unknown) => ctx.case(fn, `${fn} ${name}`, input, thunk);

  // Zone is set inside each thunk so every case is independent of the order of the others.
  const at = (label: string, s: string, tz: string, atIso: string) =>
    c('shiftAtIn', `${label} ${s} ${tz} ${atIso}`, { schedule: s, tz, at: atIso }, () => {
      setTz(tz);
      return f.shiftAtIn(sched(s), new Date(atIso));
    });
  const byDate = (label: string, s: string, tz: string, date: string, code: string) =>
    c('shiftByDateIn', `${label} ${s} ${tz} ${date} ${code}`, { schedule: s, tz, date, code }, () => {
      setTz(tz);
      return f.shiftByDateIn(sched(s), date, code);
    });
  const prodDay = (label: string, s: string, tz: string, date: string) =>
    c('productionDayIn', `${label} ${s} ${tz} ${date}`, { schedule: s, tz, date }, () => {
      setTz(tz);
      return f.productionDayIn(sched(s), date);
    });
  const range = (fn: 'productionDaysBetween' | 'shiftsBetween', label: string, s: string, tz: string, a: string, b: string) =>
    c(fn, `${label} ${s} ${tz} ${a} ${b}`, { schedule: s, tz, from: a, to: b }, () => {
      setTz(tz);
      return f[fn](sched(s), new Date(a), new Date(b));
    });
  const status = (label: string, s: string, nowIso: string) =>
    c('scheduleStatus', `${label} ${s} ${nowIso}`, { schedule: s, now: nowIso }, () => {
      const r = f.scheduleStatus(sched(s), new Date(nowIso));
      return { active: f.versionToWire(r.active), inTransition: wireOrNull(r.inTransition), scheduled: wireOrNull(r.scheduled) };
    });
  const trim = (label: string, s: string, atIso: string) =>
    c('trimSchedule', `${label} ${s} ${atIso}`, { schedule: s, at: atIso }, () =>
      f.scheduleToWire(f.trimSchedule(sched(s), new Date(atIso))),
    );
  const siteDay = (fn: 'siteDate' | 'startOfSiteDay' | 'siteMinuteOfDay', label: string, tz: string, atIso: string) =>
    c(fn, `${label} ${tz} ${atIso}`, { tz, at: atIso }, () => {
      setTz(tz);
      return f[fn](new Date(atIso));
    });

  // ---- test cases (old literals)
  const W = 'Asia/Makassar';
  const J = 'Asia/Jayapura';
  for (const a of ['2026-11-05T02:42:00.000Z', '2026-11-05T12:00:00.000Z', '2026-11-05T18:30:00.000Z', '2026-11-05T22:00:00.000Z'])
    at('test', 'INITIAL', W, a);
  byDate('test', 'INITIAL', W, '2026-11-05', 'NS');
  byDate('test', 'INITIAL', W, '2026-11-05', 'DS');
  at('test previousShift', 'INITIAL', W, '2026-11-05T09:59:59.999Z');
  siteDay('siteDate', 'test', W, '2026-11-05T17:00:00.000Z');
  byDate('test', 'INITIAL', J, '2026-11-25', 'DS');
  for (const a of ['2026-11-24T21:00:00.000Z', '2026-11-24T20:59:59.000Z', '2026-11-24T17:00:00.000Z']) at('test', 'INITIAL', J, a);
  for (const a of ['2026-11-24T15:00:00.000Z', '2026-11-24T14:59:00.000Z']) siteDay('siteDate', 'test', J, a);
  siteDay('startOfSiteDay', 'test startOfSiteDate', J, '2026-11-24T15:00:00.000Z');
  siteDay('siteMinuteOfDay', 'test', W, '2026-11-07T02:42:00.000Z');

  const rows: [string, string][] = [
    ['SA', '2026-11-07T09:59:59.999Z'], ['SA', '2026-11-07T10:00:00.000Z'], ['SA', '2026-11-07T10:00:00.001Z'],
    ['SA', '2026-11-07T22:00:00.000Z'], ['SA', '2026-11-07T22:59:59.999Z'], ['SA', '2026-11-07T23:00:00.000Z'],
    ['SA', '2026-11-08T10:00:00.000Z'], ['SA', '2026-11-08T11:00:00.000Z'], ['SA', '2026-11-01T04:00:00.000Z'],
    ['SB', '2026-11-07T20:59:59.999Z'], ['SB', '2026-11-07T21:00:00.000Z'], ['SB', '2026-11-07T22:00:00.000Z'],
    ['SC', '2026-11-07T21:59:59.999Z'], ['SC', '2026-11-07T22:00:00.000Z'], ['SC', '2026-11-08T10:00:00.000Z'],
    ['SC', '2026-11-08T10:59:59.999Z'], ['SC', '2026-11-08T11:00:00.000Z'], ['SC', '2026-11-08T22:00:00.000Z'],
    ['SC', '2026-11-08T23:00:00.000Z'], ['SD', '2026-11-08T08:59:59.999Z'], ['SD', '2026-11-08T09:00:00.000Z'],
    ['SD', '2026-11-08T21:00:00.000Z'], ['SA', '2026-11-07T12:00:00.000Z'],
    ['SA', '2026-11-09T00:00:00.000Z'], ['SA', '2026-11-07T22:30:00.000Z'],
  ];
  for (const [s, a] of rows) at('test', s, W, a);
  for (const [s, date] of [['SA', '2026-11-07'], ['SA', '2026-11-08'], ['SB', '2026-11-07'], ['SC', '2026-11-08'], ['SD', '2026-11-08'], ['INITIAL', '2026-11-05']])
    prodDay('test', s as string, W, date as string);
  byDate('test', 'SA', W, '2026-11-07', 'NS');
  byDate('test', 'SA', W, '2026-11-08', 'DS');
  byDate('test', 'SC', W, '2026-11-08', 'DS');
  at('test previousShiftIn', 'SA', W, '2026-11-07T22:59:59.999Z');
  range('productionDaysBetween', 'test', 'SA', W, '2026-11-07T00:00:00.000Z', '2026-11-08T12:00:00.000Z');
  range('productionDaysBetween', 'test', 'SA', W, '2026-11-07T23:00:00.000Z', '2026-11-08T23:00:00.000Z');
  range('productionDaysBetween', 'test', 'SA', W, '2026-11-07T00:00:00.000Z', '2026-11-06T00:00:00.000Z');
  range('shiftsBetween', 'test', 'SA', W, '2026-11-07T00:00:00.000Z', '2026-11-08T00:00:00.000Z');
  range('shiftsBetween', 'test', 'SA', W, '2026-11-07T00:00:00.000Z', '2026-11-07T00:00:00.000Z');
  for (const n of ['2026-11-07T02:00:00.000Z', '2026-11-07T12:00:00.000Z', '2026-11-08T00:00:00.000Z']) status('test', 'SA', n);
  status('test', 'INITIAL', '2026-11-07T02:00:00.000Z');
  trim('test', 'SA', '2026-11-09T00:00:00.000Z');
  trim('test', 'SA', '2026-11-07T12:00:00.000Z');
  for (const [date, n] of [['2026-11-30', 1], ['2026-03-01', -1]] as const)
    c('plusDays', `test ${date} ${n}`, { date, days: n }, () => f.plusDays(date, n));

  // ---- gen: shiftAtIn sweep, boundaries, versions
  const sweepFrom = Date.parse('2026-11-05T00:00:00.000Z');
  const sweepTo = Date.parse('2026-11-10T00:00:00.000Z');
  const versionEdges: number[] = [];
  for (const v of [fx.vA, fx.vB, fx.vC, fx.vD, SCHEDS.SE?.[1]] as { transitionStart: Date; effectiveFrom: Date }[])
    versionEdges.push(v.transitionStart.getTime(), v.effectiveFrom.getTime());
  for (const s of Object.keys(SCHEDS)) {
    for (const tz of ZONES) {
      const done = new Set<number>();
      const one = (ms: number) => {
        if (done.has(ms)) return;
        done.add(ms);
        at('gen', s, tz, iso(ms));
      };
      const edges = new Set<number>(versionEdges);
      for (let t = sweepFrom; t < sweepTo; t += 37 * MIN) {
        one(t);
        setTz(tz);
        const x = f.shiftAtIn(SCHEDS[s], new Date(t)) as Info; // cached path
        const y = f.shiftAtIn(sched(s), new Date(t)) as Info;
        if (JSON.stringify(x) !== JSON.stringify(y)) throw new Error(`cache differs ${s} ${tz} ${iso(t)}`);
        edges.add(y.start.getTime());
        edges.add(y.end.getTime());
      }
      // local midnight in the zone, each day of the sweep
      setTz(tz);
      for (let t = sweepFrom; t <= sweepTo; t += DAY) edges.add((f.startOfSiteDay(new Date(t)) as Date).getTime());
      for (const e of [...edges].sort((a, b) => a - b)) for (const d of [-1, 0, 1]) one(e + d);
    }
  }

  // ---- gen: by date, production day
  const dates: string[] = [];
  for (let i = 0; i <= 6; i++) dates.push(f.plusDays('2026-11-04', i));
  for (const s of Object.keys(SCHEDS))
    for (const tz of ZONES)
      for (const date of dates) {
        byDate('gen', s, tz, date, 'DS');
        byDate('gen', s, tz, date, 'NS');
        prodDay('gen', s, tz, date);
      }

  // ---- gen: ranges (20 windows from rng(3), some empty or reversed)
  const r = ctx.rng(3);
  const windows: [string, string][] = [];
  const base = Date.parse('2026-11-04T00:00:00.000Z');
  for (let i = 0; i < 20; i++) {
    const a = base + Math.floor(r() * 6 * DAY);
    const len = i % 7 === 3 ? 0 : Math.floor((r() * 3.2 - 0.2) * DAY);
    windows.push([iso(a), iso(a + len)]);
  }
  for (const s of Object.keys(SCHEDS))
    for (const tz of ZONES)
      for (const [a, b] of windows) {
        range('productionDaysBetween', 'gen', s, tz, a, b);
        range('shiftsBetween', 'gen', s, tz, a, b);
      }

  // ---- gen: status and trim (zone independent)
  const nows = [fx.NOW_DS as Date, fx.NOW_NS as Date].map((x) => x.getTime());
  for (const e of versionEdges) nows.push(e - 1, e, e + 1);
  for (const s of Object.keys(SCHEDS))
    for (const n of [...new Set(nows)]) {
      status('gen', s, iso(n));
      trim('gen', s, iso(n));
    }

  // ---- gen: site day helpers around local midnight, month/year/leap ends
  for (const tz of ZONES)
    for (const day of ['2026-11-05', '2026-11-06', '2027-01-01', '2028-02-29', '2028-03-01']) {
      setTz(tz);
      const mid = (f.startOfSiteDay(new Date(`${day}T12:00:00.000Z`)) as Date).getTime();
      for (const d of [-1, 0, 1]) {
        siteDay('siteDate', 'gen', tz, iso(mid + d));
        siteDay('startOfSiteDay', 'gen', tz, iso(mid + d));
        siteDay('siteMinuteOfDay', 'gen', tz, iso(mid + d));
      }
    }

  // ---- gen: plusDays
  for (const date of ['2026-11-30', '2026-03-01', '2026-12-31', '2026-01-31', '2028-02-28', '2028-02-29', '2027-02-28'])
    for (const n of [-1, 1, 31, 366]) c('plusDays', `gen ${date} ${n}`, { date, days: n }, () => f.plusDays(date, n));

  // ---- gen: wire
  for (const s of Object.keys(SCHEDS))
    c('scheduleToWire', `gen ${s}`, { schedule: s }, () => f.scheduleToWire(sched(s)));
}
