// Oracle for the Site Editor geofence bodies (editor-zod.json): the schemas of
// apps/web/src/server/modules/geofences/geofences.schema.ts (dev) run with the zod of the old repo node_modules
// (read only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts. "en" is CUSTOM for a
// message of the schema: the catalogue translates those, not zod. For a value that parses, "audit" is the parsed value
// (ids give the id itself).
// Regenerate (Node 24; the old repo is only read):
//   node internal/geofence/testdata/editor-zod-oracle.mjs <old repo> > internal/geofence/testdata/editor-zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

// ---- copy of geofences.schema.ts (dev) ----
const UNIT_ID_RE = /^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/
const URGENT_TARGET_UNITS = ['rit', 'volume']
const GEOFENCE_TYPES = ['loading', 'dumping', 'checkpoint', 'speed_zone', 'restricted', 'facility', 'destination']
const geofenceIdSchema = z.string().regex(/^GF-[A-Z0-9-]+$/, 'ID geofence tidak valid')
// siteLon and siteLat of apps/web/src/server/site-bounds.ts for the bka profile (bounds of site-meta.json, MARGIN_DEG)
const [W, S, E, N] = [116.82, -0.64, 116.877496, -0.597268]
const lon = z.number().refine((v) => v >= W - 0.01 && v <= E + 0.01, 'Titik di luar area site')
const lat = z.number().refine((v) => v >= S - 0.01 && v <= N + 0.01, 'Titik di luar area site')
const position = z.tuple([lon, lat])
const ringSchema = z
  .array(position)
  .min(4)
  .max(201)
  .refine(
    (ring) => {
      const a = ring[0]
      const b = ring[ring.length - 1]
      return a !== undefined && b !== undefined && a[0] === b[0] && a[1] === b[1]
    },
    { message: 'Polygon belum tertutup. Tutup bentuk dengan klik titik pertama' },
  )
const polygonSchema = z.object({ type: z.literal('Polygon'), coordinates: z.tuple([ringSchema]) })
const multiPolygonSchema = z.object({
  type: z.literal('MultiPolygon'),
  coordinates: z
    .array(z.tuple([ringSchema]))
    .min(1)
    .max(8),
})
const shapeSchema = z.union([
  z.object({ kind: z.literal('polygon') }),
  z.object({ kind: z.literal('circle'), center: position, radiusM: z.number().min(10).max(2000) }),
])
const fields = {
  name: z.string().trim().min(3, 'Nama minimal 3 huruf').max(80),
  type: z.enum(GEOFENCE_TYPES),
  speedLimitKmh: z.number().int().min(5).max(80).nullable(),
  materialCode: z.string().max(20).nullable(),
  loaderUnitId: z.string().regex(UNIT_ID_RE, 'Excavator tidak valid').nullable(),
  loadMin: z
    .number()
    .min(0.5, 'Waktu muat minimal 0,5 menit')
    .max(30, 'Waktu muat maksimal 30 menit')
    .nullable(),
  isActive: z.boolean(),
  urgent: z.boolean(),
  urgentTarget: z
    .object({ unit: z.enum(URGENT_TARGET_UNITS), value: z.number().positive().max(1_000_000) })
    .nullable(),
  geometry: z.union([polygonSchema, multiPolygonSchema]),
  shape: shapeSchema,
}
const needsLimit = (o) => o.type !== 'speed_zone' || (o.speedLimitKmh ?? null) !== null
const createGeofenceSchema = z
  .object({
    ...fields,
    speedLimitKmh: fields.speedLimitKmh.default(null),
    materialCode: fields.materialCode.default(null),
    loaderUnitId: fields.loaderUnitId.default(null),
    loadMin: fields.loadMin.default(null),
    isActive: fields.isActive.default(true),
    urgent: fields.urgent.default(false),
    urgentTarget: fields.urgentTarget.default(null),
    shape: fields.shape.default({ kind: 'polygon' }),
    parentId: geofenceIdSchema.nullable().default(null),
  })
  .refine(needsLimit, { message: 'Zona batas kecepatan wajib punya batas kecepatan', path: ['speedLimitKmh'] })
  .refine((o) => (o.type === 'destination') === (o.parentId !== null), {
    message: 'Kotak antrean wajib punya area kerja',
    path: ['parentId'],
  })
  .refine((o) => !o.urgent || o.type === 'dumping', {
    message: 'Request material cuma untuk processor',
    path: ['urgent'],
  })
  .refine((o) => !o.urgent || o.materialCode !== null, {
    message: 'Request material wajib punya material',
    path: ['materialCode'],
  })
  .refine((o) => o.urgent || o.urgentTarget === null, {
    message: 'Target hanya untuk request material',
    path: ['urgentTarget'],
  })
