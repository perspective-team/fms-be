// P2H decisions of D:p2h.ts: p2hAction, p2hFindings, p2hAnswerGaps.
// "test ..." cases copy p2h.test.ts; "gen ..." cases add edges and seeded random forms.
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
type Codes = Record<string, { action: string; label: string }>;
type Item = { key: string; dangerCode: string };
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

export async function build(ctx: Ctx): Promise<void> {
  const p2h = await ctx.domain('p2h.ts');
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);

  const REV003: Codes = { AA: { action: 'stop', label: 'Stop operasi' }, A: { action: 'fix_24h', label: '1 x 24 jam' } };
  const FORM2017: Codes = {
    A: { action: 'stop', label: 'Stop operasi' },
    B: { action: 'fix_shift', label: '1 shift' },
    C: { action: 'fix_weekly', label: 'Mingguan' },
  };
  const items: Item[] = [
    { key: 'rem', dangerCode: 'AA' },
    { key: 'ac', dangerCode: 'A' },
    { key: 'lampu', dangerCode: 'B' },
  ];

  // p2hAction
  for (const [cn, codes] of [['REV003', REV003], ['FORM2017', FORM2017], ['kosong', {}]] as [string, Codes][]) {
    for (const code of ['AA', 'A', 'B', 'C', '', 'a', 'XX']) {
      add('p2hAction', `${cn === 'REV003' && code === 'B' ? 'test' : 'gen'} ${cn} ${code || 'kosong'}`, { codes, code }, () =>
        fn(p2h, 'p2hAction')(codes, code),
      );
    }
  }

  // p2hFindings
  const pf = (name: string, its: Item[], answers: Record<string, boolean>, codes: Codes): void =>
    add('p2hFindings', name, { items: its, answers, codes }, () => fn(p2h, 'p2hFindings')(its, answers, codes));
  pf('test rev 003', items, { rem: false, ac: false, lampu: true }, REV003);
  pf('test form 2017', items, { rem: true, ac: false, lampu: false }, FORM2017);
  pf('test semua aman', items, { rem: true, ac: true, lampu: true }, REV003);
  pf('test kode tidak dikenal stop', items, { lampu: false }, REV003);
  pf('gen tanpa item', [], { rem: false }, REV003);
  pf('gen semua X form 2017', items, { rem: false, ac: false, lampu: false }, FORM2017);
  pf('gen jawaban kosong', items, {}, REV003);
  pf('gen kunci ganda di item', [...items, { key: 'rem', dangerCode: 'A' }], { rem: false }, REV003);
  pf('gen kode kosong', [{ key: 'x', dangerCode: '' }], { x: false }, REV003);
  pf('gen urutan item dipertahankan', [
    { key: 'z', dangerCode: 'A' }, { key: 'a', dangerCode: 'AA' }, { key: 'm', dangerCode: 'A' }, { key: 'b', dangerCode: 'AA' },
  ], { a: false, b: false, m: false, z: false }, REV003);
  const r = ctx.rng(81);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  const keys = ['rem', 'ac', 'lampu', 'oli', 'ban', 'klakson', 'sabuk', 'apar'];
  const codeSets: Codes[] = [REV003, FORM2017, {}, { A: { action: 'fix_weekly', label: 'x' }, AA: { action: 'fix_shift', label: 'y' } }];
  for (let i = 0; i < 150; i++) {
    const its: Item[] = keys.filter(() => r() < 0.7).map((key) => ({ key, dangerCode: pick(['AA', 'A', 'B', 'C', 'Z']) }));
    const answers: Record<string, boolean> = {};
    for (const k of keys) {
      const roll = r();
      if (roll < 0.5) answers[k] = true;
      else if (roll < 0.8) answers[k] = false;
    }
    pf(`gen rng81 #${i}`, its, answers, pick(codeSets));
  }

  // p2hAnswerGaps: `unknown` follows JS key order (integer-like first); Go has maps, so the Go test
  // compares `unknown` as a set. The old caller only uses the lengths.
  const pg = (name: string, itemKeys: string[], answers: Record<string, boolean>): void =>
    add('p2hAnswerGaps', name, { itemKeys, answers }, () => fn(p2h, 'p2hAnswerGaps')(itemKeys, answers));
  pg('test kurang dan asing', ['rem', 'ac'], { rem: true, x: false });
  pg('test cocok', ['rem'], { rem: false });
  pg('test kosong', [], {});
  pg('gen semua kurang', ['a', 'b', 'c'], {});
  pg('gen semua asing', [], { a: true, b: false });
  pg('gen kunci ganda di template', ['a', 'a', 'b'], { b: true });
  pg('gen false dihitung dijawab', ['a'], { a: false });
  for (let i = 0; i < 100; i++) {
    const itemKeys = keys.filter(() => r() < 0.6);
    const answers: Record<string, boolean> = {};
    for (const k of [...keys, 'extra1', 'extra2']) if (r() < 0.6) answers[k] = r() < 0.5;
    pg(`gen rng81 #${i}`, itemKeys, answers);
  }
}
