// SSE filter per role: A:lib/live/filter.ts (filterForRole, alertVisibleTo). "test ..." cases copy
// filter.test.ts; "gen ..." cases cover every role x event type x alert target list on four maps.
// apps/web/src/lib/live/filter.ts is loaded from the old working tree (run.sh sets its tsconfig).
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
type Entry = { fullAccess: boolean; homeKey: string; keys: string[] };
type AMap = Record<string, Entry>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

// Every UiEvent type of S:ui-events.ts, plus one the filter does not know.
const TYPES = [
  'units', 'clock', 'kpi', 'cycle', 'zone', 'alert', 'alert_updated', 'message', 'order', 'order_updated',
  'suggestion', 'breakdown_updated', 'operator_changed', 'shift_ended', 'site_changed', 'bogus',
];

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const shared = await imp('packages/shared/src/access.ts');
  const enums = await imp('packages/shared/src/domain-enums.ts');
  const filter = await imp('apps/web/src/lib/live/filter.ts');
  const ROLES = enums.BUILTIN_ROLES as string[];
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  const users = JSON.parse(readFileSync(join(old, 'data/master/users.json'), 'utf8')) as { role_access: unknown };
  const seed = fn(shared, 'accessMapFromSeed')(users.role_access) as AMap;
  const role = (keys: string[]): Entry => ({ fullAccess: false, homeKey: keys[0] ?? 'live', keys });
  // the map of filter.test.ts
  const testMap: AMap = {
    dispatcher: role(['live', 'dispatch', 'chat', 'attendance']),
    safety: role(['live', 'alerts', 'safety']),
    manager: role(['overview', 'reports']),
    maintenance: role(['maintenance']),
    admin: { fullAccess: true, homeKey: 'live', keys: [] },
    developer: { fullAccess: true, homeKey: 'live', keys: [] },
    custom: role(['live']),
  };
  const none: AMap = Object.fromEntries(ROLES.map((r) => [r, role([])]));
  // only one menu key per role, so each NEEDS key shows up alone
  const lone = (k: string): AMap => Object.fromEntries(ROLES.map((r) => [r, role([k])]));
  const maps: [string, AMap][] = [
    ['seed', seed],
    ['testMap', testMap],
    ['none', none],
    ['loneChat', lone('chat')],
    ['loneDispatch', lone('dispatch')],
    ['loneLive', lone('live')],
    ['loneAttendance', lone('attendance')],
  ];
  for (const [n, m] of maps) ctx.fixture(n, m);

  const ev = (type: string, targetRoles: string[] | undefined): unknown => ({
    type,
    data: targetRoles ? { id: 1, targetRoles } : { id: 1 },
  });
  const ff = (name: string, mapName: string, m: AMap, type: string, targetRoles: string[] | undefined, r: string): void =>
    add('filterForRole', name, { map: mapName, type, targetRoles, role: r, baseRole: r === 'custom' ? 'safety' : r }, () =>
      fn(filter, 'filterForRole')(ev(type, targetRoles), { role: r, baseRole: r === 'custom' ? 'safety' : r }, m),
    );
  const targets: string[][] = [[], ['safety'], ['dispatcher', 'safety'], ['admin'], ['developer'], [...ROLES], ['ghost']];

  // test: the calls of filter.test.ts
  ff('test overspeed safety', 'testMap', testMap, 'alert', ['safety', 'dispatcher'], 'safety');
  ff('test overspeed dispatcher', 'testMap', testMap, 'alert', ['safety', 'dispatcher'], 'dispatcher');
  ff('test overspeed maintenance', 'testMap', testMap, 'alert', ['safety', 'dispatcher'], 'maintenance');
  ff('test overspeed admin', 'testMap', testMap, 'alert', ['safety', 'dispatcher'], 'admin');
  ff('test developer melihat semua', 'testMap', testMap, 'alert', ['dispatcher'], 'developer');
  for (const t of ['safety', 'maintenance']) ff(`test role buatan sendiri ${t}`, 'testMap', testMap, 'alert', [t], 'custom');
  ff('test clock manager', 'testMap', testMap, 'clock', undefined, 'manager');
  ff('test units maintenance', 'testMap', testMap, 'units', undefined, 'maintenance');
  for (const r of ['dispatcher', 'safety', 'manager', 'admin']) ff(`test message ${r}`, 'testMap', testMap, 'message', undefined, r);
  for (const type of ['order', 'order_updated', 'suggestion']) {
    for (const r of ['dispatcher', 'safety']) ff(`test ${type} ${r}`, 'testMap', testMap, type, undefined, r);
  }
  for (const r of ['dispatcher', 'safety', 'manager', 'maintenance']) {
    ff(`test operator_changed ${r}`, 'testMap', testMap, 'operator_changed', undefined, r);
  }

  // gen: every map x role x type (alerts with every target list)
  for (const [mn, m] of maps) {
    for (const r of [...ROLES, 'ghost']) {
      for (const type of TYPES) {
        if (type === 'alert' || type === 'alert_updated') {
          targets.forEach((t, i) => ff(`gen ${mn} ${r} ${type} targets#${i}`, mn, m, type, t, r));
        } else {
          ff(`gen ${mn} ${r} ${type}`, mn, m, type, undefined, r);
        }
      }
    }
  }

  // alertVisibleTo
  for (const r of [...ROLES, 'ghost', '']) {
    targets.forEach((t, i) =>
      add('alertVisibleTo', `gen ${r || 'kosong'} targets#${i}`, { targetRoles: t, role: r }, () =>
        fn(filter, 'alertVisibleTo')({ targetRoles: t }, r),
      ),
    );
  }
}
