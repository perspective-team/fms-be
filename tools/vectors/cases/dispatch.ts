// Dispatch suggestion event (W:dispatch.ts evaluate): the bytes of the `suggestion` UI event for the fleets of
// internal/dispatch TestEventsThroughPublish. apps/worker is not importable without a database, so the reason and the
// event literal below are copied from dev:apps/worker/src/dispatch.ts (cb54d43) evaluate; the numbers come from the old domain.
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Figures = { mf: number; prodPerHour: number; queueMin: number; hangMin: number };
type Suggestion = {
  fromFleetId: string;
  toFleetId: string;
  unitIds: string[];
  before: { from: Figures; to: Figures };
  after: { from: Figures; to: Figures };
  gainPerHour: number;
};

export async function build(ctx: Ctx): Promise<void> {
  const mf = await ctx.domain('match-factor.ts');
  const fmt = await ctx.domain('format.ts');
  const mat = await ctx.domain('material.ts');
  const fmtNumber = fmt.fmtNumber as Fn;

  // F2: 9 trucks on EX-02, F4: 4 trucks on EX-04, HD465-7R payload 24 on OB (same as the Go test context)
  const f2 = ['DT-201', 'DT-202', 'DT-203', 'DT-204', 'DT-205', 'DT-206', 'DT-207', 'DT-208', 'DT-209'];
  const f4 = ['DT-210', 'DT-211', 'DT-212', 'DT-213'];
  const snap = (id: string, trucks: string[], ct: number) => ({
    id,
    trucks: trucks.length,
    loadMin: 2.8,
    cycleMinNoQueue: ct,
    payload: 24,
    truckModel: 'HD465-7R',
    acceptsTruckModels: ['HD465-7R', 'HD785-7'],
    material: 'OB',
    active: true,
    movableTruckIds: [...trucks].reverse(),
  });
  const snapshots = [snap('F2', f2, 18.7), snap('F4', f4, 24.2)];

  ctx.case('suggestionEvent', 'test F2 over, F4 under', { snapshots }, () => {
    const s = (mf.suggestRebalance as Fn)(snapshots) as Suggestion;
    const id = 1; // first suggestion of a fresh database
    // fleet names (from?.name) since 9834d03; the Go test fleets are named "Fleet <loader>"
    const fromName = 'Fleet EX-02';
    const toName = 'Fleet EX-04';
    const unit = (mat.unitLabel as Fn)('BCM') as string;
    const units = [...s.unitIds].sort();
    const reason =
      `Pindahkan ${units.join(' & ')} dari ${fromName} ke ${toName}. ` +
      `Antri ${fromName} ${fmtNumber(s.before.from.queueMin, 1)} jadi ${fmtNumber(s.after.from.queueMin, 1)} mnt/rit, ` +
      `produksi naik ~${fmtNumber(s.gainPerHour)} ${unit}/jam.`;
    const expected = {
      before: { [s.fromFleetId]: s.before.from, [s.toFleetId]: s.before.to },
      after: { [s.fromFleetId]: s.after.from, [s.toFleetId]: s.after.to },
      gain_per_hour: s.gainPerHour,
      gain_per_shift: s.gainPerHour * 9.5,
      unit,
    };
    return JSON.stringify({
      type: 'suggestion',
      data: { id, status: 'open', reason, unitIds: units, fromFleetId: s.fromFleetId, toFleetId: s.toFleetId, expected },
    });
  });
}
