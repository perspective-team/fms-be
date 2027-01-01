// Oracle for the Site Editor road and STA bodies (editor-zod.json): the schemas of
// apps/web/src/server/modules/roads/{roads,road-points}.schema.ts (dev) run with the zod of the old repo node_modules
// (read only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts. "en" is CUSTOM for a
// message of the schema: the catalogue translates those, not zod. For a value that parses, "audit" is the parsed value
// (road and STA bodies; ids give the id itself).
// Regenerate (Node 24; the old repo is only read):
//   node internal/road/testdata/editor-zod-oracle.mjs <old repo> > internal/road/testdata/editor-zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const { z } = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href).then((m) => ({ z: m }))

z.config(z.locales.id())

const ROAD_KINDS = ['haul', 'rim', 'ramp', 'dump_ramp', 'access']
const CODE_MSG = 'Kode jalan 2 sampai 16 huruf/angka/strip, mis. JC-01'
const EMPTY_MSG = 'Tidak ada yang diubah'
const CUSTOM = new Set([CODE_MSG, EMPTY_MSG, 'ID ruas tidak valid', 'ID STA tidak valid', 'Isi lon dan lat sekaligus'])
// messages the old catalogue (en.ts) has no English for: the English answer keeps the Indonesian text
const UNTRANSLATED = new Set(['ID simpul tidak valid'])

// siteLon and siteLat of apps/web/src/server/site-bounds.ts for the bka profile (bounds of site-meta.json, MARGIN_DEG)
const [W, S, E, N] = [116.82, -0.64, 116.877496, -0.597268]
const lon = z.number().refine((v) => v >= W - 0.01 && v <= E + 0.01, 'Titik di luar area site')
const lat = z.number().refine((v) => v >= S - 0.01 && v <= N + 0.01, 'Titik di luar area site')

const createRoadSchema = z.object({
  roadCode: z
    .string()
    .trim()
    .transform((s) => s.toUpperCase())
    .pipe(z.string().regex(/^[A-Z0-9][A-Z0-9-]{1,15}$/, CODE_MSG)),
  roadName: z.string().trim().min(1).max(60),
  kind: z.enum(ROAD_KINDS).default('access'),
  speedLimitKmh: z.number().int().min(5).max(80).default(20),
  widthM: z.number().int().min(4).max(60).default(15),
  twoWay: z.boolean().default(true),
  coordinates: z
    .array(z.tuple([lon, lat]))
    .min(2)
    .max(200),
})

const updateRoadSchema = z
  .object({
    roadName: z.string().trim().min(1).max(60),
    kind: z.enum(ROAD_KINDS),
    speedLimitKmh: z.number().int().min(5).max(80),
    widthM: z.number().int().min(4).max(60),
    twoWay: z.boolean(),
    isActive: z.boolean(),
    coordinates: z
      .array(z.tuple([lon, lat]))
      .min(2)
      .max(2000),
    confirmRouteChange: z.boolean(),
  })
  .partial()
  .refine((p) => Object.keys(p).some((k) => k !== 'confirmRouteChange'), EMPTY_MSG)

const roadIdSchema = z.string().regex(/^E[\w-]{1,10}$/, 'ID ruas tidak valid')
const nodeIdSchema = z.string().regex(/^[A-Z0-9_-]{1,20}$/, 'ID simpul tidak valid')
const WAYPOINT_COLORS = ['gf-waypoint', 'chart-1', 'chart-2', 'chart-3', 'chart-4', 'chart-5', 'chart-6']
const moveNodeSchema = z
  .object({
    lon: lon.optional(),
    lat: lat.optional(),
    color: z.enum(WAYPOINT_COLORS).nullable().optional(),
    confirmRouteChange: z.boolean().optional(),
  })
  .refine((p) => (p.lon === undefined) === (p.lat === undefined), 'Isi lon dan lat sekaligus')
  .refine((p) => p.lon !== undefined || p.color !== undefined, EMPTY_MSG)
const createNodeSchema = z.object({
  lon,
  lat,
  color: z.enum(WAYPOINT_COLORS).nullable().optional(),
})

