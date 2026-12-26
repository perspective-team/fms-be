// Inbound stream/pubsub messages: telemetryV1Schema (S:telemetry.ts), opsEventSchema (S:events.ts),
// workerCommandSchema (S:site-profile.ts). The worker does JSON.parse then safeParse then Date.parse(ts)
// (W:entries.ts), so every case is a raw string and the output is {ok:false} or {ok:true, data, tsMs}.
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

type Schema = { safeParse: (x: unknown) => { success: boolean; data?: unknown } };

const shared = async (file: string): Promise<Record<string, unknown>> =>
  import(pathToFileURL(join(process.env.OLD_REPO as string, 'packages/shared/src', file)).href);

// nextAfter steps one ulp from x towards +Infinity (dir 1) or -Infinity (dir -1): "out of range by the smallest step".
const f64 = new Float64Array(1);
const i64 = new BigInt64Array(f64.buffer);
function nextAfter(x: number, dir: 1 | -1): number {
  if (x === 0) return dir * Number.MIN_VALUE;
  f64[0] = x;
  i64[0] += (x > 0) === (dir > 0) ? 1n : -1n;
  return f64[0] as number;
}

function run(schema: Schema, raw: string): unknown {
  let json: unknown;
  try {
    json = JSON.parse(raw);
  } catch {
    return { ok: false };
  }
  const p = schema.safeParse(json);
  if (!p.success) return { ok: false };
  const data = p.data as Record<string, unknown>;
  return 'ts' in data ? { ok: true, data, tsMs: Date.parse(data.ts as string) } : { ok: true, data };
}

const validTs = [
  '2026-11-07T02:00:00.000Z',
  '2026-11-07T02:00:00Z',
  '2026-11-07T10:00:00+08:00',
  '2026-11-06T20:30:00-05:30',
  '2026-11-07T02:00:00.5Z',
  '2026-11-07T02:00:00.123456Z',
  '2026-11-07T02:00:00.123456789+08:00',
  '2026-11-07T02:00:00.9999999Z',
  '2024-02-29T23:59:59.999Z',
  '2000-02-29T00:00:00Z',
  '0000-01-01T00:00:00+23:59',
  '0000-02-29T00:00:00Z',
  '9999-12-31T23:59:59.999-23:59',
  '1970-01-01T00:00:00-00:00',
  '1969-12-31T23:59:59.999Z',
  `2026-11-07T02:00:00.${'7'.repeat(400)}Z`,
];
const invalidTs = [
  '2026-11-07T02:00:00+0800',
  '2026-11-07T02:00:00',
  '2026-11-07T02:00:00.000',
  '2026-11-07T02:00:60Z',
  '2016-12-31T23:59:60Z',
  '2026-02-30T00:00:00Z',
  '2100-02-29T00:00:00Z',
  '2026-11-07T24:00:00Z',
  '2026-11-07T02:00Z',
  '2026-11-07T02:00:00.Z',
  '2026-11-07T02:00:00+24:00',
  '2026-11-07T02:00:00+08:60',
  '2026-11-07T02:00:00+08',
  '2026-11-07t02:00:00z',
  '2026-11-07 02:00:00Z',
  '2026-11-07T02:00:00−' + '08:00',
  '+02026-11-07T02:00:00Z',
  '2026-11-07',
  '2026-13-01T00:00:00Z',
  '2026-11-31T00:00:00Z',
  '2026-11-07T02:00:00Z ',
  ' 2026-11-07T02:00:00Z',
  '2026-11-07T02:00:00Z\n',
  '2026-11-07T0٢:00:00Z',
  '',
];

