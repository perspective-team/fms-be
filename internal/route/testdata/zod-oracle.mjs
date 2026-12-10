// Oracle for the custom route validation (zod.json): the schemas of apps/web/src/server/modules/routes/routes.schema.ts
// and the unit and fleet id schemas of dispatch.schema.ts (dev) run with the zod of the old repo node_modules (read
// only), then the first issue rendered like zodMessage in apps/web/src/server/http.ts. "en" is CUSTOM for a message of
// the schema: the catalogue translates those, not zod.
// Regenerate (Node 24; the old repo is only read):
//   node internal/route/testdata/zod-oracle.mjs <old repo> > internal/route/testdata/zod.json
import { createRequire } from 'node:module'
import { pathToFileURL } from 'node:url'
import { readdirSync } from 'node:fs'

const oldRepo = process.argv[2]
const pnpm = `${oldRepo}/node_modules/.pnpm`
const zodDir = readdirSync(pnpm).find((d) => d.startsWith('zod@4'))
const z = await import(pathToFileURL(createRequire(`${pnpm}/${zodDir}/`).resolve('zod')).href)

z.config(z.locales.id())

const UNIT_ID_RE = /^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$/
const unitIdSchema = z.string().regex(UNIT_ID_RE, 'Kode unit tidak valid')
const fleetIdSchema = z.string().regex(/^F\d{1,3}$/, 'Fleet tidak valid')

const CUSTOM = new Set([
  'Kode unit tidak valid',
  'Fleet tidak valid',
  'ID rute tidak valid',
  'Titik tidak valid',
  'Maksimal 8 waypoint',
  'Asal dan tujuan sama. Pilih tujuan lain atau tambah waypoint',
  'Nama minimal 3 huruf',
  'Pilih unit atau fleet tujuan',
])

// routes.schema.ts
const routeIdSchema = z.string().regex(/^R-[A-Z0-9-]+$/, 'ID rute tidak valid')
const nodeId = z.string().regex(/^[A-Z0-9_]{2,12}$/, 'Titik tidak valid')
const routeStopsSchema = z
  .object({
    from: nodeId,
    to: nodeId,
    via: z.array(nodeId).max(8, 'Maksimal 8 waypoint').default([]),
  })
  .refine((o) => o.from !== o.to || o.via.length > 0, {
    message: 'Asal dan tujuan sama. Pilih tujuan lain atau tambah waypoint',
    path: ['to'],
  })
const createRouteSchema = z.object({
  name: z.string().trim().min(3, 'Nama minimal 3 huruf').max(80),
  stops: routeStopsSchema,
})
const sendRouteSchema = z
  .object({
    unitIds: z.array(unitIdSchema).max(40).default([]),
    fleetId: fleetIdSchema.optional(),
    note: z.string().trim().max(300).optional(),
  })
  .refine((o) => o.unitIds.length > 0 || o.fleetId, {
    message: 'Pilih unit atau fleet tujuan',
    path: ['unitIds'],
  })

function render(err) {
  const first = err.issues[0]
  const where = first.path.length ? ` (${first.path.join('.')})` : ''
  const id = first.message
  const en = CUSTOM.has(first.message) ? 'CUSTOM' : z.locales.en().localeError(first)
  return { where, id, en }
}

const cases = []
const add = (schema, label, input) => cases.push({ schema, label, input })
const s = (label, input) => add('stops', label, input)
const c = (label, input) => add('create', label, input)
const d = (label, input) => add('send', label, input)

