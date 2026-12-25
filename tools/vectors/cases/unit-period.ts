// Unit period (M:units/unit-period.ts): resolveUnitPeriod (the report periods and yesterday), parseUnitPeriod over a raw
// query string, and trackQuery (M:units/track.schema.ts). "test" cases copy unit-period.test.ts and track.schema.test.ts;
// "gen" cases sweep every key, now at each hour over 3 days around a shift time change (fixture SA), for several
// schedules, zones and both languages, plus tables of raw query strings. apps/web/src is loaded from the old working tree
// (run.sh guards it and sets the app's tsconfig).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Mod = Record<string, unknown>;

const ZONES = ['Asia/Makassar', 'Asia/Jayapura'] as const;
const HOUR = 3_600_000;
const KEYS = ['shift', 'today', 'yesterday', '7d', '30d', 'mtd'] as const;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  type Issue = { path: PropertyKey[]; message: string };
  type Q = { period: string; from?: string; to?: string; fromAt?: string; toAt?: string };
  const unit = (await imp('apps/web/src/server/modules/units/unit-period.ts')) as {
    resolveUnitPeriod: (q: Q, now: Date, schedule: readonly unknown[]) => unknown;
    parseUnitPeriod: (sp: URLSearchParams) => unknown;
  };
  const track = (await imp('apps/web/src/server/modules/units/track.schema.ts')) as {
    trackQuery: { parse: (v: unknown) => unknown };
  };
  const zodMod = (await imp('apps/web/node_modules/zod/index.js')) as {
    z: { config: (c: unknown) => void; locales: { id: () => unknown; en: () => { localeError: (i: never) => string } } };
  };
  const z = zodMod.z;
  const i18n = (await imp('apps/web/src/lib/i18n/index.ts')) as { tr: (t: string, ...a: unknown[]) => string };
  const shift = await ctx.domain('shift.ts');
  const fx = await ctx.domain('shift-fixtures.ts');
  const fmt = await ctx.domain('format.ts');
  const setTz = fmt.setSiteTimeZone as (tz: string) => void;
  const setLocaleResolver = fmt.setLocaleResolver as (fn: () => 'id' | 'en') => void;
  // biome-ignore lint/suspicious/noExplicitAny: old domain functions are untyped here
  const f = shift as Record<string, any>;

  // same setup as http.ts: zod messages in Indonesian
  z.config(z.locales.id());

  const SCHEDS: Record<string, readonly unknown[]> = {
    INITIAL: f.INITIAL_SCHEDULE,
    SA: fx.SA as readonly unknown[],
    SC: fx.SC as readonly unknown[],
    // non-zero minutes, uneven DS 11.5 h / NS 12.5 h (WITA)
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
  const sched = (name: string): readonly unknown[] => [...(SCHEDS[name] as readonly unknown[])];
  const iso = (ms: number) => new Date(ms).toISOString();

  const resolveQ = (label: string, s: string, tz: string, locale: 'id' | 'en', q: Q, nowIso: string) =>
    ctx.case(
      'resolveUnitPeriod',
      `resolveUnitPeriod ${label} ${s} ${tz} ${locale} ${Object.keys(q).length === 1 ? q.period : JSON.stringify(q)} ${nowIso}`,
      { schedule: s, tz, locale, ...q, now: nowIso },
      () => {
        setTz(tz);
        setLocaleResolver(() => locale);
        try {
          return unit.resolveUnitPeriod(q, new Date(nowIso), sched(s));
        } finally {
          setLocaleResolver(() => 'id');
        }
      },
    );
  const resolve = (label: string, s: string, tz: string, locale: 'id' | 'en', period: string, nowIso: string) =>
    resolveQ(label, s, tz, locale, { period }, nowIso);

  // parseUnitPeriod and trackQuery over a raw query string, like units.controller.ts, then the message http.ts builds
  // from the first issue.
  const parse = (fn: 'parseUnitPeriod' | 'trackQuery', run: (sp: URLSearchParams) => unknown) => (label: string, locale: 'id' | 'en', qs: string) =>
    ctx.case(fn, `${fn} ${label} ${locale} ${qs}`, { locale, qs }, () => {
      setLocaleResolver(() => locale);
      try {
        return { ok: true, data: run(new URLSearchParams(qs)) };
      } catch (e) {
        const first = (e as { issues: Issue[] }).issues[0] as Issue;
        const custom = i18n.tr(first.message);
        const msg = custom !== first.message || locale === 'id' ? custom : z.locales.en().localeError(first as never);
        const where = first.path.length ? ` (${first.path.join('.')})` : '';
        return { ok: false, message: i18n.tr('Data yang dikirim tidak valid{0}: {1}.', where, msg) };
      } finally {
        setLocaleResolver(() => 'id');
      }
    });
  const query = parse('parseUnitPeriod', unit.parseUnitPeriod);
  const trackQs = parse('trackQuery', (sp) => track.trackQuery.parse(Object.fromEntries(sp)));

  const W = 'Asia/Makassar';
  const J = 'Asia/Jayapura';

  // ---- test cases (unit-period.test.ts literals; the fixture SA is the old planA)
  resolve('test shift', 'INITIAL', W, 'id', 'shift', '2026-11-08T02:00:00Z');
  resolve('test today', 'INITIAL', W, 'id', 'today', '2026-11-08T02:00:00Z');
  resolve('test yesterday', 'INITIAL', W, 'id', 'yesterday', '2026-11-08T02:00:00Z');
  resolve('test yesterday night shift', 'INITIAL', W, 'id', 'yesterday', '2026-11-08T18:00:00Z');
  resolve('test 7d', 'INITIAL', W, 'id', '7d', '2026-11-08T02:00:00Z');
  const AT = { period: 'custom', fromAt: '2026-11-07T23:00:00.000Z', toAt: '2026-11-08T05:00:00.000Z' };
  resolveQ('test rentang', 'INITIAL', W, 'id', AT, '2026-11-08T02:00:00Z');
  resolveQ('gen rentang', 'INITIAL', J, 'en', AT, '2026-11-09T02:00:00Z');
  resolveQ('gen custom dates', 'SA', W, 'id', { period: 'custom', from: '2026-11-06', to: '2026-11-07' }, '2026-11-09T02:00:00Z');

  // ---- gen: every key, now at each hour over 3 days around the SA change (transition 2026-11-07T10:00Z,
  // effective 2026-11-07T23:00Z). The fixtures SA, SC and SE are WITA wall-clock schedules: in another zone some dates
  // have no DS or NS and the old code throws, so only INITIAL runs in both zones.
  const t0 = Date.parse('2026-11-07T00:00:00.000Z');
  const zonesOf = (s: string) => (s === 'INITIAL' ? ZONES : [W]);
  for (const s of Object.keys(SCHEDS)) {
    for (const tz of zonesOf(s)) {
      for (let h = 0; h < 72; h++) {
        if (tz === J && h % 4 !== 0) continue; // second zone every 4 h
        for (const k of KEYS) resolve('gen', s, tz, 'id', k, iso(t0 + h * HOUR));
        if (h % 6 === 0 && s === 'SA') for (const k of KEYS) resolve('gen', s, tz, 'en', k, iso(t0 + h * HOUR));
      }
    }
  }
  // month edges and a leap day (yesterday crosses the month)
  for (const n of ['2026-12-01T00:00:00.000Z', '2026-12-01T23:30:00.000Z', '2026-11-30T22:30:00.000Z', '2028-02-29T03:00:00.000Z', '2027-01-01T00:00:00.000Z'])
    for (const k of KEYS) {
      resolve('month edge', 'INITIAL', W, 'id', k, n);
      resolve('month edge', 'INITIAL', J, 'en', k, n);
    }

  // ---- gen: parseUnitPeriod
  const at = (from: string, to: string) => `fromAt=${from}&toAt=${to}`;
  const D7 = '2026-11-07T00:00:00Z';
  const D8 = '2026-11-08T00:00:00Z';
  const raws: [string, string][] = [
    ['missing', ''],
    ['other keys', 'tab=riwayat'],
    ['empty', 'period='],
    ['shift', 'period=shift'],
    ['today', 'period=today'],
    ['yesterday', 'period=yesterday'],
    ['7d', 'period=7d'],
    ['30d', 'period=30d'],
    ['mtd', 'period=mtd'],
    ['custom', 'period=custom'],
    ['bad', 'period=week'],
    ['case', 'period=Today'],
    ['space', 'period=%207d'],
    ['number', 'period=7'],
    ['first period wins ok', 'period=7d&period=week'],
    ['first period wins bad', 'period=week&period=7d'],
    ['last from wins bad', 'period=custom&from=2026-11-07&from=x'],
    ['last from wins ok', 'period=custom&from=x&from=2026-11-07'],
    ['bad from', 'from=x'],
    ['bad to', 'to=x'],
    ['bad fromAt', 'fromAt=x'],
    ['bad toAt', 'toAt=x'],
    ['bad period and bad from', 'period=week&from=x'],
    ['yesterday ignores bad keys', 'period=yesterday&from=x&toAt=y'],
    ['to without from', 'period=custom&to=2026-11-07'],
    ['at ok', `period=custom&${at(D7, D8)}`],
    ['fromAt alone', `period=custom&fromAt=${D7}`],
    ['fromAt alone on shift', `fromAt=${D7}`],
    ['at reversed', `period=custom&${at(D8, D7)}`],
    ['at too long', `period=custom&${at('2026-01-01T00:00:00Z', D7)}`],
  ];
  for (const [label, qs] of raws) {
    query(`gen ${label}`, 'id', qs);
    query(`gen ${label}`, 'en', qs);
  }

  // ---- trackQuery (track.schema.test.ts and the order of the checks)
  const tracks: [string, string][] = [
    ['missing', ''],
    ['hours over period', 'hours=1&period=shift'],
    ['hours 48', 'hours=48'],
    ['hours 0.25', 'hours=0.25'],
    ['hours 0.2', 'hours=0.2'],
    ['hours 24', 'hours=24'],
    ['hours empty', 'hours='],
    ['hours abc', 'hours=abc'],
    ['hours infinite', 'hours=Infinity'],
    ['hours last wins', 'hours=48&hours=2'],
    ['hours with bad custom', 'hours=2&period=custom'],
    ['shift', 'period=shift'],
    ['today', 'period=today'],
    ['7d', 'period=7d'],
    ['yesterday', 'period=yesterday'],
    ['period last wins', 'period=7d&period=shift'],
    ['24 hours', `period=custom&${at('2026-11-08T04:00:00Z', '2026-11-09T04:00:00Z')}`],
    ['24 hours and a minute', `period=custom&${at('2026-11-08T03:59:00Z', '2026-11-09T04:00:00Z')}`],
    ['reversed', `period=custom&${at('2026-11-09T04:00:00Z', '2026-11-09T03:00:00Z')}`],
    ['fromAt alone', `period=custom&fromAt=${D7}`],
    ['custom alone', 'period=custom'],
    ['custom with dates only', 'period=custom&from=2026-11-07&to=2026-11-07'],
    ['shift does not check the range', `period=shift&${at(D8, D7)}`],
    ['shift does not check fromAt alone', `period=shift&fromAt=${D7}`],
    ['bad from', 'from=x'],
    ['bad to', 'to=x'],
    ['bad fromAt', 'fromAt=x'],
    ['bad toAt', 'toAt=x&hours=1'],
    ['bad toAt before bad hours', 'toAt=x&hours=99'],
    ['bad period before bad hours', 'period=7d&hours=99'],
    ['bad hours before the range', 'period=custom&hours=99'],
  ];
  for (const [label, qs] of tracks) {
    trackQs(`gen ${label}`, 'id', qs);
    trackQs(`gen ${label}`, 'en', qs);
  }
}
