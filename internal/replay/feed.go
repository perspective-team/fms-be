package replay

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	pollEvery = 10 * time.Millisecond
	waitLimit = 5 * time.Minute
)

// Chunk is at most --chunk consecutive entries of one tick, with that tick's clock.
type Chunk struct {
	Entries []Entry
	Clock   Clock
}

// Chunks splits a tick; a chunk never runs past its clock line, and a tick without entries is one empty chunk
// (the clock still moves).
func Chunks(t Tick, size int) []Chunk {
	if len(t.Entries) == 0 {
		return []Chunk{{Clock: t.Clock}}
	}
	var out []Chunk
	for i := 0; i < len(t.Entries); i += size {
		out = append(out, Chunk{Entries: t.Entries[i:min(i+size, len(t.Entries))], Clock: t.Clock})
	}
	return out
}

// Feeder writes chunks to the streams and remembers the last id per stream.
type Feeder struct {
	rdb  *redis.Client
	last map[string]string
}

// NewFeeder feeds rdb.
func NewFeeder(rdb *redis.Client) *Feeder { return &Feeder{rdb: rdb, last: map[string]string{}} }

// SetClock writes the sim:clock hash.
func (f *Feeder) SetClock(ctx context.Context, c Clock) error {
	if err := f.rdb.HSet(ctx, realtime.KeySimClock, c.Fields()).Err(); err != nil {
		return fmt.Errorf("HSET %s: %w", realtime.KeySimClock, err)
	}
	return nil
}

// Add XADDs the chunk's entries to evt:ops / tlm:raw in recorded order inside one MULTI.
func (f *Feeder) Add(ctx context.Context, c Chunk) error {
	if len(c.Entries) == 0 {
		return nil
	}
	streams := make([]string, len(c.Entries))
	cmds, err := f.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		for i, e := range c.Entries {
			streams[i] = realtime.StreamTelemetryRaw
			if e.Kind == KindOps {
				streams[i] = realtime.StreamOps
			}
			p.XAdd(ctx, &redis.XAddArgs{Stream: streams[i], Values: []any{realtime.StreamDataField, e.Data}})
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("XADD chunk: %w", err)
	}
	for i, cmd := range cmds {
		if x, ok := cmd.(*redis.StringCmd); ok {
			f.last[streams[i]] = x.Val()
		}
	}
	return nil
}

// Drained waits until the worker group has read and ACKed everything fed so far on both streams
// (XINFO GROUPS: pending 0, lag 0, last-delivered-id = the last id fed). alive returns an error once the worker died.
func (f *Feeder) Drained(ctx context.Context, alive func() error) error {
	return pollUntil(ctx, alive, "stream belum habis dibaca worker", func() (bool, error) {
		for _, s := range []string{realtime.StreamTelemetryRaw, realtime.StreamOps} {
			ok, err := f.drained(ctx, s)
			if !ok || err != nil {
				return false, err
			}
		}
		return true, nil
	})
}

func (f *Feeder) drained(ctx context.Context, stream string) (bool, error) {
	groups, err := f.rdb.XInfoGroups(ctx, stream).Result()
	if err != nil {
		return false, nil //nolint:nilerr // the stream or group does not exist yet: keep waiting
	}
	for _, g := range groups {
		if g.Name != realtime.GroupWorker {
			continue
		}
		last, fed := f.last[stream]
		// lag is -1 when Redis cannot compute it; last-delivered-id still proves it
		return g.Pending == 0 && g.Lag <= 0 && (!fed || g.LastDeliveredID == last), nil
	}
	return false, nil
}

// pollUntil polls cond every pollEvery until it holds, the worker dies, or waitLimit passes.
func pollUntil(ctx context.Context, alive func() error, what string, cond func() (bool, error)) error {
	deadline := time.Now().Add(waitLimit)
	for {
		ok, err := cond()
		if err != nil {
			// name the wait and say whether the worker still runs: a bare "unexpected EOF" from Redis or
			// Postgres looks like a dead worker but is not one
			return fmt.Errorf("%s: %w (worker: %s)", what, err, workerStatus(alive()))
		}
		if ok {
			return nil
		}
		if err := alive(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New(what + " setelah " + waitLimit.String())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollEvery):
		}
	}
}

func workerStatus(err error) string {
	if err == nil {
		return "masih jalan"
	}
	return err.Error()
}
