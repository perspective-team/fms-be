// Oracle for overlay validation (zod.json): the schemas of apps/web/src/server/modules/site-map/overlay.schema.ts (old
// dev 09a6923) run with the zod of the old repo node_modules (read only), the first issue rendered like zodMessage in
// apps/web/src/server/http.ts. "en" is CUSTOM for a message of the schema (the catalogue translates those).
// Big inputs are written as a spec ({ gen, n }) and built again by the Go test.
// Regenerate (Node 24; the old repo is only read):
//   node internal/overlay/testdata/zod-oracle.mjs <old repo> > internal/overlay/testdata/zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

const OVERLAY_EPSG = [32650, 32651, 32652, 32653, 32750, 32751, 32752, 32753]
const overlayEpsgSchema = z.coerce
  .number()
  .int()
  .refine((n) => OVERLAY_EPSG.includes(n), 'Sistem koordinat tidak didukung')
  .default(32752)
const coord = z.tuple([z.number(), z.number()])
const props = z.object({ elev: z.number().nullable() })
const MAX_ITEMS = 100_000
const overlayDataSchema = z.object({
  type: z.literal('FeatureCollection'),
  features: z
    .array(
      z.object({
        type: z.literal('Feature'),
        properties: props,
        geometry: z.discriminatedUnion('type', [
          z.object({ type: z.literal('LineString'), coordinates: z.array(coord).min(2).max(MAX_ITEMS) }),
          z.object({ type: z.literal('Point'), coordinates: coord }),
        ]),
      }),
    )
    .max(MAX_ITEMS),
})
const createOverlaySchema = z.object({
  name: z.string().trim().min(1).max(80),
  epsg: overlayEpsgSchema,
  fileName: z.string().trim().min(1).max(255),
  data: overlayDataSchema,
})
const updateOverlaySchema = z.object({ isVisible: z.boolean() })
const overlayIdSchema = z.string().regex(/^OV-\d{4,}$/, 'ID overlay tidak valid')
const CUSTOM = new Set(['Sistem koordinat tidak didukung', 'ID overlay tidak valid'])

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const point = { type: 'Feature', properties: { elev: null }, geometry: { type: 'Point', coordinates: [116.85, -0.62] } }
const line = {
  type: 'Feature',
  properties: { elev: 270.5 },
  geometry: { type: 'LineString', coordinates: [[116.85, -0.62], [116.86, -0.61]] },
}
const fc = (features) => ({ type: 'FeatureCollection', features })
const base = { name: 'Desain', epsg: 32750, fileName: 'desain.dxf', data: fc([point]) }
const withData = (data) => ({ ...base, data })
const withFeature = (f) => withData(fc([f]))
const withGeom = (geometry) => withFeature({ ...point, geometry })

// generated big inputs (same builders in the Go test)
const gens = {
  features: (n) => withData(fc(Array.from({ length: n }, () => point))),
  coords: (n) => withGeom({ type: 'LineString', coordinates: Array.from({ length: n }, () => [116.85, -0.62]) }),
  'features-bad-last': (n) =>
    withData(fc([...Array.from({ length: n - 1 }, () => point), { ...point, type: 'X' }])),
}

const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })
const c = (label, input) => add('create', label, input)
const gen = (label, g, n) => cases.push({ schema: 'create', label, gen: g, n, input: gens[g](n) })

c('ok point', base)
c('ok line', withFeature(line))
c('ok mixed', withData(fc([line, point, line])))
c('ok empty features', withData(fc([])))
c('null', null)
c('array', [])
c('string', 'x')
c('empty object', {})
c('name missing', { ...base, name: undefined })
c('name number', { ...base, name: 5 })
c('name null', { ...base, name: null })
c('name empty', { ...base, name: '' })
c('name spaces', { ...base, name: '   ' })
c('name trimmed', { ...base, name: '  Pit A  ' })
c('name 80', { ...base, name: 'x'.repeat(80) })
c('name 81', { ...base, name: 'x'.repeat(81) })
c('name 80 padded', { ...base, name: ` ${'x'.repeat(80)} ` })
c('name emoji 80', { ...base, name: '\u{1F6A7}'.repeat(80) })
c('name emoji 81', { ...base, name: '\u{1F6A7}'.repeat(81) })
c('epsg missing', { ...base, epsg: undefined })
for (const e of [32650, 32651, 32652, 32653, 32751, 32752, 32753, '32752', ' 32750 ', [32750], ['32751'], [[32752]]])
  c(`epsg ok ${JSON.stringify(e)}`, { ...base, epsg: e })
