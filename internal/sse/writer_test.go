package sse

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeWriter is a ResponseWriter whose Write can be held back, like a socket of a client that
// stopped reading.
type fakeWriter struct {
	hdr  http.Header
	hold chan struct{} // nil: never blocks; otherwise Write waits until it is closed

	mu   sync.Mutex
	code int
	buf  bytes.Buffer
}

func newFakeWriter() *fakeWriter { return &fakeWriter{hdr: http.Header{}} }

func (f *fakeWriter) Header() http.Header { return f.hdr }

func (f *fakeWriter) WriteHeader(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.code = code
}

func (f *fakeWriter) Write(b []byte) (int, error) {
	if f.hold != nil {
		<-f.hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.Write(b)
}

func (f *fakeWriter) Flush() {}

func (f *fakeWriter) body() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.buf.String()
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// run starts serve in a goroutine; done closes when the handler returned.
func run(ctx context.Context, t *testing.T, w http.ResponseWriter, start func(s *Stream) func(), tick func() (<-chan time.Time, func())) (done chan struct{}) {
	t.Helper()
	if tick == nil {
		tick = func() (<-chan time.Time, func()) { return make(chan time.Time), func() {} }
	}
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/stream", nil)
	done = make(chan struct{})
	go func() {
		defer close(done)
		serve(w, r, start, tick)
	}()
	return done
}

func waitDone(t *testing.T, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not return")
	}
}

func TestFramingAndHeaders(t *testing.T) {
	w := newFakeWriter()
	var sp atomic.Pointer[Stream]
	var cleaned atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	done := run(ctx, t, w, func(s *Stream) func() {
		sp.Store(s)
		return func() { cleaned.Add(1) }
	}, nil)
	waitFor(t, "start", func() bool { return sp.Load() != nil })
	stream := sp.Load()
	stream.Send([]byte(`{"a":1}`))
	stream.Comment("x")
	want := "retry: 3000\n\ndata: {\"a\":1}\n\n: x\n\n"
	waitFor(t, "frames", func() bool { return w.body() == want })
	for k, v := range map[string]string{
		"Content-Type":      "text/event-stream; charset=utf-8",
		"Cache-Control":     "no-cache, no-transform",
		"Connection":        "keep-alive",
		"X-Accel-Buffering": "no",
	} {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	w.mu.Lock()
	if w.code != http.StatusOK {
		t.Errorf("status %d", w.code)
	}
	w.mu.Unlock()
	cancel()
	waitDone(t, done)
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times", cleaned.Load())
	}
}

// Port of sse.test.ts: a client that does not read is dropped once its queue passes the limit.
func TestSlowClientDroppedAndReleased(t *testing.T) {
	w := newFakeWriter()
	w.hold = make(chan struct{})
	var sp atomic.Pointer[Stream]
	var cleaned atomic.Int32
	done := run(t.Context(), t, w, func(s *Stream) func() {
		sp.Store(s)
		return func() { cleaned.Add(1) }
	}, nil)
	waitFor(t, "start", func() bool { return sp.Load() != nil })
	stream := sp.Load()
	chunk := bytes.Repeat([]byte("x"), 16*1024)
	for range (maxBacklog / len(chunk)) * 2 {
		stream.Send(chunk)
	}
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times, want 1", cleaned.Load())
	}
	stream.Send(chunk) // after the drop: ignored, no second cleanup
	close(w.hold)
	waitDone(t, done)
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times after exit, want 1", cleaned.Load())
	}
}

func TestBacklogLimitIsExact(t *testing.T) {
	w := newFakeWriter()
	w.hold = make(chan struct{})
	defer close(w.hold)
	var sp atomic.Pointer[Stream]
	var cleaned atomic.Int32
	run(t.Context(), t, w, func(s *Stream) func() {
		sp.Store(s)
		return func() { cleaned.Add(1) }
	}, nil)
	waitFor(t, "start", func() bool { return sp.Load() != nil })
	stream := sp.Load()
	// the retry line (13 bytes) is queued; fill to exactly maxBacklog, then one byte over
	n := maxBacklog - len(retryLine) - len("data: \n\n")
	stream.Send(bytes.Repeat([]byte("x"), n))
	if cleaned.Load() != 0 {
		t.Fatal("dropped at exactly the limit")
	}
	stream.Comment("")
	if cleaned.Load() != 1 {
		t.Fatal("not dropped over the limit")
	}
}

