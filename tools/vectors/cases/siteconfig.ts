// Site config the worker reads: loadSiteConfig (shared/config.ts), the initial unit status of
// masterFiles.units() (shared/master.ts) and the Pengaturan overrides mergeRules / `{ ...baseTargets, ...s.targets }`
// (shared/site-settings.ts, applied by worker/context.ts after loadSettings validated them).
//
// bka is read through the old loader (FMS_ROOT = the guarded working tree, data/master). wbn and mbma are not guarded:
// their files are read from <ref> with git show and parsed with the same schemas the loader uses.
//
// Output shape: per_shift is a list of [code, value] pairs so the key order of the object is part of the vector.
// mergeRules / mergeTargets: `valid` is the verdict of the zod schema loadSettings applies; an invalid value
// is ignored by the worker (the defaults stay), so the expected rules/targets then equal the base.
import { execFileSync } from 'node:child_process';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

const PROFILES = ['bka', 'wbn', 'mbma'] as const;

export async function build(ctx: Ctx): Promise<void> {
  const oldRepo = process.env.OLD_REPO as string;
  const ref = process.env.OLD_REF ?? 'dev';
  const shared = (file: string) => import(pathToFileURL(join(oldRepo, 'packages/shared/src', file)).href);
  const git = (path: string): unknown => JSON.parse(execFileSync('git', ['-C', oldRepo, 'show', `${ref}:${path}`], { encoding: 'utf8' }));

  // biome-ignore lint/suspicious/noExplicitAny: old shared modules are untyped here
  type Any = Record<string, any>;
  const config = (await shared('config.ts')) as Any;
  const siteConfig = (await shared('site-config.ts')) as Any;
  const master = (await shared('master.ts')) as Any;
  const settings = (await shared('site-settings.ts')) as Any;

  const cfgOf = (p: string): Any =>
    p === 'bka'
      ? config.loadSiteConfig('bka')
      : siteConfig.siteConfigSchema.parse(git(`data/profiles/${p}/site.json`));
  const unitsOf = (p: string): Any[] =>
    p === 'bka'
      ? master.masterFiles.units()
      : (git(`data/profiles/${p}/units.json`) as Any).units.map((u: unknown) => master.unitMasterSchema.parse(u));

  for (const p of PROFILES) {
    ctx.case('loadSiteConfig', `site ${p}`, { profile: p }, () => {
      const c = cfgOf(p);
      return {
        site: { name: c.site.name, timezone: c.site.timezone },
        rules: c.rules,
        targets: { per_shift: Object.entries(c.targets.per_shift) },
      };
    });
    ctx.case('initialStatus', `units ${p}`, { profile: p }, () => {
      const m = new Map(unitsOf(p).map((u) => [u.id, u.initial]));
      return Object.fromEntries([...m].map(([id, i]) => [id, { status: i.status, reason_code: i.reason_code }]));
    });
  }

  const mergeRules = (p: string, overrides: unknown) => {
    const base = cfgOf(p).rules;
    const parsed = settings.ruleOverridesSchema.safeParse(overrides);
    return { valid: parsed.success, rules: settings.mergeRules(base, parsed.success ? parsed.data : {}) };
  };
  const mergeTargets = (p: string, overrides: unknown) => {
    const base = cfgOf(p).targets.per_shift;
    const parsed = settings.targetOverridesSchema.safeParse(overrides);
    return { valid: parsed.success, per_shift: Object.entries({ ...base, ...(parsed.success ? parsed.data : {}) }) };
  };

  // Hand-written cases: the literals of site-settings.test.ts, every key at both bounds, and every way a value is refused.
  const rulesCases: [string, unknown][] = [
    ['empty', {}],
    ['test: tolerance 10', { overspeed: { tolerance_kmh: 10 } }],
    ['test: tolerance 7', { overspeed: { tolerance_kmh: 7 } }],
    ['test: idle 0 refused', { idle: { min_minutes: 0 } }],
    ['test: tolerance 5', { overspeed: { tolerance_kmh: 5 } }],
    ['every key', {
      overspeed: { tolerance_kmh: 8, min_duration_s: 12 },
      idle: { min_minutes: 20 },
      fuel: { standard_deviation_pct: 22.5, refuel_reconciliation_pct: 7.25 },
      offline: { timeout_s: 120 },
    }],
    ['empty sections', { overspeed: {}, idle: {}, fuel: {}, offline: {} }],
    ['lower bounds', {
      overspeed: { tolerance_kmh: 0, min_duration_s: 1 },
      idle: { min_minutes: 1 },
      fuel: { standard_deviation_pct: 1, refuel_reconciliation_pct: 1 },
      offline: { timeout_s: 15 },
    }],
    ['upper bounds', {
      overspeed: { tolerance_kmh: 15, min_duration_s: 60 },
      idle: { min_minutes: 60 },
      fuel: { standard_deviation_pct: 50, refuel_reconciliation_pct: 30 },
      offline: { timeout_s: 600 },
    }],
    ['tolerance below', { overspeed: { tolerance_kmh: -1 } }],
    ['tolerance above', { overspeed: { tolerance_kmh: 16 } }],
    ['tolerance not integer', { overspeed: { tolerance_kmh: 2.5 } }],
    ['tolerance integer as 5.0', { overspeed: { tolerance_kmh: 5.0 } }],
    ['duration 0', { overspeed: { min_duration_s: 0 } }],
    ['duration 61', { overspeed: { min_duration_s: 61 } }],
    ['idle 61', { idle: { min_minutes: 61 } }],
    ['idle fraction', { idle: { min_minutes: 1.5 } }],
    ['fuel sd 0.5', { fuel: { standard_deviation_pct: 0.5 } }],
    ['fuel sd 50.5', { fuel: { standard_deviation_pct: 50.5 } }],
    ['refuel 30.5', { fuel: { refuel_reconciliation_pct: 30.5 } }],
    ['offline 14', { offline: { timeout_s: 14 } }],
    ['offline 601', { offline: { timeout_s: 601 } }],
    ['offline fraction', { offline: { timeout_s: 30.5 } }],
    ['one bad key spoils the rest', { overspeed: { tolerance_kmh: 9 }, idle: { min_minutes: 99 } }],
    ['string number', { overspeed: { tolerance_kmh: '5' } }],
    ['boolean', { offline: { timeout_s: true } }],
    ['null leaf', { overspeed: { tolerance_kmh: null } }],
    ['null section', { overspeed: null }],
    ['null whole', null],
    ['array whole', []],
    ['number whole', 5],
    ['string whole', 'x'],
    ['array section', { idle: [] }],
    ['string section', { fuel: 'x' }],
    ['unknown top key', { overspeed: { tolerance_kmh: 4 }, extra: 1 }],
    ['unknown inner key', { overspeed: { tolerance_kmh: 4, severity: { minor_max_over_kmh: 1 } } }],
    ['unknown section only', { queue: { radius_m: 1 }, ritase: { max_cycle_min: 1 } }],
    ['garbage in unknown key', { extra: null, idle: { min_minutes: 3 } }],
  ];
  for (const p of PROFILES) for (const [n, o] of rulesCases) ctx.case('mergeRules', `${p} ${n}`, { profile: p, overrides: o }, () => mergeRules(p, o));

  // 100 generated overrides: mostly valid, some out of range, null, wrong type or with unknown keys.
  const r = ctx.rng(61);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  const num = (lo: number, hi: number, int: boolean) => {
    const v = lo + r() * (hi - lo);
    return int ? Math.round(v) : Math.round(v * 100) / 100;
  };
  const SECTIONS: Record<string, Record<string, [number, number, boolean]>> = {
    overspeed: { tolerance_kmh: [0, 15, true], min_duration_s: [1, 60, true] },
    idle: { min_minutes: [1, 60, true] },
    fuel: { standard_deviation_pct: [1, 50, false], refuel_reconciliation_pct: [1, 30, false] },
    offline: { timeout_s: [15, 600, true] },
  };
  const leaf = ([lo, hi, int]: [number, number, boolean]): unknown => {
    const d = r();
    if (d < 0.78) return num(lo, hi, int);
    if (d < 0.84) return hi + num(1, 20, int); // above
    if (d < 0.9) return lo - num(1, 20, int); // below
    if (d < 0.94) return null;
    if (d < 0.97) return String(num(lo, hi, int));
    return num(lo, hi, false) + 0.5; // usually not an integer
  };
  for (let i = 0; i < 100; i++) {
    const o: Record<string, unknown> = {};
    for (const [sec, keys] of Object.entries(SECTIONS)) {
      if (r() < 0.45) continue;
      const d = r();
      if (d < 0.04) {
        o[sec] = null;
        continue;
      }
      const s: Record<string, unknown> = {};
      for (const [k, b] of Object.entries(keys)) if (r() < 0.6) s[k] = leaf(b);
      if (r() < 0.15) s[pick(['severity', 'min', 'extra', 'tolerance'])] = pick([1, null, 'x', { a: 1 }]);
      o[sec] = s;
    }
    if (r() < 0.25) o[pick(['queue', 'ritase', 'traffic', 'unknown'])] = pick([{ radius_m: 5 }, null, 7, []]);
    const p = pick(PROFILES);
    ctx.case('mergeRules', `gen ${i}`, { profile: p, overrides: o }, () => mergeRules(p, o));
  }

  const targetCases: [string, unknown][] = [
    ['empty', {}],
    ['test: OB 13000', { OB: 13000 }],
    ['test: new key LIM_2', { LIM_2: 10 }],
    ['test: 1AB refused', { '1AB': 10 }],
    ['test: lowercase refused', { ob: 1 }],
    ['reverse order of base', { COAL: 1, OB: 2 }],
    ['existing and new', { ZZ: 5, OB: 3, AB: 4 }],
    ['nickel codes', { LIM: 1, SAP: 2, NI_ORE: 3, OB: 4 }],
    ['zero and max', { OB: 0, COAL: 1_000_000 }],
    ['above max', { OB: 1_000_001 }],
    ['negative', { OB: -1 }],
    ['fraction', { OB: 12.5 }],
    ['key too short', { A: 1 }],
    ['key 10 chars', { ABCDEFGHIJ: 1 }],
    ['key 11 chars', { ABCDEFGHIJK: 1 }],
    ['key with dash', { 'A-B': 1 }],
    ['key with space', { 'A B': 1 }],
    ['key ends with newline', { 'AB\n': 1 }],
    ['string value', { OB: '5' }],
    ['null value', { OB: null }],
    ['one bad spoils the rest', { OB: 5, ob: 6 }],
    ['null whole', null],
    ['array whole', []],
    ['number whole', 5],
  ];
  for (const p of PROFILES) for (const [n, o] of targetCases) ctx.case('mergeTargets', `targets ${p} ${n}`, { profile: p, overrides: o }, () => mergeTargets(p, o));

  const t = ctx.rng(62);
  const tp = <T>(xs: readonly T[]): T => xs[Math.floor(t() * xs.length)] as T;
  const CODES = ['OB', 'COAL', 'LIM', 'SAP', 'NI_ORE', 'TOP_SOIL', 'WASTE', 'ab', 'X', '1A', 'LONGCODE123'];
  for (let i = 0; i < 30; i++) {
    const o: Record<string, unknown> = {};
    for (let k = tp([0, 1, 2, 3, 4]); k > 0; k--) {
      const v = t() < 0.9 ? Math.round(t() * 1_000_000) : tp([null, -5, 2_000_000, 'x']);
      o[tp(CODES)] = v;
    }
    const p = tp(PROFILES);
    ctx.case('mergeTargets', `targets gen ${i}`, { profile: p, overrides: o }, () => mergeTargets(p, o));
  }
}