for (const e of [4326, 32749, 0, -32750, 32750.5, null, true, false, '', 'abc', [], [1, 2], {}, [null], '1e400', 9007199254740993, -9007199254740993, '0x7FEE', 'Infinity'])
  c(`epsg ${JSON.stringify(e)}`, { ...base, epsg: e })
c('fileName missing', { ...base, fileName: undefined })
c('fileName empty', { ...base, fileName: '' })
c('fileName spaces', { ...base, fileName: '  ' })
c('fileName number', { ...base, fileName: 1 })
c('fileName 255', { ...base, fileName: 'x'.repeat(255) })
c('fileName 256', { ...base, fileName: 'x'.repeat(256) })
c('fileName trimmed', { ...base, fileName: ' a.dxf ' })
c('data missing', { ...base, data: undefined })
c('data null', withData(null))
c('data array', withData([]))
c('data string', withData('x'))
c('data empty object', withData({}))
c('data type missing', withData({ features: [point] }))
c('data type wrong', withData({ type: 'Feature', features: [point] }))
c('data type number', withData({ type: 1, features: [point] }))
c('data type null', withData({ type: null, features: [point] }))
c('features missing', withData({ type: 'FeatureCollection' }))
c('features object', withData({ type: 'FeatureCollection', features: {} }))
c('features null', withData({ type: 'FeatureCollection', features: null }))
c('feature null', withData(fc([null])))
c('feature number', withData(fc([1])))
c('feature array', withData(fc([[]])))
c('feature empty', withData(fc([{}])))
c('feature type wrong', withFeature({ ...point, type: 'X' }))
c('feature type missing', withFeature({ ...point, type: undefined }))
c('feature properties missing', withFeature({ ...point, properties: undefined }))
c('feature properties null', withFeature({ ...point, properties: null }))
c('feature properties array', withFeature({ ...point, properties: [] }))
c('elev missing', withFeature({ ...point, properties: {} }))
c('elev string', withFeature({ ...point, properties: { elev: '5' } }))
c('elev bool', withFeature({ ...point, properties: { elev: true } }))
c('elev number', withFeature({ ...point, properties: { elev: 12.5 } }))
c('elev huge', withFeature({ ...point, properties: { elev: 1e300 } }))
c('properties extra dropped', withFeature({ ...point, properties: { elev: 1, layer: 'A' } }))
c('feature extra keys dropped', withFeature({ ...point, id: 5, bbox: [1, 2] }))
c('geometry missing', withFeature({ ...point, geometry: undefined }))
c('geometry null', withGeom(null))
c('geometry array', withGeom([]))
c('geometry string', withGeom('x'))
c('geometry empty', withGeom({}))
c('geometry type wrong', withGeom({ type: 'Polygon', coordinates: [] }))
c('geometry type number', withGeom({ type: 1, coordinates: [1, 2] }))
c('geometry type null', withGeom({ type: null, coordinates: [1, 2] }))
c('geometry type lower', withGeom({ type: 'point', coordinates: [1, 2] }))
c('point coords missing', withGeom({ type: 'Point' }))
c('point coords null', withGeom({ type: 'Point', coordinates: null }))
c('point coords object', withGeom({ type: 'Point', coordinates: {} }))
c('point coords empty', withGeom({ type: 'Point', coordinates: [] }))
c('point coords one', withGeom({ type: 'Point', coordinates: [1] }))
c('point coords three', withGeom({ type: 'Point', coordinates: [1, 2, 3] }))
c('point coords four', withGeom({ type: 'Point', coordinates: [1, 2, 3, 4] }))
c('point coords string', withGeom({ type: 'Point', coordinates: ['1', 2] }))
c('point coords y string', withGeom({ type: 'Point', coordinates: [1, '2'] }))
c('point coords null item', withGeom({ type: 'Point', coordinates: [null, 2] }))
c('point coords nested', withGeom({ type: 'Point', coordinates: [[1, 2]] }))
c('point coords string whole', withGeom({ type: 'Point', coordinates: '1,2' }))
c('point extra keys', withGeom({ type: 'Point', coordinates: [1, 2], foo: 1 }))
c('line coords missing', withGeom({ type: 'LineString' }))
c('line coords null', withGeom({ type: 'LineString', coordinates: null }))
c('line coords empty', withGeom({ type: 'LineString', coordinates: [] }))
c('line coords one', withGeom({ type: 'LineString', coordinates: [[1, 2]] }))
c('line coords flat', withGeom({ type: 'LineString', coordinates: [1, 2] }))
c('line coords bad item', withGeom({ type: 'LineString', coordinates: [[1, 2], [3]] }))
c('line coords bad item first', withGeom({ type: 'LineString', coordinates: [['a', 2], [3, 4]] }))
c('line coords one bad', withGeom({ type: 'LineString', coordinates: [[1]] }))
c('line coords item three', withGeom({ type: 'LineString', coordinates: [[1, 2], [3, 4, 5]] }))
c('line coords item null', withGeom({ type: 'LineString', coordinates: [[1, 2], null] }))
c('second feature bad', withData(fc([point, { ...point, properties: { elev: 'x' } }])))
c('two bad: type and features', withData({ type: 'X', features: null }))
c('two bad: name and data', { ...base, name: '', data: null })
c('two bad: epsg and fileName', { ...base, epsg: 1, fileName: '' })
c('feature bad type and geometry', withFeature({ type: 'X', properties: {}, geometry: null }))
c('geometry point with line coords', withGeom({ type: 'Point', coordinates: [[1, 2], [3, 4]] }))
c('geometry line with point coords', withGeom({ type: 'LineString', coordinates: [1, 2] }))
c('extra top keys', { ...base, foo: 1 })
c('data extra keys', withData({ ...fc([point]), bbox: [1, 2, 3, 4], name: 'x' }))
gen('100000 features', 'features', 100_000)
gen('100001 features', 'features', 100_001)
gen('100001 features last bad', 'features-bad-last', 100_001)
gen('100000 coords', 'coords', 100_000)
gen('100001 coords', 'coords', 100_001)

