// Unit period (M:units/unit-period.ts): resolveUnitPeriod (shift, today, yesterday, 7d, 30d) and the unitPeriodQuery
// schema. "test" cases copy unit-period.test.ts; "gen" cases sweep every key, now at each hour over 3 days around a
// shift time change (fixture SA), for several schedules, zones and both languages, plus a table of raw `period`
// values. apps/web/src is loaded from the old working tree (run.sh guards it and sets the app's tsconfig).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Mod = Record<string, unknown>;

const ZONES = ['Asia/Makassar', 'Asia/Jayapura'] as const;
const HOUR = 3_600_000;
const KEYS = ['shift', 'today', 'yesterday', '7d', '30d'] as const;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  type Issue = { path: PropertyKey[]; message: string };
  const unit = (await imp('apps/web/src/server/modules/units/unit-period.ts')) as {
    resolveUnitPeriod: (key: string, now: Date, schedule: readonly unknown[]) => unknown;
    unitPeriodQuery: { safeParse: (v: unknown) => { success: boolean; data?: unknown; error?: { issues: Issue[] } } };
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

  const resolve = (label: string, s: string, tz: string, locale: 'id' | 'en', key: string, nowIso: string) =>
    ctx.case(
      'resolveUnitPeriod',
      `resolveUnitPeriod ${label} ${s} ${tz} ${locale} ${key} ${nowIso}`,
      { schedule: s, tz, locale, key, now: nowIso },
      () => {
        setTz(tz);
        setLocaleResolver(() => locale);
        try {
          return unit.resolveUnitPeriod(key, new Date(nowIso), sched(s));
        } finally {
          setLocaleResolver(() => 'id');
        }
      },
    );

  // unitPeriodQuery over `period`, like units.controller.ts: searchParams.get('period') ?? undefined, then the
  // message http.ts builds from the first issue. `raw` null is a missing key.
  const query = (label: string, locale: 'id' | 'en', raw: string | null) =>
    ctx.case('unitPeriodQuery', `unitPeriodQuery ${label} ${locale} ${JSON.stringify(raw)}`, { locale, raw }, () => {
      setLocaleResolver(() => locale);
      try {
        const r = unit.unitPeriodQuery.safeParse({ period: raw ?? undefined });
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

  // ---- test cases (unit-period.test.ts literals; the fixture SA is the old planA)
  resolve('test shift', 'INITIAL', W, 'id', 'shift', '2026-11-08T02:00:00Z');
  resolve('test today', 'INITIAL', W, 'id', 'today', '2026-11-08T02:00:00Z');
  resolve('test yesterday', 'INITIAL', W, 'id', 'yesterday', '2026-11-08T02:00:00Z');
  resolve('test yesterday night shift', 'INITIAL', W, 'id', 'yesterday', '2026-11-08T18:00:00Z');
  resolve('test 7d', 'INITIAL', W, 'id', '7d', '2026-11-08T02:00:00Z');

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

  // ---- gen: unitPeriodQuery over the raw `period` value (null = missing key)
  const raws: [string, string | null][] = [
    ['missing', null],
    ['empty', ''],
    ['shift', 'shift'],
    ['today', 'today'],
    ['yesterday', 'yesterday'],
    ['7d', '7d'],
    ['30d', '30d'],
    ['mtd is not a unit period', 'mtd'],
    ['custom is not a unit period', 'custom'],
    ['bad', 'week'],
    ['case', 'Today'],
    ['space', ' 7d'],
    ['number', '7'],
  ];
  for (const [label, raw] of raws) {
    query(`gen ${label}`, 'id', raw);
    query(`gen ${label}`, 'en', raw);
  }
}
