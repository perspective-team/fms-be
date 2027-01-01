// Who may change whom: D:user-admin.ts userDenial. The rule has no other input than these shapes, so the cases walk the
// combinations: every actor with a seeded pick of targets and actions.
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;

export async function build(ctx: Ctx): Promise<void> {
  const denial = (await ctx.domain('user-admin.ts')).userDenial as Fn;
  const roles = [null, 'central_admin', 'developer'];
  const on = (siteId: string, isActive = true) => ({ siteId, isActive });
  const grants = [[], [on('wbn')], [on('wbn', false)], [on('mbma')], [on('wbn'), on('mbma')], [on('wbn', false), on('mbma')], [on('wbn'), on('mbma', false)]];
  const actors = roles.flatMap((globalRole) =>
    [false, true].flatMap((isDemo) => [[], ['wbn'], ['wbn', 'mbma']].map((adminSites) => ({ id: 'a', globalRole, isDemo, adminSites }))));
  const targets: unknown[] = [null];
  for (const id of ['a', 't'])
    for (const globalRole of roles)
      for (const isDemo of [false, true])
        for (const mustChangePassword of [false, true])
          for (const g of grants) targets.push({ id, globalRole, isDemo, mustChangePassword, grants: g });
  const actions: unknown[] = [
    { kind: 'status' }, { kind: 'reset' }, ...roles.map((value) => ({ kind: 'global_role', value })),
    ...['wbn', 'mbma', 'bka'].flatMap((siteId) => [{ kind: 'grant', siteId }, { kind: 'grant', siteId, isActive: true }, { kind: 'grant', siteId, isActive: false }]),
    ...[[], ['wbn'], ['wbn', 'mbma']].flatMap((siteIds) => roles.map((globalRole) => ({ kind: 'create', siteIds, globalRole }))),
  ];
  const r = ctx.rng(62);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  // demo and not-admin actors always give one answer: few of them, the rest go where the rules differ
  const weighted = actors.flatMap((a) => Array(a.isDemo || (!a.globalRole && a.adminSites.length === 0) ? 1 : 8).fill(a));
  for (let i = 0; i < 1500; i++) {
    const action = pick(actions) as { kind: string };
    const actor = pick(weighted);
    const target = action.kind === 'create' ? null : pick(targets);
    ctx.case('userDenial', `userDenial: gen rng62 #${i}`, { actor, target, action }, () => denial(actor, target, action));
  }
}
