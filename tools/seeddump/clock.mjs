// Loaded with NODE_OPTIONS=--import: moves the clock of the old seed by SEEDDUMP_OFFSET_MS, so a fixture is always
// anchored in the day shift, whatever the time of the dump is.
const offset = Number(process.env.SEEDDUMP_OFFSET_MS)
if (!Number.isFinite(offset)) throw new Error('SEEDDUMP_OFFSET_MS bukan angka')
const Real = Date
const now = () => Real.now() + offset
// a proxy, not a subclass: TZDate of @date-fns/tz walks the own methods of Date.prototype
globalThis.Date = new Proxy(Real, {
  construct: (target, args, newTarget) => Reflect.construct(target, args.length === 0 ? [now()] : args, newTarget),
  get: (target, key) => (key === 'now' ? now : target[key]),
})
