// Server-side formatting from packages/domain/src/format.ts (numbers, distances, STA, HM, time, date).
// "test" cases repeat format.test.ts calls of ported functions, "gen" cases cover edges and branches.
// Locale and zones are process globals in the old code, so every case sets them and resets after.
import type { Ctx } from '../export.ts';

type Locale = 'id' | 'en';
type Fmt = {
  setLocaleResolver: (fn: () => Locale) => void;
  setSiteTimeZone: (tz: string) => void;
  setDisplayTimeZone: (tz: string) => void;
  fmtNumber: (n: number, decimals: number) => string;
  fmtSpeed: (n: number) => string;
  fmtKm: (n: number) => string;
  fmtDistance: (n: number) => string;
  formatSta: (n: number) => string;
  fmtHmInput: (n: number) => string;
  fmtTime: (d: string) => string;
  fmtDate: (d: string) => string;
  tzLabel: (tz: string) => string;
  localUnit: (u: string) => string;
};

const SITE = 'Asia/Makassar';
const show = (x: number): string => (Object.is(x, -0) ? '-0' : String(x));
const LOCALES: Locale[] = ['id', 'en'];
const ZONES = ['Asia/Makassar', 'Asia/Jayapura', 'Asia/Jakarta'];

export async function build(ctx: Ctx): Promise<void> {
  const f = (await ctx.domain('format.ts')) as unknown as Fmt;

  // with runs fn under one locale and display zone, then restores the defaults.
  const withEnv = <T>(locale: Locale, tz: string, fn: () => T): T => {
    f.setLocaleResolver(() => locale);
    f.setSiteTimeZone(tz);
    f.setDisplayTimeZone(tz);
    try {
      return fn();
    } finally {
      f.setLocaleResolver(() => 'id');
      f.setSiteTimeZone(SITE);
      f.setDisplayTimeZone(SITE);
    }
  };
  const num = (kind: string, fn: keyof Fmt, locale: Locale, n: number): void => {
    ctx.case(fn, `${kind} ${fn} ${locale} ${show(n)}`, { locale, n }, () =>
      withEnv(locale, SITE, () => (f[fn] as (x: number) => string)(n)),
    );
  };

  // fmtNumber
  const numbers = [
    0, -0, 1, 1234, 12345, 12500, 1234567.891, 0.5, 1.5, 2.5, -2.5, 1.005, 0.045, -0.04, 999.995, 0.1 + 0.2,
    123456789012.345, 1e21, Number.NaN, Number.POSITIVE_INFINITY,
    // extra: carries, shortest-vs-binary ties, tiny and huge values, negative ties
    Number.NEGATIVE_INFINITY, 0.95, 99.95, 1.45, -1234.5, 1e-7, 5e-324, 4503599627370497, 1e300, -999999.5, 0.78,
  ];
  for (const locale of LOCALES) {
    for (const n of numbers) {
      for (const decimals of [0, 1, 2]) {
        ctx.case('fmtNumber', `gen fmtNumber ${locale} ${show(n)} ${decimals}`, { locale, n, decimals }, () =>
          withEnv(locale, SITE, () => f.fmtNumber(n, decimals)),
        );
      }
    }
  }
  ctx.case('fmtNumber', 'test fmtNumber id 12500', { locale: 'id', n: 12500, decimals: 0 }, () =>
    withEnv('id', SITE, () => f.fmtNumber(12500, 0)),
  );

  // fmtSpeed, fmtKm, fmtDistance, formatSta, fmtHmInput
  for (const locale of LOCALES) {
    for (const n of [0, 32.4, 32.5, -0.4, 120, Number.NaN]) num('gen', 'fmtSpeed', locale, n);
    for (const n of [0, 5, 5.05, 5.04999, 12.345, -0.04, Number.NaN]) num('gen', 'fmtKm', locale, n);
    for (const n of [0, 4, 5, 595, 600, 994.9, 995, 999.9, 1000, 1234, 1250, 10050, Number.NaN]) {
      num('gen', 'fmtDistance', locale, n);
    }
  }
  num('test', 'fmtKm', 'id', 5.24);
  num('test', 'fmtSpeed', 'id', 31.6);
  num('test', 'fmtSpeed', 'en', 32);
  num('test', 'fmtDistance', 'id', 604);
  num('test', 'fmtDistance', 'id', 1240);
  for (const n of [-3, 0, 0.5, 999.5, 1249.5, 1250, 100000, 50, 1249.6]) {
    ctx.case('formatSta', `formatSta ${show(n)}`, { n }, () => f.formatSta(n));
  }
  for (const n of [0, 0.05, 15780.2, 15780.25, 12345.65, 1e6, 100]) {
    ctx.case('fmtHmInput', `fmtHmInput ${show(n)}`, { n }, () => f.fmtHmInput(n));
  }

  // fmtTime, fmtDate
  const times = [
    ...Array.from({ length: 12 }, (_, i) => `2026-${String(i + 1).padStart(2, '0')}-15T02:30:00Z`),
    '2026-11-04T16:00:00Z', '2026-12-31T15:59:59.999Z', '2026-11-05T02:42:00Z', '2026-11-05T16:30:00Z',
  ];
  for (const locale of LOCALES) {
    for (const tz of ZONES) {
      for (const t of times) {
        for (const fn of ['fmtTime', 'fmtDate'] as const) {
          ctx.case(fn, `${fn} ${locale} ${tz} ${t}`, { locale, tz, t }, () => withEnv(locale, tz, () => f[fn](t)));
        }
      }
    }
  }

  for (const tz of [...ZONES, 'UTC', 'Europe/London']) {
    ctx.case('tzLabel', `tzLabel ${tz}`, { tz }, () => f.tzLabel(tz));
  }

  // localUnit: the five English replacements and their word boundaries
  for (const locale of LOCALES) {
    for (const u of ['km/jam', 'L/jam', 'jam', 'mnt', 'dtk', 'rit', 'rit/jam', 'BCM', 'jamming', 'ritase', 'mnt dtk']) {
      ctx.case('localUnit', `localUnit ${locale} ${u}`, { locale, u }, () => withEnv(locale, SITE, () => f.localUnit(u)));
    }
  }
}
