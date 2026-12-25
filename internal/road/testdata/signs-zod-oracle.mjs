// Oracle for road sign validation (signs-zod.json): the schemas of apps/web/src/server/modules/roads/road-signs.schema.ts
// (dev, SIGN_TYPES of packages/shared/src/road-signs.ts) run with the zod of the old repo node_modules (read only), then
// the first issue rendered like zodMessage in apps/web/src/server/http.ts. "en" is CUSTOM for a message of the schema:
// the catalogue translates those, not zod.
// Regenerate (Node 24; the old repo is only read):
//   node internal/road/testdata/signs-zod-oracle.mjs <old repo> > internal/road/testdata/signs-zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

const SIGN_TYPES = [
  'speed_limit',
  'uphill',
  'downhill',
  'sharp_curve',
  'intersection',
  'stop',
  'equipment_area',
  'dust',
  'no_overtaking',
  'text',
]
const CUSTOM = new Set(['Tidak ada yang diubah', 'Sistem koordinat tidak didukung', 'ID rambu tidak valid'])

const label = z.string().trim().min(1).max(40)
const limit = z.number().int().min(5).max(80)
const direction = z.enum(['forward', 'reverse', 'both'])
// siteLon and siteLat of apps/web/src/server/site-bounds.ts for the bka profile (bounds of site-meta.json, MARGIN_DEG)
const [W, S, E, N] = [116.82, -0.64, 116.877496, -0.597268]
const siteLon = z.number().refine((v) => v >= W - 0.01 && v <= E + 0.01, 'Titik di luar area site')
const siteLat = z.number().refine((v) => v >= S - 0.01 && v <= N + 0.01, 'Titik di luar area site')
const createSignSchema = z.object({
  lon: siteLon,
  lat: siteLat,
  signType: z.enum(SIGN_TYPES),
  speedLimitKmh: limit.optional(),
  label: label.optional(),
  direction: direction.default('both'),
})
const updateSignSchema = z
  .object({
    signType: z.enum(SIGN_TYPES),
    speedLimitKmh: limit.nullable(),
    label: label.nullable(),
    direction,
    isActive: z.boolean(),
  })
  .partial()
  .refine((p) => Object.keys(p).length > 0, 'Tidak ada yang diubah')
const DXF_EPSG = [32750, 32749, 32650, 32651]
const epsgSchema = z.coerce
  .number()
  .int()
  .refine((n) => DXF_EPSG.includes(n), 'Sistem koordinat tidak didukung')
  .default(32750)
const importSchema = z.object({
  items: z
    .array(
      z.object({
        kind: z.enum(['sign', 'sta']),
        block: z.string().max(120).nullable(),
        signType: z.enum(SIGN_TYPES).optional(),
        speedLimitKmh: z.number().int().optional(),
        label: z.string().trim().max(40).optional(),
        lon: siteLon,
        lat: siteLat,
      }),
    )
    .min(1)
    .max(500),
})
const signIdSchema = z.string().regex(/^RS-\d{4}$/, 'ID rambu tidak valid')

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })
const c = (label, input) => add('create', label, input)
const p = (label, input) => add('patch', label, input)
const imp = (label, input) => add('import', label, input)
const base = { lon: 116.85, lat: -0.62, signType: 'stop' }
const item = { kind: 'sign', block: 'RAMBU_STOP', signType: 'stop', lon: 116.85, lat: -0.62 }