// ---- stops (POST /api/site/routes/preview) ----
const stops = { from: 'N1', to: 'N2' }
s('stops empty object', {})
s('stops null', null)
s('stops array', [])
s('stops string', 'x')
s('stops number', 5)
s('stops ok', stops)
s('stops ok with extra key', { ...stops, extra: 1 })
s('from missing', { to: 'N2' })
s('from number', { ...stops, from: 5 })
s('from null', { ...stops, from: null })
s('from lower case', { ...stops, from: 'n1' })
s('from one char', { ...stops, from: 'A' })
s('from 12 chars ok', { ...stops, from: 'ABCDEFGHIJKL' })
s('from 13 chars', { ...stops, from: 'ABCDEFGHIJKLM' })
s('from underscore ok', { ...stops, from: 'N_1' })
s('from dash', { ...stops, from: 'N-1' })
s('from newline', { ...stops, from: 'N1\n' })
s('to missing', { from: 'N1' })
s('to bad', { ...stops, to: 'x' })
s('both bad', { from: 'x', to: 'y' })
s('from ok to missing via bad', { from: 'N1', via: 'x' })
s('via missing is empty', stops)
s('via null', { ...stops, via: null })
s('via string', { ...stops, via: 'N3' })
s('via object', { ...stops, via: {} })
s('via item number', { ...stops, via: ['N3', 5] })
s('via item null', { ...stops, via: [null] })
s('via item bad', { ...stops, via: ['N3', 'x'] })
s('via 8 ok', { ...stops, via: ['N3', 'N4', 'N5', 'N6', 'N7', 'N8', 'N9', 'N10'] })
s('via 9', { ...stops, via: ['N3', 'N4', 'N5', 'N6', 'N7', 'N8', 'N9', 'N10', 'N11'] })
s('via 9 with a bad item', { ...stops, via: ['N3', 'N4', 'N5', 'N6', 'N7', 'N8', 'N9', 'N10', 'x'] })
s('via bad item before the 9th', { ...stops, via: ['x', 'N4', 'N5', 'N6', 'N7', 'N8', 'N9', 'N10', 'N11'] })
s('same from and to', { from: 'N1', to: 'N1' })
s('same from and to with empty via', { from: 'N1', to: 'N1', via: [] })
s('same from and to with via ok', { from: 'N1', to: 'N1', via: ['N2'] })
s('same from and to with bad via', { from: 'N1', to: 'N1', via: ['x'] })
s('to bad and same', { from: 'x', to: 'x' })

// ---- create (POST /api/site/routes) ----
const name = 'Rute uji'
c('create empty object', {})
c('create null', null)
c('create array', [])
c('create ok', { name, stops })
c('create ok trimmed', { name: '  Rute  ', stops })
c('name missing', { stops })
c('name number', { name: 5, stops })
c('name null', { name: null, stops })
c('name short', { name: 'ab', stops })
c('name spaces short', { name: '  ab  ', stops })
c('name 3 ok', { name: 'abc', stops })
c('name 80 ok', { name: 'x'.repeat(80), stops })
c('name 81', { name: 'x'.repeat(81), stops })
c('name 3 code points ok', { name: '\u{1F600}\u{1F600}\u{1F600}', stops })
c('name 80 code points ok', { name: '\u{1F600}'.repeat(80), stops })
c('name 81 code points', { name: '\u{1F600}'.repeat(81), stops })
c('stops missing', { name })
c('stops null', { name, stops: null })
c('stops string', { name, stops: 'x' })
c('stops array', { name, stops: [] })
c('stops from missing', { name, stops: { to: 'N2' } })
c('stops from bad', { name, stops: { from: 'x', to: 'N2' } })
c('stops via bad item', { name, stops: { ...stops, via: ['N3', 'x'] } })
c('stops via 9', { name, stops: { ...stops, via: ['N3', 'N4', 'N5', 'N6', 'N7', 'N8', 'N9', 'N10', 'N11'] } })
c('stops same', { name, stops: { from: 'N1', to: 'N1' } })
c('stops same with via ok', { name, stops: { from: 'N1', to: 'N1', via: ['N2'] } })
c('name bad and stops bad', { name: 'ab', stops: { from: 'x', to: 'y' } })
c('name ok and stops same', { name: 'abc', stops: { from: 'N1', to: 'N1' } })

