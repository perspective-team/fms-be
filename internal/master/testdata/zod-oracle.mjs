// Oracle for master data validation (zod.json): the schemas of apps/web/src/lib/master-records.ts (dev) run with the zod
// of the old repo node_modules (read only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts.
// "en" is CUSTOM for a message of the schema: the catalogue translates those, not zod. For a value that parses, "audit"
// is what the old service wrote to audit_log.data (operator: without the pin, update with pinChanged).
// Regenerate (Node 24; the old repo is only read):
//   node internal/master/testdata/zod-oracle.mjs <old repo> > internal/master/testdata/zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const { z } = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href).then((m) => ({ z: m }))

z.config(z.locales.id())

const UNIT_ID_RE = /^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/
const OPERATOR_ROLES = ['operator', 'operator_spare', 'supervisor', 'mechanic']
const DELAY_CATEGORIES = ['standby', 'delay', 'maintenance']
const QUICK_KINDS = ['operator_to_dispatcher', 'dispatcher_to_operator', 'broadcast']

const MASTER_MSG = {
  required: 'Wajib diisi.',
  number: 'Isi angka.',
  unitId: 'Format kode unit seperti DT-110 atau ADT 108: huruf besar dan angka, dipisah tanda hubung atau spasi.',
  operatorId: 'Format ID seperti OPR-1050 atau OPR-W0001: 3 huruf, tanda hubung, boleh 1 huruf, lalu 2 sampai 4 angka.',
  delayCode: 'Format kode seperti S14: 1 huruf lalu 2 angka.',
  quickCode: 'Format kode seperti Q10 atau BC07: 1 sampai 3 huruf lalu 2 sampai 3 angka.',
  model: 'Pilih model.',
  year: 'Tahun antara 1990 dan 2100.',
  hm: 'HM antara 0 dan 999.999.',
  name: 'Nama minimal 2 huruf.',
  tooLong: 'Terlalu panjang.',
  crew: 'Pilih crew.',
  role: 'Pilih peran.',
  date: 'Tanggal tidak valid.',
  simperExpiry: 'Isi tanggal berlaku SIMPER.',
  pin: 'PIN 4 sampai 6 angka.',
  category: 'Pilih kategori.',
  kind: 'Pilih arah pesan.',
  text: 'Isi pesan minimal 2 huruf.',
  sort: 'Urutan 0 sampai 999.',
  nik: 'NIK 4 sampai 30 karakter: huruf, angka, atau tanda hubung. Contoh BKA-192803.',
}
const CUSTOM = new Set(Object.values(MASTER_MSG))

const optText = (max) => z.string().trim().max(max, MASTER_MSG.tooLong).nullable()
const nik = z.string().trim().toUpperCase().regex(/^[A-Z0-9-]{4,30}$/, MASTER_MSG.nik).nullable()
const num = () => z.number({ error: MASTER_MSG.number })

const unitFields = {
  modelId: z.string({ error: MASTER_MSG.model }).min(1, MASTER_MSG.model),
  year: num().int(MASTER_MSG.year).min(1990, MASTER_MSG.year).max(2100, MASTER_MSG.year).nullable(),
  hmStart: num().min(0, MASTER_MSG.hm).max(999_999, MASTER_MSG.hm),
  haulGroup: z.enum(['internal', 'external']).nullable().optional(),
  gpsImei: optText(40),
  fuelFlowMeter: optText(40),
  dashcam: optText(40),
  tablet: optText(40),
  isActive: z.boolean(),
}
const expectUpdatedAt = z.iso.datetime({ offset: true }).optional()
const unitUpdateSchema = z.object({ ...unitFields, expectUpdatedAt })
const unitCreateSchema = z.object({
  id: z.string().trim().toUpperCase().regex(UNIT_ID_RE, MASTER_MSG.unitId),
  ...unitFields,
})

const operatorFields = {
  name: z.string().trim().min(2, MASTER_MSG.name).max(80, MASTER_MSG.tooLong),
  employeeNo: nik,
  crew: z.enum(['A', 'B'], { error: MASTER_MSG.crew }),
  role: z.enum(OPERATOR_ROLES, { error: MASTER_MSG.role }),
  title: optText(60),
  simperNumber: optText(40),
  simperPermits: optText(160),
  simperExpiry: z.string().regex(/^\d{4}-\d{2}-\d{2}$/, MASTER_MSG.date).nullable(),
  isActive: z.boolean(),
}
const simperComplete = (o) => !o.simperNumber || !!o.simperExpiry
const pin = z.string().regex(/^\d{4,6}$/, MASTER_MSG.pin)
const operatorCreateSchema = z
  .object({
    id: z.string().trim().toUpperCase().regex(/^[A-Z]{3}-[A-Z]?\d{2,4}$/, MASTER_MSG.operatorId),
    ...operatorFields,
    pin,
  })
  .refine(simperComplete, { path: ['simperExpiry'], message: MASTER_MSG.simperExpiry })
