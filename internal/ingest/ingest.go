package ingest

import (
	"bytes"
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	// maxBuffer is how many points stay in memory while Redis is down; after that McEasy gets 503.
	maxBuffer = 50_000
	maxWarned = 10_000
	// maxLoggedBody is how much of an incomplete event goes to the log.
	maxLoggedBody = 1000

	flushEvery   = 2 * time.Second
	writeTimeout = 10 * time.Second
)

// Deps is what an Ingest works with.
type Deps struct {
	Secret  string
	Enforce bool
	Index   func() *Index
	// Write appends the points of one site, already in time order, to its tlm:raw.
	Write func(ctx context.Context, redisDB int, points []realtime.Telemetry) error
	Log   *slog.Logger
}

type buffered struct {
	redisDB int
	data    realtime.Telemetry
}

// Ingest checks webhook bodies and holds their points for a moment, then sends them in time order: McEasy sends several
// points at once without an order, and the worker drops a point older than the last one of its unit. Safe for
// concurrent use.
type Ingest struct {
	deps          Deps
	signatureSeen atomic.Bool
	flushing      sync.Mutex // one flush at a time

	mu     sync.Mutex
	buffer []buffered
	warned map[string]struct{} // once per device and reason, so the log does not fill up
}

// New returns an Ingest with an empty buffer.
func New(deps Deps) *Ingest { return &Ingest{deps: deps, warned: map[string]struct{}{}} }

// Receive handles one webhook body and returns the HTTP status.
func (g *Ingest) Receive(ctx context.Context, h http.Header, rawBody []byte) int {
	if VerifySignature(h, rawBody, g.deps.Secret) {
		if !g.signatureSeen.Swap(true) {
			g.deps.Log.InfoContext(ctx, "signature McEasy cocok", "enforce", g.deps.Enforce)
		}
	} else {
		signature := "salah"
		if h.Get(headerSignature) == "" {
			signature = "tidak ada"
		}
		what := "tetap diterima (MCEASY_SIGNATURE_MODE=log)"
		if g.deps.Enforce {
			what = "ditolak"
		}
		g.warnOnce(ctx, "signature:"+signature, "signature McEasy tidak cocok, request "+what, "signature", signature)
		if g.deps.Enforce {
			return http.StatusUnauthorized
		}
	}
	p, kind := ParseLocation(rawBody)
	switch kind {
	case KindIgnored:
		return http.StatusOK
	case KindInvalid:
		g.warnOnce(ctx, "invalid", "event lokasi McEasy tidak lengkap, dilewati",
			"rawBody", jsstr.Slice(string(bytes.ToValidUTF8(rawBody, []byte("\uFFFD"))), maxLoggedBody))
		return http.StatusOK
	case KindLocation:
	}
	return g.add(ctx, p)
}

func (g *Ingest) add(ctx context.Context, p Point) int {
	ref, match := g.deps.Index().Find(p)
	if match != MatchOK {
		why := "GPS belum terdaftar: isi GPS IMEI unit di Master Data"
		if match == MatchAmbiguous {
			why = "GPS IMEI atau kode unit ini dipakai lebih dari satu unit: betulkan di Master Data"
		}
		g.warnOnce(ctx, warnKey(match, p.IMEI), why, "imei", p.IMEI, "codes", p.Codes)
		return http.StatusOK
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.buffer) >= maxBuffer {
		return http.StatusServiceUnavailable
	}
	delete(g.warned, warnKey(MatchUnknown, p.IMEI))
	delete(g.warned, warnKey(MatchAmbiguous, p.IMEI))
	p.Data.UnitID = ref.UnitID
	g.buffer = append(g.buffer, buffered{ref.RedisDB, p.Data})
	return http.StatusOK
}

func warnKey(m Match, imei string) string { return string(m) + ":" + imei }

func (g *Ingest) warnOnce(ctx context.Context, key, msg string, args ...any) {
	g.mu.Lock()
	_, seen := g.warned[key]
	if !seen {
		if len(g.warned) >= maxWarned {
			clear(g.warned)
		}
		g.warned[key] = struct{}{}
	}
	g.mu.Unlock()
	if !seen {
		g.deps.Log.WarnContext(ctx, msg, args...)
	}
}

// Flush sends the buffer. The points of a site that cannot be written go back into the buffer for the next flush.
func (g *Ingest) Flush(ctx context.Context) {
	g.flushing.Lock()
	defer g.flushing.Unlock()
	g.mu.Lock()
	batch := g.buffer
	g.buffer = nil
	g.mu.Unlock()
	slices.SortStableFunc(batch, func(a, b buffered) int { return cmp.Compare(a.data.TSMs, b.data.TSMs) })
	var order []int
	points := map[int][]realtime.Telemetry{}
	for _, b := range batch {
		if _, ok := points[b.redisDB]; !ok {
			order = append(order, b.redisDB)
		}
		points[b.redisDB] = append(points[b.redisDB], b.data)
	}
	for _, db := range order {
		if err := g.write(ctx, db, points[db]); err != nil {
			g.deps.Log.WarnContext(ctx, "gagal menulis ke Redis, dicoba lagi", "err", err, "redisDb", db, "points", len(points[db]))
			g.mu.Lock()
			for _, t := range points[db] {
				g.buffer = append(g.buffer, buffered{db, t})
			}
			g.mu.Unlock()
		}
	}
}

func (g *Ingest) write(ctx context.Context, db int, points []realtime.Telemetry) error {
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return g.deps.Write(ctx, db, points)
}

// Pending is the number of points not sent yet.
func (g *Ingest) Pending() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.buffer)
}

// Run flushes every 2 s until ctx ends. The caller flushes what is left once the HTTP server has stopped.
func (g *Ingest) Run(ctx context.Context) {
	t := time.NewTicker(flushEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.Flush(context.WithoutCancel(ctx)) // a stop must not cut a write in half: its points would be sent twice
		}
	}
}