// Port of "klien putus saat setup masih jalan" (#37).
func TestLeaveDuringSetupReleases(t *testing.T) {
	w := newFakeWriter()
	var cleaned atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := run(ctx, t, w, func(*Stream) func() {
		close(entered)
		<-release
		return func() { cleaned.Add(1) }
	}, nil)
	<-entered
	cancel()
	time.Sleep(20 * time.Millisecond)
	if cleaned.Load() != 0 {
		t.Fatal("cleanup ran before it existed")
	}
	close(release)
	waitDone(t, done)
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times, want 1", cleaned.Load())
	}
}

func TestReadingClientKept(t *testing.T) {
	w := newFakeWriter()
	var sp atomic.Pointer[Stream]
	var cleaned atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	done := run(ctx, t, w, func(s *Stream) func() {
		sp.Store(s)
		return func() { cleaned.Add(1) }
	}, nil)
	waitFor(t, "start", func() bool { return sp.Load() != nil })
	stream := sp.Load()
	chunk := bytes.Repeat([]byte("x"), 16*1024)
	for i := range 200 {
		stream.Send(chunk)
		want := i + 1
		waitFor(t, "chunk written", func() bool { return strings.Count(w.body(), "data: ") == want })
	}
	if cleaned.Load() != 0 {
		t.Fatal("a reading client was dropped")
	}
	cancel()
	waitDone(t, done)
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times", cleaned.Load())
	}
}

func TestStreamCloseWritesQueuedThenEnds(t *testing.T) {
	w := newFakeWriter()
	var cleaned atomic.Int32
	done := run(t.Context(), t, w, func(s *Stream) func() {
		s.Send([]byte("a"))
		s.Send([]byte("b"))
		s.Close()
		return func() { cleaned.Add(1) }
	}, nil)
	waitDone(t, done)
	if got, want := w.body(), "retry: 3000\n\ndata: a\n\ndata: b\n\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times", cleaned.Load())
	}
}

func TestPingEvery15s(t *testing.T) {
	if pingInterval != 15*time.Second {
		t.Fatalf("pingInterval %v", pingInterval)
	}
	w := newFakeWriter()
	tick := make(chan time.Time, 1)
	var ticksCreated atomic.Int32
	release := make(chan struct{})
	entered := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	done := run(ctx, t, w, func(*Stream) func() {
		close(entered)
		<-release
		return func() {}
	}, func() (<-chan time.Time, func()) {
		ticksCreated.Add(1)
		return tick, func() {}
	})
	<-entered
	waitFor(t, "retry line", func() bool { return w.body() == retryLine })
	if ticksCreated.Load() != 0 {
		t.Fatal("ticker started before setup finished")
	}
	close(release)
	waitFor(t, "ticker", func() bool { return ticksCreated.Load() == 1 })
	tick <- time.Now()
	waitFor(t, "ping", func() bool { return w.body() == retryLine+": ping\n\n" })
	tick <- time.Now()
	waitFor(t, "second ping", func() bool { return w.body() == retryLine+": ping\n\n: ping\n\n" })
	cancel()
	waitDone(t, done)
}

// A server with an open stream shuts down within a second once the hub closes (Task 6 wires
// RegisterOnShutdown(hub.Close)); other requests are not cut.
func TestShutdownClosesStreams(t *testing.T) {
	hub := NewHub(nil, "", slog.New(slog.NewTextHandler(io.Discard, nil)))
	var cleaned atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, stop := hub.Bind(r)
		defer stop()
		Serve(w, r, func(*Stream) func() { return func() { cleaned.Add(1) } })
	}))
	srv.Config.RegisterOnShutdown(hub.Close)
	srv.Start()
	defer srv.Close()

	resp, err := http.Get(srv.URL) //nolint:noctx // test client
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line := make([]byte, len(retryLine))
	if _, err := io.ReadFull(resp.Body, line); err != nil || string(line) != retryLine {
		t.Fatalf("first bytes %q %v", line, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	start := time.Now()
	if err := srv.Config.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v after %v", err, time.Since(start))
	}
	if cleaned.Load() != 1 {
		t.Fatalf("cleanup ran %d times", cleaned.Load())
	}
}
