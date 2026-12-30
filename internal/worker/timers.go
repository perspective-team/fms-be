package worker

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/rollup"
	"github.com/perspective-team/fms-be/internal/shift"
)

const (
	// fullRefreshMs: every live:unit key is written again this often even when unchanged (its TTL is 300 s).
	fullRefreshMs = 60_000
	liveUnitTTL   = 300 * time.Second

	// timer intervals of W:main.ts
	everyUnits     = time.Second
	everyOffline   = 5 * time.Second
	everySessions  = time.Minute
	everyDispatch  = 10 * time.Second
	everyKpi       = 10 * time.Second
	everyRollup    = 5 * time.Minute
	everyRetention = time.Hour
)

// registerTimers adds the old intervals in their registration order (W:main.ts:136-262), runs the retention once
// at start like the old `void retention()`, and starts the clock. Each callback's synchronous part runs at its due
// instant; what came after an await in the old code goes through later().
func (r *runtime) registerTimers(ctx context.Context) {
	r.clk.Every(everyUnits, "units", r.unitsTick)
	r.clk.Every(everyOffline, "offline", r.offlineTick)
	r.clk.Every(everySessions, "sessions", r.sessionsTick)
	r.clk.Every(everyDispatch, "dispatch", r.dispatchTick)
	r.clk.Every(everyKpi, "kpi", func(ctx context.Context) { later(ctx, r.kpiTick) })
	r.retention(ctx)
	r.clk.Every(everyRollup, "rollup", r.rollupTick)
	r.clk.Every(everyRetention, "retention", func(ctx context.Context) { later(ctx, r.retention) })
	if m, ok := r.clk.(*manualClock); ok {
		// the harness checks the DB right after `ok`: the queue the callbacks filled is written first
		m.beforeReply = func(ctx context.Context) { _ = r.flushWithRetry(ctx) }
	}
	r.clk.start(ctx)
}

// simNow is "now" for offline, session timeout and KPI: the sim clock when valid, else the wall clock (a stopped
// gateway still lets units go offline), but never before the data already processed.
func (r *runtime) simNow(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	v, err := r.rdb.HGet(ctx, realtime.KeySimClock, "simTime").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 0, err
	}
	t, ok := parseSimTime(v)
	if !ok {
		t = r.clk.NowMs()
	}
	return max(t, r.proc.Now), nil
}

// siteClock is the sim clock or the wall clock, whichever is later, without proc.Now (which a future sample can push).
func (r *runtime) siteClock(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	v, err := r.rdb.HGet(ctx, realtime.KeySimClock, "simTime").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 0, err
	}
	t, ok := parseSimTime(v)
	if !ok {
		t = 0
	}
	return max(t, r.clk.NowMs()), nil
}

// parseSimTime is Date.parse for the ISO instants the simulator writes (toISOString); anything else is invalid.
// shortcut: JS also parses other date formats (RFC 2822, no-zone local time); the simulator never writes them.
func parseSimTime(v string) (int64, bool) {
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return 0, false
	}
	return t.UnixMilli(), true
}

// unitsTick (1 s): the units that changed go to the UI, plus the live snapshot (new clients get every unit from it).
// It runs while catching up too (units move fast on the map instead of an empty map). All synchronous in the old code.
func (r *runtime) unitsTick(ctx context.Context) {
	if r.proc.Now == 0 {
		return
	}
	sh := r.cal.At(time.UnixMilli(r.proc.Now))
	key := shiftKey(sh)
	lite := r.proc.LiteUnits(key)
	changed := ChangedUnits(lite, r.sentLite)
	live := r.proc.LiveUnits(key, lite)
	p := r.rdb.Pipeline()
	if len(changed) > 0 {
		if b, err := jsjson.Marshal(realtime.Event{Type: "units", Data: changed}); err == nil {
			p.Publish(ctx, realtime.ChannelUIEvents, b)
		} else {
			r.log.Warn("gagal publikasi posisi", "err", err)
		}
	}
	if b, err := jsjson.Marshal(live); err == nil {
		p.Set(ctx, realtime.KeyLiveSnapshot, b, 0)
	} else {
		r.log.Warn("gagal publikasi posisi", "err", err)
	}
	now := r.clk.NowMs()
	full := now-r.fullAt >= fullRefreshMs
	if full {
		r.fullAt = now
	}
	for _, u := range live {
		b, err := jsjson.Marshal(u)
		if err != nil {
			r.log.Warn("gagal publikasi posisi", "unit", u.ID, "err", err)
			continue
		}
		if !full && r.sentLive[u.ID] == string(b) {
			continue
		}
		r.sentLive[u.ID] = string(b)
		p.Set(ctx, realtime.KeyLiveUnit(u.ID), b, liveUnitTTL)
	}
	ectx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if _, err := p.Exec(ectx); err != nil {
		r.log.Warn("gagal publikasi posisi", "err", err)
	}
}

// offlineTick (5 s): units without data past the timeout go offline.
func (r *runtime) offlineTick(ctx context.Context) {
	if !r.proc.Live {
		return
	}
	later(ctx, func(ctx context.Context) {
		n, err := r.simNow(ctx)
		if err != nil {
			r.log.Error("cek offline gagal", "err", err)
			return
		}
		r.proc.CheckOffline(n)
	})
}

// sessionsTick (60 s): close the sim sessions left behind (simulator stopped before logout) at their shift end, and
// the abandoned tablet sessions (shift end + 2 h, tablet quiet 30 min).
func (r *runtime) sessionsTick(ctx context.Context) {
	if !r.proc.Live {
		return
	}
	later(ctx, func(ctx context.Context) {
		if err := r.closeSessions(ctx); err != nil {
			r.log.Error("tutup sesi timeout gagal", "err", err)
		}
	})
}

