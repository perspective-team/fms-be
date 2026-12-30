// Oracle for the bodies and queries of cutover and unit control (zod.json): cutover.schema.ts and unit-control.schema.ts of
// the old repo (6c092b5) run with its own zod (read only), the first issue rendered like zodMessage in
// apps/web/src/server/http.ts. "en" is CUSTOM for a message of the schema (the catalogue translates those).
// Regenerate (Node 24; the old repo is only read):
//   node internal/cutover/testdata/zod-oracle.mjs <old repo> > internal/cutover/testdata/zod.json
import { createRequire } from 'node:module'
import { readdirSync, readFileSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { stripTypeScriptTypes } from 'node:module'

const old = process.argv[2]
const pnpm = `${old}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)
z.config(z.locales.id())

const enums = readFileSync(`${old}/packages/shared/src/domain-enums.ts`, 'utf8')
const unitRe = new RegExp(enums.match(/UNIT_ID_RE = \/(.*)\/\n/)[1])
const idSchema = z.string().regex(unitRe, 'Kode unit tidak valid')
// the schema files themselves, without their imports
const load = (file, names, extra = {}) => {
  const src = readFileSync(`${old}/apps/web/src/server/modules/${file}`, 'utf8')
    .replace(/^import .*$/gm, '')
    .replace(/^export type .*$/gm, '')
    .replace(/^export /gm, '')
  const env = { z, idSchema, ...extra }
  return new Function(...Object.keys(env), `${stripTypeScriptTypes(src)}\nreturn { ${names} }`)(...Object.values(env))
}
const uc = load('unit-control/unit-control.schema.ts', 'reasonText, setStatusSchema, setOperatorSchema, setHmSchema')
const cu = load('cutover/cutover.schema.ts', 'shiftSchema, unitShiftSchema, reopenSchema, correctionSchema', { reasonText: uc.reasonText })
const schemas = {
  shift: cu.shiftSchema, unitShift: cu.unitShiftSchema, reopen: cu.reopenSchema, correction: cu.correctionSchema,
  setStatus: uc.setStatusSchema, setOperator: uc.setOperatorSchema, setHm: uc.setHmSchema,
}
const CUSTOM = new Set(['Kode unit tidak valid', 'Isi payload lebih dari 0', 'Pilih alasannya dulu'])

const cases = []
const add = (schema, input) => cases.push([schema, input])
const bads = [undefined, null, 5, 'x', '', true, [], {}]
const S = { shiftDate: '2020-03-02', shiftCode: 'DS' }
for (const schema of ['shift', 'unitShift', 'reopen', 'correction', 'setStatus', 'setOperator', 'setHm'])
  for (const v of [null, [], 'x', 5, {}]) add(schema, v)
for (const schema of ['shift', 'unitShift', 'reopen', 'correction']) {
  const ok = { ...S, unitId: 'DT-103', type: 'fuel', liters: 1 }
  add(schema, ok)
  for (const shiftDate of [...bads, '2020-02-30', '2020-3-2', '2020-02-29', '2021-02-29', '0000-01-01', ' 2020-03-02']) add(schema, { ...ok, shiftDate })
  for (const shiftCode of [...bads, 'NS', 'ds']) add(schema, { ...ok, shiftCode })
  for (const unitId of [...bads, 'dt-103', 'WL-1 A']) add(schema, { ...ok, unitId })
}
const reasons = [...bads, '  dicek  ', '   ', 'x'.repeat(200), 'x'.repeat(201), ` ${'x'.repeat(200)} `, '\u{1F6A7}'.repeat(200)]
for (const reason of reasons) {
  add('reopen', { ...S, reason })
  add('correction', { ...S, type: 'cycle_void', id: 1, reason })
  add('setStatus', { status: 'operating', note: reason })
  add('setStatus', { status: 'delay', reasonCode: 'D01', note: reason })
  add('setOperator', { operatorId: 'OPR-1', reason })
  add('setHm', { hm: 1, reason })
}
const trip = { operatorId: 'OPR-1', materialCode: 'OB', payload: 40, loadGeofenceId: 'G1', dumpGeofenceId: null }
const at = '2020-03-02T10:00:00+08:00'
const bodies = {
  cycle_edit: { id: 7, ...trip },
  cycle_add: { unitId: 'DT-103', dumpEndAt: at, ...trip },
  cycle_void: { id: 7 },
  cycle_accept: { id: 7 },
  fuel: { unitId: 'DT-103', liters: 300 },
  session_hm: { id: 7, hmLogin: 100, hmLogout: null },
  status: { unitId: 'DT-103', from: at, to: '2020-03-02T03:00:00.123456Z', status: 'standby', reasonCode: 'S01' },
}
const values = {
  id: [0, -1, 1.5, 9007199254740991, 9007199254740992, 1e300],
  payload: [0, -1, 0.001, 1000, 1000.1, 1e300], liters: [-0.1, 0, 50000, 50000.1], hmLogin: [-1, 0, 999999.9, 1000000],
  hmLogout: [-1, 0, 999999.9, 1000000],
  dumpEndAt: ['2020-03-02T10:00:00', '2020-03-02T10:00Z', '2020-03-02T10:00+08:00', '2020-03-02T10:00:00+0800', '2020-03-02 10:00:00Z', '2020-02-30T10:00:00Z', '2020-03-02T24:00:00Z', '2020-03-02T10:00:00z', '2020-03-02'],
  from: ['2020-03-02T10:00:00'], to: ['2020-03-02T10:00:00'], status: ['operating', 'breakdown', 'maintenance', 'offline'],
}
for (const [type, body] of Object.entries(bodies)) {
  add('correction', { ...S, type, ...body })
  add('correction', { ...S, type, ...body, extra: 1, payload: body.payload ?? 'x' })
  add('correction', { ...S, type })
  for (const key of Object.keys(body)) for (const v of [...bads, ...(values[key] ?? [])]) add('correction', { ...S, type, ...body, [key]: v })
}
for (const type of [...bads, 'cycle_del']) add('correction', { ...S, shiftDate: 'x', type, ...bodies.cycle_edit })
add('correction', { type: 'cycle_edit', shiftCode: 'x', reason: 5, id: 0 })
for (const status of [...bads, 'operating', 'standby', 'delay', 'breakdown']) add('setStatus', { status })
for (const reasonCode of [...bads, 'S06', 's06', 'S6', 'S066', 'S06\n']) add('setStatus', { status: 'standby', reasonCode })
add('setStatus', { status: 'operating', reasonCode: 5 })
for (const operatorId of [...bads, 'x'.repeat(20), 'x'.repeat(21)]) add('setOperator', { operatorId })
for (const hm of [...bads, 0, -1, 999999.9, 1000000, 120.55]) add('setHm', { hm })

const out = cases.map(([schema, input]) => {
  const body = JSON.stringify(input)
  const r = schemas[schema].safeParse(JSON.parse(body))
  if (r.success) return { schema, body, value: r.data }
  const i = r.error.issues[0]
  return {
    schema, body, where: i.path.length ? ` (${i.path.join('.')})` : '', id: i.message,
    en: CUSTOM.has(i.message) ? 'CUSTOM' : z.locales.en().localeError(i),
  }
})
console.log(`[\n${out.map((c) => JSON.stringify(c)).join(',\n')}\n]`)
