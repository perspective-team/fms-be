package sitestate

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/migrate/migratetest"
	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// fakeClock is the injected wall clock of the cache rules.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

func (c *fakeClock) add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newTestProvider(pool *pgxpool.Pool, rdb redis.Cmdable) (*Provider, *fakeClock) {
	clk := &fakeClock{t: time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)}
	p := NewProvider(pool, rdb)
	p.now = clk.now
	return p, clk
}

func current(t *testing.T, p *Provider) State {
	t.Helper()
	s, err := p.Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func exec(t *testing.T, pool *pgxpool.Pool, sql string) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql); err != nil {
		t.Fatal(err)
	}
}

// setDSStart replaces the schedule by one version starting DS at ds (NS 12 h later).
func setDSStart(t *testing.T, pool *pgxpool.Pool, ds, ns string) {
	t.Helper()
	exec(t, pool, "DELETE FROM shift_schedule")
	exec(t, pool, "INSERT INTO shift_schedule (effective_from, ds_start, ns_start, ds_ishoma_start, ns_ishoma_start) "+
		"VALUES ('-infinity', '"+ds+"', '"+ns+"', '11:30', '23:30')")
}

func closedRedis() *redis.Client {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = rdb.Close()
	return rdb
}

func TestSiteStateReloadsOnVersionBump(t *testing.T) {
	pool := migratetest.Migrated(t)
	rdb := testenv.Redis(t)
	ctx := t.Context()
	rdb.Del(ctx, realtime.KeyShiftScheduleVersion)
	t.Cleanup(func() { rdb.Del(context.WithoutCancel(ctx), realtime.KeyShiftScheduleVersion) })
	p, _ := newTestProvider(pool, rdb)

	s := current(t, p)
	if len(s.Calendar.Schedule) != 1 || s.Calendar.Schedule[0].DSStart != "06:00" {
		t.Fatalf("empty table: schedule %+v, want the initial one", s.Calendar.Schedule)
	}
	if s.Profile != "bka" || s.Calendar.Loc.String() != "Asia/Makassar" || s.DisplayTZ != "" || s.DisplayZone() != "Asia/Makassar" {
		t.Fatalf("defaults: %q %q %q %q", s.Profile, s.Calendar.Loc, s.DisplayTZ, s.DisplayZone())
	}

	// a DB change without a version bump stays unseen (the version is unchanged: null)
	setDSStart(t, pool, "07:00", "19:00")
	exec(t, pool, `INSERT INTO site_setting (key, value) VALUES ('site_profile', '{"id":"wbn"}')`)
	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "06:00" {
		t.Fatalf("before bump DSStart = %s, want the cached 06:00", got)
	}
	if err := rdb.Incr(ctx, realtime.KeyShiftScheduleVersion).Err(); err != nil {
		t.Fatal(err)
	}
	s = current(t, p)
	if s.Calendar.Schedule[0].DSStart != "07:00" || s.Profile != "wbn" || s.Calendar.Loc.String() != "Asia/Jayapura" {
		t.Fatalf("after bump: %s %q %q", s.Calendar.Schedule[0].DSStart, s.Profile, s.Calendar.Loc)
	}

	// DB down: the old copy stays (A:server/shift-schedule.ts catch)
	pool.Close()
	rdb.Incr(ctx, realtime.KeyShiftScheduleVersion)
	if s = current(t, p); s.Calendar.Schedule[0].DSStart != "07:00" || s.Profile != "wbn" {
		t.Fatalf("db down: %s %q, want the old copy", s.Calendar.Schedule[0].DSStart, s.Profile)
	}
}

func TestSiteStateFallbackAfter30s(t *testing.T) {
	pool := migratetest.Migrated(t)
	p, clk := newTestProvider(pool, closedRedis())

	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "06:00" {
		t.Fatalf("DSStart = %s", got)
	}
	setDSStart(t, pool, "07:00", "19:00")
	clk.add(29 * time.Second)
	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "06:00" {
		t.Fatalf("at 29 s DSStart = %s, want the cached 06:00", got)
	}
	clk.add(time.Second)
	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "07:00" {
		t.Fatalf("at 30 s DSStart = %s, want the reloaded 07:00", got)
	}
}

