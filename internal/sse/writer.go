package sse

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/platform/httpx"
)

// WriteError writes the JSON error contract of a stream route before the stream opens (the SSE routes run outside
// Huma), logging 5xx causes like httpx does.
func WriteError(w http.ResponseWriter, r *http.Request, e *apperr.Error) {
	if e.GetStatus() >= http.StatusInternalServerError {
		slog.ErrorContext(r.Context(), "server error", "request_id", httpx.RequestIDFrom(r.Context()),
			"method", r.Method, "path", r.URL.Path, "err", e.Err)
	}
	b, _ := e.MarshalJSON() // only strings, cannot fail
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(e.GetStatus())
	_, _ = w.Write(b) //nolint:gosec // G705: our own JSON error body, served as application/json
}

const (
	// maxBacklog is the old MAX_BACKLOG: a client with more than this queued is dropped
	// (EventSource reconnects and gets a fresh snapshot). The old HIGH_WATER (64 KiB) cancels out
	// of its check (desiredSize < HIGH_WATER - MAX_BACKLOG), so the rule is queued bytes > maxBacklog.
	maxBacklog   = 1024 * 1024
	pingInterval = 15 * time.Second
	// writeTimeout bounds one write to a dead client so Shutdown is not held by it.
	writeTimeout = 10 * time.Second
	retryLine    = "retry: 3000\n\n"
	pingLine     = ": ping\n\n"
)

// Stream is the handle a start function gets. Every method is safe from any goroutine and never
// blocks: data goes into the client's bounded queue.
type Stream struct{ c *client }

// Send queues `data: <data>\n\n`.
func (s *Stream) Send(data []byte) {
	b := make([]byte, 0, len(data)+len("data: \n\n"))
	b = append(append(append(b, "data: "...), data...), "\n\n"...)
	s.c.enqueue(b)
}

// Comment queues `: <c>\n\n`.
func (s *Stream) Comment(c string) { s.c.enqueue([]byte(": " + c + "\n\n")) }

// Close ends the stream after the queued data is written, and runs the cleanup.
func (s *Stream) Close() { s.c.shutdown(false) }

// client is one SSE connection: a byte-bounded queue drained by one writer goroutine.
type client struct {
	rc   *http.ResponseController
	wake chan struct{} // capacity 1: the queue went from empty to filled
	done chan struct{} // closed once the stream is finished

	mu      sync.Mutex
	queue   [][]byte
	queued  int // bytes in queue plus the chunk being written
	closed  bool
	discard bool // drop what is queued instead of writing it
	cleanup func()
	once    sync.Once
}

func (c *client) enqueue(b []byte) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.queue = append(c.queue, b)
	c.queued += len(b)
	over := c.queued > maxBacklog
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	if over {
		c.shutdown(true)
	}
}

// shutdown ends the stream once and runs the cleanup once. discard also drops the queue and
// interrupts a write that is blocked on a client that stopped reading.
func (c *client) shutdown(discard bool) {
	c.mu.Lock()
	if discard {
		c.discard = true
		c.queue, c.queued = nil, 0
		_ = c.rc.SetWriteDeadline(time.Now()) // ErrNotSupported on a plain recorder is fine
	}
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.done)
	f := c.cleanup
	c.mu.Unlock()
	if f != nil {
		c.once.Do(f)
	}
}

// setCleanup stores the cleanup; if the client already left during setup it runs right away.
func (c *client) setCleanup(f func()) {
	if f == nil {
		f = func() {}
	}
	c.mu.Lock()
	c.cleanup = f
	closed := c.closed
	c.mu.Unlock()
	if closed {
		c.once.Do(f)
	}
}

func isNotSupported(err error) bool { return errors.Is(err, http.ErrNotSupported) }

func (c *client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// writeLoop drains the queue to w and flushes after each batch. It returns when the stream is
// closed and the queue is empty (or discarded), or when a write fails.
func (c *client) writeLoop(w http.ResponseWriter) {
	for {
		c.mu.Lock()
		batch, closed := c.queue, c.closed
		c.queue = nil
		c.mu.Unlock()
		if len(batch) == 0 {
			if closed {
				return
			}
			select {
			case <-c.wake:
			case <-c.done:
			}
			continue
		}
		for _, b := range batch {
			if !c.write(w, b) {
				return
			}
		}
		if err := c.rc.Flush(); err != nil && !isNotSupported(err) {
			c.shutdown(true)
			return
		}
	}
}

func (c *client) write(w http.ResponseWriter, b []byte) bool {
	c.mu.Lock()
	if c.discard {
		c.mu.Unlock()
		return false
	}
	_ = c.rc.SetWriteDeadline(time.Now().Add(writeTimeout)) // under mu so a discard cannot be overwritten
	c.mu.Unlock()
	_, err := w.Write(b)
	c.mu.Lock()
	if !c.discard {
		c.queued -= len(b)
	}
	c.mu.Unlock()
	if err != nil {
		c.shutdown(true)
		return false
	}
	return true
}

// Serve answers r as an SSE stream. It writes the retry line first, calls start (which may block
// on Redis) with the stream and runs the returned cleanup exactly once, also when the client
// leaves during setup. After setup a `: ping` comment goes out every 15 s. Serve returns when
// the client leaves, the stream is closed, the client is dropped for lagging, or r's context ends.
func Serve(w http.ResponseWriter, r *http.Request, start func(s *Stream) (cleanup func())) {
	serve(w, r, start, func() (<-chan time.Time, func()) {
		t := time.NewTicker(pingInterval)
		return t.C, t.Stop
	})
}

func serve(w http.ResponseWriter, r *http.Request, start func(s *Stream) func(), newTick func() (<-chan time.Time, func())) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	c := &client{rc: http.NewResponseController(w), wake: make(chan struct{}, 1), done: make(chan struct{})}
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop(w)
	}()
	stopWatch := context.AfterFunc(r.Context(), func() { c.shutdown(true) })
	defer func() {
		stopWatch()
		c.shutdown(true) // normally already closed; makes sure a panic in start still releases
		<-writerDone
	}()

	c.enqueue([]byte(retryLine))
	c.setCleanup(start(&Stream{c: c}))
	if c.isClosed() {
		<-writerDone
		return
	}
	tick, stop := newTick()
	defer stop()
	for {
		select {
		case <-tick:
			c.enqueue([]byte(pingLine))
		case <-c.done:
			<-writerDone // a Stream.Close drains first; discard paths return at once
			return
		}
	}
}