const label = z.string().trim().min(1).max(30)
const createStaSchema = z.object({
  lon,
  lat,
  label: label.optional(),
})
const updateStaSchema = z
  .object({ label, isActive: z.boolean() })
  .partial()
  .refine((p) => Object.keys(p).length > 0, EMPTY_MSG)
const staIdSchema = z.string().regex(/^STA-\d{4}$/, 'ID STA tidak valid')

const schemas = {
  'road-create': createRoadSchema,
  'road-update': updateRoadSchema,
  'road-id': roadIdSchema,
  'node-id': nodeIdSchema,
  'node-move': moveNodeSchema,
  'node-create': createNodeSchema,
  'sta-create': createStaSchema,
  'sta-update': updateStaSchema,
  'sta-id': staIdSchema,
}

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : UNTRANSLATED.has(first.message) ? first.message : z.locales.en().localeError(first)
  return { where, id, en }
}

const A = [116.85, -0.62]
const B = [116.855, -0.615]
const road = { roadCode: ' jc-01 ', roadName: ' Jalan uji ', kind: 'haul', speedLimitKmh: 30, widthM: 12, twoWay: false, coordinates: [A, B] }
const rep = (n, v) => Array.from({ length: n }, () => v)

const sets = [
  ['road-create', road, [
    ['empty', {}], ['null', null], ['array', []], ['string', 'x'], ['number', 5], ['bool', true],
    ['code missing', { ...road, roadCode: undefined }], ['code number', { ...road, roadCode: 5 }], ['code null', { ...road, roadCode: null }],
    ['code empty', { ...road, roadCode: '' }], ['code one char', { ...road, roadCode: 'a' }], ['code dash first', { ...road, roadCode: '-ab' }],
    ['code 16 ok', { ...road, roadCode: 'a'.repeat(16) }], ['code 17', { ...road, roadCode: 'a'.repeat(17) }],
    ['code underscore', { ...road, roadCode: 'ab_c' }], ['code space inside', { ...road, roadCode: 'ab c' }], ['code trimmed lower ok', { ...road, roadCode: '  hr-01  ' }],
    ['code digits ok', { ...road, roadCode: '12' }], ['code sharp s', { ...road, roadCode: 'straße' }],
    ['name missing', { ...road, roadName: undefined }], ['name number', { ...road, roadName: 5 }], ['name blank', { ...road, roadName: '   ' }],
    ['name 60 ok', { ...road, roadName: 'x'.repeat(60) }], ['name 61', { ...road, roadName: 'x'.repeat(61) }], ['name emoji 60 ok', { ...road, roadName: '😀'.repeat(60) }],
    ['kind default', { ...road, kind: undefined }], ['kind bad', { ...road, kind: 'x' }], ['kind null', { ...road, kind: null }], ['kind number', { ...road, kind: 3 }],
    ['kind dump_ramp ok', { ...road, kind: 'dump_ramp' }],
    ['speed default', { ...road, speedLimitKmh: undefined }], ['speed string', { ...road, speedLimitKmh: '30' }], ['speed null', { ...road, speedLimitKmh: null }],
    ['speed float', { ...road, speedLimitKmh: 30.5 }], ['speed 4', { ...road, speedLimitKmh: 4 }], ['speed 5 ok', { ...road, speedLimitKmh: 5 }],
    ['speed 80 ok', { ...road, speedLimitKmh: 80 }], ['speed 81', { ...road, speedLimitKmh: 81 }], ['speed huge', { ...road, speedLimitKmh: 1e300 }],
    ['speed neg huge', { ...road, speedLimitKmh: -1e300 }], ['speed 2^53', { ...road, speedLimitKmh: 9007199254740992 }], ['speed 2^53 minus', { ...road, speedLimitKmh: 9007199254740991 }],
    ['speed neg 2^53', { ...road, speedLimitKmh: -9007199254740992 }], ['speed neg', { ...road, speedLimitKmh: -1 }], ['speed bool', { ...road, speedLimitKmh: true }],
    ['width default', { ...road, widthM: undefined }], ['width 3', { ...road, widthM: 3 }], ['width 61', { ...road, widthM: 61 }], ['width float', { ...road, widthM: 4.5 }],
    ['width string', { ...road, widthM: 'x' }], ['width 4 ok', { ...road, widthM: 4 }], ['width 60 ok', { ...road, widthM: 60 }],
    ['twoWay default', { ...road, twoWay: undefined }], ['twoWay string', { ...road, twoWay: 'true' }], ['twoWay null', { ...road, twoWay: null }],
    ['coords missing', { ...road, coordinates: undefined }], ['coords null', { ...road, coordinates: null }], ['coords object', { ...road, coordinates: {} }],
    ['coords empty', { ...road, coordinates: [] }], ['coords one', { ...road, coordinates: [A] }], ['coords 200 ok', { ...road, coordinates: rep(200, A) }],
    ['coords 201', { ...road, coordinates: rep(201, A) }],
    ['point string', { ...road, coordinates: ['x', B] }], ['point null', { ...road, coordinates: [A, null] }], ['point object', { ...road, coordinates: [A, {}] }],
    ['point empty', { ...road, coordinates: [[], B] }], ['point one', { ...road, coordinates: [[116.85], B] }], ['point three', { ...road, coordinates: [A, [116.85, -0.62, 5]] }],
    ['point four', { ...road, coordinates: [A, [116.85, -0.62, 5, 6]] }],
    ['lon string', { ...road, coordinates: [['116.85', -0.62], B] }], ['lon null', { ...road, coordinates: [[null, -0.62], B] }],
    ['lon low', { ...road, coordinates: [A, [116.8, -0.62]] }], ['lon high', { ...road, coordinates: [A, [116.9, -0.62]] }],
    ['lon edge low', { ...road, coordinates: [[116.81, -0.62], B] }], ['lon edge high', { ...road, coordinates: [[116.887496, -0.62], B] }],
    ['lon old edge high', { ...road, coordinates: [[116.89, -0.62], B] }],
    ['lon just low', { ...road, coordinates: [[116.80999, -0.62], B] }],
    ['lat string', { ...road, coordinates: [A, [116.85, '-0.62']] }], ['lat low', { ...road, coordinates: [A, [116.85, -0.7]] }],
    ['lat high', { ...road, coordinates: [A, [116.85, -0.5]] }], ['lat edge low', { ...road, coordinates: [[116.85, -0.65], B] }],
    ['lat edge high', { ...road, coordinates: [[116.85, -0.587268], B] }], ['lat old edge high ok', { ...road, coordinates: [[116.85, -0.59], B] }], ['lat huge', { ...road, coordinates: [A, [116.85, 1e300]] }],
    ['third point bad', { ...road, coordinates: [A, B, [0, 0]] }],
    ['speed infinity', { __raw: '{"roadCode":"JC-01","roadName":"x","speedLimitKmh":1e999,"coordinates":[[116.85,-0.62],[116.855,-0.615]]}' }],
    ['speed neg infinity', { __raw: '{"roadCode":"JC-01","roadName":"x","speedLimitKmh":-1e999,"coordinates":[[116.85,-0.62],[116.855,-0.615]]}' }],
    ['width infinity', { __raw: '{"roadCode":"JC-01","roadName":"x","widthM":1e999,"coordinates":[[116.85,-0.62],[116.855,-0.615]]}' }],
    ['lon infinity', { __raw: '{"roadCode":"JC-01","roadName":"x","coordinates":[[116.85,-0.62],[1e999,-0.615]]}' }],
    ['lat neg infinity', { __raw: '{"roadCode":"JC-01","roadName":"x","coordinates":[[116.85,-0.62],[116.85,-1e999]]}' }],
    ['speed neg zero', { __raw: '{"roadCode":"JC-01","roadName":"x","speedLimitKmh":-0,"coordinates":[[116.85,-0.62],[116.855,-0.615]]}' }],
    ['duplicate key last wins', { __raw: '{"roadCode":"JC-01","roadName":"a","roadName":"","coordinates":[[116.85,-0.62],[116.855,-0.615]]}' }],
    ['exponent ok', { __raw: '{"roadCode":"JC-01","roadName":"x","speedLimitKmh":3e1,"coordinates":[[1.1685e2,-0.62],[116.855,-0.615]]}' }],
    ['two bad name first', { ...road, roadName: '', speedLimitKmh: 1 }], ['two bad code first', { ...road, roadCode: '!', roadName: '' }],
    ['unknown key ok', { ...road, foo: 1 }], ['defaults only', { roadCode: 'JC-02', roadName: 'N', coordinates: [A, B] }], ['ok', road],
  ]],
  ['road-update', {}, [
    ['empty', {}], ['null', null], ['array', []], ['string', 'x'], ['unknown only', { foo: 1 }],
    ['name only ok', { roadName: ' Baru ' }], ['name blank', { roadName: ' ' }], ['name long', { roadName: 'x'.repeat(61) }], ['name null', { roadName: null }],
    ['kind ok', { kind: 'rim' }], ['kind bad', { kind: 'x' }], ['kind null', { kind: null }],
    ['speed ok', { speedLimitKmh: 40 }], ['speed low', { speedLimitKmh: 4 }], ['speed float', { speedLimitKmh: 1.5 }], ['speed string', { speedLimitKmh: '5' }],
    ['width ok', { widthM: 20 }], ['width high', { widthM: 61 }], ['width null', { widthM: null }],
    ['twoWay false ok', { twoWay: false }], ['twoWay string', { twoWay: 'no' }], ['isActive false ok', { isActive: false }], ['isActive null', { isActive: null }],
    ['all ok', { roadName: 'A', kind: 'ramp', speedLimitKmh: 10, widthM: 8, twoWay: true, isActive: true }],
    ['speed infinity', { __raw: '{"speedLimitKmh":1e999}' }], ['duplicate key', { __raw: '{"roadName":"a","roadName":"b"}' }],
    ['two bad', { roadName: '', kind: 'x' }], ['bad then empty', { kind: 'x', foo: 1 }], ['code ignored', { roadCode: 'ZZ' }],
    ['confirm only', { confirmRouteChange: true }], ['confirm string', { roadName: 'A', confirmRouteChange: 'y' }],
    ['coords ok', { coordinates: [A, B], confirmRouteChange: true }], ['coords one', { coordinates: [A] }],
    ['coords 2000 ok', { coordinates: rep(2000, A) }], ['coords 2001', { coordinates: rep(2001, A) }],
    ['coords null', { coordinates: null }], ['coords point bad', { coordinates: [A, [116.8, -0.62]] }],
    ['coords point short', { coordinates: [A, [116.85]] }], ['coords then name', { coordinates: [A, B], roadName: 'X' }],
  ]],
  ['node-move', {}, [
    ['empty', {}], ['null', null], ['array', []], ['confirm only', { confirmRouteChange: true }],
    ['move ok', { lon: 116.85, lat: -0.62 }], ['move confirm ok', { lon: 116.85, lat: -0.62, confirmRouteChange: true }],
    ['lon only', { lon: 116.85 }], ['lat only', { lat: -0.62 }], ['lon only with color', { lon: 116.85, color: 'chart-1' }],
    ['color only ok', { color: 'chart-2' }], ['color null ok', { color: null }], ['color bad', { color: 'red' }], ['color number', { color: 1 }],
    ['lon low', { lon: 116.8, lat: -0.62 }], ['lat high', { lon: 116.85, lat: -0.5 }], ['lon null', { lon: null, lat: -0.62 }],
    ['lon string', { lon: '116.85', lat: -0.62 }], ['confirm string', { color: 'chart-1', confirmRouteChange: 1 }],
    ['all ok', { lon: 116.85, lat: -0.62, color: 'gf-waypoint', confirmRouteChange: false }],
    ['lon infinity', { __raw: '{"lon":1e999,"lat":-0.62}' }], ['unknown only', { x: 1 }],
  ]],
  ['node-create', {}, [
    ['empty', {}], ['null', null], ['ok', { lon: 116.85, lat: -0.62 }], ['color ok', { lon: 116.85, lat: -0.62, color: 'chart-6' }],
    ['color null ok', { lon: 116.85, lat: -0.62, color: null }], ['color bad', { lon: 116.85, lat: -0.62, color: 'x' }],
    ['lon missing', { lat: -0.62 }], ['lat missing', { lon: 116.85 }], ['lon low', { lon: 116.8, lat: -0.62 }],
    ['lat null', { lon: 116.85, lat: null }], ['confirm ignored ok', { lon: 116.85, lat: -0.62, confirmRouteChange: 'x' }],
  ]],
  ['sta-create', {}, [
    ['empty', {}], ['null', null], ['array', []], ['lon missing', { lat: -0.62 }], ['lat missing', { lon: 116.85 }],
    ['lon string', { lon: '116.85', lat: -0.62 }], ['lon low', { lon: 116.8, lat: -0.62 }], ['lon high', { lon: 116.9, lat: -0.62 }],
    ['lat low', { lon: 116.85, lat: -0.7 }], ['lat high', { lon: 116.85, lat: -0.5 }], ['lat null', { lon: 116.85, lat: null }],
    ['label ok', { lon: 116.85, lat: -0.62, label: ' STA Pos ' }], ['label blank', { lon: 116.85, lat: -0.62, label: '  ' }],
    ['label empty', { lon: 116.85, lat: -0.62, label: '' }], ['label 30 ok', { lon: 116.85, lat: -0.62, label: 'x'.repeat(30) }],
    ['label 31', { lon: 116.85, lat: -0.62, label: 'x'.repeat(31) }], ['label number', { lon: 116.85, lat: -0.62, label: 5 }],
    ['label null', { lon: 116.85, lat: -0.62, label: null }], ['label undefined ok', { lon: 116.85, lat: -0.62, label: undefined }],
    ['label emoji 30 ok', { lon: 116.85, lat: -0.62, label: '😀'.repeat(30) }],
    ['lon infinity', { __raw: '{"lon":1e999,"lat":-0.62}' }], ['lat neg infinity', { __raw: '{"lon":116.85,"lat":-1e999}' }],
    ['two bad', { lon: 1, lat: 1 }], ['ok', { lon: 116.85, lat: -0.62 }],
  ]],
  ['sta-update', {}, [
    ['empty', {}], ['null', null], ['unknown only', { x: 1 }], ['label ok', { label: ' Baru ' }], ['label blank', { label: ' ' }],
    ['label long', { label: 'x'.repeat(31) }], ['label null', { label: null }], ['isActive ok', { isActive: false }], ['isActive string', { isActive: 'x' }],
    ['both ok', { label: 'A', isActive: true }], ['two bad', { label: '', isActive: 5 }],
  ]],
]