// invalidateShiftSchedule: after a save the next request reloads at once, also without Redis (no version to compare).
func TestInvalidateScheduleReloadsWithoutRedis(t *testing.T) {
	pool := migratetest.Migrated(t)
	p, clk := newTestProvider(pool, closedRedis())

	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "06:00" {
		t.Fatalf("DSStart = %s", got)
	}
	setDSStart(t, pool, "07:00", "19:00")
	clk.add(time.Second)
	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "06:00" {
		t.Fatalf("before invalidate DSStart = %s, want the cached 06:00", got)
	}
	p.InvalidateSchedule()
	if got := current(t, p).Calendar.Schedule[0].DSStart; got != "07:00" {
		t.Fatalf("after invalidate DSStart = %s, want the reloaded 07:00", got)
	}
}

func TestSiteStateVersionReadGivesUpAfter300ms(t *testing.T) {
	pool := migratetest.Migrated(t)
	rdb := redis.NewClient(&redis.Options{Addr: stalledServer(t)})
	t.Cleanup(func() { _ = rdb.Close() })
	p, _ := newTestProvider(pool, rdb)
	start := time.Now()
	current(t, p)
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Current took %v with a stalled Redis, want the 300 ms give-up", d)
	}
}

// stalledServer accepts connections and never replies: a Redis that hangs, without touching a shared server.
func stalledServer(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})
	return ln.Addr().String()
}

func TestDisplayTimeZoneTTL(t *testing.T) {
	pool := migratetest.Migrated(t)
	p, clk := newTestProvider(pool, closedRedis())
	if got := current(t, p).DisplayTZ; got != "" {
		t.Fatalf("no row: DisplayTZ = %q", got)
	}
	exec(t, pool, `INSERT INTO site_setting (key, value) VALUES ('display', '{"timezone":"Asia/Jakarta"}')`)
	clk.add(9 * time.Second)
	if got := current(t, p).DisplayTZ; got != "" {
		t.Fatalf("at 9 s DisplayTZ = %q, want the cached empty value", got)
	}
	clk.add(time.Second)
	s := current(t, p)
	if s.DisplayTZ != "Asia/Jakarta" || s.DisplayZone() != "Asia/Jakarta" {
		t.Fatalf("at 10 s DisplayTZ = %q zone %q", s.DisplayTZ, s.DisplayZone())
	}
	// a value outside DISPLAY_TIME_ZONES fails displaySettingsSchema: no choice
	exec(t, pool, `UPDATE site_setting SET value = '{"timezone":"Europe/Paris"}' WHERE key = 'display'`)
	clk.add(10 * time.Second)
	if got := current(t, p).DisplayTZ; got != "" {
		t.Fatalf("invalid zone: DisplayTZ = %q", got)
	}
	// DB down keeps the last value
	exec(t, pool, `UPDATE site_setting SET value = '{"timezone":"Asia/Jayapura"}' WHERE key = 'display'`)
	clk.add(10 * time.Second)
	current(t, p)
	pool.Close()
	clk.add(10 * time.Second)
	if got := current(t, p).DisplayTZ; got != "Asia/Jayapura" {
		t.Fatalf("db down: DisplayTZ = %q, want the last Asia/Jayapura", got)
	}
}

func TestFromContext(t *testing.T) {
	if s := From(context.Background()); s.Profile != "" {
		t.Fatalf("empty context: %+v", s)
	}
	want := State{Profile: "wbn", DisplayTZ: "Asia/Jayapura"}
	if got := From(WithState(context.Background(), want)); got.Profile != "wbn" || got.DisplayTZ != "Asia/Jayapura" {
		t.Fatalf("From = %+v", got)
	}
}
