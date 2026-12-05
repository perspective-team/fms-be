package siteclock_test

import (
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/testenv"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

func TestSiteNowReadsSimClock(t *testing.T) {
	rdb := testenv.Redis(t)
	ctx := t.Context()
	t.Cleanup(func() { rdb.Del(ctx, realtime.KeySimClock) })

	if err := rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2026-11-05T07:30:00.123456Z").Err(); err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 11, 5, 7, 30, 0, 123_000_000, time.UTC)
	if got := siteclock.Now(ctx, rdb); !got.Equal(want) {
		t.Errorf("Now = %v, want %v (truncated to ms)", got, want)
	}

	// an offset is accepted like new Date()
	rdb.HSet(ctx, realtime.KeySimClock, "simTime", "2026-11-05T15:30:00+08:00")
	if got := siteclock.Now(ctx, rdb); !got.Equal(time.Date(2026, 11, 5, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("offset: Now = %v", got)
	}

	for _, bad := range []string{"", "not a date"} {
		rdb.HSet(ctx, realtime.KeySimClock, "simTime", bad)
		assertWallClock(t, siteclock.Now(ctx, rdb))
	}
	rdb.Del(ctx, realtime.KeySimClock)
	assertWallClock(t, siteclock.Now(ctx, rdb))
}

func TestSiteNowFallsBackWhenRedisDown(t *testing.T) {
	rdb := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
	_ = rdb.Close()
	assertWallClock(t, siteclock.Now(t.Context(), rdb))
}

func assertWallClock(t *testing.T, got time.Time) {
	t.Helper()
	if d := time.Since(got); d < 0 || d > 2*time.Second {
		t.Errorf("Now = %v, want the wall clock", got)
	}
	if got.Nanosecond()%int(time.Millisecond) != 0 {
		t.Errorf("Now = %v is not truncated to ms", got)
	}
}