func (r *runtime) closeSessions(ctx context.Context) error {
	n, err := r.simNow(ctx)
	if err != nil {
		return err
	}
	now := time.UnixMilli(n)
	simClosed, err := opsession.CloseEndedSim(ctx, r.pool, *r.cal, now)
	if err != nil {
		return err
	}
	if len(simClosed) > 0 {
		r.proc.OnSimSessionsClosed(simClosed) //nolint:contextcheck // Task 16 API: publishes with its own timeout
	}
	closed, err := opsession.CloseTimedOut(ctx, r.pool, r.rdb, *r.cal, now, r.clk.NowMs())
	if err != nil || len(closed) == 0 {
		return err
	}
	if err := r.proc.OnSessionsTimedOut(ctx, closed, now); err != nil {
		return err
	}
	// a failure (DB down) is fine: the jobs stay queued and go with the next batch's flush
	if !r.isLost() {
		_ = r.w.Flush(ctx, false)
	}
	ids := make([]int64, len(closed))
	for i, c := range closed {
		ids[i] = c.Session.ID
	}
	r.log.Info("sesi tablet ditutup (timeout)", "sessions", ids)
	return nil
}

// dispatchTick (10 s): dispatch suggestions (evaluated every 60 s of site time).
func (r *runtime) dispatchTick(ctx context.Context) {
	if !r.proc.Live {
		return
	}
	later(ctx, func(ctx context.Context) {
		n, err := r.simNow(ctx)
		if err != nil {
			r.log.Error("evaluasi dispatch gagal", "err", err)
			return
		}
		r.disp.Evaluate(n)
	})
}

// kpiTick (10 s, not gated by live): the shift KPI to live:kpi:shift and ui:events in one MULTI.
func (r *runtime) kpiTick(ctx context.Context) {
	if err := r.kpiOnce(ctx); err != nil {
		r.log.Error("gagal hitung KPI", "err", err)
	}
}

func (r *runtime) kpiOnce(ctx context.Context) error {
	n, err := r.simNow(ctx)
	if err != nil {
		return err
	}
	k, err := r.kpi.Compute(ctx, r.pool, r.sc, *r.cal, r.proc.UnitStatuses(), time.UnixMilli(n))
	if err != nil {
		return err
	}
	data, err := jsjson.Marshal(k)
	if err != nil {
		return err
	}
	ev, err := jsjson.Marshal(realtime.Event{Type: "kpi", Data: k})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	_, err = r.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, realtime.KeyLiveKpiShift, data, 0)
		p.Publish(ctx, realtime.ChannelUIEvents, ev)
		return nil
	})
	return err
}

// rollupTick (5 min, and once on the switch to live): the daily status summary of closed production days and the
// hourly hauler trail. Only live and with data: while catching up a "closed" day is not complete yet. `rolling` is set
// synchronously, so a second tick before the first finished does nothing (two DELETE + INSERT can collide).
func (r *runtime) rollupTick(ctx context.Context) {
	if !r.proc.Live || r.proc.Now == 0 || r.rolling {
		return
	}
	r.rolling = true
	now := time.UnixMilli(r.proc.Now)
	later(ctx, func(ctx context.Context) {
		cal := *r.cal // read on the worker goroutine: a schedule reload replaces r.cal.Schedule
		r.offLoop(ctx, func(ctx context.Context) { r.rollup(ctx, cal, now) }, func() { r.rolling = false })
	})
}

func (r *runtime) rollup(ctx context.Context, cal shift.Calendar, now time.Time) {
	if r.cfg.hooks.rollup != nil {
		r.cfg.hooks.rollup(ctx)
		return
	}
	days, err := rollup.RefreshStateDaily(ctx, r.pool, cal, now)
	if err != nil {
		r.log.Error("ringkasan status gagal", "err", err)
		return
	}
	r.log.Debug("ringkasan status harian", "days", days)
	if _, err := rollup.RefreshTrailHourly(ctx, r.pool, now); err != nil {
		r.log.Error("ringkasan status gagal", "err", err)
	}
}

// retention (1 h and at start): telemetry older than TELEMETRY_RETENTION_DAYS on the sim clock, login logs older
// than 90 days, then ANALYZE.
func (r *runtime) retention(ctx context.Context) {
	n, err := r.simNow(ctx)
	if err != nil {
		r.log.Error("retensi gagal", "err", err)
		return
	}
	r.offLoop(ctx, func(ctx context.Context) {
		res, err := rollup.Retention(ctx, r.pool, time.UnixMilli(n), r.cfg.RetentionDays)
		if res.Telemetry > 0 {
			r.log.Info("retensi telemetri", "deleted", res.Telemetry)
		}
		if res.AuthLog > 0 {
			r.log.Info("retensi log login", "deleted", res.AuthLog)
		}
		if res.CoreErr != nil {
			r.log.Error("retensi log login core gagal", "err", res.CoreErr)
		} else if res.CoreAuthLog > 0 {
			r.log.Info("retensi log login core", "deleted", res.CoreAuthLog)
		}
		if err != nil {
			r.log.Error("retensi gagal", "err", err)
		}
	}, nil)
}

// offLoop runs work like the old `void` promise. On the wall clock it runs in its own goroutine so the consume loop
// goes on (rollup and retention take seconds on a full DB; work touches only the DB and the logger), then done runs
// back on the worker goroutine through r.bg. On the manual clock (replay) both run inline, in order, as before.
func (r *runtime) offLoop(ctx context.Context, work task, done func()) {
	if _, manual := r.clk.(*manualClock); manual {
		work(ctx)
		if done != nil {
			done()
		}
		return
	}
	go func() {
		work(ctx)
		if done == nil {
			return
		}
		select {
		case r.bg <- done:
		case <-ctx.Done():
		}
	}()
}
