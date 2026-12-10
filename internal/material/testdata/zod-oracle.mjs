// Oracle for material validation (zod.json): the schemas of packages/shared/src/material.ts (dev) run with the zod of
// the old repo node_modules (read only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts.
// "en" is CUSTOM for a message of the schema: the catalogue translates those, not zod.
// Regenerate (Node 24; the old repo is only read):
//   node internal/material/testdata/zod-oracle.mjs <old repo> > internal/material/testdata/zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

const MATERIAL_KINDS = ['waste', 'product']
const MATERIAL_UNITS = ['BCM', 'TON', 'WMT']
const MATERIAL_COLORS = ['chart-1', 'chart-2', 'chart-3', 'chart-4', 'chart-5', 'chart-6']
const MATERIAL_CODE_RE = /^[A-Z][A-Z0-9_]{1,9}$/
const UNITS_BY_KIND = { waste: ['BCM', 'TON'], product: ['TON', 'WMT'] }
const unitAllowed = (k, u) => UNITS_BY_KIND[k].includes(u)
const MATERIAL_MSG = {
  code: 'Kode 2 sampai 10 karakter: huruf besar, angka, atau garis bawah, diawali huruf.',
  name: 'Nama 2 sampai 60 karakter.',
  unitKind: 'Waste pakai BCM atau TON. Product pakai TON atau WMT.',
  payload: 'Payload harus lebih dari 0 dan maksimal 500.',
  density: 'Densitas harus lebih dari 0 dan maksimal 10 t/BCM.',
  modelDup: 'Model truk muncul dua kali di tabel payload.',
  empty: 'Tidak ada yang diubah.',
}
const CUSTOM = new Set(Object.values(MATERIAL_MSG))

const materialCodeSchema = z.string().trim().toUpperCase().regex(MATERIAL_CODE_RE, MATERIAL_MSG.code)
const nameSchema = z.string().trim().min(2, MATERIAL_MSG.name).max(60, MATERIAL_MSG.name)
const densitySchema = z.number(MATERIAL_MSG.density).positive(MATERIAL_MSG.density).max(10, MATERIAL_MSG.density).nullable()
const payloadsSchema = z
  .array(
    z.object({
      modelId: z.string().min(1),
      payload: z.number(MATERIAL_MSG.payload).positive(MATERIAL_MSG.payload).max(500, MATERIAL_MSG.payload),
    }),
  )
  .refine((list) => new Set(list.map((p) => p.modelId)).size === list.length, MATERIAL_MSG.modelDup)
const fields = {
  name: nameSchema,
  kind: z.enum(MATERIAL_KINDS),
  unit: z.enum(MATERIAL_UNITS),
  densityTPerBcm: densitySchema,
  color: z.enum(MATERIAL_COLORS),
  sort: z.number().int().min(0).max(999),
  isActive: z.boolean(),
  payloads: payloadsSchema,
}
const materialCreateSchema = z
  .object({
    code: materialCodeSchema,
    ...fields,
    densityTPerBcm: densitySchema.default(null),
    isActive: fields.isActive.default(true),
    payloads: payloadsSchema.default([]),
  })
  .superRefine((v, ctx) => {
    if (!unitAllowed(v.kind, v.unit)) ctx.addIssue({ code: 'custom', path: ['unit'], message: MATERIAL_MSG.unitKind })
  })
const materialPatchSchema = z.object(fields).partial().refine((v) => Object.keys(v).length > 0, MATERIAL_MSG.empty)
const materialCodeParam = z.string().regex(MATERIAL_CODE_RE)

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const base = { code: 'LIM', name: 'Kapur', kind: 'product', unit: 'TON', color: 'chart-3', sort: 3 }
const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })
const c = (label, input) => add('create', label, input)
const p = (label, input) => add('patch', label, input)

