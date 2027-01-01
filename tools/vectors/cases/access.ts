// Access rules: D:access.ts (canAccess, accessKeysOf, seesAllAlerts), homeFor of A:lib/nav.ts and the catalog
// tables (S:access.ts ACCESS_KEYS, locks; nav.ts MENU hrefs). "test ..." cases copy the calls of the old
// access.test.ts and nav.test.ts; "gen ..." cases add every role x key and seeded random maps.
// apps/web/src/lib/nav.ts is loaded from the old working tree; run.sh passes its tsconfig for the "@/" alias.
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
type Entry = { fullAccess: boolean; homeKey: string; keys: string[] };
type AMap = Record<string, Entry>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const shared = await imp('packages/shared/src/access.ts');
  const enums = await imp('packages/shared/src/domain-enums.ts');
  const dom = await ctx.domain('access.ts');
  const nav = await imp('apps/web/src/lib/nav.ts');
  const ROLES = enums.BUILTIN_ROLES as string[];
  const KEYS = shared.ACCESS_KEYS as string[];
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  // Maps: the demo seed (data/master/users.json), the map of access.test.ts, and the two extremes.
  const users = JSON.parse(readFileSync(join(old, 'data/master/users.json'), 'utf8')) as { role_access: unknown };
  const seed = fn(shared, 'accessMapFromSeed')(users.role_access) as AMap;
  const testMap = fn(shared, 'accessMapFromSeed')({
    dispatcher: {
      home: 'live',
      keys: ['live', 'overview', 'alerts', 'cameras', 'dispatch', 'chat', 'geofences', 'maintenance', 'production', 'fuel', 'safety', 'playback', 'reports', 'master'],
    },
    safety: { home: 'live', keys: ['live', 'alerts', 'cameras', 'chat', 'safety', 'playback', 'reports'] },
    manager: { home: 'overview', keys: ['live', 'overview', 'maintenance', 'production', 'fuel', 'safety', 'reports', 'master'] },
    maintenance: { home: 'maintenance', keys: ['live', 'alerts', 'maintenance', 'fuel', 'reports', 'master'] },
    admin: { home: 'live', keys: KEYS.filter((k) => k !== 'activity') },
    central_admin: { home: 'live', keys: KEYS.filter((k) => k !== 'activity') },
    owner: { home: 'live', keys: ['live', 'overview', 'reports'] },
    developer: { full_access: true, home: 'live' },
  }) as AMap;
  const none: AMap = Object.fromEntries(ROLES.map((r) => [r, { fullAccess: false, homeKey: 'live', keys: [] }]));
  const all: AMap = Object.fromEntries(ROLES.map((r) => [r, { fullAccess: true, homeKey: 'live', keys: [] }]));
  // Locked keys listed for roles that must not have them; keys outside the catalog; duplicate keys.
  const listed: AMap = Object.fromEntries(
    ROLES.map((r) => [r, { fullAccess: false, homeKey: 'access', keys: ['activity', 'access', 'live', 'nope', 'live'] }]),
  );
  ctx.fixture('seed', seed);
  ctx.fixture('testMap', testMap);
  ctx.fixture('none', none);
  ctx.fixture('all', all);
  ctx.fixture('listed', listed);
  const named: [string, AMap][] = [['seed', seed], ['testMap', testMap], ['none', none], ['all', all], ['listed', listed]];

  add('constants', 'gen', {}, () => ({
    ROLES,
    ACCESS_KEYS: KEYS,
    LOCKED: (shared.ACCESS_CATALOG as { key: string; lockedTo: string[] | null }[]).map((c) => ({
      key: c.key,
      lockedTo: c.lockedTo,
    })),
    MENU: (nav.MENU as { key: string; href: string }[]).map((m) => ({ key: m.key, href: m.href })),
  }));

  // seeded random maps: roles sometimes missing, keys shuffled, duplicates, bogus keys and home keys
  const r = ctx.rng(61);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  const randMap = (): AMap => {
    const m: AMap = {};
    for (const role of ROLES) {
      if (r() < 0.1) continue;
      const keys = KEYS.filter(() => r() < 0.4);
      for (let i = keys.length - 1; i > 0; i--) {
        const j = Math.floor(r() * (i + 1));
        [keys[i], keys[j]] = [keys[j] as string, keys[i] as string];
      }
      if (r() < 0.1 && keys.length > 0) keys.push(keys[0] as string);
      if (r() < 0.1) keys.push('nope');
      m[role] = { fullAccess: r() < 0.15, homeKey: r() < 0.1 ? 'nope' : pick(KEYS), keys };
    }
    return m;
  };
  const randMaps: AMap[] = Array.from({ length: 120 }, randMap);
  const roleOf = (): string => (r() < 0.05 ? 'ghost' : pick(ROLES));

  // canAccess
  const ca = (name: string, map: unknown, mapOf: AMap, role: string, key: string): void =>
    add('canAccess', name, { map, role, key }, () => fn(dom, 'canAccess')(mapOf, role, key));
  for (const k of KEYS) ca(`test developer ${k}`, 'testMap', testMap, 'developer', k);
  ca('test safety safety', 'testMap', testMap, 'safety', 'safety');
  ca('test safety fuel', 'testMap', testMap, 'safety', 'fuel');
  ca('test admin access', 'testMap', testMap, 'admin', 'access');
  ca('test admin shifts', 'testMap', testMap, 'admin', 'shifts');
  const fakeSafety = { ...testMap, safety: { ...testMap.safety, keys: [...(testMap.safety as Entry).keys, 'access'] } } as AMap;
  ca('test kunci terkunci tetap ditolak', fakeSafety, fakeSafety, 'safety', 'access');
  const fakeAdmin = { ...testMap, admin: { ...testMap.admin, keys: [...(testMap.admin as Entry).keys, 'activity'] } } as AMap;
  ca('test log aktivitas admin ditolak', fakeAdmin, fakeAdmin, 'admin', 'activity');
  ca('test log aktivitas developer', 'testMap', testMap, 'developer', 'activity');
  for (const [mn, m] of named) {
    for (const role of [...ROLES, 'ghost', '']) {
      for (const key of [...KEYS, 'nope', '']) ca(`gen ${mn} ${role || 'kosong'} ${key || 'kosong'}`, mn, m, role, key);
    }
  }
  randMaps.forEach((m, i) => {
    const role = roleOf();
    ca(`gen rng61 #${i}`, m, m, role, r() < 0.1 ? 'nope' : pick(KEYS));
  });

  // accessKeysOf
  const ak = (name: string, map: unknown, mapOf: AMap, role: string): void =>
    add('accessKeysOf', name, { map, role }, () => fn(dom, 'accessKeysOf')(mapOf, role));
  ak('test safety urut katalog', 'testMap', testMap, 'safety');
  ak('test developer urut katalog', 'testMap', testMap, 'developer');
  for (const [mn, m] of named) for (const role of [...ROLES, 'ghost']) ak(`gen ${mn} ${role}`, mn, m, role);
  randMaps.forEach((m, i) => ak(`gen rng61 #${i}`, m, m, roleOf()));

  // seesAllAlerts
  for (const role of [...ROLES, 'ghost', '', 'Admin']) {
    add('seesAllAlerts', `${role ? 'test' : 'gen'} ${role || 'kosong'}`, { role }, () => fn(dom, 'seesAllAlerts')(role));
  }

  // homeFor (A:lib/nav.ts)
  const hf = (name: string, map: unknown, mapOf: AMap, role: string): void =>
    add('homeFor', name, { map, role }, () => fn(nav, 'homeFor')(mapOf, role));
  hf('test manager', 'seed', seed, 'manager');
  hf('test maintenance', 'seed', seed, 'maintenance');
  hf('test developer', 'seed', seed, 'developer');
  const withSafety = (e: Entry): AMap => ({ ...seed, safety: e });
  const homeNotChecked = withSafety({ fullAccess: false, homeKey: 'cameras', keys: ['live', 'alerts'] });
  hf('test halaman awal tidak dicentang', homeNotChecked, homeNotChecked, 'safety');
  const homeShifts = withSafety({ fullAccess: false, homeKey: 'shifts', keys: ['shifts', 'alerts'] });
  hf('test halaman awal Jam shift', homeShifts, homeShifts, 'safety');
  const noMenu = withSafety({ fullAccess: false, homeKey: 'live', keys: [] });
  hf('test tanpa menu sama sekali', noMenu, noMenu, 'safety');
  for (const [mn, m] of named) for (const role of [...ROLES, 'ghost']) hf(`gen ${mn} ${role}`, mn, m, role);
  // home key that is only listed after a locked key; full access with an unknown home key
  const odd = withSafety({ fullAccess: true, homeKey: 'nope', keys: [] });
  hf('gen full access home tidak dikenal', odd, odd, 'safety');
  const lockedHome = withSafety({ fullAccess: false, homeKey: 'access', keys: ['access', 'units', 'live'] });
  hf('gen home terkunci', lockedHome, lockedHome, 'safety');
  randMaps.forEach((m, i) => hf(`gen rng61 #${i}`, m, m, roleOf()));
}