const updateGeofenceSchema = z
  .object({
    name: fields.name.optional(),
    type: fields.type.exclude(['destination']).optional(),
    speedLimitKmh: fields.speedLimitKmh.optional(),
    materialCode: fields.materialCode.optional(),
    loaderUnitId: fields.loaderUnitId.optional(),
    loadMin: fields.loadMin.optional(),
    isActive: fields.isActive.optional(),
    urgent: fields.urgent.optional(),
    urgentTarget: fields.urgentTarget.optional(),
    geometry: fields.geometry.optional(),
    shape: fields.shape.optional(),
    nodeId: z
      .string()
      .regex(/^[A-Z0-9_]{2,12}$/, 'Titik tidak valid')
      .nullable()
      .optional(),
    confirmRouteChange: z.boolean().optional(),
    moveRoadEnd: z.boolean().optional(),
    expectUpdatedAt: z.iso.datetime({ offset: true }).optional(),
  })
  .refine(
    (o) => Object.keys(o).some((k) => !['expectUpdatedAt', 'confirmRouteChange', 'moveRoadEnd'].includes(k)),
    {
      message: 'Tidak ada yang diubah',
    },
  )
// ---- end of copy ----

const CUSTOM = new Set([
  'ID geofence tidak valid',
  'Polygon belum tertutup. Tutup bentuk dengan klik titik pertama',
  'Nama minimal 3 huruf',
  'Excavator tidak valid',
  'Zona batas kecepatan wajib punya batas kecepatan',
  'Kotak antrean wajib punya area kerja',
  'Titik tidak valid',
  'Tidak ada yang diubah',
  'Waktu muat minimal 0,5 menit',
  'Waktu muat maksimal 30 menit',
  'Request material cuma untuk processor',
  'Request material wajib punya material',
  'Target hanya untuk request material',
])

const schemas = { create: createGeofenceSchema, update: updateGeofenceSchema, id: geofenceIdSchema }

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const P = [
  [116.85, -0.62],
  [116.851, -0.62],
  [116.851, -0.621],
  [116.85, -0.621],
  [116.85, -0.62],
]
const POLY = { type: 'Polygon', coordinates: [P] }
const MULTI = { type: 'MultiPolygon', coordinates: [[P], [P]] }
const base = { name: ' Area uji ', type: 'loading', geometry: POLY }
const ringOf = (n) => [...Array.from({ length: n - 1 }, (_, i) => [116.85 + i * 1e-5, -0.62]), [116.85, -0.62]]
const at = (i, v) => P.map((p, j) => (j === i ? v : p))
const circle = { kind: 'circle', center: [116.85, -0.62], radiusM: 50 }