c('empty object', {})
c('null', null)
c('array', [])
c('string', 'x')
c('number', 5)
c('bool', true)
c('minimal ok', base)
c('lon missing', { ...base, lon: undefined })
c('lon string', { ...base, lon: '116.85' })
c('lon null', { ...base, lon: null })
c('lon low', { ...base, lon: 116.8 })
c('lon edge low ok', { ...base, lon: 116.81 })
c('lon high', { ...base, lon: 116.9 })
c('lon edge high', { ...base, lon: 116.887496 })
c('lon old edge high', { ...base, lon: 116.89 })
c('lat missing', { ...base, lat: undefined })
c('lat low', { ...base, lat: -0.7 })
c('lat edge low ok', { ...base, lat: -0.65 })
c('lat high', { ...base, lat: -0.5 })
c('lat edge high ok', { ...base, lat: -0.59 })
c('lat bool', { ...base, lat: true })
c('signType missing', { ...base, signType: undefined })
c('signType bad', { ...base, signType: 'yield' })
c('signType number', { ...base, signType: 5 })
c('signType null', { ...base, signType: null })
c('signType upper', { ...base, signType: 'STOP' })
for (const t of SIGN_TYPES) c(`signType ${t}`, { ...base, signType: t })
c('limit ok', { ...base, signType: 'speed_limit', speedLimitKmh: 30 })
c('limit low edge ok', { ...base, speedLimitKmh: 5 })
c('limit high edge ok', { ...base, speedLimitKmh: 80 })
c('limit low', { ...base, speedLimitKmh: 4 })
c('limit zero', { ...base, speedLimitKmh: 0 })
c('limit negative', { ...base, speedLimitKmh: -5 })
c('limit high', { ...base, speedLimitKmh: 81 })
c('limit float', { ...base, speedLimitKmh: 30.5 })
c('limit float low', { ...base, speedLimitKmh: 0.5 })
c('limit string', { ...base, speedLimitKmh: '30' })
c('limit null', { ...base, speedLimitKmh: null })
c('limit bool', { ...base, speedLimitKmh: false })
c('limit huge', { ...base, speedLimitKmh: 1e300 })
c('limit neg huge', { ...base, speedLimitKmh: -1e300 })
c('limit above safe int', { ...base, speedLimitKmh: 9007199254740992 })
c('label ok', { ...base, label: 'Awas' })
c('label trimmed', { ...base, label: '  Awas  ' })
c('label empty', { ...base, label: '' })
c('label spaces', { ...base, label: '   ' })
c('label 40', { ...base, label: 'x'.repeat(40) })
c('label 41', { ...base, label: 'x'.repeat(41) })
c('label 40 padded', { ...base, label: `  ${'x'.repeat(40)}  ` })
c('label emoji 40', { ...base, label: '\u{1F6A7}'.repeat(40) })
c('label emoji 41', { ...base, label: '\u{1F6A7}'.repeat(41) })
c('label number', { ...base, label: 5 })
c('label null', { ...base, label: null })
c('direction ok', { ...base, direction: 'forward' })
c('direction reverse', { ...base, direction: 'reverse' })
c('direction bad', { ...base, direction: 'left' })
c('direction null', { ...base, direction: null })
c('direction number', { ...base, direction: 1 })
c('extra keys ignored', { ...base, foo: 1, isActive: false })
c('two bad fields lon first', { ...base, lon: 1, lat: 1 })
c('two bad fields lat then type', { ...base, lat: 1, signType: 'x' })
c('bad label and direction', { ...base, label: '', direction: 'x' })
c('all fields', { lon: 116.86, lat: -0.61, signType: 'speed_limit', speedLimitKmh: 25, label: ' Batas ', direction: 'reverse' })

p('patch empty', {})
p('patch unknown only', { foo: 1 })
p('patch null', null)
p('patch array', [])
p('patch string', 'x')
p('patch signType', { signType: 'dust' })
p('patch signType bad', { signType: 'x' })
p('patch signType null', { signType: null })
p('patch limit', { speedLimitKmh: 40 })
p('patch limit null ok', { speedLimitKmh: null })
p('patch limit low', { speedLimitKmh: 1 })
p('patch limit float', { speedLimitKmh: 5.5 })
p('patch limit string', { speedLimitKmh: '5' })
p('patch label ok', { label: ' x ' })
p('patch label null ok', { label: null })
p('patch label empty', { label: '' })
p('patch label long', { label: 'x'.repeat(41) })
p('patch label number', { label: 3 })
p('patch direction', { direction: 'both' })
p('patch direction bad', { direction: 'x' })
p('patch direction null', { direction: null })
p('patch isActive false', { isActive: false })
p('patch isActive true', { isActive: true })
p('patch isActive string', { isActive: 'true' })
p('patch isActive null', { isActive: null })
p('patch isActive number', { isActive: 0 })
p('patch all keys', { isActive: false, direction: 'reverse', label: 'a', speedLimitKmh: 20, signType: 'speed_limit' })
p('patch key order', { label: null, signType: 'text', isActive: true })
p('patch two bad: order of the schema', { isActive: 'x', signType: 'y' })
p('patch bad then empty is not reached', { foo: 1, label: '' })

for (const raw of ['RS-0001', 'RS-9999', 'RS-0000', 'rs-0001', 'RS-001', 'RS-00001', 'RS-000a', 'RS-0001 ', ' RS-0001', 'RS-0001\n', 'XX-0001', '', 'RS-١٢٣٤'])
  add('id', `id ${JSON.stringify(raw)}`, raw)

const epsg = (label, input) => add('epsg', label, input)
epsg('epsg missing', { kind: 'undefined' })
for (const s of ['32750', '32749', '32650', '32651', ' 32750 ', '3.2750e4', '+32750', '0x7D0E', '32750.0', '32749\n'])
  epsg(`epsg ok ${JSON.stringify(s)}`, { kind: 'string', value: s })
