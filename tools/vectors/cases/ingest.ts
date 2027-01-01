// The McEasy webhook of apps/worker/src/ingest (signature, location event, unit lookup). `raw` is the body
// exactly as sent.
import { createHmac } from 'node:crypto';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';
import type { Ctx } from '../export.ts';

const old = (file: string): Promise<Record<string, any>> =>
  import(pathToFileURL(join(process.env.OLD_REPO as string, file)).href);

const SECRET = 'rahasia-tes';
const LOCATION = {
  license_plate: 'B 1234 TES', hull_no: '', imei: '860000000000001', driver: 'TES', latitude: -6.2069387,
  longitude: 106.75586, speed: 12, direction: 86, engine_on: true, last_packet: '2026-12-22 01:13:12 +0000',
  last_receive: '2026-12-22 01:13:28 +0000', last_motion: '2026-12-22 01:13:12 +0000', motion_status: 'M',
};
const body = (data: object = {}, event: object = {}) =>
  JSON.stringify({
    company_id: 1, event_time: 1797902008567, event_id: 1, event_name: 'Location', event_type: 'Data Update',
    event_code: 'DVC-DU1/L1', event: { data: { ...LOCATION, ...data } }, ...event,
  });

export async function build(ctx: Ctx): Promise<void> {
  const { verifySignature, parseLocation } = await old('apps/worker/src/ingest/mceasy.ts');
  const { buildIndex, findUnit } = await old('apps/worker/src/ingest/units.ts');

  const sig = (name: string, raw: string, secret: string, key: string | Buffer, sep: string, data: string, h: object = {}) => {
    const headers: Record<string, string> = {
      'x-mceasywebhook-timestamp': '1797902008567', 'x-mceasywebhook-event': '1',
      'x-mceasywebhook-signature': `v1.0:${createHmac('sha256', key).update(['1797902008567', '1', data].join(sep)).digest('base64')}`,
      ...h,
    };
    ctx.case('verifySignature', name, { raw, secret, headers }, () => verifySignature(headers, raw, secret));
  };
  const raw = body();
  const inner = (r: string) => JSON.stringify(JSON.parse(r).event.data);
  // JSON.stringify changes these: spaces, 1.0, exponents, escapes, integer keys first, a key twice, <>& and U+2028
  const odd =
    '{ "event_id":1, "event": {"b":1.0, "data": {"z":1.50,"10":1e3,"2":-0,"s":"a\\/b\\u00e9\\u2028<&>","n":null,"t":[1, 2.0 ,{"q":"\\n"}],"z":1E-7,"big":12345678901234567890, "e":{}, "f":[]} } }';
  sig('raw body', raw, SECRET, SECRET, '|>', raw);
  sig('event.data with spaces around the separator', raw, SECRET, SECRET, ' |> ', inner(raw));
  sig('event', raw, SECRET, SECRET, '|>', JSON.stringify(JSON.parse(raw).event));
  sig('odd json, raw', odd, SECRET, SECRET, '|>', odd);
  sig('odd json, event', odd, SECRET, SECRET, '|>', JSON.stringify(JSON.parse(odd).event));
  sig('odd json, event.data', odd, SECRET, SECRET, '|>', inner(odd));
  sig('base64 secret, decoded', raw, Buffer.from('kunci').toString('base64'), 'kunci', '|>', raw);
  sig('secret of three letters is not decoded', raw, 'abc', Buffer.from('abc', 'base64'), '|>', raw);
  sig('wrong key', raw, SECRET, 'salah', '|>', raw);
  sig('other body', body({ speed: 13 }), SECRET, SECRET, '|>', raw);
  sig('no secret', raw, '', '', '|>', raw);
  sig('secret that is not base64 never becomes an empty key', raw, '!!!!', '', '|>', raw);
  sig('no prefix', raw, SECRET, SECRET, '|>', raw, { 'x-mceasywebhook-signature': 'abc' });
  sig('no signature', raw, SECRET, SECRET, '|>', raw, { 'x-mceasywebhook-signature': '' });
  sig('other time', raw, SECRET, SECRET, '|>', raw, { 'x-mceasywebhook-timestamp': '1' });
  sig('body is not json', '{', SECRET, SECRET, '|>', '{');
  sig('body is null', 'null', SECRET, SECRET, '|>', 'null');
  sig('event is a text', '{"event":"x"}', SECRET, SECRET, '|>', '"x"');

  const loc = (name: string, r: string) =>
    ctx.case('parseLocation', name, { raw: r }, () => {
      const p = parseLocation(r);
      return typeof p === 'string' ? { kind: p } : { kind: 'location', point: p };
    });
  loc('real event', raw);
  loc('event code DVC-DU/L1', body({}, { event_id: 7, event_code: 'DVC-DU/L1' }));
  loc('event id 1 with another code', body({}, { event_code: 'X' }));
  loc('no gps fix', body({ latitude: 0, longitude: 0 }));
  loc('minus zero', body().replace('-6.2069387', '-0').replace('106.75586', '-0.0'));
  loc('geofence alarm', body({}, { event_id: 5, event_code: 'DVC-A1/G1' }));
  loc('event id as text', body({}, { event_id: '1', event_code: 'X' }));
  loc('codes trimmed and upper case', body({ hull_no: ' adt 16 ', license_plate: 'b 1 x' }));
  loc('codes null', body({ hull_no: null, license_plate: null }));
  loc('codes missing', body({ hull_no: undefined, license_plate: undefined }));
  loc('imei trimmed', body({ imei: ' 86 ' }));
  loc('offset +0730', body({ last_packet: '2026-12-22 01:13:12 +0730' }));
  loc('offset -0800', body({ last_packet: '2026-12-22 01:13:12 -0800' }));
  loc('limits', body({ latitude: 90, longitude: -180, speed: 250, direction: 360 }));
  const bad: Record<string, object> = {
    'imei empty': { imei: ' ' }, 'imei number': { imei: 86 }, 'imei missing': { imei: undefined },
    'speed null': { speed: null }, 'speed text': { speed: '12' }, 'speed negative': { speed: -1 }, 'speed 251': { speed: 251 },
    'latitude 91': { latitude: 91 }, 'longitude -181': { longitude: -181 }, 'direction 361': { direction: 361 },
    'engine missing': { engine_on: undefined }, 'engine number': { engine_on: 1 }, 'plate number': { license_plate: 5 },
    'time word': { last_packet: 'kemarin' }, 'time without offset': { last_packet: '2026-12-22 01:13:12' },
    'time month 13': { last_packet: '2026-13-22 01:13:12 +0000' }, 'time hour 25': { last_packet: '2026-12-22 25:13:12 +0000' },
  };
  for (const [name, data] of Object.entries(bad)) loc(name, body(data));
  loc('field in another case', body().replace('"speed"', '"Speed"'));
  loc('no event', body({}, { event: undefined }));
  loc('event null', body({}, { event: null }));
  loc('data is a list', body({}, { event: { data: [] } }));
  for (const r of ['{', '', 'null', '1', '"x"', 'true', '[]', '{}']) loc(`body ${r || 'empty'}`, r);

  const unit = (unitId: string, imei: string | null, siteId = 'mbma', redisDb = 2) => ({ unitId, imei, siteId, redisDb });
  const find = (name: string, units: object[], imei: string, codes: string[]) =>
    ctx.case('findUnit', name, { units, imei, codes }, () => {
      const r = findUnit(buildIndex(units), { imei, codes });
      return typeof r === 'string' ? { match: r } : { match: 'ok', ref: r };
    });
  const IMEI = LOCATION.imei;
  const plate = unit('B 1234 TES', null);
  const hull = unit('ADT 16', '', 'wbn', 3);
  const imei = unit('DTS 481', ` ${IMEI} `);
  find('imei first', [plate, hull, imei], IMEI, ['ADT 16', 'B 1234 TES']);
  find('then hull number', [plate, hull], IMEI, ['ADT 16', 'B 1234 TES']);
  find('then plate', [plate, hull], IMEI, ['B 1234 TES']);
  find('hull number unknown, plate known', [plate], IMEI, ['ADT 99', 'B 1234 TES']);
  find('unknown', [hull], IMEI, ['B 1234 TES']);
  find('no units', [], IMEI, []);
  find('imei on two units', [unit('DTS 481', IMEI), unit('ADT 16', IMEI, 'wbn', 3)], IMEI, ['DTS 481']);
  find('imei on three units', [unit('A 1', IMEI), unit('A 2', IMEI), unit('A 3', IMEI)], IMEI, []);
  find('code on two sites', [unit('ADT 16', null), unit('ADT 16', null, 'wbn', 3)], IMEI, ['ADT 16']);
}