const createCases = [
  ['empty', {}], ['null', null], ['array', []], ['string', 'x'],
  ['ok', base], ['ok multi', { ...base, geometry: MULTI }],
  ['ok all', { ...base, type: 'speed_zone', speedLimitKmh: 30, materialCode: 'OB', loaderUnitId: 'EX 01', isActive: false, shape: circle }],
  ['name missing', { ...base, name: undefined }], ['name number', { ...base, name: 5 }], ['name null', { ...base, name: null }],
  ['name 2', { ...base, name: ' ab ' }], ['name 3 ok', { ...base, name: 'abc' }], ['name 80 ok', { ...base, name: 'x'.repeat(80) }],
  ['name 81', { ...base, name: 'x'.repeat(81) }], ['name emoji 3 ok', { ...base, name: '😀😀😀' }], ['name blank', { ...base, name: '    ' }],
  ['type missing', { ...base, type: undefined }], ['type bad', { ...base, type: 'x' }], ['type null', { ...base, type: null }], ['type number', { ...base, type: 1 }],
  ['type destination no parent', { ...base, type: 'destination' }],
  ['type destination ok', { ...base, type: 'destination', parentId: 'GF-LZ-01' }],
  ['parent on loading', { ...base, parentId: 'GF-LZ-01' }], ['parent bad', { ...base, type: 'destination', parentId: 'gf-1' }],
  ['parent number', { ...base, type: 'destination', parentId: 5 }], ['parent null ok', { ...base, parentId: null }],
  ['speed zone no limit', { ...base, type: 'speed_zone' }], ['speed zone null limit', { ...base, type: 'speed_zone', speedLimitKmh: null }],
  ['speed zone both refines', { ...base, type: 'speed_zone', parentId: 'GF-LZ-01' }],
  ['speed string', { ...base, speedLimitKmh: '30' }], ['speed float', { ...base, speedLimitKmh: 30.5 }], ['speed 4', { ...base, speedLimitKmh: 4 }],
  ['speed 81', { ...base, speedLimitKmh: 81 }], ['speed 5 ok', { ...base, speedLimitKmh: 5 }], ['speed 80 ok', { ...base, speedLimitKmh: 80 }],
  ['speed huge', { ...base, speedLimitKmh: 1e300 }], ['speed 2^53', { ...base, speedLimitKmh: 9007199254740992 }], ['speed bool', { ...base, speedLimitKmh: true }],
  ['material 20 ok', { ...base, materialCode: 'x'.repeat(20) }], ['material 21', { ...base, materialCode: 'x'.repeat(21) }],
  ['material number', { ...base, materialCode: 5 }], ['material empty ok', { ...base, materialCode: '' }], ['material emoji 20 ok', { ...base, materialCode: '😀'.repeat(20) }],
  ['loader bad', { ...base, loaderUnitId: 'EX01' }], ['loader number', { ...base, loaderUnitId: 1 }], ['loader dash ok', { ...base, loaderUnitId: 'EX-05' }],
  ['loader lower', { ...base, loaderUnitId: 'ex 01' }], ['loader null ok', { ...base, loaderUnitId: null }],
  ['active string', { ...base, isActive: 'true' }], ['active null', { ...base, isActive: null }],
  ['geometry missing', { ...base, geometry: undefined }], ['geometry null', { ...base, geometry: null }], ['geometry string', { ...base, geometry: 'x' }],
  ['geometry array', { ...base, geometry: [] }], ['geometry empty object', { ...base, geometry: {} }],
  ['geometry type bad', { ...base, geometry: { type: 'Point', coordinates: [P] } }],
  ['geometry type missing', { ...base, geometry: { coordinates: [P] } }],
  ['poly coords missing', { ...base, geometry: { type: 'Polygon' } }], ['poly coords null', { ...base, geometry: { type: 'Polygon', coordinates: null } }],
  ['poly coords empty', { ...base, geometry: { type: 'Polygon', coordinates: [] } }],
  ['poly two rings', { ...base, geometry: { type: 'Polygon', coordinates: [P, P] } }],
  ['poly ring string', { ...base, geometry: { type: 'Polygon', coordinates: ['x'] } }],
  ['poly ring 3', { ...base, geometry: { type: 'Polygon', coordinates: [P.slice(0, 2).concat([P[0]])] } }],
  ['poly ring 4 ok', { ...base, geometry: { type: 'Polygon', coordinates: [ringOf(4)] } }],
  ['poly ring 201 ok', { ...base, geometry: { type: 'Polygon', coordinates: [ringOf(201)] } }],
  ['poly ring 202', { ...base, geometry: { type: 'Polygon', coordinates: [ringOf(202)] } }],
  ['poly ring open', { ...base, geometry: { type: 'Polygon', coordinates: [at(4, [116.852, -0.62])] } }],
  ['poly ring open 3', { ...base, geometry: { type: 'Polygon', coordinates: [P.slice(0, 3)] } }],
  ['poly ring empty', { ...base, geometry: { type: 'Polygon', coordinates: [[]] } }],
  ['poly point string', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, 'x')] } }],
  ['poly point short', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, [116.85])] } }],
  ['poly point long', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, [116.85, -0.62, 1])] } }],
  ['poly lon low', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, [116.8, -0.62])] } }],
  ['poly lon old edge', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, [116.89, -0.62])] } }],
  ['poly corner edges', { ...base, geometry: { type: 'Polygon', coordinates: [at(1, [116.887496, -0.587268])] } }],
  ['poly lat high', { ...base, geometry: { type: 'Polygon', coordinates: [at(2, [116.85, -0.5])] } }],
  ['poly lon string', { ...base, geometry: { type: 'Polygon', coordinates: [at(2, ['116.85', -0.62])] } }],
  ['poly first lon low', { ...base, geometry: { type: 'Polygon', coordinates: [at(0, [116.8, -0.62])] } }],
  ['poly lon low and open', { ...base, geometry: { type: 'Polygon', coordinates: [at(0, [116.8, -0.62])].map((r) => r.slice(0, 4)) } }],
  ['poly 3 and bad point', { ...base, geometry: { type: 'Polygon', coordinates: [[P[0], [116.8, -0.62], P[0]]] } }],
  ['multi coords empty', { ...base, geometry: { type: 'MultiPolygon', coordinates: [] } }],
  ['multi 8 ok', { ...base, geometry: { type: 'MultiPolygon', coordinates: Array.from({ length: 8 }, () => [P]) } }],
  ['multi 9', { ...base, geometry: { type: 'MultiPolygon', coordinates: Array.from({ length: 9 }, () => [P]) } }],
  ['multi polygon string', { ...base, geometry: { type: 'MultiPolygon', coordinates: ['x'] } }],
  ['multi ring bad', { ...base, geometry: { type: 'MultiPolygon', coordinates: [[P], [at(1, [116.8, -0.62])]] } }],
  ['multi ring open', { ...base, geometry: { type: 'MultiPolygon', coordinates: [[at(4, [116.852, -0.62])]] } }],
  ['multi with polygon coords', { ...base, geometry: { type: 'MultiPolygon', coordinates: [P] } }],
  ['polygon with multi coords', { ...base, geometry: { type: 'Polygon', coordinates: [[P]] } }],
  ['geometry extra key ok', { ...base, geometry: { ...POLY, bbox: [1] } }],
  ['shape null', { ...base, shape: null }], ['shape string', { ...base, shape: 'x' }], ['shape empty', { ...base, shape: {} }],
  ['shape kind bad', { ...base, shape: { kind: 'x' } }], ['shape polygon ok', { ...base, shape: { kind: 'polygon' } }],
  ['shape circle ok', { ...base, shape: circle }], ['shape circle no center', { ...base, shape: { kind: 'circle', radiusM: 50 } }],
  ['shape circle center bad', { ...base, shape: { ...circle, center: [116.8, -0.62] } }],
  ['shape circle radius 9', { ...base, shape: { ...circle, radiusM: 9 } }], ['shape circle radius 2001', { ...base, shape: { ...circle, radiusM: 2001 } }],
  ['shape circle radius string', { ...base, shape: { ...circle, radiusM: '50' } }], ['shape circle radius float ok', { ...base, shape: { ...circle, radiusM: 10.5 } }],
  ['shape polygon extra ok', { ...base, shape: { kind: 'polygon', center: 1 } }],
  ['two bad name first', { ...base, name: '', type: 'x' }], ['bad type and geometry', { ...base, type: 'x', geometry: null }],
  ['speed infinity', { __raw: '{"name":"Area","type":"loading","speedLimitKmh":1e999,"geometry":{"type":"Polygon","coordinates":[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}' }],
  ['lon infinity', { __raw: '{"name":"Area","type":"loading","geometry":{"type":"Polygon","coordinates":[[[1e999,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}' }],
  ['radius infinity', { __raw: '{"name":"Area","type":"loading","shape":{"kind":"circle","center":[116.85,-0.62],"radiusM":1e999},"geometry":{"type":"Polygon","coordinates":[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}' }],
  ['unknown key ok', { ...base, foo: 1, nodeId: 'X' }],
  ['loadMin ok', { ...base, loadMin: 2.5 }], ['loadMin null ok', { ...base, loadMin: null }],
  ['loadMin 0.4', { ...base, loadMin: 0.4 }], ['loadMin 31', { ...base, loadMin: 31 }], ['loadMin string', { ...base, loadMin: '2' }],
  ['loadMin 0.5 ok', { ...base, loadMin: 0.5 }], ['loadMin 30 ok', { ...base, loadMin: 30 }],
  ['loadMin infinity', { __raw: '{"name":"Area","type":"loading","loadMin":1e999,"geometry":{"type":"Polygon","coordinates":[[[116.85,-0.62],[116.851,-0.62],[116.851,-0.621],[116.85,-0.62]]]}}' }],
  ['urgent string', { ...base, urgent: 'true' }], ['urgent null', { ...base, urgent: null }],
  ['urgent on loading', { ...base, urgent: true, materialCode: 'OB' }],
  ['urgent no material', { ...base, type: 'dumping', urgent: true }],
  ['urgent ok', { ...base, type: 'dumping', urgent: true, materialCode: 'OB' }],
  ['urgent target ok', { ...base, type: 'dumping', urgent: true, materialCode: 'OB', urgentTarget: { unit: 'rit', value: 40 } }],
  ['urgent target volume ok', { ...base, type: 'dumping', urgent: true, materialCode: 'OB', urgentTarget: { unit: 'volume', value: 1200.5, x: 1 } }],
  ['target without urgent', { ...base, urgentTarget: { unit: 'rit', value: 4 } }],
  ['target null ok', { ...base, urgentTarget: null }],
  ['target string', { ...base, urgentTarget: 'x' }], ['target array', { ...base, urgentTarget: [] }],
  ['target unit bad', { ...base, urgentTarget: { unit: 'ton', value: 4 } }],
  ['target unit missing', { ...base, urgentTarget: { value: 4 } }],
  ['target value 0', { ...base, urgentTarget: { unit: 'rit', value: 0 } }],
  ['target value negative', { ...base, urgentTarget: { unit: 'rit', value: -1 } }],
  ['target value big', { ...base, urgentTarget: { unit: 'rit', value: 1000001 } }],
  ['target value string', { ...base, urgentTarget: { unit: 'rit', value: '4' } }],
  ['target value missing', { ...base, urgentTarget: { unit: 'rit' } }],
  ['target both bad', { ...base, urgentTarget: { unit: 'x', value: 0 } }],
  ['urgent type and target', { ...base, urgent: true, urgentTarget: { unit: 'rit', value: 4 } }],
  ['urgent all refines', { ...base, type: 'speed_zone', urgent: true }],
]

