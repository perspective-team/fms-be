// Controlled clock for the old TypeScript worker under the replay harness (preloaded by oldworker.sh with
// --import). Date.now, argument-less new Date()/Date(), setInterval and clearInterval follow the harness;
// setTimeout stays real (backoff, shutdown). No dependency.
//
// Protocol (internal/replay/clockctl.go): env REPLAY_WALL_START_MS fixes the wall clock at start. The harness
// writes `advance <ms>` on fd 3; the clock moves forward, every due interval callback fires in due-time order
// (ties in registration order, like Node) with Date.now() at its due time, then `ok <wallMs>` goes to fd 4.
import { writeSync } from 'node:fs'
import { Socket } from 'node:net'
import { createInterface } from 'node:readline'

const start = Number(process.env.REPLAY_WALL_START_MS)
if (!Number.isSafeInteger(start)) throw new Error('oldclock: REPLAY_WALL_START_MS harus epoch ms')
let now = start

const RealDate = Date
RealDate.now = () => now
globalThis.Date = new Proxy(RealDate, {
  construct: (target, args, newTarget) => Reflect.construct(target, args.length === 0 ? [now] : args, newTarget),
  apply: () => new RealDate(now).toString(),
})

type Timer = { id: number; due: number; ms: number; fn: (...a: unknown[]) => void; args: unknown[] }
const timers = new Map<number, Timer>() // insertion order = registration order
let lastId = 0

class Handle {
  constructor(readonly timer: Timer) {}
  ref() {
    return this
  }
  unref() {
    return this
  }
  hasRef() {
    return true
  }
  refresh() {
    this.timer.due = now + this.timer.ms
    return this
  }
  close() {
    timers.delete(this.timer.id)
    return this
  }
  [Symbol.toPrimitive]() {
    return this.timer.id
  }
}

const realClearInterval = globalThis.clearInterval
globalThis.setInterval = ((fn: (...a: unknown[]) => void, ms?: number, ...args: unknown[]) => {
  let delay = Number(ms)
  if (!(delay >= 1 && delay <= 2 ** 31 - 1)) delay = 1 // Node's rule
  const t: Timer = { id: ++lastId, due: now + delay, ms: delay, fn, args }
  timers.set(t.id, t)
  return new Handle(t)
}) as unknown as typeof setInterval
globalThis.clearInterval = ((h: unknown) => {
  if (h instanceof Handle) timers.delete(h.timer.id)
  else if (typeof h === 'number' && timers.has(h)) timers.delete(h)
  else realClearInterval(h as NodeJS.Timeout)
}) as typeof clearInterval

function advance(ms: number): void {
  const target = now + ms
  for (;;) {
    let next: Timer | undefined
    for (const t of timers.values()) if (t.due <= target && (next === undefined || t.due < next.due)) next = t
    if (next === undefined) break
    now = next.due
    next.due = now + next.ms
    next.fn(...next.args)
  }
  now = target
}

const input = new Socket({ fd: 3, readable: true, writable: false })
input.unref()
createInterface({ input }).on('line', (line) => {
  const m = /^advance (\d+)$/.exec(line)
  if (!m) {
    writeSync(4, `error perintah tidak dikenal: ${line}\n`)
    return
  }
  advance(Number(m[1]))
  writeSync(4, `ok ${now}\n`)
})
