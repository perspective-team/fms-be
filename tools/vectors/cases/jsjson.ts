// JSON.stringify output the worker relies on when it writes UI events and Redis values.
// Inputs that JSON cannot carry are described: object keys as [key, value] pairs in literal
// order, `undefined` array items as null.
import type { Ctx } from '../export.ts';

const show = (x: number): string => (Object.is(x, -0) ? '-0' : String(x));
// U+2028 LINE SEPARATOR and U+2029 PARAGRAPH SEPARATOR, built so the source stays ASCII.
const LS = String.fromCharCode(0x2028);
const PS = String.fromCharCode(0x2029);

export function build(ctx: Ctx): void {
  const nums = [
    0, -0, 1, -1.5, 0.1 + 0.2, 1e21, 1e-7, -1e-7, 1e-6, 123e-20, 5e-324, 1.7976931348623157e308, 2 ** 53 + 2,
    123456789012345680000, Number.NaN, Number.POSITIVE_INFINITY, Number.NEGATIVE_INFINITY,
  ];
  for (const x of nums) ctx.case('num', `num ${show(x)}`, { x }, () => JSON.stringify(x));

  for (const iso of ['2026-11-05T02:30:00.123Z', '2026-11-05T02:30:00.123456Z', '1970-01-01T00:00:00Z']) {
    ctx.case('date', `date iso ${iso}`, { iso }, () => JSON.stringify(new Date(iso)));
  }
  ctx.case('date', 'date ms 1762309800123.9', { ms: 1762309800123.9 }, () =>
    JSON.stringify(new Date(1762309800123.9)),
  );

  const strs = [
    '<a&b>', LS + PS, 'é😀', '\u0000\u001f', '"\\/', '\\u2028', `\\${LS}`, '\b\f\n\r\t\u007f', '',
  ];
  for (const [i, s] of strs.entries()) ctx.case('str', `str #${i}`, { s }, () => JSON.stringify(s));

  const obj = { b: 1, a: 2, '10': 3, '2': 4, '01': 5, '-1': 6, '-0': 7 };
  const entries = [['b', 1], ['a', 2], ['10', 3], ['2', 4], ['01', 5], ['-1', 6], ['-0', 7]];
  ctx.case('object', 'object int-like keys', { entries }, () => JSON.stringify(obj));
  const big = { z: 1, '4294967295': 2, '4294967294': 3, '0': 4, '1.5': 5 };
  const bigEntries = [['z', 1], ['4294967295', 2], ['4294967294', 3], ['0', 4], ['1.5', 5]];
  ctx.case('object', 'object index bounds', { entries: bigEntries }, () => JSON.stringify(big));

  ctx.case('undefinedField', 'undefined field', {}, () => JSON.stringify({ x: undefined, y: null }));

  ctx.case('array', 'array undefined NaN', { xs: [1, null, 'NaN'] }, () =>
    JSON.stringify([1, undefined, Number.NaN]),
  );

  // A UI-event-like payload: Date fields, a Record built at runtime holding Dates and -0, an
  // inner Record with an index key, and a string with < and U+2028. The Go handler builds the
  // same shape from structs, Object and Time.
  const ms = 1762309800123;
  ctx.case('nested', 'nested object time', { ms }, () => {
    const byUnit: Record<string, unknown> = {};
    byUnit['DT-02'] = { at: new Date(ms + 1000), v: -0 };
    byUnit['7'] = { at: new Date(ms), v: 1.5 };
    const inner: Record<string, number> = {};
    inner.b = 2;
    inner['3'] = 1;
    return JSON.stringify({ type: 'kpi', data: { at: new Date(ms), units: byUnit, inner, note: `<${LS}>` } });
  });
}
