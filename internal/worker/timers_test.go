package worker

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/shift"
)

// TestRollupOffLoopWall: on the wall clock rollupTick returns while the rollup runs, a tick meanwhile does nothing
// (no overlap), and `rolling` is cleared back on the worker goroutine (r.bg), after which a tick runs it again.
func TestRollupOffLoopWall(t *testing.T) {
	ctx := t.Context()
	var runs atomic.Int32
	release := make(chan struct{})
	r := &runtime{
		clk: NewWallClock(), proc: &Processor{Live: true, Now: 1}, cal: &shift.Calendar{}, bg: make(chan func()),
		cfg: RunConfig{hooks: testHooks{rollup: func(context.Context) {
			runs.Add(1)
			<-release
		}}},
	}
	tick := make(chan struct{})
	go func() { r.rollupTick(ctx); close(tick) }()
	select {
	case <-tick:
	case <-time.After(5 * time.Second):
		t.Fatal("rollupTick blocked the worker goroutine")
	}
	if !r.rolling {
		t.Fatal("rolling not set by the tick")
	}
	r.rollupTick(ctx) // still rolling: no second run
	release <- struct{}{}
	select {
	case done := <-r.bg:
		if !r.rolling {
			t.Fatal("rolling cleared off the worker goroutine")
		}
		done()
	case <-time.After(5 * time.Second):
		t.Fatal("no done on r.bg")
	}
	if r.rolling || runs.Load() != 1 {
		t.Fatalf("rolling %v, runs %d; want false and 1", r.rolling, runs.Load())
	}
	go func() { <-r.bg }() // the next run's done
	r.rollupTick(ctx)
	release <- struct{}{}
	if runs.Load() != 2 {
		t.Fatalf("runs %d after the guard cleared, want 2", runs.Load())
	}
}