const p = (label, input) => add('patch', label, input)
p('true', { isVisible: true })
p('false', { isVisible: false })
p('empty', {})
p('null', null)
p('array', [])
p('string', 'x')
p('isVisible string', { isVisible: 'true' })
p('isVisible number', { isVisible: 1 })
p('isVisible null', { isVisible: null })
p('extra keys', { isVisible: true, name: 'x' })

for (const raw of ['OV-0001', 'OV-9999', 'OV-12345', 'OV-0000', 'ov-0001', 'OV-001', 'OV-000a', 'OV-0001 ', ' OV-0001', 'OV-0001\n', 'BM-0001', '', 'OV-١٢٣٤', 'OV-0001x'])
  add('id', `id ${JSON.stringify(raw)}`, raw)

const epsg = (label, input) => add('epsg', label, input)
epsg('epsg missing', { kind: 'undefined' })
for (const s of ['32750', '32752', '32653', ' 32751 ', '3.2752e4', '+32752', '0x7FF0', '32752.0'])
  epsg(`epsg ok ${JSON.stringify(s)}`, { kind: 'string', value: s })
for (const s of ['', ' ', 'abc', '4326', '32749', '0', '32752.5', 'Infinity', '-Infinity', 'NaN', '1e400', '9007199254740993', '-9007199254740993'])
  epsg(`epsg ${JSON.stringify(s)}`, { kind: 'string', value: s })
epsg('epsg file part', { kind: 'file' })

const schemas = { create: createOverlaySchema, patch: updateOverlaySchema, id: overlayIdSchema, epsg: overlayEpsgSchema }
const out = []
for (const k of cases) {
  let input = k.input
  let body
  if (k.schema === 'epsg') {
    input = k.input.kind === 'undefined' ? undefined : k.input.kind === 'file' ? new File([''], 'x.dxf') : k.input.value
    body = JSON.stringify(k.input)
  } else if (k.gen) {
    // JSON round trip like parseJson
    input = JSON.parse(JSON.stringify(k.input))
  } else {
    body = JSON.stringify(k.input)
    input = body === undefined ? undefined : JSON.parse(body)
  }
  const r = schemas[k.schema].safeParse(input)
  const head = k.gen ? { label: k.label, schema: k.schema, gen: k.gen, n: k.n } : { label: k.label, schema: k.schema, body }
  if (r.success) {
    const value = k.gen ? { features: r.data.data.features.length } : JSON.parse(JSON.stringify(r.data))
    out.push({ ...head, ok: true, value })
  } else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