for (const s of ['', ' ', 'abc', '32700', '1', '0', '-32750', '32750.5', '1e999', 'Infinity', '-Infinity', 'NaN', '0x', '1,5', '32 750', '1e400', '9007199254740993', '-9007199254740993', '1e21', '0b101', '0o7', 'true'])
  epsg(`epsg ${JSON.stringify(s)}`, { kind: 'string', value: s })
epsg('epsg file part', { kind: 'file' })

imp('import empty object', {})
imp('import null', null)
imp('import array', [])
imp('import items string', { items: 'x' })
imp('import items object', { items: {} })
imp('import items null', { items: null })
imp('import no items', { items: [] })
imp('import one ok', { items: [item] })
imp('import item number', { items: [1] })
imp('import item null', { items: [null] })
imp('import item array', { items: [[]] })
imp('import item empty', { items: [{}] })
imp('import kind bad', { items: [{ ...item, kind: 'x' }] })
imp('import kind missing', { items: [{ ...item, kind: undefined }] })
imp('import kind number', { items: [{ ...item, kind: 1 }] })
imp('import sta ok', { items: [{ kind: 'sta', block: null, lon: 116.85, lat: -0.62 }] })
imp('import block missing', { items: [{ ...item, block: undefined }] })
imp('import block null ok', { items: [{ ...item, block: null }] })
imp('import block number', { items: [{ ...item, block: 5 }] })
imp('import block 120', { items: [{ ...item, block: 'x'.repeat(120) }] })
imp('import block 121', { items: [{ ...item, block: 'x'.repeat(121) }] })
imp('import block padded not trimmed', { items: [{ ...item, block: ' x ' }] })
imp('import signType missing ok', { items: [{ ...item, signType: undefined }] })
imp('import signType bad', { items: [{ ...item, signType: 'x' }] })
imp('import signType null', { items: [{ ...item, signType: null }] })
imp('import limit any int', { items: [{ ...item, speedLimitKmh: 500 }] })
imp('import limit zero ok', { items: [{ ...item, speedLimitKmh: 0 }] })
imp('import limit negative ok', { items: [{ ...item, speedLimitKmh: -3 }] })
imp('import limit float', { items: [{ ...item, speedLimitKmh: 1.5 }] })
imp('import limit string', { items: [{ ...item, speedLimitKmh: '5' }] })
imp('import limit null', { items: [{ ...item, speedLimitKmh: null }] })
imp('import label empty ok', { items: [{ ...item, label: '' }] })
imp('import label trimmed', { items: [{ ...item, label: '  STA A  ' }] })
imp('import label spaces', { items: [{ ...item, label: '   ' }] })
imp('import label 40', { items: [{ ...item, label: 'x'.repeat(40) }] })
imp('import label 41', { items: [{ ...item, label: 'x'.repeat(41) }] })
imp('import label null', { items: [{ ...item, label: null }] })
imp('import lon missing', { items: [{ ...item, lon: undefined }] })
imp('import lon low', { items: [{ ...item, lon: 116 }] })
imp('import lon high', { items: [{ ...item, lon: 117 }] })
imp('import lat missing', { items: [{ ...item, lat: undefined }] })
imp('import lat low', { items: [{ ...item, lat: -1 }] })
imp('import lat high', { items: [{ ...item, lat: 0 }] })
imp('import second item bad', { items: [item, { ...item, lon: 1 }] })
imp('import third item bad kind', { items: [item, item, { ...item, kind: 'x' }] })
imp('import first bad second worse', { items: [{ ...item, lat: 5 }, { ...item, kind: 'x' }] })
imp('import 500 ok', { items: Array.from({ length: 500 }, () => item) })
imp('import 501', { items: Array.from({ length: 501 }, () => item) })
imp('import 501 with a bad one', { items: [...Array.from({ length: 500 }, () => item), { ...item, kind: 'x' }] })
imp('import extra keys', { items: [{ ...item, foo: 1 }], bar: 2 })
imp('import two bad fields', { items: [{ ...item, kind: 'x', lon: 1 }] })

const schemas = { create: createSignSchema, patch: updateSignSchema, import: importSchema, id: signIdSchema, epsg: epsgSchema }
const out = []
for (const k of cases) {
  let input = k.input
  let body = JSON.stringify(k.input)
  if (k.schema === 'epsg') {
    // the form value as the controller reads it: form.get('epsg') ?? undefined
    input = k.input.kind === 'undefined' ? undefined : k.input.kind === 'file' ? new File([''], 'x.dxf') : k.input.value
    body = JSON.stringify(k.input)
  }
  const r = schemas[k.schema].safeParse(input)
  const head = { label: k.label, schema: k.schema, body }
  if (r.success) {
    const value = JSON.parse(JSON.stringify(r.data))
    const keys = k.schema === 'patch' ? Object.keys(r.data) : undefined
    out.push({ ...head, ok: true, value, keys })
  } else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
