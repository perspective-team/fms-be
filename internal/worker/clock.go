package worker

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"
)

// task is a timer callback or a clock command; tasks run on the worker goroutine, one at a time.
type task func(ctx context.Context)

// Clock is the worker's "now" and its interval timers (the old Date.now and setInterval). Callbacks are delivered on
// tasks() and the worker runs them on its own goroutine, serialised with the stream batches.
type Clock interface {
	NowMs() int64
	// Every registers an interval callback; register every timer before Run starts the clock.
	Every(d time.Duration, name string, fn func(ctx context.Context))
	start(ctx context.Context)
	tasks() <-chan task
}

type laterKey struct{}

type laterQueue struct{ fns []task }

// later runs fn after the synchronous part of a timer callback: inside a manual-clock advance it is queued and runs
// after every due callback, at the advance target (the old callbacks' async continuations); otherwise at once.
func later(ctx context.Context, fn task) {
	if q, ok := ctx.Value(laterKey{}).(*laterQueue); ok {
		q.fns = append(q.fns, fn)
		return
	}
	fn(ctx)
}

type timerDef struct {
	d    time.Duration
	name string
	fn   task
}

type wallClock struct {
	timers []timerDef
	ch     chan task
}

// NewWallClock is the real clock: time.Now and one ticker per timer.
func NewWallClock() Clock { return &wallClock{ch: make(chan task)} }

func (c *wallClock) NowMs() int64 { return time.Now().UnixMilli() }

func (c *wallClock) Every(d time.Duration, name string, fn func(ctx context.Context)) {
	c.timers = append(c.timers, timerDef{d, name, fn})
}

func (c *wallClock) tasks() <-chan task { return c.ch }

// start: a tick that finds the worker busy waits for it; the ticker drops the ticks missed meanwhile.
func (c *wallClock) start(ctx context.Context) {
	for _, t := range c.timers {
		go func() {
			tk := time.NewTicker(t.d)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
					select {
					case c.ch <- t.fn:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
}

type manualTimer struct {
	due, ms int64
	fn      task
}

// manualClock is the replay clock (Task 13 protocol, tools/replay/oldclock.ts): `advance <ms>` on cmd steps to each
// due instant, `ok <ms>` on reply. now and the timers are only touched on the worker goroutine.
type manualClock struct {
	now    int64
	timers []*manualTimer
	cmd    io.Reader
	reply  io.Writer
	ch     chan task
	// beforeReply flushes the writer queue (deferred publishes included) before `ok`.
	beforeReply func(ctx context.Context)
}

var advanceRe = regexp.MustCompile(`^advance (\d+)$`)

// NewManualClock is the clock of `--clock manual`: it starts at startMs and moves only on `advance` commands read from
// cmd; replies go to reply.
func NewManualClock(startMs int64, cmd io.Reader, reply io.Writer) Clock {
	return &manualClock{now: startMs, cmd: cmd, reply: reply, ch: make(chan task)}
}

func (c *manualClock) NowMs() int64 { return c.now }

func (c *manualClock) Every(d time.Duration, _ string, fn func(ctx context.Context)) {
	ms := max(d.Milliseconds(), 1) // Node's rule for a delay below 1
	c.timers = append(c.timers, &manualTimer{due: c.now + ms, ms: ms, fn: fn})
}

func (c *manualClock) tasks() <-chan task { return c.ch }

// start reads commands one line at a time; each becomes one task, so commands never overlap.
func (c *manualClock) start(ctx context.Context) {
	go func() {
		sc := bufio.NewScanner(c.cmd)
		for sc.Scan() {
			line := sc.Text()
			select {
			case c.ch <- func(ctx context.Context) { c.command(ctx, line) }:
			case <-ctx.Done():
				return
			}
		}
	}()
}

func (c *manualClock) command(ctx context.Context, line string) {
	m := advanceRe.FindStringSubmatch(line)
	if m == nil {
		_, _ = fmt.Fprintf(c.reply, "error perintah tidak dikenal: %s\n", line)
		return
	}
	ms, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		_, _ = fmt.Fprintf(c.reply, "error perintah tidak dikenal: %s\n", line)
		return
	}
	c.advance(ctx, ms)
	if c.beforeReply != nil {
		c.beforeReply(ctx)
	}
	_, _ = fmt.Fprintf(c.reply, "ok %d\n", c.now)
}

// advance steps to each due instant up to now+ms (earliest first, ties in registration order), moving the timer's
// next due before its callback runs; the queued continuations then run at the target, in step order.
func (c *manualClock) advance(ctx context.Context, ms int64) {
	target := c.now + ms
	q := &laterQueue{}
	stepCtx := context.WithValue(ctx, laterKey{}, q)
	for {
		var next *manualTimer
		for _, t := range c.timers {
			if t.due <= target && (next == nil || t.due < next.due) {
				next = t
			}
		}
		if next == nil {
			break
		}
		c.now = next.due
		next.due += next.ms
		next.fn(stepCtx)
	}
	c.now = target
	for _, fn := range q.fns {
		fn(ctx)
	}
}