const updateCases = [
  ['empty', {}], ['null', null], ['array', []], ['unknown only', { foo: 1 }],
  ['expect only', { expectUpdatedAt: '2026-01-01T00:00:00.000Z' }], ['confirm only', { confirmRouteChange: true }],
  ['expect and confirm', { expectUpdatedAt: '2026-01-01T00:00:00Z', confirmRouteChange: false }],
  ['name ok', { name: ' Baru ' }], ['name short', { name: 'ab' }], ['name null', { name: null }],
  ['type ok', { type: 'restricted' }], ['type destination', { type: 'destination' }], ['type bad', { type: 'x' }], ['type null', { type: null }],
  ['speed null ok', { speedLimitKmh: null }], ['speed 4', { speedLimitKmh: 4 }], ['speed ok', { speedLimitKmh: 40 }],
  ['material null ok', { materialCode: null }], ['material long', { materialCode: 'x'.repeat(21) }],
  ['loader null ok', { loaderUnitId: null }], ['loader bad', { loaderUnitId: 'x' }],
  ['active ok', { isActive: false }], ['active null', { isActive: null }],
  ['geometry ok', { geometry: POLY }], ['geometry null', { geometry: null }], ['geometry bad', { geometry: { type: 'Polygon', coordinates: [P.slice(0, 3)] } }],
  ['shape ok', { shape: circle }], ['shape null', { shape: null }], ['shape bad', { shape: { kind: 'circle' } }],
  ['node ok', { nodeId: 'DT_IN' }], ['node null ok', { nodeId: null }], ['node lower', { nodeId: 'dt in' }], ['node short', { nodeId: 'A' }],
  ['node 12 ok', { nodeId: 'A'.repeat(12) }], ['node 13', { nodeId: 'A'.repeat(13) }], ['node number', { nodeId: 5 }], ['node dash', { nodeId: 'N-001' }],
  ['confirm string', { name: 'Abc', confirmRouteChange: 'yes' }], ['confirm null', { name: 'Abc', confirmRouteChange: null }],
  ['expect bad', { name: 'Abc', expectUpdatedAt: 'kemarin' }], ['expect null', { name: 'Abc', expectUpdatedAt: null }],
  ['expect no offset', { name: 'Abc', expectUpdatedAt: '2026-01-01T00:00:00' }],
  ['expect offset ok', { name: 'Abc', expectUpdatedAt: '2026-01-01T08:00:00+08:00' }],
  ['expect offset compact', { name: 'Abc', expectUpdatedAt: '2026-01-01T08:00:00+0800' }],
  ['expect offset hours', { name: 'Abc', expectUpdatedAt: '2026-01-01T08:00:00+08' }],
  ['expect micro ok', { name: 'Abc', expectUpdatedAt: '2026-01-01T00:00:00.123456Z' }],
  ['expect lower z', { name: 'Abc', expectUpdatedAt: '2026-01-01t00:00:00z' }],
  ['expect date only', { name: 'Abc', expectUpdatedAt: '2026-01-01' }],
  ['expect no seconds', { name: 'Abc', expectUpdatedAt: '2026-01-01T00:00Z' }],
  ['expect month 13', { name: 'Abc', expectUpdatedAt: '2026-13-01T00:00:00Z' }],
  ['expect feb 30', { name: 'Abc', expectUpdatedAt: '2026-02-30T00:00:00Z' }],
  ['expect feb 29 leap', { name: 'Abc', expectUpdatedAt: '2024-02-29T00:00:00Z' }],
  ['expect hour 24', { name: 'Abc', expectUpdatedAt: '2026-01-01T24:00:00Z' }],
  ['expect space', { name: 'Abc', expectUpdatedAt: '2026-01-01 00:00:00Z' }],
  ['expect only bad', { expectUpdatedAt: 'x' }],
  ['two bad', { name: '', type: 'x' }], ['bad then empty', { type: 'x', foo: 1 }],
  ['parent ignored', { parentId: 'GF-LZ-01' }], ['speed infinity', { __raw: '{"speedLimitKmh":1e999}' }],
  ['all ok', { name: 'Abc', type: 'dumping', speedLimitKmh: 20, materialCode: 'OB', loaderUnitId: 'EX 05', isActive: true, geometry: MULTI, shape: { kind: 'polygon' }, nodeId: 'DP_T1', confirmRouteChange: true, expectUpdatedAt: '2026-01-01T00:00:00.000Z' }],
  ['undefined values ok', { __raw: '{"name":"Abc"}' }],
  ['moveRoadEnd only', { moveRoadEnd: false }], ['moveRoadEnd and expect', { moveRoadEnd: true, expectUpdatedAt: '2026-01-01T00:00:00Z' }],
  ['moveRoadEnd string', { name: 'Abc', moveRoadEnd: 'no' }], ['moveRoadEnd ok', { geometry: POLY, moveRoadEnd: false }],
  ['loadMin ok', { loadMin: 3 }], ['loadMin null ok', { loadMin: null }], ['loadMin low', { loadMin: 0.1 }], ['loadMin high', { loadMin: 40 }],
  ['urgent ok', { urgent: true }], ['urgent off ok', { urgent: false }], ['urgent null', { urgent: null }],
  ['target ok', { urgentTarget: { unit: 'volume', value: 10 } }], ['target null ok', { urgentTarget: null }],
  ['target bad', { urgentTarget: { unit: 'rit', value: 0 } }], ['target without urgent ok', { name: 'Abc', urgentTarget: { unit: 'rit', value: 2 } }],
  ['all new ok', { loadMin: 1, urgent: true, urgentTarget: { unit: 'rit', value: 5 }, moveRoadEnd: true, nodeId: 'DP_T1' }],
]

const out = []
for (const [schema, list] of [['create', createCases], ['update', updateCases]]) {
  for (const [label, input] of list) {
    // body is what goes on the wire (undefined keys are not sent); __raw is wire text JSON.stringify cannot write
    const raw = input && typeof input === 'object' && '__raw' in input
    const body = raw ? input.__raw : JSON.stringify(input)
    const r = schemas[schema].safeParse(JSON.parse(body))
    const head = { label: `${schema} ${label}`, schema, body }
    if (r.success) out.push({ ...head, ok: true, audit: JSON.parse(JSON.stringify(r.data)) })
    else out.push({ ...head, ok: false, ...render(r.error) })
  }
}
for (const raw of ['GF-LZ-01', 'GF-DS-LZ-01', 'GF-', 'GF-a', 'gf-LZ-01', 'GF-LZ_01', 'GF-LZ 01', '', 'GF-LZ-01\n', 'X-GF-1', 'GF--']) {
  const r = geofenceIdSchema.safeParse(raw)
  const head = { label: `id ${JSON.stringify(raw)}`, schema: 'id', body: raw }
  if (r.success) out.push({ ...head, ok: true, audit: r.data })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
