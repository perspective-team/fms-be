// Package siteclock gives the site's "now": the simulator clock when one runs, else the wall clock
// (old siteNow, A:server/modules/units/units.controller.ts:22).
package siteclock

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
)

// readTimeout bounds the sim:clock read so a slow Redis cannot hold a request (old readyRedis skipped a Redis not ready).
const readTimeout = 300 * time.Millisecond

// simTimeField is the sim:clock hash field the simulator writes.
const simTimeField = "simTime"

// Now is HGET sim:clock simTime; a missing, unparsable or failed read gives the wall clock. Truncated to ms like a JS Date.
func Now(ctx context.Context, rdb redis.Cmdable) time.Time {
	v, err := redisx.Race(ctx, readTimeout, func(ctx context.Context) (string, error) {
		return rdb.HGet(ctx, realtime.KeySimClock, simTimeField).Result()
	})
	// shortcut: RFC 3339 only, JS new Date() also takes other forms; the simulator always writes toISOString().
	if err == nil {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return time.UnixMilli(t.UnixMilli()).UTC()
		}
	}
	return time.UnixMilli(time.Now().UnixMilli()).UTC()
}
