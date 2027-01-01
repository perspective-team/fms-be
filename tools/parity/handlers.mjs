// Lists every HTTP handler of the old backend: one entry per exported method of an app/api route file.
// Usage (through handlers.sh): node handlers.mjs <extract dir with apps/web/src> > parity/handlers.yaml
//
// Flags per handler come from reading the route file and the functions it calls (two levels), not from running it:
//   session: the code calls requireAccess, requireTablet, requireUser, requireDeveloper or throws Errors.unauthorized,
//            or the path is outside the public list of the old proxy (see PROXY_PUBLIC)
//   body:    the code reads a JSON body (parseJson, req.json) or raw bytes (arrayBuffer, formData)
//   query:   the code parses searchParams.get('x') with no `?? fallback` (so a missing value is a 400)
// Handlers with no session flag are printed on stderr so a human can check that they are really public.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'

const root = process.argv[2]
if (!root) {
  console.error('usage: node handlers.mjs <dir with apps/web/src>')
  process.exit(2)
}
const src = join(root, 'apps/web/src')
const api = join(src, 'app/api')
const METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE']

function* walk(dir) {
  for (const e of readdirSync(dir).sort()) {
    const p = join(dir, e)
    if (statSync(p).isDirectory()) yield* walk(p)
    else if (e === 'route.ts') yield p
  }
}

function resolveModule(from, spec) {
  const base = spec.startsWith('@/') ? join(src, spec.slice(2)) : spec.startsWith('.') ? join(dirname(from), spec) : null
  if (!base) return null
  for (const c of [`${base}.ts`, join(base, 'index.ts')]) if (existsSync(c)) return c
  return null
}

// ident (or namespace) -> module file, from `import { a, b as c } from '...'` and `import * as ns from '...'`
function imports(file, text) {
  const m = new Map()
  for (const x of text.matchAll(/import\s+(?:type\s+)?(?:\*\s+as\s+(\w+)|\{([^}]*)\})\s+from\s+'([^']+)'/g)) {
    const mod = resolveModule(file, x[3])
    if (!mod) continue
    if (x[1]) m.set(x[1], { mod, ns: true })
    else for (const part of x[2].split(',')) {
      const [orig, alias] = part.trim().split(/\s+as\s+/)
      if (orig) m.set(alias ?? orig, { mod, name: orig })
    }
  }
  return m
}

// text of `export [async] function name` or `[export] const name =` up to the next top level declaration
function declText(text, name) {
  const re = new RegExp(`^(?:export\\s+)?(?:async\\s+function\\s+${name}\\b|function\\s+${name}\\b|const\\s+${name}\\s*=)`, 'm')
  const m = re.exec(text)
  if (!m) return null
  const rest = text.slice(m.index)
  const next = rest.slice(1).search(/\n(?:export\s|(?:async\s+)?function\s|const\s)/)
  return next < 0 ? rest : rest.slice(0, next + 1)
}

// the code of a handler plus the functions it calls, `depth` levels down
function collect(file, text, depth, seen = new Set()) {
  let out = text
  if (depth === 0) return out
  const imp = imports(file, readFileSync(file, 'utf8'))
  const calls = new Set()
  // `handle(ident)` (or handleGlobal) and `handle(obj.member)` first: the generic call pattern would eat the `handle(` part
  for (const x of text.matchAll(/handle(?:Global)?\((\w+)\)|handle(?:Global)?\((\w+)\.\w+\)|\b(\w+)\.(\w+)\(|\b(\w+)\(/g)) calls.add(x)
  for (const x of calls) {
    const ns = x[3] && imp.get(x[3])?.ns ? { ref: imp.get(x[3]), name: x[4] } : null
    // an imported object (unitCrud.create): scan the whole object
    const obj = x[2] ?? x[3]
    const objRef = obj && imp.get(obj) && !imp.get(obj).ns ? { ref: imp.get(obj), name: imp.get(obj).name } : null
    const id = x[1] ?? x[5]
    const named = id && imp.get(id) && !imp.get(id).ns ? { ref: imp.get(id), name: imp.get(id).name } : null
    const t = ns ?? named ?? objRef
    if (!t) continue
    const key = `${t.ref.mod}#${t.name}`
    if (seen.has(key)) continue
    seen.add(key)
    const body = declText(readFileSync(t.ref.mod, 'utf8'), t.name)
    if (body) out += '\n' + collect(t.ref.mod, body, depth - 1, seen)
  }
  // same file helpers (`params`, `siteNow`) too
  const own = readFileSync(file, 'utf8')
  for (const x of text.matchAll(/\b(\w+)\(/g)) {
    const key = `${file}#${x[1]}`
    if (imp.has(x[1]) || seen.has(key)) continue
    seen.add(key)
    const body = declText(own, x[1])
    if (body && body !== text) out += '\n' + collect(file, body, depth - 1, seen)
  }
  return out
}

// apps/web/src/proxy.ts answers 401 for every /api path outside this list before any controller runs, so those
// handlers need a session whatever their controller does. Logout and the map files have no 401 at all: logout always
// answers 200, a map file without a session is a 404 like a site that does not exist.
const PROXY_PUBLIC = ['/api/auth', '/api/health', '/api/tablet', '/api/map/layout', '/api/map/site', '/api/map/tiles', '/api/brand']

const entries = []
for (const file of walk(api)) {
  const text = readFileSync(file, 'utf8')
  const segs = relative(api, dirname(file)).split('/').filter(Boolean)
  const path = '/api' + (segs.length ? '/' + segs.map((s) => s.replace(/^\[(.+)\]$/, '{$1}')).join('/') : '')
  for (const method of METHODS) {
    const m = new RegExp(`^export\\s+(?:const|async\\s+function)\\s+${method}\\b`, 'm').exec(text)
    if (!m) continue
    const rest = text.slice(m.index)
    const next = rest.slice(1).search(/\n(?:export\s)/)
    const own = next < 0 ? rest : rest.slice(0, next + 1)
    const all = collect(file, own, 2)
    const session =
      /\b(?:requireAccess|requireTablet|requireUser|requireDeveloper)\(|Errors\.unauthorized\(/.test(all) ||
      !PROXY_PUBLIC.some((p) => path === p || path.startsWith(p + '/'))
    const body = /\bparseJson(?:OrEmpty)?\(|\.json\(\)|\barrayBuffer\(|\bformData\(/.test(all)
    const query = /\.parse\([^\n]*searchParams\.get\('\w+'\)\s*\)/.test(all)
    entries.push({ handler: `${method} ${path}`, session, body, query })
  }
}
entries.sort((a, b) => (a.handler < b.handler ? -1 : a.handler > b.handler ? 1 : 0))

let out = '# Generated by tools/parity/handlers.sh from the route files of the old repo (ref dev). Do not edit by hand.\n'
out += '# session: needs a login (401 case required); body: reads a body (400 case); query: has a required query value (400 case).\n'
for (const e of entries) out += `- handler: ${e.handler}\n  session: ${e.session}\n  body: ${e.body}\n  query: ${e.query}\n`
process.stdout.write(out)
console.error('public (no session): ' + entries.filter((e) => !e.session).map((e) => e.handler).join(', '))
console.error(`${entries.length} handlers`)
