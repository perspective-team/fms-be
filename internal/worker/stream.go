package worker

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const (
	// batchSize is COUNT per stream of one XREADGROUP; a batch below half of it means the worker caught up (live).
	batchSize = 2000
	readBlock = time.Second
	// futureToleranceMs: telemetry more than 15 minutes ahead of the site clock (a wrong device clock) is dropped.
	futureToleranceMs = 15 * 60_000
	ackChunk          = 1000
)

var streams = []string{realtime.StreamTelemetryRaw, realtime.StreamOps}

// entry is a valid stream entry (W:entries.ts Entry): telemetry when tlm is set, else ops.
type entry struct {
	stream, id string
	ts         int64
	tlm        *realtime.Telemetry
	ops        realtime.Ops
}

// ref is a stream entry to ACK.
type ref struct{ stream, id string }

// parseEntries splits an XREADGROUP reply into valid entries and broken ones (ACKed anyway). A pending entry whose
// body was trimmed comes without fields and is broken (W:entries.ts parses 'null'). Entries are sorted by ts, ops
// before telemetry at the same ts (operator status applies before the sample), stable like the V8 sort.
func parseEntries(res []redis.XStream) (entries []entry, bad []ref) {
	for _, s := range res {
		for _, m := range s.Messages {
			raw := "null"
			if v, ok := m.Values[realtime.StreamDataField].(string); ok {
				raw = v
			}
			e := entry{stream: s.Stream, id: m.ID}
			if s.Stream == realtime.StreamTelemetryRaw {
				t, err := realtime.ParseTelemetry([]byte(raw))
				if err != nil {
					bad = append(bad, ref{s.Stream, m.ID})
					continue
				}
				e.ts, e.tlm = t.TSMs, &t
			} else {
				o, err := realtime.ParseOps([]byte(raw))
				if err != nil {
					bad = append(bad, ref{s.Stream, m.ID})
					continue
				}
				e.ts, e.ops = o.TSMs(), o
			}
			entries = append(entries, e)
		}
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		if c := cmp.Compare(a.ts, b.ts); c != 0 {
			return c
		}
		switch {
		case (a.tlm == nil) == (b.tlm == nil):
			return 0
		case a.tlm == nil:
			return -1
		}
		return 1
	})
	return entries, bad
}

func total(res []redis.XStream) int {
	n := 0
	for _, s := range res {
		n += len(s.Messages)
	}
	return n
}

// ensureGroups creates the worker group on both streams (new entries only, `$`); an existing group is fine.
func ensureGroups(ctx context.Context, rdb redis.Cmdable) error {
	for _, s := range streams {
		err := rdb.XGroupCreateMkStream(ctx, s, realtime.GroupWorker, "$").Err()
		if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
			return err
		}
	}
	return nil
}

// readGroup is one XREADGROUP on both streams from id (`0` pending, `>` new); nothing within the block is no error.
func readGroup(ctx context.Context, rdb redis.Cmdable, consumer, id string) ([]redis.XStream, error) {
	res, err := rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: realtime.GroupWorker, Consumer: consumer, Streams: []string{streams[0], streams[1], id, id},
		Count: batchSize, Block: readBlock,
	}).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	return res, err
}

// ackGroups groups the ids by stream in first-seen order (the old Map).
func ackGroups(entries []entry, bad []ref) ([]string, map[string][]string) {
	var order []string
	ids := map[string][]string{}
	add := func(stream, id string) {
		if _, ok := ids[stream]; !ok {
			order = append(order, stream)
		}
		ids[stream] = append(ids[stream], id)
	}
	for _, e := range entries {
		add(e.stream, e.id)
	}
	for _, b := range bad {
		add(b.stream, b.id)
	}
	return order, ids
}

// checkpoint writes worker:state and the XACKs of the batch in one MULTI, so a restart continues from exactly this
// point (W:main.ts:364).
func checkpoint(ctx context.Context, rdb redis.Cmdable, state []byte, entries []entry, bad []ref) error {
	order, ids := ackGroups(entries, bad)
	_, err := rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Set(ctx, realtime.KeyWorkerState, state, 0)
		for _, s := range order {
			for list := ids[s]; len(list) > 0; {
				n := min(ackChunk, len(list))
				p.XAck(ctx, s, realtime.GroupWorker, list[:n]...)
				list = list[n:]
			}
		}
		return nil
	})
	return err
}

// trim drops every entry before the last id of the batch from each stream (all ACKed: the reply is in id order).
func trim(ctx context.Context, rdb redis.Cmdable, res []redis.XStream) error {
	for _, s := range res {
		if len(s.Messages) == 0 {
			continue
		}
		if err := rdb.XTrimMinIDApprox(ctx, s.Stream, s.Messages[len(s.Messages)-1].ID, 0).Err(); err != nil {
			return err
		}
	}
	return nil
}
