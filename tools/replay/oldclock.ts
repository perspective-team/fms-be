// Controlled clock for the old TypeScript worker under the replay harness (preloaded by oldworker.sh with
// --import). Date.now, argument-less new Date()/Date(), setInterval and clearInterval follow the harness;
// setTimeout stays real (backoff, shutdown). No dependency.
//
// Protocol (internal/replay/clockctl.go): env REPLAY_WALL_START_MS fixes the wall clock at start. The harness
// writes `advance <ms>` on fd 3; the clock steps to each due instant up to now+ms (earliest first, ties in
// registration order), runs that callback (awaiting a returned thenable), then sets now+ms and writes
// `ok <wallMs>` to fd 4.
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

// Steps the clock to each due instant in turn; a callback that returns a thenable is awaited before the next
// one, so callbacks never overlap. (The old worker's callbacks return undefined: their async work is waited
// for by the harness's loop and quiet checks, not here.)
async function advance(ms: number): Promise<void> {
  const target = now + ms
  for (;;) {
    let next: Timer | undefined
    for (const t of timers.values()) if (t.due <= target && (next === undefined || t.due < next.due)) next = t
    if (next === undefined) break
    now = next.due
    next.due = now + next.ms
    const r = next.fn(...next.args) as unknown
    if (r !== null && typeof r === 'object' && typeof (r as PromiseLike<unknown>).then === 'function') await r
  }
  now = target
}

// one command at a time: lines are queued behind the running advance
let queue = Promise.resolve()
const input = new Socket({ fd: 3, readable: true, writable: false })
input.unref()
createInterface({ input }).on('line', (line) => {
  queue = queue.then(async () => {
    const m = /^advance (\d+)$/.exec(line)
    if (!m) {
      writeSync(4, `error perintah tidak dikenal: ${line}\n`)
      return
    }
    await advance(Number(m[1]))
    writeSync(4, `ok ${now}\n`)
  })
  // a throwing timer callback crashes the process, as it would under real timers
  queue.catch((err) =>
    process.nextTick(() => {
      throw err
    }),
  )
})