c('empty object', {})
c('null', null)
c('array', [])
c('string', 'x')
c('number', 5)
c('bool', true)
c('code number', { ...base, code: 5 })
c('code lower ok', { ...base, code: ' lim_2 ' })
c('code starts digit', { ...base, code: '1AB' })
c('code long', { ...base, code: 'ABCDEFGHIJK' })
c('code empty', { ...base, code: '' })
c('name missing', { ...base, name: undefined })
c('name number', { ...base, name: 5 })
c('name short', { ...base, name: 'a' })
c('name spaces short', { ...base, name: '  a ' })
c('name long', { ...base, name: 'x'.repeat(61) })
c('kind missing', { ...base, kind: undefined })
c('kind bad', { ...base, kind: 'x' })
c('kind number', { ...base, kind: 5 })
c('kind null', { ...base, kind: null })
c('unit bad', { ...base, unit: 'X' })
c('density string', { ...base, densityTPerBcm: '1' })
c('density zero', { ...base, densityTPerBcm: 0 })
c('density neg', { ...base, densityTPerBcm: -1 })
c('density big', { ...base, densityTPerBcm: 11 })
c('density null ok', { ...base, densityTPerBcm: null })
c('color bad', { ...base, color: 'chart-7' })
c('sort missing', { ...base, sort: undefined })
c('sort string', { ...base, sort: '1' })
c('sort float', { ...base, sort: 1.5 })
c('sort neg', { ...base, sort: -1 })
c('sort big', { ...base, sort: 1000 })
c('sort huge', { ...base, sort: 1e300 })
c('sort null', { ...base, sort: null })
c('isActive string', { ...base, isActive: 'true' })
c('isActive null', { ...base, isActive: null })
c('payloads string', { ...base, payloads: 'x' })
c('payloads object', { ...base, payloads: {} })
c('payloads item number', { ...base, payloads: [1] })
c('payloads item empty', { ...base, payloads: [{}] })
c('payloads modelId empty', { ...base, payloads: [{ modelId: '', payload: 1 }] })
c('payloads modelId number', { ...base, payloads: [{ modelId: 5, payload: 1 }] })
c('payloads payload zero', { ...base, payloads: [{ modelId: 'A', payload: 0 }] })
c('payloads payload big', { ...base, payloads: [{ modelId: 'A', payload: 501 }] })
c('payloads payload string', { ...base, payloads: [{ modelId: 'A', payload: '1' }] })
c('payloads payload missing', { ...base, payloads: [{ modelId: 'A' }] })
c('payloads second bad', { ...base, payloads: [{ modelId: 'A', payload: 1 }, { modelId: 'B', payload: 0 }] })
c('payloads dup', { ...base, payloads: [{ modelId: 'A', payload: 1 }, { modelId: 'A', payload: 2 }] })
c('waste TON', { ...base, kind: 'waste', unit: 'TON' })
c('waste WMT', { ...base, kind: 'waste', unit: 'WMT' })
c('product BCM', { ...base, kind: 'product', unit: 'BCM' })
c('name short and unit mismatch', { ...base, name: 'a', kind: 'waste', unit: 'WMT' })
c('two bad fields', { ...base, name: 'a', color: 'x' })
c('minimal ok', base)
p('patch empty', {})
p('patch unknown only', { foo: 1 })
p('patch null', null)
p('patch array', [])
p('patch name null', { name: null })
p('patch name short', { name: 'a' })
p('patch kind bad', { kind: 'x' })
p('patch kind null', { kind: null })
p('patch density null ok', { densityTPerBcm: null })
p('patch density string', { densityTPerBcm: 'x' })
p('patch sort float', { sort: 1.5 })
p('patch sort null', { sort: null })
p('patch isActive null', { isActive: null })
p('patch payloads empty ok', { payloads: [] })
p('patch payloads dup', { payloads: [{ modelId: 'A', payload: 1 }, { modelId: 'A', payload: 2 }] })
p('patch payloads null', { payloads: null })
p('patch ok', { name: 'Kapur', isActive: false })
p('patch two bad', { sort: 1000, name: 'a' })

const out = []
for (const k of cases) {
  const schema = k.schema === 'create' ? materialCreateSchema : materialPatchSchema
  const r = schema.safeParse(k.input)
  // body is what goes on the wire (undefined keys are not sent)
  const head = { label: k.label, schema: k.schema, body: JSON.stringify(k.input) }
  if (r.success) out.push({ ...head, ok: true, value: JSON.parse(JSON.stringify(r.data)) })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['nope', 'ob', 'OB', 'A', '1A', 'ABCDEFGHIJK', 'A B', '']) {
  const head = { label: `param ${raw}`, schema: 'param', body: raw }
  const r = materialCodeParam.safeParse(raw)
  if (r.success) out.push({ ...head, ok: true })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
