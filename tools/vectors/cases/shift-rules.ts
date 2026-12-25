// Shift rules: planShiftChange (shift-plan.ts), tablet session rules (session.ts) and attendance
// (attendance.ts). "test" cases copy shift-plan.test.ts, session.test.ts and attendance.test.ts
// literals of the ported functions; "gen" cases sweep schedules x zones x instants.
// Schedules are fixtures in wire form; each case names one and its site zone.
import type { Ctx } from '../export.ts';

type Sched = readonly unknown[];
type In = { dsStart: string; nsStart: string; dsIshomaStart: string; nsIshomaStart: string };

const W = 'Asia/Makassar';
const J = 'Asia/Jayapura';
const ZONES = [W, J] as const;
const MIN = 60_000;
const H = 3_600_000;

export async function build(ctx: Ctx): Promise<void> {
  const shift = await ctx.domain('shift.ts');
  const fx = await ctx.domain('shift-fixtures.ts');
  const plan = await ctx.domain('shift-plan.ts');
  const session = await ctx.domain('session.ts');
  const att = await ctx.domain('attendance.ts');
  const { setSiteTimeZone } = await ctx.domain('format.ts');
  const setTz = setSiteTimeZone as (tz: string) => void;

  // biome-ignore lint/suspicious/noExplicitAny: old domain functions are untyped here
  type Any = Record<string, any>;
  const f = shift as Any;
  const p = plan as Any;
  const s = session as Any;
  const a = att as Any;

  /** `ds/ns/dsIshoma/nsIshoma`; ISHOMA left out = 11:30 / 23:30 (old test helper) */
  const inp = (x: string): In => {
    const [dsStart, nsStart, dsIshomaStart = '11:30', nsIshomaStart = '23:30'] = x.split('/');
    return { dsStart: dsStart as string, nsStart: nsStart as string, dsIshomaStart, nsIshomaStart };
  };
  const single = (x: string): Sched => [{ effectiveFrom: f.SCHEDULE_ORIGIN, transitionStart: null, ...inp(x) }];

  const SCHEDS: Record<string, Sched> = {
    INITIAL: f.INITIAL_SCHEDULE,
    SA: fx.SA as Sched,
    SB: fx.SB as Sched,
    SC: fx.SC as Sched,
    SD: fx.SD as Sched,
    SINGLE_EARLY: single('01:00/09:00/04:00/20:00'),
    SINGLE_LATE: single('15:00/23:00/18:00/02:00'),
  };
  for (const [name, x] of Object.entries(SCHEDS)) ctx.fixture(name, f.scheduleToWire(x));
  // A fresh array per call: the old shiftAtIn caches per schedule array, the vectors record the uncached result.
  const sched = (name: string): Sched => [...(SCHEDS[name] as Sched)];
  const iso = (ms: number) => new Date(ms).toISOString();
  const c = (fn: string, name: string, input: unknown, thunk: () => unknown) => ctx.case(fn, `${fn} ${name}`, input, thunk);

  // ---- constants and messages
  c('constants', 'all', {}, () => ({
    stepMin: p.SHIFT_STEP_MIN,
    minH: p.SHIFT_MIN_H,
    maxH: p.SHIFT_MAX_H,
    transitionMinH: p.TRANSITION_MIN_H,
    transitionMaxH: p.TRANSITION_MAX_H,
    earlyLoginMin: s.EARLY_LOGIN_MIN,
    sessionTimeoutAfterShiftMin: s.SESSION_TIMEOUT_AFTER_SHIFT_MIN,
    tabletIdleMin: s.TABLET_IDLE_MIN,
    hmGapToleranceH: s.HM_GAP_TOLERANCE_H,
    lateGraceMin: a.LATE_GRACE_MIN,
  }));
  c('planMessages', 'all', {}, () => p.SHIFT_PLAN_MESSAGES);

  // ---- planShiftChange
  const planCase = (label: string, sc: string, tz: string, now: string, input: In, window: number) =>
    c('planShiftChange', `${label} ${sc} ${tz} ${now} ${Object.values(input).join('/')} w${window}`,
      { schedule: sc, tz, now, input, ishomaWindowMin: window }, () => {
        setTz(tz);
        return p.planShiftChange(sched(sc), new Date(now), input, { ishomaWindowMin: window });
      });

  const NOW_DS = (fx.NOW_DS as Date).toISOString();
  const NOW_NS = (fx.NOW_NS as Date).toISOString();
  const A = fx.INPUT_A as In;
  const B = fx.INPUT_B as In;
  const T = 'test';
  planCase(T, 'INITIAL', W, NOW_DS, A, 120);
  for (const [now, input] of [[NOW_DS, B], [NOW_NS, A], [NOW_NS, B], ['2026-11-07T10:00:00.000Z', A], ['2026-11-07T09:59:59.999Z', A]] as const)
    planCase(T, 'INITIAL', W, now, input, 120);
  for (const [now, x] of [
    [NOW_DS, '00:00/12:00/04:00/18:00'], [NOW_DS, '12:00/20:00/14:00/22:00'], [NOW_NS, '03:00/12:00/06:00/18:00'],
    [NOW_DS, '06:00/14:00/09:00/20:00'], [NOW_DS, '06:00/18:00/16:00'], [NOW_DS, '06:00/18:00/11:30/04:00'],
    [NOW_DS, '06:00/18:00/11:30/00:30'],
  ] as const)
    planCase(T, 'INITIAL', W, now, inp(x), 120);
  planCase(T, 'SA', W, NOW_DS, B, 120);
  planCase(T, 'SA', W, '2026-11-07T12:00:00.000Z', inp('08:00/20:00/12:00/23:00'), 120);
  planCase(T, 'SA', W, NOW_DS, A, 120);
  for (const [sc, now, input] of [
    ['INITIAL', NOW_DS, inp('12:15/20:15/14:00/22:00')],
    ['INITIAL', NOW_NS, inp('03:00/11:45/06:00/18:00')],
    ['INITIAL', NOW_DS, { ...A, dsStart: '07:10' }],
    ['INITIAL', NOW_DS, { ...A, nsIshomaStart: '00:40' }],
    ['INITIAL', NOW_DS, { ...A, dsStart: '7:00' }],
    ['INITIAL', NOW_DS, { ...A, nsStart: '24:00' }],
    ['INITIAL', NOW_DS, { ...A, dsStart: '19:00', nsStart: '07:00' }],
    ['INITIAL', NOW_DS, inp('06:00/13:45')],
    ['INITIAL', NOW_DS, inp('06:00/22:15')],
    ['INITIAL', NOW_DS, inp('06:00/18:00/16:15')],
    ['INITIAL', NOW_DS, inp('06:00/18:00/05:45')],
    ['INITIAL', NOW_DS, inp('06:00/18:00/11:30/04:15')],
    ['INITIAL', NOW_DS, inp('06:00/18:00/11:30/17:45')],
    ['INITIAL', NOW_DS, inp('06:00/18:00/11:30/23:30')],
    ['SINGLE_EARLY', '2026-11-07T00:00:00.000Z', inp('15:00/23:00/18:00/02:00')],
    ['SINGLE_LATE', '2026-11-06T18:00:00.000Z', inp('01:00/09:00/04:00/20:00')],
  ] as const)
    planCase(T, sc, W, now, input as In, 120);

  // test property sweep: every input of the "valid schedule" loop
  const hh = (m: number) => `${String(Math.floor(m / 60)).padStart(2, '0')}:${String(m % 60).padStart(2, '0')}`;
  for (const now of [NOW_DS, NOW_NS, '2026-11-07T09:45:00.000Z', '2026-11-07T21:45:00.000Z'])
    for (let ds = 0; ds < 24 * 60; ds += 45)
      for (let len = 8 * 60; len <= 16 * 60; len += 90) {
        const ns = ds + len;
        if (ns >= 24 * 60) continue;
        planCase('test sweep', 'INITIAL', W, now, { dsStart: hh(ds), nsStart: hh(ns), dsIshomaStart: hh(ds), nsIshomaStart: hh(ns) }, 120);
      }

  // gen: schedules x zones x now every 3 h x inputs, ISHOMA window 60
  const genInputs: [string, In][] = [
    ['A', A],
    ['B', B],
    ['format', { ...A, dsStart: '6:00' }],
    ['step', { ...A, dsStart: '06:10' }],
    ['order', { ...A, dsStart: '19:00', nsStart: '07:00' }],
    ['length', inp('07:00/14:00/09:00/20:00')],
    ['ishoma_ds', inp('06:00/18:00/17:30')],
    ['ishoma_ds_edge', inp('06:00/18:00/17:00')],
    ['ishoma_ns', inp('06:00/18:00/11:30/05:30')],
    ['ishoma_ns_edge', inp('06:00/18:00/11:30/05:00')],
    ['shift7h', inp('13:00/23:00/14:00/23:00')],
    ['odd', inp('06:15/17:45/11:45/23:15')],
  ];
  for (const sc of ['INITIAL', 'SA', 'SB', 'SC', 'SD'])
    for (const tz of ZONES)
      for (let t = Date.parse('2026-11-06T00:00:00.000Z'); t < Date.parse('2026-11-09T00:00:00.000Z'); t += 3 * H) {
        const now = iso(t);
        // the active values: last version of the base the old code compares against (unchanged)
        const st = f.scheduleStatus(sched(sc), new Date(t));
        const base = st.scheduled ? sched(sc).filter((v) => v !== st.scheduled) : sched(sc);
        const last = base[base.length - 1] as In;
        const active = { dsStart: last.dsStart, nsStart: last.nsStart, dsIshomaStart: last.dsIshomaStart, nsIshomaStart: last.nsIshomaStart };
        planCase('gen active', sc, tz, now, active, 60);
        for (const [, input] of genInputs) planCase('gen', sc, tz, now, input, 60);
      }

  // ---- session
  c('crewOfShift', 'DS', { code: 'DS' }, () => s.crewOfShift('DS'));
  c('crewOfShift', 'NS', { code: 'NS' }, () => s.crewOfShift('NS'));

  const early = (label: string, sc: string, tz: string, at: string) =>
    c('inEarlyLoginWindow', `${label} ${sc} ${tz} ${at}`, { schedule: sc, tz, at }, () => {
      setTz(tz);
      f.setShiftSchedule(sched(sc));
      return s.inEarlyLoginWindow(new Date(at));
    });
  // crewOf: null = default crewOfShift, else a fixed map per shift code
  const sessFor = (label: string, sc: string, tz: string, at: string, operatorCrew: string, crewOf: Record<string, string> | null) =>
    c('sessionShiftFor', `${label} ${sc} ${tz} ${at} ${operatorCrew} ${crewOf ? JSON.stringify(crewOf) : 'default'}`,
      { schedule: sc, tz, at, operatorCrew, crewOf }, () => {
        setTz(tz);
        f.setShiftSchedule(sched(sc));
        return s.sessionShiftFor({ at: new Date(at), operatorCrew, crewOf: crewOf ? (code: string) => crewOf[code] : undefined });
      });

  for (const at of ['2026-11-07T09:50:00.000Z', '2026-11-07T04:00:00.000Z', '2026-11-07T09:00:00.000Z', '2026-11-07T21:50:00.000Z'])
    early(T, 'INITIAL', W, at);
  for (const [at, crew] of [
    ['2026-11-07T09:50:00.000Z', 'B'], ['2026-11-07T09:50:00.000Z', 'A'], ['2026-11-07T04:00:00.000Z', 'A'],
    ['2026-11-07T04:00:00.000Z', 'B'], ['2026-11-07T22:10:00.000Z', 'A'], ['2026-11-07T21:50:00.000Z', 'A'],
    ['2026-11-07T21:50:00.000Z', 'B'],
  ] as const)
    sessFor(T, 'INITIAL', W, at, crew, null);
  sessFor(T, 'INITIAL', W, '2026-11-07T09:50:00.000Z', 'B', { DS: 'A', NS: 'A' });

  for (const sc of ['INITIAL', 'SA', 'SB', 'SC', 'SD'])
    for (const tz of ZONES)
      for (let t = Date.parse('2026-11-07T00:00:00.000Z'); t < Date.parse('2026-11-09T00:00:00.000Z'); t += 20 * MIN) {
        const at = iso(t);
        early('gen', sc, tz, at);
        sessFor('gen', sc, tz, at, 'A', null);
        sessFor('gen', sc, tz, at, 'B', null);
      }
  // swapped crews and the edge 1 ms around the window
  for (const at of ['2026-11-07T08:59:59.999Z', '2026-11-07T09:00:00.000Z', '2026-11-07T09:00:00.001Z']) {
    early('gen edge', 'INITIAL', W, at);
    sessFor('gen edge', 'INITIAL', W, at, 'A', { DS: 'B', NS: 'A' });
  }

  const hm = (label: string, hmEnd: number, hmStart: number | null, workSeconds: number) =>
    c('checkHmEnd', `${label} ${hmEnd} ${hmStart} ${workSeconds}`, { hmEnd, hmStart, workSeconds }, () =>
      s.checkHmEnd({ hmEnd, hmStart, workSeconds }));
  hm(T, 15780.2, 15780.2, 3600);
  hm(T, 15779.9, 15780.2, 3600);
  hm(T, 15793.3, 15780.2, 12 * 3600);
  hm(T, 15793.2, 15780.2, 12 * 3600);
  hm(T, 100, null, 3600);
  for (const start of [0, 0.1, 1234.5, 15780.2, 99999.9])
    for (const ws of [0, 3600, 43200]) {
      hm('gen', start + 5, null, ws);
      hm('gen', start - 0.1, start, ws);
      hm('gen', start, start, ws);
      hm('gen', start + 13.05, start, ws);
      hm('gen', start + 13.15, start, ws);
      hm('gen', start + 1.05, start, ws);
    }

  // null in the input stands for null, undefined and NaN: JSON has no other way to write them, and all are skipped
  const sys = (label: string, ...values: (number | null)[]) =>
    c('systemHm', `${label} ${JSON.stringify(values)}`, { values }, () => s.systemHm(...values));
  sys(T, 15780.2, 15781.46, null);
  sys(T, 15790, 15781.4);
  sys(T, null, null, -1, null, 12.3);
  sys(T);
  sys(T, null, null);
  sys('gen', -0.1);
  sys('gen', 0);
  sys('gen', 0.04, 0.05);
  for (const v of [1.05, 1.15, 104.45, 104.46, 999_999.94, 999_999.95]) sys('gen', v, v - 0.1);

  const timedOut = (label: string, shiftEnd: string, simNow: string, lastSeenMs: number | null, wallNowMs: number) =>
    c('sessionTimedOut', `${label} ${shiftEnd} ${simNow} ${lastSeenMs} ${wallNowMs}`, { shiftEnd, simNow, lastSeenMs, wallNowMs }, () =>
      s.sessionTimedOut({ shiftEnd: new Date(shiftEnd), simNow: new Date(simNow), lastSeenMs, wallNowMs }));
  const wall = 1_000_000_000_000;
  const END = '2026-11-07T10:00:00.000Z';
  timedOut(T, END, '2026-11-07T11:59:00.000Z', null, wall);
  for (const seen of [null, wall - 10 * MIN, wall - 30 * MIN]) timedOut(T, END, '2026-11-07T12:00:00.000Z', seen, wall);
  for (const sim of ['2026-11-07T11:59:59.999Z', '2026-11-07T12:00:00.000Z', '2026-11-07T12:00:00.001Z'])
    for (const seen of [null, wall - 30 * MIN + 1, wall - 30 * MIN, wall, wall + 5 * MIN]) timedOut('gen', END, sim, seen, wall);

  const wwe = (label: string, reason: string, logoutAt: string, lastSeenAt: string | null) =>
    c('workWindowEnd', `${label} ${reason} ${logoutAt} ${lastSeenAt}`, { reason, logoutAt, lastSeenAt }, () =>
      s.workWindowEnd({ reason, logoutAt: new Date(logoutAt), lastSeenAt: lastSeenAt ? new Date(lastSeenAt) : null }));
  const LOGOUT = '2026-11-07T10:30:00.000Z';
  wwe(T, 'shift_end', LOGOUT, '2026-11-07T10:05:00.000Z');
  wwe(T, 'timeout', LOGOUT, '2026-11-07T10:05:00.000Z');
  wwe(T, 'timeout', LOGOUT, null);
  wwe(T, 'logout', LOGOUT, '2026-11-07T11:00:00.000Z');
  for (const reason of ['shift_end', 'timeout', 'logout'])
    for (const seen of [null, '2026-11-07T10:29:59.999Z', LOGOUT, '2026-11-07T10:30:00.001Z']) wwe('gen', reason, LOGOUT, seen);

  // ---- attendance (shifts of the old test: shiftByDate on the initial schedule, WITA)
  setTz(W);
  const ds = f.shiftByDateIn(sched('INITIAL'), '2026-11-07', 'DS');
  const ns = f.shiftByDateIn(sched('INITIAL'), '2026-11-07', 'NS');
  const status = (label: string, logins: string[], o: { scheduled?: boolean; now?: Date; shift?: typeof ds } = {}) => {
    const sh = o.shift ?? ds;
    const input = {
      scheduled: o.scheduled ?? true,
      logins,
      shiftStart: sh.start.toISOString(),
      shiftEnd: sh.end.toISOString(),
      now: (o.now ?? sh.end).toISOString(),
    };
    c('attendanceStatus', `${label} ${JSON.stringify(input)}`, input, () =>
      a.attendanceStatus({ ...input, logins: logins.map((x) => new Date(x)), shiftStart: sh.start, shiftEnd: sh.end, now: o.now ?? sh.end }));
  };
  status(T, ['2026-11-06T22:15:00.000Z']);
  status(T, ['2026-11-06T22:15:01.000Z']);
  status(T, ['2026-11-06T22:23:00.000Z']);
  status(T, ['2026-11-07T09:50:00.000Z'], { shift: ns });
  status(T, [], { now: new Date(ds.end.getTime() - 1) });
  status(T, [], { now: ds.end });
  status(T, ['2026-11-06T22:40:00.000Z'], { scheduled: false });
  status(T, ['2026-11-06T23:10:00.000Z', '2026-11-06T22:05:00.000Z']);
  status('gen', ['2026-11-06T22:15:00.001Z']);
  status('gen', ['2026-11-06T22:16:00.000Z']);
  status('gen', ['2026-11-06T22:16:00.001Z']);
  status('gen', ['2026-11-06T21:00:00.000Z']);
  status('gen', ['2026-11-07T11:00:00.000Z']);
  status('gen', ['2026-11-06T22:30:00.000Z', '2026-11-06T22:30:00.000Z']);
  status('gen', [], { scheduled: false });
  status('gen', ['2026-11-07T02:00:00.000Z', '2026-11-06T22:20:00.000Z'], { scheduled: false });
  status('gen', [], { now: new Date(ds.start.getTime() - 1) });
  status('gen', [], { now: new Date(ds.end.getTime() + 1) });

  const tag = (label: string, x: { scheduled: boolean; scheduledUnitId: string | null; usedUnitId: string | null; spare: boolean; operatorCrew: string; shiftCrew: string }) =>
    c('attendanceTag', `${label} ${JSON.stringify(x)}`, x, () => a.attendanceTag(x));
  const base = { spare: false, operatorCrew: 'A', shiftCrew: 'A' };
  tag(T, { ...base, scheduled: true, scheduledUnitId: 'DT-103', usedUnitId: 'DT-305' });
  tag(T, { ...base, scheduled: true, scheduledUnitId: 'DT-103', usedUnitId: 'DT-103' });
  tag(T, { ...base, scheduled: true, scheduledUnitId: 'DT-103', usedUnitId: null });
  tag(T, { ...base, spare: true, scheduled: false, scheduledUnitId: null, usedUnitId: 'DT-106' });
  tag(T, { ...base, operatorCrew: 'B', scheduled: false, scheduledUnitId: null, usedUnitId: 'DT-107' });
  tag(T, { ...base, spare: true, operatorCrew: 'B', scheduled: false, scheduledUnitId: null, usedUnitId: 'DT-107' });
  for (const scheduled of [true, false])
    for (const scheduledUnitId of [null, '', 'DT-103'])
      for (const usedUnitId of [null, '', 'DT-103', 'DT-305'])
        for (const spare of [true, false])
          for (const [operatorCrew, shiftCrew] of [['A', 'A'], ['A', 'B'], ['B', 'B']])
            tag('gen', { scheduled, scheduledUnitId, usedUnitId, spare, operatorCrew, shiftCrew });
}
