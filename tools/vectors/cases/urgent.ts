// Request material targets of D:urgent.ts: parseUrgentTarget and urgentTargetMet (the server and worker use these two;
// urgentProgressPct is UI only). "test ..." cases copy urgent.test.ts; "gen ..." cases add edges.
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;

export async function build(ctx: Ctx): Promise<void> {
  const u = await ctx.domain('urgent.ts');
  const parse = u.parseUrgentTarget as Fn;
  const met = u.urgentTargetMet as Fn;
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  const targets: [string, unknown][] = [
    ['test rit 40', { unit: 'rit', value: 40 }],
    ['test volume string', { unit: 'volume', value: '1200.5' }],
    ['test ton', { unit: 'ton', value: 10 }],
    ['test rit 0', { unit: 'rit', value: 0 }],
    ['test null', null],
    ['test string', '40'],
    ['gen negative', { unit: 'rit', value: -1 }],
    ['gen value missing', { unit: 'rit' }],
    ['gen value null', { unit: 'volume', value: null }],
    ['gen value true', { unit: 'rit', value: true }],
    ['gen value empty string', { unit: 'rit', value: '' }],
    ['gen value spaces', { unit: 'rit', value: ' 7 ' }],
    ['gen value hex', { unit: 'rit', value: '0x10' }],
    ['gen value text', { unit: 'rit', value: 'abc' }],
    ['gen value array one', { unit: 'rit', value: [3] }],
    ['gen value object', { unit: 'rit', value: {} }],
    ['gen value fraction', { unit: 'volume', value: 0.25 }],
    ['gen extra key', { unit: 'rit', value: 2, x: 1 }],
    ['gen array', []],
    ['gen number', 5],
    ['gen bool', true],
    ['gen empty object', {}],
  ];
  for (const [name, v] of targets) add('parseUrgentTarget', name, { v }, () => parse(v))

  const cases: [string, unknown, unknown][] = [
    ['test rit 2 of 3', { unit: 'rit', value: 3 }, { rit: 2, volume: 999 }],
    ['test rit 3 of 3', { unit: 'rit', value: 3 }, { rit: 3, volume: 0 }],
    ['test volume rounding', { unit: 'volume', value: 100 }, { rit: 9, volume: 99.996 }],
    ['test volume short', { unit: 'volume', value: 100 }, { rit: 9, volume: 99.9 }],
    ['gen volume exact edge', { unit: 'volume', value: 100 }, { rit: 0, volume: 99.995 }],
    ['gen volume over', { unit: 'volume', value: 100 }, { rit: 0, volume: 150 }],
    ['gen rit fraction target', { unit: 'rit', value: 2.5 }, { rit: 2, volume: 0 }],
    ['gen rit over', { unit: 'rit', value: 2.5 }, { rit: 3, volume: 0 }],
  ];
  for (const [name, t, done] of cases) add('urgentTargetMet', name, { t, done }, () => met(t, done))
}