const operatorUpdateSchema = z
  .object({ ...operatorFields, pin: pin.nullable(), expectUpdatedAt })
  .refine(simperComplete, { path: ['simperExpiry'], message: MASTER_MSG.simperExpiry })

const delayFields = {
  category: z.enum(DELAY_CATEGORIES, { error: MASTER_MSG.category }),
  name: z.string().trim().min(2, MASTER_MSG.name).max(60, MASTER_MSG.tooLong),
  pinned: z.boolean().default(false),
  isActive: z.boolean(),
}
const delayCodeUpdateSchema = z.object(delayFields)
const delayCodeCreateSchema = z.object({
  code: z.string().trim().toUpperCase().regex(/^[A-Z]\d{2}$/, MASTER_MSG.delayCode),
  ...delayFields,
})

const quickFields = {
  kind: z.enum(QUICK_KINDS, { error: MASTER_MSG.kind }),
  text: z.string().trim().min(2, MASTER_MSG.text).max(160, MASTER_MSG.tooLong),
  sort: num().int(MASTER_MSG.sort).min(0, MASTER_MSG.sort).max(999, MASTER_MSG.sort),
  isActive: z.boolean(),
}
const quickMessageUpdateSchema = z.object(quickFields)
const quickMessageCreateSchema = z.object({
  code: z.string().trim().toUpperCase().regex(/^[A-Z]{1,3}\d{2,3}$/, MASTER_MSG.quickCode),
  ...quickFields,
})

const masterKeyParam = z
  .string()
  .regex(/^[A-Za-z0-9-]+(?: [A-Za-z0-9-]+){0,3}$/)
  .min(2)
  .max(20)

const schemas = {
  'unit-create': unitCreateSchema,
  'unit-update': unitUpdateSchema,
  'operator-create': operatorCreateSchema,
  'operator-update': operatorUpdateSchema,
  'delay-create': delayCodeCreateSchema,
  'delay-update': delayCodeUpdateSchema,
  'quick-create': quickMessageCreateSchema,
  'quick-update': quickMessageUpdateSchema,
}

function audit(schema, v) {
  if (schema === 'operator-create') {
    const { pin: _p, ...logged } = v
    return logged
  }
  if (schema === 'operator-update') {
    const { pin: p, ...logged } = v
    return { ...logged, pinChanged: !!p }
  }
  return v
}

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })

const unit = { id: ' dt-990 ', modelId: 'HD785-7', year: 2024, hmStart: 10, gpsImei: null, fuelFlowMeter: null, dashcam: null, tablet: 'TAB-990', isActive: true }
const unitUp = { ...unit, id: undefined }
const op = {
  id: ' opr-9901 ', name: ' Tes Operator ', employeeNo: ' bka-1 ', crew: 'A', role: 'operator', title: null,
  simperNumber: 'SIM-1', simperPermits: 'HD785, PC2000', simperExpiry: '2027-12-31', isActive: true, pin: '4321',
}
const opUp = { ...op, id: undefined, pin: null }
const delay = { code: ' s99 ', category: 'standby', name: ' Tes delay ', pinned: false, isActive: true }
const delayUp = { ...delay, code: undefined }
const quick = { code: ' q99 ', kind: 'operator_to_dispatcher', text: ' Tes pesan ', sort: 99, isActive: true }
const quickUp = { ...quick, code: undefined }

