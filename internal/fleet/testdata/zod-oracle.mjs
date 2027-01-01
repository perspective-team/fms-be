// Oracle for fleet validation (zod.json): the schemas of M:fleets/fleets.schema.ts (6c092b59) run with the zod of the old repo
// node_modules (read only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts.
// "en" is CUSTOM for a message of the schema: the catalogue translates those, not zod.
// Regenerate (Node 24; the old repo is only read):
//   node internal/fleet/testdata/zod-oracle.mjs <old repo> > internal/fleet/testdata/zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

// UNIT_ID_RE of packages/shared/src/domain-enums.ts and the id schemas of dispatch.schema.ts and geofences.schema.ts
const UNIT_ID_RE = /^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/
const unitIdSchema = z.string().regex(UNIT_ID_RE, 'Kode unit tidak valid')
const fleetIdSchema = z.string().regex(/^F\d{1,3}$/, 'Fleet tidak valid')
const geofenceIdSchema = z.string().regex(/^GF-[A-Z0-9-]+$/, 'ID geofence tidak valid')

const truckIdsSchema = z.array(unitIdSchema).max(200, 'Satu fleet maksimal 200 hauler.')

const fleetDraftSchema = z.object({
  name: z.string().trim().min(3, 'Isi nama fleet minimal 3 huruf.').max(60, 'Nama fleet maksimal 60 huruf.'),
  loadGeofenceId: geofenceIdSchema,
  materialCode: z.string().regex(/^[A-Z][A-Z0-9_]{1,9}$/, 'Material tidak valid'),
  dumpGeofenceId: geofenceIdSchema,
  truckIds: truckIdsSchema.default([]),
  isActive: z.boolean().default(true),
  haulGroup: z.enum(['internal', 'external']).nullable().optional(),
})
const updateFleetSchema = fleetDraftSchema
  .partial()
  .extend({
    truckIds: truckIdsSchema.optional(),
    isActive: z.boolean().optional(),
    confirmRouteChange: z.boolean().default(false),
  })
  .refine((v) => Object.keys(v).some((k) => k !== 'confirmRouteChange'), 'Tidak ada yang diubah.')
const previewFleetSchema = fleetDraftSchema
  .omit({ name: true, isActive: true, haulGroup: true })
  .extend({ fleetId: fleetIdSchema.optional() })
const importFleetsSchema = z.object({
  items: z
    .array(fleetDraftSchema.extend({ n: z.number().int().min(1).max(10_000) }))
    .min(1, 'Tidak ada fleet untuk diimport.')
    .max(50, 'Maksimal 50 fleet sekali import.'),
})

// Messages with an English entry in the old dictionary (A:lib/i18n/en.ts). 'Nama fleet maksimal 60 huruf.' and 'Material
// tidak valid' have none, so the old zodMessage fell back to zod's own English text for them.
const CUSTOM = new Set([
  'Isi nama fleet minimal 3 huruf.',
  'Kode unit tidak valid',
  'ID geofence tidak valid',
  'Fleet tidak valid',
  'Tidak ada yang diubah.',
  'Satu fleet maksimal 200 hauler.',
])

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const base = {
  name: 'Fleet Baru',
  loadGeofenceId: 'GF-LZ-05',
  materialCode: 'COAL',
  dumpGeofenceId: 'GF-DZ-ROM',
  truckIds: ['DT-305', 'DT-306'],
  isActive: true,
}
const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })
const d = (label, input) => add('draft', label, input)
const u = (label, input) => add('update', label, input)
const p = (label, input) => add('preview', label, input)