// ---- send (POST /api/site/routes/{id}/send) ----
d('send empty object', {})
d('send null', null)
d('send array', [])
d('send string', 'x')
d('send unit ok', { unitIds: ['DT-305'] })
d('send fleet ok', { fleetId: 'F1' })
d('send both ok', { unitIds: ['DT-305', 'DT-103'], fleetId: 'F2', note: ' Pindah ' })
d('send duplicates ok', { unitIds: ['DT-305', 'DT-305'] })
d('send empty units no fleet', { unitIds: [] })
d('send empty units with fleet ok', { unitIds: [], fleetId: 'F10' })
d('send note only', { note: 'x' })
d('send unitIds null', { unitIds: null })
d('send unitIds string', { unitIds: 'DT-305' })
d('send unitIds object', { unitIds: {} })
d('send unit item number', { unitIds: [5] })
d('send unit item null', { unitIds: [null] })
d('send unit item bad', { unitIds: ['DT-305', 'x'] })
d('send unit item lower case', { unitIds: ['dt-305'] })
d('send unit item no dash', { unitIds: ['DT305'] })
d('send 40 units ok', { unitIds: Array.from({ length: 40 }, (_, i) => `DT-${100 + i}`) })
d('send 41 units', { unitIds: Array.from({ length: 41 }, (_, i) => `DT-${100 + i}`) })
d('send 41 units with a bad one', { unitIds: [...Array.from({ length: 40 }, (_, i) => `DT-${100 + i}`), 'x'] })
d('send fleet bad', { unitIds: ['DT-305'], fleetId: 'X1' })
d('send fleet null', { unitIds: ['DT-305'], fleetId: null })
d('send fleet number', { unitIds: ['DT-305'], fleetId: 1 })
d('send fleet empty', { unitIds: ['DT-305'], fleetId: '' })
d('send fleet 4 digits', { fleetId: 'F1000' })
d('send fleet 3 digits ok', { fleetId: 'F100' })
d('send note number', { unitIds: ['DT-305'], note: 5 })
d('send note null', { unitIds: ['DT-305'], note: null })
d('send note empty ok', { unitIds: ['DT-305'], note: '' })
d('send note spaces ok', { unitIds: ['DT-305'], note: '   ' })
d('send note 300 ok', { unitIds: ['DT-305'], note: 'n'.repeat(300) })
d('send note 301', { unitIds: ['DT-305'], note: 'n'.repeat(301) })
d('send note 301 after trim ok', { unitIds: ['DT-305'], note: ' ' + 'n'.repeat(300) + ' ' })
d('send unit bad and fleet bad', { unitIds: ['x'], fleetId: 'x' })
d('send fleet bad and note long', { fleetId: 'x', note: 'n'.repeat(301) })
d('send fleet ok and note long', { fleetId: 'F1', note: 'n'.repeat(301) })
d('send note long and nothing to send', { note: 'n'.repeat(301) })

const out = []
const schemas = { stops: routeStopsSchema, create: createRouteSchema, send: sendRouteSchema }
for (const k of cases) {
  const r = schemas[k.schema].safeParse(k.input)
  // body is what goes on the wire (undefined keys are not sent)
  const head = { label: k.label, schema: k.schema, body: JSON.stringify(k.input) }
  if (r.success) out.push({ ...head, ok: true, value: JSON.parse(JSON.stringify(r.data)) })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
for (const raw of ['R-C-01', 'R-F1-HAUL', 'R-', 'R--', 'r-c-01', 'R-c', 'X', '', 'R-C-01 ', ' R-C-01', 'R-C_01', 'R-C-01\n']) {
  const head = { label: `param ${JSON.stringify(raw)}`, schema: 'param', body: raw }
  const r = routeIdSchema.safeParse(raw)
  if (r.success) out.push({ ...head, ok: true })
  else out.push({ ...head, ok: false, ...render(r.error) })
}
console.log(JSON.stringify(out, null, 1))