export async function build(ctx: Ctx): Promise<void> {
  const { telemetryV1Schema } = (await shared('telemetry.ts')) as { telemetryV1Schema: Schema };
  const { opsEventSchema } = (await shared('events.ts')) as { opsEventSchema: Schema };
  const { workerCommandSchema } = (await shared('site-profile.ts')) as { workerCommandSchema: Schema };

  const tlm = (name: string, raw: string) =>
    ctx.case('telemetry', `tlm ${name}`, { raw }, () => run(telemetryV1Schema, raw));
  const ops = (name: string, raw: string) => ctx.case('ops', `ops ${name}`, { raw }, () => run(opsEventSchema, raw));
  const cmd = (name: string, raw: string) =>
    ctx.case('workerCommand', `cmd ${name}`, { raw }, () => run(workerCommandSchema, raw));

  // ---- telemetry: examples from the worker tests (W:processor.test.ts; most are partial on purpose)
  const TS = Date.parse('2026-11-07T02:00:00.000Z');
  const iso = (ms: number) => new Date(ms).toISOString();
  tlm('test processor arrival', JSON.stringify({ v: 1, unitId: 'DT-103', ts: iso(TS + 60_000), lon: 116.85, lat: -0.62, speedKmh: 0, headingDeg: 0, ignition: true }));
  tlm('test processor no fix', JSON.stringify({ v: 1, unitId: 'DT-103', ts: iso(TS + 60_000), lon: 0, lat: 0, gpsFix: 'none', speedKmh: 0, headingDeg: 0, ignition: false, hm: 1234 }));
  tlm('test processor minimal', JSON.stringify({ v: 1, unitId: 'DT-103', ts: iso(TS + 60_000) }));
  tlm('test processor dms', JSON.stringify({ v: 1, unitId: 'DT-205', ts: iso(TS + 62_000), lon: 116.85, lat: -0.62, dms: 'fatigue' }));

  const full = {
    v: 1, source: 'sim', deviceId: 'SIM-DT-101', unitId: 'DT-101', ts: '2026-11-07T02:00:00.000Z',
    lat: -0.62, lon: 116.85, speedKmh: 32.5, headingDeg: 271.3, gpsFix: 'ok', ignition: true,
    fuelInLph: 80.25, fuelOutLph: 20.5, fuelTotalL: 152340.7, payload: 85.2, hm: 12345.6, dms: 'drowsy',
  };
  const fullJson = (over: Record<string, unknown>) => JSON.stringify({ ...full, ...over });
  tlm('full valid', JSON.stringify(full));
  for (const [i, ts] of validTs.entries()) tlm(`ts valid #${i} ${ts.slice(0, 40)}`, fullJson({ ts }));
  for (const [i, ts] of invalidTs.entries()) tlm(`ts invalid #${i} ${JSON.stringify(ts)}`, fullJson({ ts }));
  tlm('ts number', fullJson({ ts: TS }));
  tlm('ts null', fullJson({ ts: null }));
  tlm('unknown keys stripped', fullJson({ extra: 1, nested: { a: [1] }, V: 2 }));
  tlm('v 1.0', JSON.stringify(full).replace('"v":1', '"v":1.0'));
  tlm('v 1e0', JSON.stringify(full).replace('"v":1', '"v":1e0'));
  tlm('v string', fullJson({ v: '1' }));
  tlm('v true', fullJson({ v: true }));
  tlm('key case V', JSON.stringify(full).replace('"v":1', '"V":1'));
  tlm('key case UnitId', JSON.stringify(full).replace('"unitId"', '"UnitId"'));
  tlm('duplicate key last wins', JSON.stringify(full).replace('"unitId":"DT-101"', '"unitId":"DT-101","unitId":"DT-999"'));
  tlm('duplicate key case variants', JSON.stringify(full).replace('"unitId":"DT-101"', '"unitId":"DT-101","UNITID":"X"'));
  tlm('escaped key', JSON.stringify(full).replace('"unitId"', '"u\\u006eitId"'));
  tlm('lat 1e400', JSON.stringify(full).replace('"lat":-0.62', '"lat":1e400'));
  tlm('lat 1e-400', JSON.stringify(full).replace('"lat":-0.62', '"lat":1e-400'));
  tlm('lat -1e-400', JSON.stringify(full).replace('"lat":-0.62', '"lat":-1e-400'));
  tlm('lat -0', JSON.stringify(full).replace('"lat":-0.62', '"lat":-0'));
  tlm('lat 5e-324', fullJson({ lat: 5e-324 }));
  tlm('lat long digits', JSON.stringify(full).replace('"lat":-0.62', '"lat":-0.6200000000000000000000000000001'));
  tlm('unitId astral', fullJson({ unitId: '\u{1F69A}' }));
  tlm('unitId lone surrogate', JSON.stringify(full).replace('"unitId":"DT-101"', '"unitId":"\\ud800"'));
  tlm('unitId empty', fullJson({ unitId: '' }));
  tlm('deviceId space', fullJson({ deviceId: ' ' }));
  tlm('optional null', fullJson({ hm: null }));
  tlm('dms null', fullJson({ dms: null }));
  tlm('ignition 1', fullJson({ ignition: 1 }));
  tlm('gpsFix OK', fullJson({ gpsFix: 'OK' }));
  tlm('source mdvr', fullJson({ source: 'mdvr' }));
  tlm('source can', fullJson({ source: 'can' }));
  tlm('source gps', fullJson({ source: 'gps' }));
  // fuelLevelL (tank level sensor, 72d8a44): optional, min 0; a negative value rejects the whole sample
  for (const l of [248.5, 0, -1, nextAfter(0, -1), Number.MIN_VALUE, 1.7976931348623157e308, null, '248'])
    tlm(`fuelLevelL ${JSON.stringify(l)}`, fullJson({ fuelLevelL: l }));
  tlm('fuelLevelL -0', fullJson({ fuelLevelL: 1 }).replace('"fuelLevelL":1', '"fuelLevelL":-0'));
  tlm('fuelLevelL first key', JSON.stringify({ fuelLevelL: 12.25, ...full }));
  tlm('fuelLevelL minimal', JSON.stringify({ v: 1, unitId: 'DT-103', ts: '2026-11-07T02:00:00.000Z', fuelLevelL: 3 }));

  // ---- telemetry: not an object / not JSON (W:entries.ts null body is JSON.parse('null'))
  const notObjects = ['null', '', ' ', '{', '[]', '[{}]', '"x"', '1', 'true', '{}', 'nul', '{"v":1,}', "{'v':1}",
    '﻿{}', `${JSON.stringify(full)} x`, ` \n${JSON.stringify(full)}\t `, `${JSON.stringify(full)}${JSON.stringify(full)}`];
  for (const [i, raw] of notObjects.entries()) tlm(`raw #${i} ${JSON.stringify(raw.slice(0, 20))}`, raw);

  // ---- telemetry: 400 generated objects (rng 71)
  const r = ctx.rng(71);
  const pick = <T>(xs: readonly T[]): T => xs[Math.floor(r() * xs.length)] as T;
  type Field = { key: string; kind: 'num' | 'str' | 'enum' | 'bool' | 'v' | 'ts'; min?: number; max?: number; values?: string[]; optional?: boolean };
  const fields: Field[] = [
    { key: 'v', kind: 'v' },
    { key: 'source', kind: 'enum', values: ['sim', 'gps', 'mdvr', 'can'] },
    { key: 'deviceId', kind: 'str' },
    { key: 'unitId', kind: 'str' },
    { key: 'ts', kind: 'ts' },
    { key: 'lat', kind: 'num', min: -90, max: 90 },
    { key: 'lon', kind: 'num', min: -180, max: 180 },
    { key: 'speedKmh', kind: 'num', min: 0, max: 250 },
    { key: 'headingDeg', kind: 'num', min: 0, max: 360 },
    { key: 'gpsFix', kind: 'enum', values: ['ok', 'weak', 'none'] },
    { key: 'ignition', kind: 'bool' },
    { key: 'fuelInLph', kind: 'num', min: 0, optional: true },
    { key: 'fuelOutLph', kind: 'num', min: 0, optional: true },
    { key: 'fuelTotalL', kind: 'num', min: 0, optional: true },
    { key: 'payload', kind: 'num', min: 0, optional: true },
    { key: 'hm', kind: 'num', min: 0, optional: true },
    { key: 'dms', kind: 'enum', values: ['drowsy', 'fatigue'], optional: true },
  ];
  const modes = ['valid', 'missing', 'wrongType', 'null', 'below', 'above', 'boundary'] as const;
  const allTs = [...validTs, ...invalidTs];
  for (let i = 0; i < 400; i++) {
    const o: Record<string, unknown> = {};
    for (const f of fields) {
      if (f.optional && r() < 0.5) continue;
      switch (f.kind) {
        case 'v': o[f.key] = 1; break;
        case 'str': o[f.key] = pick(['DT-101', 'EX-01', 'ADT 108', 'x', 'SIM-ADT 108']); break;
        case 'enum': o[f.key] = pick(f.values as string[]); break;
        case 'bool': o[f.key] = r() < 0.5; break;
        case 'ts': o[f.key] = i % 5 === 0 ? (allTs[(i / 5) % allTs.length] as string) : pick(validTs); break;
        case 'num': {
          const lo = f.min ?? 0;
          const hi = f.max ?? 5000;
          o[f.key] = lo + r() * (hi - lo);
          break;
        }
      }
    }
    const f = fields[i % fields.length] as Field;
    const mode = pick(modes);
    switch (mode) {
      case 'valid': break;
      case 'missing': delete o[f.key]; break;
      case 'null': o[f.key] = null; break;
      case 'wrongType':
        o[f.key] = f.kind === 'num' || f.kind === 'v' ? '12' : f.kind === 'bool' ? 'true' : 123;
        break;
      case 'below':
        if (f.kind === 'num') o[f.key] = nextAfter(f.min as number, -1);
        else if (f.kind === 'str') o[f.key] = '';
        else if (f.kind === 'enum') o[f.key] = (f.values as string[])[0]?.toUpperCase();
        else if (f.kind === 'v') o[f.key] = 0;
        else if (f.kind === 'ts') o[f.key] = pick(invalidTs);
        else o[f.key] = 0;
        break;
      case 'above':
        if (f.kind === 'num') o[f.key] = f.max === undefined ? 1.7976931348623157e308 : nextAfter(f.max, 1);
        else if (f.kind === 'str') o[f.key] = 'x'.repeat(300);
        else if (f.kind === 'enum') o[f.key] = `${(f.values as string[])[0]} `;
        else if (f.kind === 'v') o[f.key] = nextAfter(1, 1);
        else if (f.kind === 'ts') o[f.key] = pick(invalidTs);
        else o[f.key] = null;
        break;
      case 'boundary':
        if (f.kind === 'num') o[f.key] = r() < 0.5 || f.max === undefined ? f.min : f.max;
        break;
    }
    tlm(`gen rng71 #${i} ${f.key} ${mode}`, JSON.stringify(o));
  }

  // ---- ops: worker test examples (W:entries.test.ts, W:ops-dedupe.test.ts, W:processor*.test.ts)
  const T = '2026-11-07T02:00:00.000Z';
  const testOps: Record<string, unknown>[] = [
    { type: 'demo_reset', ts: T, actor: 'dispatcher' },
    { type: 'weather_changed', condition: 'hujan_lebat', ts: T, actor: 'admin' },
    { type: 'weather_changed', condition: 'cerah', ts: T, actor: 'admin' },
    { type: 'fleet_assigned', unitId: 'DT-101', fleetId: 'F1', ts: T, actor: 'admin' },
    { type: 'fleet_assigned', unitId: 'DT-101', fleetId: null, ts: T, actor: 'admin' },
    { type: 'session_hm_filled', unitId: 'DT-101', sessionId: 1, ts: T, actor: 'admin' },
    { type: 'materials_changed', ts: T, actor: 'admin', code: 'KAPUR' },
    { type: 'rules_changed', ts: T, actor: 'admin' },
    { type: 'fleet_changed', ts: T, actor: 'a', fleetId: 'F1', active: true },
    { type: 'suggestion_evaluate', ts: T, actor: 'a' },
    { type: 'order_acked', ts: T, actor: 'a', unitId: 'DT-101', orderId: 1 },
    { type: 'order_cancelled', ts: T, actor: 'dispatcher', unitId: 'DT-101', orderId: 1 },
    { type: 'operator_session', ts: T, actor: 'a', unitId: 'DT-101', operatorId: null, sessionId: 4, hold: true },
    { type: 'operator_session', ts: T, actor: 'a', unitId: 'DT-101', operatorId: 'OPR-1001', sessionId: 5 },
    { type: 'units_changed', ts: T, actor: 'admin', unitId: 'DT-141' },
    { type: 'road_changed', ts: T, actor: 'dispatcher', segmentIds: ['E-001'] },
    { type: 'shift_schedule_changed', ts: T, actor: 'developer' },
    { type: 'breakdown_updated', ts: iso(TS + 1000), actor: 'maintenance', unitId: 'DT-101', breakdownId: 1, status: 'resolved' },
  ];
  for (const [i, e] of testOps.entries()) ops(`test #${i} ${e.type}`, JSON.stringify(e));

  // ---- ops: per type one full valid object, then each key missing. `defaults` keys fall back to null.
  const b = { ts: '2026-11-07T10:00:00.250+08:00', actor: 'dispatcher' };
  const types: { e: Record<string, unknown>; defaults?: string[] }[] = [
    { e: { ...b, type: 'status_set', unitId: 'DT-101', status: 'delay', reasonCode: 'D01', source: 'tablet' } },
    { e: { ...b, type: 'breakdown_reported', unitId: 'DT-101', breakdownId: 7, categoryCode: 'ENG', note: 'mesin', lon: 116.85, lat: -0.62 }, defaults: ['note', 'lon', 'lat'] },
    { e: { ...b, type: 'breakdown_updated', unitId: 'DT-101', breakdownId: null, status: 'in_repair' } },
    { e: { ...b, type: 'order_created', unitId: 'DT-101', orderId: 3 } },
    { e: { ...b, type: 'order_acked', unitId: 'DT-101', orderId: 3 } },
    { e: { ...b, type: 'order_cancelled', unitId: 'DT-101', orderId: 3 } },
    { e: { ...b, type: 'fleet_assigned', unitId: 'DT-101', fleetId: 'F2' } },
    { e: { ...b, type: 'geofence_changed', geofenceId: 'GF-LZ-01' } },
    { e: { ...b, type: 'rules_changed' } },
    { e: { ...b, type: 'refuel_recorded', unitId: 'DT-101', liters: 450.5, source: 'fuel_truck', fuelman: 'FM-01', hm: 1234.5, lon: 116.85, lat: -0.62 }, defaults: ['fuelman', 'hm', 'lon', 'lat'] },
    { e: { ...b, type: 'weather_changed', condition: 'kabut' } },
    { e: { ...b, type: 'demo_reset' } },
    { e: { ...b, type: 'suggestion_evaluate' } },
    { e: { ...b, type: 'fleet_changed', fleetId: 'F1', active: false } },
    { e: { ...b, type: 'operator_session', unitId: 'DT-101', operatorId: 'OPR-0001', sessionId: null, hold: false }, defaults: ['hold'] },
    { e: { ...b, type: 'sim_operator_session', unitId: 'DT-101', operatorId: 'OPR-0001', action: 'logout' } },
    { e: { ...b, type: 'session_hm_filled', unitId: 'DT-101', sessionId: 9 } },
    { e: { ...b, type: 'shift_schedule_changed' } },
    { e: { ...b, type: 'materials_changed', code: 'OB' } },
    { e: { ...b, type: 'units_changed', unitId: 'EXC 3012' } },
    { e: { ...b, type: 'road_changed', segmentIds: ['E-001', 'E-002'] } },
  ];
  for (const { e } of types) {
    ops(`${e.type} valid`, JSON.stringify(e));
    for (const k of Object.keys(e)) {
      const { [k]: _, ...rest } = e;
      ops(`${e.type} missing ${k}`, JSON.stringify(rest));
      ops(`${e.type} null ${k}`, JSON.stringify({ ...e, [k]: null }));
    }
    ops(`${e.type} extra key`, JSON.stringify({ ...e, extra: { x: 1 }, Type: 'x' }));
    for (const [i, ts] of [validTs[5], validTs[7], invalidTs[0], invalidTs[3]].entries()) {
      ops(`${e.type} ts #${i}`, JSON.stringify({ ...e, ts }));
    }
  }

  // ---- ops: enums, ranges and types per field
  const v = (type: string) => (types.find((x) => x.e.type === type) as { e: Record<string, unknown> }).e;
  const variants: [string, Record<string, unknown>][] = [];
  for (const s of ['operating', 'delay', 'standby', 'breakdown', 'maintenance', 'offline', 'idle', 'Operating'])
    variants.push([`status_set status ${s}`, { ...v('status_set'), status: s }]);
  for (const s of ['dispatcher', 'auto', 7]) variants.push([`status_set source ${s}`, { ...v('status_set'), source: s }]);
  for (const s of ['reported', 'acknowledged', 'mechanic_dispatched', 'in_repair', 'resolved', 'done'])
    variants.push([`breakdown_updated status ${s}`, { ...v('breakdown_updated'), status: s }]);
  for (const id of [0, -3, 1.5, 2 ** 53 - 1, 2 ** 53, -(2 ** 53 - 1), -(2 ** 53), 1e21, '3'])
    variants.push([`breakdown_updated breakdownId ${id}`, { ...v('breakdown_updated'), breakdownId: id }]);
  for (const id of [0, 1.000000001, 2 ** 53, '1'])
    variants.push([`order_acked orderId ${id}`, { ...v('order_acked'), orderId: id }]);
  for (const id of [0, -1, 1.5, 2 ** 53, '1'])
    variants.push([`order_cancelled orderId ${id}`, { ...v('order_cancelled'), orderId: id }]);
  for (const n of ['', 'x'.repeat(500), 'x'.repeat(501), '\u{1F69A}'.repeat(250), '\u{1F69A}'.repeat(251), '\u{1F69A}'.repeat(500), '\u{1F69A}'.repeat(501),'é'.repeat(500), 5])
    variants.push([`breakdown_reported note len ${[...String(n)].length} ${typeof n}`, { ...v('breakdown_reported'), note: n }]);
  for (const l of [0, -1, Number.MIN_VALUE, 5000, nextAfter(5000, 1), 0.001, '10'])
    variants.push([`refuel_recorded liters ${l}`, { ...v('refuel_recorded'), liters: l }]);
  for (const c of ['cerah', 'berawan', 'hujan_ringan', 'hujan_lebat', 'kabut', 'hujan', 'CERAH'])
    variants.push([`weather_changed ${c}`, { ...v('weather_changed'), condition: c }]);
  for (const a of ['login', 'logout', 'Login']) variants.push([`sim_operator_session ${a}`, { ...v('sim_operator_session'), action: a }]);
  for (const h of [true, false, 'true', 0]) variants.push([`operator_session hold ${h}`, { ...v('operator_session'), hold: h }]);
  for (const s of [[], ['E-001'], [1], [null], 'E-001', [['E']], ['']])
    variants.push([`road_changed segmentIds ${JSON.stringify(s)}`, { ...v('road_changed'), segmentIds: s }]);
  for (const a of ['', ' ', 5]) variants.push([`actor ${JSON.stringify(a)}`, { ...v('rules_changed'), actor: a }]);
  for (const t of ['STATUS_SET', 'unknown', 'order', '', 5, null]) variants.push([`type ${JSON.stringify(t)}`, { ...v('rules_changed'), type: t }]);
  variants.push(['status_set unitId empty', { ...v('status_set'), unitId: '' }]);
  variants.push(['fleet_changed active 1', { ...v('fleet_changed'), active: 1 }]);
  variants.push(['refuel_recorded hm negative', { ...v('refuel_recorded'), hm: -5 }]);
  variants.push(['breakdown_reported lon string', { ...v('breakdown_reported'), lon: '116' }]);
  variants.push(['geofence_changed geofenceId number', { ...v('geofence_changed'), geofenceId: 1 }]);
  variants.push(['fleet_assigned fleetId empty', { ...v('fleet_assigned'), fleetId: '' }]);
  for (const [i, [name, e]] of variants.entries()) ops(`variant #${i} ${name}`, JSON.stringify(e));
  ops('session_hm_filled sessionId 1.0', JSON.stringify(v('session_hm_filled')).replace('"sessionId":9', '"sessionId":9.0'));
  ops('session_hm_filled sessionId 9e0', JSON.stringify(v('session_hm_filled')).replace('"sessionId":9', '"sessionId":9e0'));
  ops('order_created orderId 1e400', JSON.stringify(v('order_created')).replace('"orderId":3', '"orderId":1e400'));
  ops('duplicate type last wins', JSON.stringify(v('rules_changed')).replace('"type":"rules_changed"', '"type":"order_acked","type":"rules_changed"'));
  for (const [i, raw] of notObjects.entries()) ops(`raw #${i} ${JSON.stringify(raw.slice(0, 20))}`, raw);

  // ---- worker command (S:site-profile.ts:72)
  const cmds: [string, unknown][] = [
    ['valid bka', { cmd: 'site_profile_switch', profile: 'bka', actor: 'admin' }],
    ['valid wbn', { cmd: 'site_profile_switch', profile: 'wbn', actor: 'developer' }],
    ['valid mbma', { cmd: 'site_profile_switch', profile: 'mbma', actor: 'developer' }],
    ['actor empty ok', { cmd: 'site_profile_switch', profile: 'wbn', actor: '' }],
    ['extra keys', { cmd: 'site_profile_switch', profile: 'bka', actor: 'a', ts: 'x', extra: 1 }],
    ['profile unknown', { cmd: 'site_profile_switch', profile: 'xyz', actor: 'a' }],
    ['profile upper', { cmd: 'site_profile_switch', profile: 'BKA', actor: 'a' }],
    ['profile null', { cmd: 'site_profile_switch', profile: null, actor: 'a' }],
    ['profile missing', { cmd: 'site_profile_switch', actor: 'a' }],
    ['actor missing', { cmd: 'site_profile_switch', profile: 'bka' }],
    ['actor null', { cmd: 'site_profile_switch', profile: 'bka', actor: null }],
    ['actor number', { cmd: 'site_profile_switch', profile: 'bka', actor: 1 }],
    ['cmd unknown', { cmd: 'reset', profile: 'bka', actor: 'a' }],
    ['cmd missing', { profile: 'bka', actor: 'a' }],
    ['array', [{ cmd: 'site_profile_switch', profile: 'bka', actor: 'a' }]],
  ];
  for (const [name, c] of cmds) cmd(name, JSON.stringify(c));
  for (const [i, raw] of notObjects.slice(0, 14).entries()) cmd(`raw #${i} ${JSON.stringify(raw.slice(0, 20))}`, raw);

  // ---- sim commands the Go side builds (old sendSim: simCommandSchema.parse then JSON.stringify, A:server/ops.ts).
  // Output is the exact text sent on cmd:sim, so key order and left-out keys are proven too.
  const { simCommandSchema } = (await shared('events.ts')) as { simCommandSchema: Schema };
  const { ORDER_KINDS, UNIT_ASSIGN_KINDS } = (await shared('domain-enums.ts')) as Record<string, string[]>;
  ctx.case('enums', 'domain enums', {}, () => ({ ORDER_KINDS, UNIT_ASSIGN_KINDS }));
  const sim = (name: string, c: unknown) =>
    ctx.case('simCommand', `sim ${name}`, { raw: JSON.stringify(c) }, () => {
      const p = simCommandSchema.safeParse(c);
      return p.success ? { ok: true, json: JSON.stringify(p.data) } : { ok: false };
    });
  const order = { cmd: 'order', unitId: 'DT-101', orderId: 7, fleetId: null, reasonCode: null };
  for (const kind of [...ORDER_KINDS, 'bogus', 'NEXT_DUMP', ''] as string[]) sim(`order kind ${kind || 'empty'}`, { ...order, kind });
  sim('order next_dump dumpNode', { ...order, kind: 'next_dump', dumpNode: 'DP_B1' });
  sim('order dump_now dumpNode execute', { ...order, kind: 'dump_now', dumpNode: 'DP_B1', execute: true });
  sim('order next_load fleet', { ...order, kind: 'next_load', fleetId: 'F2' });
  sim('order go_to point', { ...order, kind: 'go_to', nodeId: 'N1', lon: 116.85, lat: -0.625, reasonCode: 'S06' });
  // every key, written in reverse order: the output follows the schema order
  const all: Record<string, unknown> = {
    cmd: 'order', unitId: 'DT-101', kind: 'follow_route', orderId: 9, fleetId: 'F1', nodeId: 'N9', lon: 116.5, lat: -0.5,
    reasonCode: 'S01', fromNode: 'N1', edges: [{ dir: 'reverse', edge: 'E1', extra: 1 }], dumpNode: 'DP_A', execute: true,
  };
  sim('order all keys reversed', Object.fromEntries(Object.entries(all).reverse()));
  sim('cancel_order', { cmd: 'cancel_order', unitId: 'DT-101', orderId: 42 });
  sim('cancel_order reversed extra', { extra: true, orderId: 43, unitId: 'DT-102', cmd: 'cancel_order' });
}
