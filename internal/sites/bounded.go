package sites

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

const (
	// siteTimeout is SITE_TIMEOUT_MS: how long a page waits for one site.
	siteTimeout = 1500 * time.Millisecond
	// readLimit ends a read nobody waits for any more.
	readLimit = 30 * time.Second
)

var errSlow = errors.New("lewat 1500 ms")

// reads are the reads in progress by site and name. A read without an answer is shared: while the Redis or database of a
// site hangs, reloading the page adds nothing to its queue (boundedRead).
type reads struct {
	mu   sync.Mutex
	open map[string]*read
}

type read struct {
	done   chan struct{}
	value  any
	err    error
	logged bool // one warning per read, however many tabs wait for it
}

// bounded is boundedRead with logOnce: ok is false when the read failed or took longer than siteTimeout.
func bounded[T any](ctx context.Context, rs *reads, siteID, name string, fn func(context.Context) (T, error)) (v T, ok bool) {
	key := siteID + "/" + name
	rs.mu.Lock()
	r := rs.open[key]
	if r == nil {
		r = &read{done: make(chan struct{})}
		rs.open[key] = r
		go func() {
			// the others keep waiting when this caller leaves
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), readLimit)
			defer cancel()
			r.value, r.err = fn(ctx)
			rs.mu.Lock()
			delete(rs.open, key)
			rs.mu.Unlock()
			close(r.done)
		}()
	}
	rs.mu.Unlock()

	timer := time.NewTimer(siteTimeout)
	defer timer.Stop()
	err := errSlow
	select {
	case <-ctx.Done():
		return v, false // the browser left
	case <-r.done:
		if err = r.err; err == nil {
			return r.value.(T), true //nolint:forcetypeassert // one name has one type
		}
	case <-timer.C:
	}
	rs.mu.Lock()
	first := !r.logged
	r.logged = true
	rs.mu.Unlock()
	if first {
		slog.WarnContext(ctx, "data site gagal dibaca", "err", err, "site", siteID, "read", name)
	}
	return v, false
}