const sets = [
  ['unit-create', unit, [
    ['empty', {}], ['null', null], ['array', []], ['string', 'x'], ['number', 5], ['bool', true],
    ['id number', { ...unit, id: 5 }], ['id bad', { ...unit, id: 'x' }], ['id lower wbn', { ...unit, id: 'adt 108' }],
    ['id empty', { ...unit, id: '' }],
    ['model missing', { ...unit, modelId: undefined }], ['model number', { ...unit, modelId: 5 }], ['model empty', { ...unit, modelId: '' }],
    ['year missing', { ...unit, year: undefined }], ['year string', { ...unit, year: '2020' }], ['year float', { ...unit, year: 2020.5 }],
    ['year low', { ...unit, year: 1989 }], ['year high', { ...unit, year: 2101 }], ['year null ok', { ...unit, year: null }],
    ['hm missing', { ...unit, hmStart: undefined }], ['hm string', { ...unit, hmStart: '1' }], ['hm neg', { ...unit, hmStart: -1 }],
    ['hm big', { ...unit, hmStart: 1000000 }], ['hm fraction ok', { ...unit, hmStart: 10.55 }], ['hm null', { ...unit, hmStart: null }],
    ['haul internal ok', { ...unit, haulGroup: 'internal' }], ['haul null ok', { ...unit, haulGroup: null }],
    ['haul bad', { ...unit, haulGroup: 'x' }], ['haul number', { ...unit, haulGroup: 1 }],
    ['gps missing', { ...unit, gpsImei: undefined }], ['gps number', { ...unit, gpsImei: 5 }], ['gps long', { ...unit, gpsImei: 'x'.repeat(41) }],
    ['gps spaces ok', { ...unit, gpsImei: '  356  ' }], ['gps empty ok', { ...unit, gpsImei: '' }],
    ['fuel long', { ...unit, fuelFlowMeter: 'x'.repeat(41) }], ['dashcam long', { ...unit, dashcam: 'x'.repeat(41) }],
    ['tablet missing', { ...unit, tablet: undefined }],
    ['active missing', { ...unit, isActive: undefined }], ['active string', { ...unit, isActive: 'true' }], ['active null', { ...unit, isActive: null }],
    ['two bad', { ...unit, year: 1, tablet: 5 }], ['unknown key ok', { ...unit, foo: 1 }], ['ok', unit],
  ]],
  ['unit-update', unitUp, [
    ['empty', {}], ['model missing', { ...unitUp, modelId: undefined }],
    ['expect ok', { ...unitUp, expectUpdatedAt: '2026-12-06T10:00:00.123Z' }],
    ['expect offset ok', { ...unitUp, expectUpdatedAt: '2026-12-06T10:00:00+07:00' }],
    ['expect no seconds', { ...unitUp, expectUpdatedAt: '2026-12-06T10:00Z' }],
    ['expect no zone', { ...unitUp, expectUpdatedAt: '2026-12-06T10:00:00' }],
    ['expect date only', { ...unitUp, expectUpdatedAt: '2026-12-06' }],
    ['expect bad date', { ...unitUp, expectUpdatedAt: '2026-02-30T10:00:00Z' }],
    ['expect leap ok', { ...unitUp, expectUpdatedAt: '2028-02-29T10:00:00Z' }],
    ['expect number', { ...unitUp, expectUpdatedAt: 5 }], ['expect null', { ...unitUp, expectUpdatedAt: null }],
    ['expect empty', { ...unitUp, expectUpdatedAt: '' }],
    ['ok', unitUp], ['active false ok', { ...unitUp, isActive: false }],
  ]],
  ['operator-create', op, [
    ['empty', {}], ['array', []],
    ['id bad', { ...op, id: 'x' }], ['id wbn ok', { ...op, id: 'opr-w0001' }], ['id staff', { ...op, id: 'stf-01' }], ['id 5 digits', { ...op, id: 'OPR-12345' }],
    ['name missing', { ...op, name: undefined }], ['name short', { ...op, name: ' a ' }], ['name long', { ...op, name: 'x'.repeat(81) }], ['name number', { ...op, name: 5 }],
    ['nik missing', { ...op, employeeNo: undefined }], ['nik short', { ...op, employeeNo: 'ab' }], ['nik empty', { ...op, employeeNo: '' }],
    ['nik bad char', { ...op, employeeNo: 'ab_cd' }], ['nik null ok', { ...op, employeeNo: null }], ['nik long', { ...op, employeeNo: 'A'.repeat(31) }],
    ['crew missing', { ...op, crew: undefined }], ['crew bad', { ...op, crew: 'C' }], ['crew null', { ...op, crew: null }], ['crew lower', { ...op, crew: 'a' }],
    ['role missing', { ...op, role: undefined }], ['role bad', { ...op, role: 'boss' }], ['role mechanic ok', { ...op, role: 'mechanic' }],
    ['title long', { ...op, title: 'x'.repeat(61) }], ['title missing', { ...op, title: undefined }], ['title empty ok', { ...op, title: '' }],
    ['simper number long', { ...op, simperNumber: 'x'.repeat(41) }], ['permits long', { ...op, simperPermits: 'x'.repeat(161) }],
    ['permits missing', { ...op, simperPermits: undefined }],
    ['expiry missing', { ...op, simperExpiry: undefined }], ['expiry bad', { ...op, simperExpiry: '31-12-2027' }], ['expiry spaces', { ...op, simperExpiry: ' 2027-12-31' }],
    ['expiry null with number', { ...op, simperExpiry: null }], ['expiry empty with number', { ...op, simperExpiry: '' }],
    ['no simper ok', { ...op, simperNumber: null, simperPermits: null, simperExpiry: null }],
    ['number blank no expiry', { ...op, simperNumber: '   ', simperExpiry: null }],
    ['active missing', { ...op, isActive: undefined }],
    ['pin missing', { ...op, pin: undefined }], ['pin null', { ...op, pin: null }], ['pin short', { ...op, pin: '123' }], ['pin letters', { ...op, pin: '12a4' }],
    ['pin number', { ...op, pin: 1234 }], ['pin long', { ...op, pin: '1234567' }], ['pin 6 ok', { ...op, pin: '123456' }],
    ['refine and bad pin', { ...op, simperExpiry: null, pin: '1' }], ['two bad', { ...op, name: 'a', crew: 'C' }],
    ['ok', op],
  ]],
  ['operator-update', opUp, [
    ['empty', {}], ['pin missing', { ...opUp, pin: undefined }], ['pin null ok', opUp], ['pin set ok', { ...opUp, pin: '9999' }],
    ['pin bad', { ...opUp, pin: 'abcd' }], ['expect ok', { ...opUp, expectUpdatedAt: '2026-12-06T10:00:00.123Z' }],
    ['expect bad', { ...opUp, expectUpdatedAt: 'x' }], ['refine', { ...opUp, simperExpiry: null }],
    ['id ignored', { ...opUp, id: 'zzz' }],
  ]],
  ['delay-create', delay, [
    ['empty', {}], ['code bad', { ...delay, code: 'S1' }], ['code lower ok', { ...delay, code: 's14' }], ['code 3 digits', { ...delay, code: 'S141' }],
    ['code number', { ...delay, code: 5 }],
    ['category missing', { ...delay, category: undefined }], ['category bad', { ...delay, category: 'x' }], ['category null', { ...delay, category: null }],
    ['name short', { ...delay, name: 'a' }], ['name long', { ...delay, name: 'x'.repeat(61) }], ['name missing', { ...delay, name: undefined }],
    ['pinned missing ok', { ...delay, pinned: undefined }], ['pinned null', { ...delay, pinned: null }], ['pinned string', { ...delay, pinned: 'true' }],
    ['pinned true ok', { ...delay, pinned: true }],
    ['active missing', { ...delay, isActive: undefined }], ['ok', delay],
  ]],
  ['delay-update', delayUp, [
    ['empty', {}], ['code ignored', { ...delayUp, code: 'zzz' }], ['category bad', { ...delayUp, category: 'x' }], ['ok', delayUp],
  ]],
  ['quick-create', quick, [
    ['empty', {}], ['code bad', { ...quick, code: '1' }], ['code long', { ...quick, code: 'ABCD01' }], ['code 3 letters ok', { ...quick, code: 'bc07' }],
    ['code 4 digits', { ...quick, code: 'Q1234' }],
    ['kind missing', { ...quick, kind: undefined }], ['kind bad', { ...quick, kind: 'x' }], ['kind broadcast ok', { ...quick, kind: 'broadcast' }],
    ['text short', { ...quick, text: ' a ' }], ['text long', { ...quick, text: 'x'.repeat(161) }], ['text missing', { ...quick, text: undefined }],
    ['sort missing', { ...quick, sort: undefined }], ['sort string', { ...quick, sort: '1' }], ['sort float', { ...quick, sort: 1.5 }],
    ['sort neg', { ...quick, sort: -1 }], ['sort big', { ...quick, sort: 1000 }], ['sort huge', { ...quick, sort: 1e300 }], ['sort null', { ...quick, sort: null }],
    ['sort zero ok', { ...quick, sort: 0 }],
    ['active string', { ...quick, isActive: 'x' }], ['ok', quick],
  ]],
  ['quick-update', quickUp, [
    ['empty', {}], ['kind bad', { ...quickUp, kind: 'x' }], ['ok', quickUp],
  ]],
]
for (const [schema, , list] of sets) for (const [label, input] of list) add(schema, label, input)

const out = []
for (const k of cases) {
  const r = schemas[k.schema].safeParse(k.input)
  // body is what goes on the wire (undefined keys are not sent)
  const head = { label: `${k.schema} ${k.label}`, schema: k.schema, body: JSON.stringify(k.input) }
  if (r.success) out.push({ ...head, ok: true, audit: JSON.parse(JSON.stringify(audit(k.schema, r.data))) })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['nope', 'ob', 'OB', 'A', '1A', 'ABCDEFGHIJKLMNOPQRSTU', 'A B', 'ADT 108', 'a b c d', 'a b c d e', 'a  b', ' a', 'a_b', 'a-', '-', 'a b c d e f g', '']) {
  const head = { label: `param ${raw}`, schema: 'param', body: raw }
  const r = masterKeyParam.safeParse(raw)
  if (r.success) out.push({ ...head, ok: true, audit: r.data.toUpperCase() })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
