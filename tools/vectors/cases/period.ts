// Report period (M:reports/period.ts): resolvePeriod and the periodQuery schema.
// "test" cases copy period.test.ts; "gen" cases sweep every preset, now at each hour over 3 days around a shift
// time change (fixture SA), custom ranges of 0, 91, 92 days, reversed, and a table of bad queries.
// apps/web/src is loaded from the old working tree (run.sh guards it and sets the app's tsconfig).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Mod = Record<string, unknown>;

const ZONES = ['Asia/Makassar', 'Asia/Jayapura'] as const;
const HOUR = 3_600_000;
const PRESETS = ['shift', 'today', '7d', '30d', 'mtd'] as const;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const period = (await imp('apps/web/src/server/modules/reports/period.ts')) as {
    resolvePeriod: (q: unknown, now: Date, schedule: readonly unknown[]) => unknown;
    periodQuery: { safeParse: (v: unknown) => { success: boolean; data?: unknown; error?: { issues: Issue[] } } };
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
  type Issue = { path: PropertyKey[]; message: string };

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

  type Q = { period?: string; from?: string; to?: string; fromAt?: string; toAt?: string };
  const resolve = (label: string, s: string, tz: string, locale: 'id' | 'en', q: Q, nowIso: string) =>
    ctx.case(
      'resolvePeriod',
      `resolvePeriod ${label} ${s} ${tz} ${locale} ${JSON.stringify(q)} ${nowIso}`,
      { schedule: s, tz, locale, ...q, now: nowIso },
      () => {
        setTz(tz);
        setLocaleResolver(() => locale);
        try {
          return period.resolvePeriod(q, new Date(nowIso), sched(s));
        } finally {
          setLocaleResolver(() => 'id');
        }
      },
    );

  // periodQuery over a raw query string, like reports.controller.ts: Object.fromEntries(searchParams), then the
  // message http.ts builds from the first issue (zodMessage + the "(path)" part).
  const query = (label: string, locale: 'id' | 'en', qs: string) =>
    ctx.case('periodQuery', `periodQuery ${label} ${locale} ${qs}`, { locale, qs }, () => {
      setLocaleResolver(() => locale);
      try {
        const raw = Object.fromEntries(new URLSearchParams(qs));
        const r = period.periodQuery.safeParse(raw);
        if (r.success) return { ok: true, data: r.data };
        const first = r.error?.issues[0] as Issue;
        const custom = i18n.tr(first.message);
        const msg = custom !== first.message || locale === 'id' ? custom : z.locales.en().localeError(first as never);
        const where = first.path.length ? ` (${first.path.join('.')})` : '';
        return { ok: false, message: i18n.tr('Data yang dikirim tidak valid{0}: {1}.', where, msg) };
      } finally {
        setLocaleResolver(() => 'id');
      }
    });

  const W = 'Asia/Makassar';
  const J = 'Asia/Jayapura';

  // ---- test cases (period.test.ts literals; the fixture SA is the old planA)
  const T = (label: string, q: Q, nowIso: string, s = 'SA') => resolve(`test ${label}`, s, W, 'id', q, nowIso);
  T('today mulai DS jadwal baru', { period: 'today' }, '2026-11-08T02:00:00Z');
  T('7d', { period: '7d' }, '2026-11-08T02:00:00Z');
  T('30d', { period: '30d' }, '2026-11-08T02:00:00Z');
  T('custom 25 jam', { period: 'custom', from: '2026-11-07', to: '2026-11-07' }, '2026-11-10T00:00:00Z');
  T('custom sesudah transisi', { period: 'custom', from: '2026-11-08', to: '2026-11-08' }, '2026-11-10T00:00:00Z');
  T('custom dipotong di now', { period: 'custom', from: '2026-11-08', to: '2026-11-08' }, '2026-11-08T05:00:00Z');
  T('shift transisi', { period: 'shift' }, '2026-11-07T12:00:00Z');
  for (const q of [
    { period: 'today' },
    { period: '7d' },
    { period: 'custom', from: '2026-11-07', to: '2026-11-08' },
  ])
    T('jadwal proses', q, '2026-11-08T02:00:00Z');
  T('jadwal awal', { period: 'custom', from: '2026-11-03', to: '2026-11-04' }, '2026-11-10T00:00:00Z', 'INITIAL');

  // limit: 92 days ok-ish (91 days apart), 92 apart fails, reversed, to without from, other preset ignores to
  const ok = (label: string, from?: string, to?: string) => {
    const parts = ['period=custom'];
    if (from !== undefined) parts.push(`from=${from}`);
    if (to !== undefined) parts.push(`to=${to}`);
    query(`test ${label}`, 'id', parts.join('&'));
  };
  ok('92 hari', '2026-08-15', '2026-11-14');
  ok('93 hari', '2026-08-14', '2026-11-14');
  ok('1901', '1901-01-01', '2026-11-14');
  ok('terbalik', '2026-11-14', '2026-11-13');
  ok('to tanpa from', undefined, '2026-11-14');
  ok('from saja', '2026-11-14');
  query('test preset lain', 'id', 'period=7d&from=1901-01-01&to=2026-11-14');

  // fromAt/toAt: both needed, end after start, at most 92 days, cut at now
  const okAt = (fromAt?: string, toAt?: string) =>
    query(
      'test fromAt/toAt',
      'id',
      ['period=custom', fromAt && `fromAt=${fromAt}`, toAt && `toAt=${toAt}`].filter(Boolean).join('&'),
    );
  okAt('2026-11-08T22:00:00Z', '2026-11-09T22:00:00Z');
  okAt('2026-11-09T22:00:00Z', '2026-11-08T22:00:00Z');
  okAt('2026-11-09T22:00:00Z', '2026-11-09T22:00:00Z');
  okAt('2026-08-01T00:00:00Z', '2026-11-09T00:00:00Z');
  okAt('2026-11-08T22:00:00Z');
  okAt(undefined, '2026-11-08T22:00:00Z');
  okAt('bukan%20tanggal', '2026-11-08T22:00:00Z');
  T('fromAt/toAt', { period: 'custom', fromAt: '2026-11-08T22:00:00Z', toAt: '2026-11-09T22:00:00Z' }, '2026-11-09T04:00:00Z');
  T('fromAt masa depan', { period: 'custom', fromAt: '2026-11-10T00:00:00Z', toAt: '2026-11-11T00:00:00Z' }, '2026-11-09T04:00:00Z');

  // ---- gen: every preset, now at each hour over 3 days around the SA change (transition 2026-11-07T10:00Z,
  // effective 2026-11-07T23:00Z), schedules x zones; English every 6 h
  const t0 = Date.parse('2026-11-07T00:00:00.000Z');
  // The fixtures SA, SC and SE are WITA wall-clock schedules: in another zone some dates have no DS or NS and the
  // old code throws; the Go port returns a safe value there (TestResolvePeriodMissingShift), so only INITIAL runs in both zones.
  const zonesOf = (s: string) => (s === 'INITIAL' ? ZONES : [W]);
  for (const s of Object.keys(SCHEDS)) {
    for (const tz of zonesOf(s)) {
      for (let h = 0; h < 72; h++) {
        if (tz === J && h % 4 !== 0) continue; // second zone every 4 h
        for (const p of PRESETS) resolve('gen', s, tz, 'id', { period: p }, iso(t0 + h * HOUR));
        if (h % 6 === 0 && s === 'SA') for (const p of PRESETS) resolve('gen', s, tz, 'en', { period: p }, iso(t0 + h * HOUR));
      }
    }
  }
  // month edges for mtd and a leap day
  for (const n of ['2026-12-01T00:00:00.000Z', '2026-12-01T23:30:00.000Z', '2026-11-30T22:30:00.000Z', '2028-02-29T03:00:00.000Z', '2027-01-01T00:00:00.000Z'])
    for (const p of PRESETS) resolve('month edge', 'INITIAL', W, 'id', { period: p }, n);

  // ---- gen: custom ranges (0, 91, 92 days apart, reversed, from only, none) at a few nows
  const customs: [string, Q][] = [
    ['same day', { period: 'custom', from: '2026-11-07', to: '2026-11-07' }],
    ['next day', { period: 'custom', from: '2026-11-07', to: '2026-11-08' }],
    ['91 days', { period: 'custom', from: '2026-08-15', to: '2026-11-14' }],
    ['92 days', { period: 'custom', from: '2026-08-14', to: '2026-11-14' }],
    ['reversed', { period: 'custom', from: '2026-11-09', to: '2026-11-07' }],
    ['from only', { period: 'custom', from: '2026-11-08' }],
    ['to only', { period: 'custom', to: '2026-11-08' }],
    ['none', { period: 'custom' }],
    ['future', { period: 'custom', from: '2026-12-01', to: '2026-12-03' }],
    ['old', { period: 'custom', from: '2025-01-01', to: '2025-01-02' }],
    ['leap', { period: 'custom', from: '2028-02-28', to: '2028-03-01' }],
  ];
  const nows = ['2026-11-07T10:00:00.000Z', '2026-11-07T23:00:00.000Z', '2026-11-08T05:00:00.000Z', '2026-11-12T00:00:00.000Z'];
  for (const s of Object.keys(SCHEDS))
    for (const [label, q] of customs)
      for (const n of nows) {
        resolve(`gen custom ${label}`, s, W, 'id', q, n);
        resolve(`gen custom ${label}`, s, s === 'INITIAL' ? J : W, 'en', q, n);
      }
  // the other presets ignore from and to
  for (const p of PRESETS) resolve('gen ignores range', 'SA', W, 'id', { period: p, from: '2026-11-01', to: '2026-11-02' }, nows[2] as string);

  // ---- gen: fromAt/toAt (past, cut at now, in the future, offset and fraction, over from/to, one of them only)
  const ats: [string, Q][] = [
    ['past', { period: 'custom', fromAt: '2026-11-01T01:30:00Z', toAt: '2026-11-02T03:45:00Z' }],
    ['cut', { period: 'custom', fromAt: '2026-11-06T01:30:00Z', toAt: '2026-12-01T00:00:00Z' }],
    ['future', { period: 'custom', fromAt: '2026-12-01T00:00:00Z', toAt: '2026-12-02T00:00:00Z' }],
    ['offset', { period: 'custom', fromAt: '2026-11-05T08:00:00.1239+08:00', toAt: '2026-11-05T10:00:00+09:00' }],
    ['over from to', { period: 'custom', from: '2026-10-01', to: '2026-10-02', fromAt: '2026-11-01T00:00:00Z', toAt: '2026-11-01T02:00:00Z' }],
    ['fromAt only', { period: 'custom', from: '2026-11-01', fromAt: '2026-11-02T00:00:00Z' }],
    ['other preset', { period: '7d', fromAt: '2026-11-01T00:00:00Z', toAt: '2026-11-01T02:00:00Z' }],
  ];
  for (const [label, q] of ats)
    for (const n of nows) {
      resolve(`gen at ${label}`, 'SA', W, 'id', q, n);
      resolve(`gen at ${label}`, 'INITIAL', J, 'en', q, n);
    }

  // ---- gen: periodQuery table over a raw query string
  const qs: [string, string][] = [
    ['empty', ''],
    ['default', 'x=1'],
    ['each preset shift', 'period=shift'],
    ['each preset today', 'period=today'],
    ['each preset 7d', 'period=7d'],
    ['each preset 30d', 'period=30d'],
    ['each preset mtd', 'period=mtd'],
    ['each preset custom', 'period=custom'],
    ['bad preset', 'period=week'],
    ['empty preset', 'period='],
    ['case preset', 'period=Today'],
    ['last duplicate wins ok', 'period=week&period=7d'],
    ['last duplicate wins bad', 'period=7d&period=week'],
    ['from ok', 'period=7d&from=2026-11-07'],
    ['from empty', 'from='],
    ['from month 13', 'from=2026-13-01'],
    ['from feb 30', 'from=2026-02-30'],
    ['from feb 29 leap', 'from=2028-02-29'],
    ['from feb 29 not leap', 'from=2027-02-29'],
    ['from century not leap', 'from=1900-02-29'],
    ['from century leap', 'from=2000-02-29'],
    ['from year 0', 'from=0000-01-01'],
    ['from short', 'from=2026-1-5'],
    ['from compact', 'from=20260105'],
    ['from datetime', 'from=2026-11-07T00:00:00Z'],
    ['from space', 'from=%202026-11-07'],
    ['from day 31 april', 'from=2026-04-31'],
    ['to bad', 'to=nope'],
    ['to empty', 'to='],
    ['bad period before bad from', 'period=x&from=y'],
    ['bad from before bad to', 'from=y&to=z'],
    ['bad to with custom', 'period=custom&from=2026-11-07&to=2026-13-01'],
    ['custom 0 days', 'period=custom&from=2026-11-07&to=2026-11-07'],
    ['custom 91 days', 'period=custom&from=2026-08-15&to=2026-11-14'],
    ['custom 92 days', 'period=custom&from=2026-08-14&to=2026-11-14'],
    ['custom reversed', 'period=custom&from=2026-11-08&to=2026-11-07'],
    ['custom to only', 'period=custom&to=2026-11-07'],
    ['custom across leap', 'period=custom&from=2028-02-01&to=2028-05-02'],
    ['custom across leap 92', 'period=custom&from=2028-02-01&to=2028-05-03'],
    ['custom far', 'period=custom&from=1901-01-01&to=2026-11-14'],
    ['custom year 0', 'period=custom&from=0000-01-01&to=0000-01-02'],
    ['custom year 9999', 'period=custom&from=9999-12-30&to=9999-12-31'],
    ['custom bad preset and range', 'period=customx&from=2026-11-14&to=2026-11-01'],
    ['other preset to only', 'period=30d&to=2026-11-07'],
    ['unknown keys', 'period=7d&foo=bar&limit=5'],
    ['at ok', 'period=custom&fromAt=2026-11-07T00:00:00Z&toAt=2026-11-07T10:00:00%2B08:00'],
    ['at 92 days', 'period=custom&fromAt=2026-08-01T00:00:00Z&toAt=2026-11-01T00:00:00Z'],
    ['at 92 days and 1 ms', 'period=custom&fromAt=2026-08-01T00:00:00Z&toAt=2026-11-01T00:00:00.001Z'],
    ['at under 1 ms', 'period=custom&fromAt=2026-11-07T00:00:00.1231Z&toAt=2026-11-07T00:00:00.1239Z'],
    ['at is checked on every preset', 'period=7d&fromAt=2026-11-07T00:00:00Z'],
    ['at without period', 'fromAt=2026-11-07T02:00:00Z&toAt=2026-11-07T01:00:00Z'],
    ['fromAt empty', 'fromAt=&toAt=2026-11-07T00:00:00Z'],
    ['fromAt no offset', 'fromAt=2026-11-07T00:00:00'],
    ['fromAt no seconds', 'fromAt=2026-11-07T00:00Z'],
    ['fromAt feb 30', 'fromAt=2026-02-30T00:00:00Z'],
    ['fromAt hour 24', 'fromAt=2026-11-07T24:00:00Z'],
    ['fromAt date only', 'fromAt=2026-11-07'],
    ['toAt bad', 'fromAt=2026-11-07T00:00:00Z&toAt=besok'],
    ['bad to before bad fromAt', 'to=x&fromAt=y&toAt=z'],
    ['bad fromAt before bad toAt', 'fromAt=y&toAt=z'],
    ['bad toAt before the to range', 'period=custom&to=2026-11-07&toAt=z'],
    ['to range before the toAt range', 'period=custom&to=2026-11-07&toAt=2026-11-07T00:00:00Z'],
  ];
  for (const [label, q] of qs) {
    query(`gen ${label}`, 'id', q);
    query(`gen ${label}`, 'en', q);
  }
}