d('ok', base)
d('ok defaults', { name: 'Fleet Baru', loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM' })
d('ok name trimmed', { ...base, name: '  Fleet Baru  ' })
d('ok unknown key dropped', { ...base, foo: 1 })
d('empty object', {})
d('null', null)
d('array', [])
d('string', 'x')
d('number', 5)
d('bool', true)
d('name missing', { ...base, name: undefined })
d('name null', { ...base, name: null })
d('name number', { ...base, name: 5 })
d('name empty', { ...base, name: '' })
d('name short', { ...base, name: 'ab' })
d('name spaces short', { ...base, name: '  ab  ' })
d('name three', { ...base, name: 'abc' })
d('name long ok', { ...base, name: 'x'.repeat(60) })
d('name long', { ...base, name: 'x'.repeat(61) })
d('name long spaces', { ...base, name: `  ${'x'.repeat(61)}  ` })
d('name emoji short', { ...base, name: '\u{1F600}\u{1F600}' })
d('name emoji three', { ...base, name: '\u{1F600}\u{1F600}\u{1F600}' })
d('name sixty emoji', { ...base, name: '\u{1F600}'.repeat(60) })
d('name sixtyone emoji', { ...base, name: '\u{1F600}'.repeat(61) })
d('front missing', { ...base, loadGeofenceId: undefined })
d('front null', { ...base, loadGeofenceId: null })
d('front number', { ...base, loadGeofenceId: 5 })
d('front empty', { ...base, loadGeofenceId: '' })
d('front lower', { ...base, loadGeofenceId: 'gf-lz-05' })
d('front spaced', { ...base, loadGeofenceId: ' GF-LZ-05' })
d('front bad', { ...base, loadGeofenceId: 'GF-' })
d('material missing', { ...base, materialCode: undefined })
d('material lower', { ...base, materialCode: 'coal' })
d('material short', { ...base, materialCode: 'C' })
d('material long', { ...base, materialCode: 'ABCDEFGHIJK' })
d('material digit first', { ...base, materialCode: '1AB' })
d('material number', { ...base, materialCode: 1 })
d('dump missing', { ...base, dumpGeofenceId: undefined })
d('dump null', { ...base, dumpGeofenceId: null })
d('dump bad', { ...base, dumpGeofenceId: 'GF-' })
d('dump lower', { ...base, dumpGeofenceId: 'gf-dz-rom' })
d('dump other prefix', { ...base, dumpGeofenceId: 'X-DZ' })
d('trucks null', { ...base, truckIds: null })
d('trucks string', { ...base, truckIds: 'DT-305' })
d('trucks object', { ...base, truckIds: {} })
d('trucks empty ok', { ...base, truckIds: [] })
d('trucks item number', { ...base, truckIds: [5] })
d('trucks item null', { ...base, truckIds: [null] })
d('trucks item bad', { ...base, truckIds: ['DT-305', 'bad'] })
d('trucks duplicate ok', { ...base, truckIds: ['DT-305', 'DT-305'] })
const many = (n) => Array.from({ length: n }, (_, i) => `DT-${100 + i}`)
d('trucks twentyone ok', { ...base, truckIds: many(21) })
d('trucks sixty ok', { ...base, truckIds: many(60) })
d('trucks two hundred ok', { ...base, truckIds: many(200) })
d('trucks 201', { ...base, truckIds: many(201) })
d('trucks 201 with bad item', { ...base, truckIds: [...many(200), 'bad'] })
d('trucks bad item first of many', { ...base, truckIds: ['bad', ...many(200)] })
d('active string', { ...base, isActive: 'true' })
d('active null', { ...base, isActive: null })
d('active number', { ...base, isActive: 1 })
d('active false ok', { ...base, isActive: false })
d('two bad fields', { ...base, name: 'a', materialCode: 'x' })
d('bad truck before bad active', { ...base, truckIds: ['x'], isActive: 'x' })
d('bad name and bad truck', { ...base, name: 'a', truckIds: [5] })

for (const [label, haulGroup] of [['internal ok', 'internal'], ['null ok', null], ['bad', 'x'], ['number', 5]]) {
  d(`haul group ${label}`, { ...base, haulGroup })
  u(`haul group ${label}`, { haulGroup })
}
p('haul group is dropped', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', haulGroup: 'x' })

u('empty', {})
u('only confirm', { confirmRouteChange: true })
u('only confirm false', { confirmRouteChange: false })
u('only unknown', { foo: 1 })
u('null', null)
u('array', [])
u('name only', { name: 'Fleet Baru' })
u('name short', { name: 'ab' })
u('name null', { name: null })
u('name undefined with confirm', { confirmRouteChange: true, name: undefined })
u('front only', { loadGeofenceId: 'GF-LZ-05' })
u('front bad', { loadGeofenceId: 'x' })
u('material only', { materialCode: 'COAL' })
u('dump only', { dumpGeofenceId: 'GF-DZ-ROM' })
u('trucks only', { truckIds: ['DT-305'] })
u('trucks empty', { truckIds: [] })
u('trucks null', { truckIds: null })
u('trucks 201', { truckIds: many(201) })
u('active only', { isActive: false })
u('active null', { isActive: null })
u('confirm string', { confirmRouteChange: 'yes', name: 'Fleet Baru' })
u('confirm null', { confirmRouteChange: null, name: 'Fleet Baru' })
u('all fields', { ...base, confirmRouteChange: true })
u('two bad', { name: 'a', loadGeofenceId: 'x' })
u('bad confirm and bad name', { confirmRouteChange: 5, name: 'a' })

p('ok', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', truckIds: ['DT-305'] })
p('ok no trucks', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM' })
p('ok fleet', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: 'F2' })
p('fleet bad', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: 'x' })
p('fleet null', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: null })
p('fleet number', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: 2 })
p('fleet empty', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: '' })
p('fleet four digits', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: 'F1234' })
p('name given is dropped', { name: 'x', isActive: false, loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM' })
p('empty', {})
p('null', null)
p('front bad', { loadGeofenceId: 'x', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM' })
p('trucks 201', { loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', truckIds: many(201) })
p('bad fleet and bad front', { loadGeofenceId: 'x', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', fleetId: 'x' })

// importFleetsSchema (Task 24): `items` of draft rows with the Excel row number n
const im = (label, input) => add('import', label, input)
const item = (o = {}) => ({ ...base, n: 2, ...o })
const items = (k) => Array.from({ length: k }, (_, i) => item({ name: `Fleet ${i}`, n: i + 2 }))
im('ok', { items: [item()] })
im('ok defaults', { items: [{ name: 'Fleet Baru', loadGeofenceId: 'GF-LZ-05', materialCode: 'COAL', dumpGeofenceId: 'GF-DZ-ROM', n: 3 }] })
im('ok fifty', { items: items(50) })
im('ok unknown keys dropped', { foo: 1, items: [item({ status: 'new', dumpName: 'ROM', errors: [] })] })
im('ok n max', { items: [item({ n: 10000 })] })
im('ok n float int', { items: [item({ n: 2.0 })] })
im('empty object', {})
im('null', null)
im('array', [])
im('string', 'x')
im('items null', { items: null })
im('items object', { items: {} })
im('items string', { items: 'x' })
im('items empty', { items: [] })
im('items fiftyone', { items: items(51) })
im('items fiftyone with bad item', { items: [...items(50), item({ name: 'a' })] })
im('item null', { items: [null] })
im('item string', { items: ['x'] })
im('item name short', { items: [item({ name: 'ab' })] })
im('item name long', { items: [item({ name: 'x'.repeat(61) })] })
im('item front bad', { items: [item({ loadGeofenceId: 'x' })] })
im('item material bad', { items: [item({ materialCode: 'x' })] })
im('item dump bad', { items: [item({ dumpGeofenceId: 'x' })] })
im('item trucks bad', { items: [item({ truckIds: ['x'] })] })
im('item trucks 201', { items: [item({ truckIds: many(201) })] })
im('item haul group', { items: [item({ haulGroup: 'external' })] })
im('item active bad', { items: [item({ isActive: 'x' })] })
im('item n missing', { items: [item({ n: undefined })] })
im('item n null', { items: [item({ n: null })] })
im('item n string', { items: [item({ n: '2' })] })
im('item n zero', { items: [item({ n: 0 })] })
im('item n negative', { items: [item({ n: -1 })] })
im('item n too big', { items: [item({ n: 10001 })] })
im('item n float', { items: [item({ n: 2.5 })] })
im('item n bool', { items: [item({ n: true })] })
im('item n huge', { items: [item({ n: 1e20 })] })
im('item n huge negative', { items: [item({ n: -1e20 })] })
im('item n negative float', { items: [item({ n: -1.5 })] })
im('second item bad', { items: [item(), item({ loadGeofenceId: 'x', n: 3 })] })
im('bad name and bad n', { items: [item({ name: 'a', n: 0 })] })
im('bad n then bad second item', { items: [item({ n: 0 }), item({ name: 'a' })] })

const schemas = {
  draft: fleetDraftSchema,
  update: updateFleetSchema,
  preview: previewFleetSchema,
  import: importFleetsSchema,
}
const out = []
for (const k of cases) {
  // through the wire: an undefined key is not sent, and the refine of update counts keys
  const r = schemas[k.schema].safeParse(JSON.parse(JSON.stringify(k.input)))
  // body is what goes on the wire (undefined keys are not sent)
  const head = { label: k.label, schema: k.schema, body: JSON.stringify(k.input) }
  if (r.success) out.push({ ...head, ok: true, value: JSON.parse(JSON.stringify(r.data)) })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['F1', 'F12', 'F123', 'F1234', 'f1', '', 'x', 'F']) {
  const head = { label: `param ${raw}`, schema: 'param', body: raw }
  const r = fleetIdSchema.safeParse(raw)
  if (r.success) out.push({ ...head, ok: true })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
