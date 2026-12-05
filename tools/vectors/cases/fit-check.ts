// Fit-to-work form: A:lib/fit-check.ts (FIT_QUESTIONS, fitRisks, fitAlertTitle).
// fitAlertTitle is not translated by locale in the old code: the title is stored in Indonesian (alert data).
// "test ..." cases copy fit-check.test.ts; "gen ..." cases cover every answer combination.
// apps/web/src/lib/fit-check.ts is loaded from the old working tree (run.sh sets its tsconfig).
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Fn = (...args: unknown[]) => unknown;
type Mod = Record<string, unknown>;
const fn = (m: Mod, name: string): Fn => m[name] as Fn;

export async function build(ctx: Ctx): Promise<void> {
  const old = process.env.OLD_REPO as string;
  const fit = (await import(pathToFileURL(join(old, 'apps/web/src/lib/fit-check.ts')).href)) as Mod;
  const add = (f: string, name: string, input: unknown, thunk: () => unknown): void =>
    ctx.case(f, `${f}: ${name}`, input, thunk);
  const QUESTIONS = fit.FIT_QUESTIONS as { key: string; riskyWhen: boolean; risk: string }[];
  const keys = QUESTIONS.map((q) => q.key);

  add('constants', 'gen', {}, () => ({
    FIT_QUESTIONS: QUESTIONS.map((q) => ({ key: q.key, riskyWhen: q.riskyWhen, risk: q.risk })),
  }));

  // fitRisks
  const fr = (name: string, a: Record<string, boolean>): void =>
    add('fitRisks', name, { answers: a }, () => fn(fit, 'fitRisks')(a));
  const safe = { slept6h: true, medication: false, problem: false, ready: true };
  fr('test jawaban aman', safe);
  fr('test slept6h', { ...safe, slept6h: false });
  fr('test medication', { ...safe, medication: true });
  fr('test problem', { ...safe, problem: true });
  fr('test ready', { ...safe, ready: false });
  fr('test semua berisiko', { slept6h: false, medication: true, problem: true, ready: false });
  // every subset of present keys with true or false (absent is never risky: undefined !== riskyWhen)
  const states: (boolean | null)[] = [true, false, null];
  for (const s0 of states) for (const s1 of states) for (const s2 of states) for (const s3 of states) {
    const a: Record<string, boolean> = {};
    [s0, s1, s2, s3].forEach((s, i) => {
      if (s !== null) a[keys[i] as string] = s;
    });
    fr(`gen ${[s0, s1, s2, s3].map((s) => (s === null ? '-' : s ? 'T' : 'F')).join('')}`, a);
  }
  fr('gen kunci asing diabaikan', { ...safe, extra: false } as Record<string, boolean>);

  // fitAlertTitle
  const ft = (name: string, unitId: string, risks: string[]): void =>
    add('fitAlertTitle', name, { unitId, risks }, () => fn(fit, 'fitAlertTitle')(unitId, risks));
  ft('test satu risiko', 'DT-103', ['slept6h']);
  ft('test dua risiko', 'DT-103', ['medication', 'ready']);
  for (const k of keys) ft(`gen ${k}`, 'DT-103', [k]);
  ft('gen semua urut form', 'DT-103', keys);
  ft('gen urutan input dipertahankan', 'DT-103', ['ready', 'problem', 'medication', 'slept6h']);
  ft('gen kunci tidak dikenal dipakai apa adanya', 'DT-103', ['slept6h', 'foo']);
  ft('gen tanpa risiko', 'DT-103', []);
  ft('gen ganda', 'DT-103', ['ready', 'ready']);
  ft('gen unit kosong', '', ['problem']);
  ft('gen unit dengan titik dua', 'A: B', ['problem']);
}
