package parity

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sseServer writes the given raw stream, flushes and keeps the connection open until the client leaves.
func sseServer(raw string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/401" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHORIZED"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache, no-transform")
		_, _ = w.Write([]byte(raw))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
}

const (
	streamBase = "retry: 3000\n\n: hello\n\ndata: {\"type\":\"snapshot\",\"data\":{\"n\":1}}\n\n"
	ping       = ": ping\n\n"
	clock      = "data: {\"type\":\"clock\",\"data\":{\"simTime\":\"2026-11-05T01:00:00.000Z\"}}\n\n"
)

func sseCase(readEvents int) Case {
	return Case{Name: "s", Role: RoleNone, ExpectStatus: 200, SSE: &SSE{Path: "/api/stream", ReadEvents: readEvents, TimeoutMS: 1500}}
}

func TestSSEFrameCompare(t *testing.T) {
	plain, withPing := sseServer(streamBase+clock), sseServer(streamBase+ping+clock+ping)
	changed := sseServer(streamBase + strings.Replace(clock, "01:00:00", "02:00:00", 1))
	defer plain.Close()
	defer withPing.Close()
	defer changed.Close()
	run := func(a, b *httptest.Server) Result {
		return Check(context.Background(), sseCase(2), NewTarget(a.URL, Roles{}), NewTarget(b.URL, Roles{}), nil)
	}
	if r := run(plain, withPing); r.Err != nil || len(r.Diffs) != 0 {
		t.Fatalf("streams that differ only in ': ping' lines must give 0 diffs: %+v %v", r.Diffs, r.Err)
	}
	r := run(plain, changed)
	if r.Err != nil || len(r.Diffs) != 1 || !strings.Contains(r.Diffs[0].Path, "$[3].data.simTime") {
		t.Fatalf("one data payload differs: want 1 diff on the clock time, got %+v %v", r.Diffs, r.Err)
	}
	// retry line and comment lines are part of the frames: a different retry is a diff.
	slow := sseServer(strings.Replace(streamBase, "3000", "5000", 1) + clock)
	defer slow.Close()
	if r := run(plain, slow); len(r.Diffs) != 1 || r.Diffs[0].Path != "$[0]" {
		t.Fatalf("retry line must be compared: %+v", r.Diffs)
	}
	// A comment other than ': ping' counts.
	other := sseServer(strings.Replace(streamBase, ": hello", ": bye", 1) + clock)
	defer other.Close()
	if r := run(plain, other); len(r.Diffs) != 1 {
		t.Fatalf("other comments must be compared: %+v", r.Diffs)
	}
	// An allow rule on the SSE items works like on a body.
	allow := AllowList{{CaseGlob: "s", JSONPath: "$[3].data.simTime", Rule: RuleISOTime, Reason: "r"}}
	if r := Check(context.Background(), sseCase(2), NewTarget(plain.URL, Roles{}), NewTarget(changed.URL, Roles{}), allow); len(r.Diffs) != 0 {
		t.Fatalf("allowed path must pass: %+v", r.Diffs)
	}
}

func TestSSEStatusPassThroughAndShortStream(t *testing.T) {
	srv := sseServer(streamBase + clock)
	defer srv.Close()
	c := sseCase(1)
	c.SSE.Path, c.ExpectStatus = "/401", 401
	r := Check(context.Background(), c, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil)
	if r.Err != nil || len(r.Diffs) != 0 || Last(r.Old).Status != 401 {
		t.Fatalf("a 401 on the stream is a normal response: %+v %v", r.Diffs, r.Err)
	}
	// Only 2 events come, 3 are wanted: the case errors instead of comparing a short stream.
	short := sseCase(3)
	short.SSE.TimeoutMS = 300
	r = Check(context.Background(), short, NewTarget(srv.URL, Roles{}), NewTarget(srv.URL, Roles{}), nil)
	if r.Err == nil || !strings.Contains(r.Err.Error(), "2 of 3 events") {
		t.Fatalf("got %v", r.Err)
	}
}

// lineReader gives one line per Read, so the number of reads says how far readFrames has got.
type lineReader struct {
	lines []string
	reads int
}

func (l *lineReader) Read(p []byte) (int, error) {
	if l.reads >= len(l.lines) {
		return 0, io.EOF
	}
	n := copy(p, l.lines[l.reads])
	l.reads++
	return n, nil
}

func TestReadFramesPublishPoint(t *testing.T) {
	lines := strings.SplitAfter(streamBase+clock+clock, "\n")
	lines = lines[:len(lines)-1] // SplitAfter leaves an empty last element
	// streamBase is 6 lines (retry, blank, comment, blank, data, blank); each clock is 2.
	for before, wantReads := range map[int]int{0: 0, 1: 6, 2: 8} {
		lr := &lineReader{lines: lines}
		calls, readsAtCall := 0, -1
		_, err := readFrames(lr, 3, before, func() error { calls++; readsAtCall = lr.reads; return nil })
		if err != nil || calls != 1 || readsAtCall != wantReads {
			t.Errorf("before %d: calls %d, reads at call %d (want %d), err %v", before, calls, readsAtCall, wantReads, err)
		}
	}
	items, err := readFrames(strings.NewReader(streamBase+clock), 2, 0, nil)
	if err != nil || len(items) != 4 { // retry, comment, snapshot, clock
		t.Fatalf("got %d items %v", len(items), err)
	}
}