const out = []
for (const [schema, , list] of sets) {
  for (const [label, input] of list) {
    // body is what goes on the wire (undefined keys are not sent); __raw is wire text JSON.stringify cannot write
    const raw = input && typeof input === 'object' && '__raw' in input
    const body = raw ? input.__raw : JSON.stringify(input)
    const r = schemas[schema].safeParse(raw ? JSON.parse(body) : input)
    const head = { label: `${schema} ${label}`, schema, body }
    if (r.success) out.push({ ...head, ok: true, audit: JSON.parse(JSON.stringify(r.data)) })
    else out.push({ ...head, ok: false, ...render(r.error) })
  }
}
for (const raw of ['E01', 'E-001', 'E', 'E1', 'E12', 'E_1', 'e01', 'E01234567890', 'E0123456789', 'E1-2', 'E 1', 'N-001', '', 'E01\n', 'Eé']) {
  const r = roadIdSchema.safeParse(raw)
  const head = { label: `road-id ${JSON.stringify(raw)}`, schema: 'road-id', body: raw }
  if (r.success) out.push({ ...head, ok: true, audit: r.data })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['N-001', 'DP_T1', 'J3', 'A', 'n-001', 'N 001', '', 'A'.repeat(20), 'A'.repeat(21), 'N.1', 'N-001\n']) {
  const r = nodeIdSchema.safeParse(raw)
  const head = { label: `node-id ${JSON.stringify(raw)}`, schema: 'node-id', body: raw }
  if (r.success) out.push({ ...head, ok: true, audit: r.data })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['STA-0001', 'STA-1', 'STA-00001', 'sta-0001', 'STA0001', 'STA-000a', '', 'STA-0001\n', 'STA-٠٠٠١']) {
  const r = staIdSchema.safeParse(raw)
  const head = { label: `sta-id ${JSON.stringify(raw)}`, schema: 'sta-id', body: raw }
  if (r.success) out.push({ ...head, ok: true, audit: r.data })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
