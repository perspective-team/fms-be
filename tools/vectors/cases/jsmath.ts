// JS number primitives the domain relies on: Math.round, Number#toFixed, Math.hypot.
// No old test file covers these directly, so every case is a "gen" case.
import type { Ctx } from '../export.ts';

const show = (x: number): string => (Object.is(x, -0) ? '-0' : String(x));

export function build(ctx: Ctx): void {
  const rounds = [
    0.5, 1.5, 2.5, -0.5, -1.5, -2.5, 0.49999999999999994, -0.49999999999999994, 4503599627370495.5, -0,
    -0.4, 1e300, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY,
  ];
  for (const x of rounds) ctx.case('round', `gen round ${show(x)}`, { x }, () => Math.round(x));

  // Round of a product: on arm64 the compiler may fuse a*b into the x - floor(x) step (FMA),
  // which breaks ties like 5.05*10. The product is computed in JS, so the expectation is V8's.
  const products: [number, number][] = [
    [5.05, 10], [1.005, 1000], [2.675, 100], [1.015, 100], [8.345, 100], [0.285, 100], [4.35, 100],
    [1.45, 10], [2.5, 2], [-5.05, 10], [-1.005, 1000], [12.345, 100],
  ];
  const pr = ctx.rng(7);
  for (let i = 0; i < 300; i++) products.push([Math.round(pr() * 1e5) / 1e3, [10, 100, 1000][i % 3] as number]);
  for (const [i, [a, b]] of products.entries()) {
    ctx.case('roundProduct', `gen roundProduct #${i} ${show(a)} ${show(b)}`, { a, b }, () => Math.round(a * b));
  }

  const fixed: [number, number][] = [
    [0.25, 1], [0.35, 1], [0.05, 1], [-0.05, 1], [-0, 1], [15780.25, 1], [15780.2, 1], [12345.65, 1],
    [123.45, 1], [1e21, 1], [1.005, 2], [2.5, 0], [0.5, 0], [-0.5, 0], [-0.25, 1], [-0.04, 1],
  ];
  for (const [x, digits] of fixed) {
    ctx.case('toFixed', `gen toFixed ${show(x)} ${digits}`, { x, digits }, () => x.toFixed(digits));
  }

  const hypots: [number, number][] = [
    [3, 4], [0, 0], [1e-300, 1e-300], [1e300, 1e300], [Number.POSITIVE_INFINITY, Number.NaN], [-3, -4],
  ];
  for (const [a, b] of hypots) {
    ctx.case('hypot', `gen hypot ${show(a)} ${show(b)}`, { a, b }, () => Math.hypot(a, b));
  }
  // No case can catch FMA fusion in the Go port: with two arguments the Kahan compensation is
  // still 0 when the second summand is formed, so n*n - 0 rounds the same fused or not.
  const r = ctx.rng(42);
  for (let i = 0; i < 500; i++) {
    const a = (r() * 2 - 1) * 6000;
    const b = (r() * 2 - 1) * 6000;
    ctx.case('hypot', `gen hypot rng42 #${i}`, { a, b }, () => Math.hypot(a, b));
  }

  // Math.exp (fdlibm in V8): edges, overflow/underflow limits, the |x| ~ 0.5*ln2 and 1.5*ln2 (k = +-1) boundaries,
  // then the range the tank level EMA uses (-dt/1000/60).
  const ln2 = Math.LN2;
  const exps = [
    0, -0, 1, -1, 709, -709, 709.782712893383973096, 709.79, 745, -745, -745.13321910194110842, -745.2,
    Number.NaN, Infinity, -Infinity, 2 ** -28, -(2 ** -28), 2 ** -29, -(2 ** -29), 5e-324,
    0.5 * ln2, -0.5 * ln2, 1.5 * ln2, -1.5 * ln2, ln2, -ln2,
    0.34657359027997264, -0.34657359027997264, 0.3465735902799727, -0.3465735902799727,
    1.0397207708399179, -1.0397207708399179, 1.039720770839918, -1.039720770839918,
    -1 / 60, -1 / 60000, -10 / 60, -600 / 60,
  ];
  const seen = new Set<string>(); // by name: a Set of numbers would merge 0 and -0
  for (const x of exps) {
    if (seen.has(show(x))) continue;
    seen.add(show(x));
    ctx.case('exp', `gen exp ${show(x)}`, { x }, () => Math.exp(x));
  }
  const re = ctx.rng(61);
  for (let i = 0; i < 2000; i++) {
    const x = i < 1000 ? -re() * 60 : -Math.floor(re() * 900_000) / 1000 / 60;
    ctx.case('exp', `gen exp rng61 #${i}`, { x }, () => Math.exp(x));
  }
}
