// Assignment rules of D:assignment.ts that tablet and dispatch need: supportTaskLabel, assignmentKind,
// statusOnAck, assignmentAcknowledged (statusAfterRepair and arrivedAt are in mining-worker).
// "test ..." cases copy assignment.test.ts; "gen ..." cases add edges and generated sets.
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const imp = (p: string): Promise<Mod> => import(pathToFileURL(join(old, p)).href) as Promise<Mod>;
  const kinds = await imp('packages/shared/src/assignment.ts');
  const enums = await imp('packages/shared/src/domain-enums.ts');
  const asg = await ctx.domain('assignment.ts');
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  add('constants', 'gen', {}, () => ({
    ASSIGNMENT_KINDS: kinds.ASSIGNMENT_KINDS,
    ORDER_KINDS: enums.ORDER_KINDS,
    UNIT_ASSIGN_KINDS: enums.UNIT_ASSIGN_KINDS,
  }));

  // D:unit-assign.ts: every order kind plus junk, both loads ("test" = a line of unit-assign.test.ts)
  const ua = await ctx.domain('unit-assign.ts');
  const tested = new Set(['next_dump', 'next_load', 'load_now', 'dump_now', 'assign_fleet']);
  for (const kind of [...(enums.ORDER_KINDS as string[]), 'bogus', '', 'NEXT_DUMP']) {
    const tag = tested.has(kind) ? 'test' : 'gen';
    for (const loaded of [true, false]) {
      add('assignBlocked', `${tag} ${kind || 'kosong'} ${loaded}`, { kind, loaded }, () => fn(ua, 'assignBlocked')(kind, loaded));
    }
    add('isDeferredOrder', `${tag} ${kind || 'kosong'}`, { kind }, () => fn(ua, 'isDeferredOrder')(kind));
    add('isDumpAssign', `${tag} ${kind || 'kosong'}`, { kind }, () => fn(ua, 'isDumpAssign')(kind));
    add('deferredTrigger', `${tag} ${kind || 'kosong'}`, { kind }, () => fn(ua, 'deferredTrigger')(kind));
  }

  // supportTaskLabel: role is `support:<task>` or anything else (null = no role)
  const roles: (string | null)[] = [
    'support:road_maintenance', 'support:disposal_timur', 'support:disposal_barat', 'support:dust_control',
    'support:field_refuel', 'support:haul_road_watering', 'support:', 'support:a', 'support:_x_', 'support:two__under',
    'support:éclair', 'support:UPPER_case', 'support:123', 'support:support:x', 'loader', 'supervisor', 'Support:x',
    'support', 'support_x', '', null,
  ];
  for (const role of roles) {
    const label = role === null ? 'null' : role === '' ? 'kosong' : role;
    add('supportTaskLabel', `${label === 'loader' || label.startsWith('support:road') || label === 'null' ? 'test' : 'gen'} ${label}`, { role }, () =>
      fn(asg, 'supportTaskLabel')(role),
    );
  }

  // assignmentKind
  type KP = { cls: string | null; role: string | null; truckFleetId: string | null; loaderFleetActive: boolean | null };
  const ak = (name: string, p: KP): void => add('assignmentKind', name, p, () => fn(asg, 'assignmentKind')(p));
  const truck = { cls: 'dump_truck', role: null, loaderFleetActive: null };
  ak('test truk dengan fleet', { ...truck, truckFleetId: 'F1' });
  ak('test truk tanpa fleet', { ...truck, truckFleetId: null });
  const ex = { cls: 'excavator', role: 'loader', truckFleetId: null };
  ak('test loader aktif', { ...ex, loaderFleetActive: true });
  ak('test loader nonaktif', { ...ex, loaderFleetActive: false });
  ak('test loader null', { ...ex, loaderFleetActive: null });
  ak('test support', { cls: 'grader', role: 'support:road_maintenance', truckFleetId: null, loaderFleetActive: null });
  ak('test supervisor', { cls: 'light_vehicle', role: 'supervisor', truckFleetId: null, loaderFleetActive: null });
  const classes = [...(enums.UNIT_CLASSES as string[]), '', null, 'DUMP_TRUCK'];
  const kroles = [null, '', 'loader', 'Loader', 'support:x', 'support:', 'supervisor'];
  const fleets = [null, '', 'F1'];
  const actives = [null, true, false];
  for (const cls of classes) {
    for (const role of kroles) {
      for (const truckFleetId of fleets) {
        for (const loaderFleetActive of actives) {
          ak(`gen ${JSON.stringify(cls)} ${JSON.stringify(role)} ${JSON.stringify(truckFleetId)} ${JSON.stringify(loaderFleetActive)}`, {
            cls,
            role,
            truckFleetId,
            loaderFleetActive,
          });
        }
      }
    }
  }

  // statusOnAck: reasonCode undefined (absent), null, set, empty
  const reasons: (string | null | undefined)[] = [undefined, null, 'S12', '', 'S06'];
  const fleetIds = [null, '', 'F2'];
  const ok = [...(enums.ORDER_KINDS as string[]), 'bogus', ''];
  for (const kind of ok) {
    for (const fleetId of fleetIds) {
      for (const reasonCode of reasons) {
        const p = reasonCode === undefined ? { fleetId } : { fleetId, reasonCode };
        add('statusOnAck', `gen ${kind || 'kosong'} ${JSON.stringify(fleetId)} ${reasonCode === undefined ? 'absent' : JSON.stringify(reasonCode)}`, { kind, ...p }, () =>
          fn(asg, 'statusOnAck')(kind, p),
        );
      }
    }
  }
  add('statusOnAck', 'test assign_fleet F2', { kind: 'assign_fleet', fleetId: 'F2' }, () =>
    fn(asg, 'statusOnAck')('assign_fleet', { fleetId: 'F2' }),
  );
  add('statusOnAck', 'test standby S12', { kind: 'standby', fleetId: null, reasonCode: 'S12' }, () =>
    fn(asg, 'statusOnAck')('standby', { fleetId: null, reasonCode: 'S12' }),
  );
  add('statusOnAck', 'test standby tanpa alasan', { kind: 'standby', fleetId: null }, () =>
    fn(asg, 'statusOnAck')('standby', { fleetId: null }),
  );
  // unit-assign.test.ts: load_now is a fleet move, the other Assign kinds keep the status
  for (const [kind, fleetId] of [['load_now', 'F2'], ['next_load', 'F2'], ['next_dump', 'F1'], ['dump_now', 'F1']]) {
    add('statusOnAck', `test ${kind} ${fleetId}`, { kind, fleetId }, () => fn(asg, 'statusOnAck')(kind, { fleetId }));
  }

  // assignmentAcknowledged: instants as ISO strings, compared at millisecond precision
  const login = '2026-11-07T00:00:00.000Z';
  const loginMs = Date.parse(login);
  const iso = (d: number): string => new Date(loginMs + d).toISOString();
  const offsets: (number | null)[] = [null, -86_400_000, -1000, -1, 0, 1, 1000, 86_400_000];
  for (const o of offsets) {
    const ackAt = o === null ? null : iso(o);
    add('assignmentAcknowledged', `${o === null || o === -1 || o === 0 ? 'test' : 'gen'} offset ${o === null ? 'null' : o}`, { acknowledgedAt: ackAt, loginAt: login }, () =>
      fn(asg, 'assignmentAcknowledged')({ acknowledgedAt: ackAt === null ? null : new Date(ackAt), loginAt: new Date(login) }),
    );
  }
  // other instants, to show nothing depends on the base date or the sub-second part
  const r = ctx.rng(71);
  for (let i = 0; i < 100; i++) {
    const base = Date.UTC(2026, 0, 1) + Math.floor(r() * 365 * 86_400_000);
    const d = r() < 0.4 ? Math.floor((r() - 0.5) * 6) : Math.floor((r() - 0.5) * 2 * 3_600_000);
    const ackAt = r() < 0.1 ? null : new Date(base + d).toISOString();
    const loginAt = new Date(base).toISOString();
    add('assignmentAcknowledged', `gen rng71 #${i}`, { acknowledgedAt: ackAt, loginAt }, () =>
      fn(asg, 'assignmentAcknowledged')({ acknowledgedAt: ackAt === null ? null : new Date(ackAt), loginAt: new Date(loginAt) }),
    );
  }
}
