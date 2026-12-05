package realtime

import (
	"context"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Event is a UI event (S:ui-events.ts UiEvent): the type, then its data, like the TS literal.
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Publish sends ev to ui:events and then, when unitID is not empty, to ui:unit:<unitID>, with
// the same payload bytes (W:processor.ts:305). Like the TS, the second PUBLISH is sent even when
// the first fails.
func Publish(ctx context.Context, rdb redis.Cmdable, ev Event, unitID string) error {
	payload, err := jsjson.Marshal(ev)
	if err != nil {
		return err
	}
	err = rdb.Publish(ctx, ChannelUIEvents, payload).Err()
	if unitID != "" {
		err = errors.Join(err, rdb.Publish(ctx, ChannelUIUnit(unitID), payload).Err())
	}
	return err
}

// PublishOps sends an ops event to the worker (old publishOps, A:server/ops.ts): validated like opsEventSchema.parse
// (an invalid event is an error and nothing is sent), then the parsed event, like JSON.stringify(parsed), is added
// to evt:ops with MAXLEN ~ STREAM_MAXLEN.ops.
func PublishOps(ctx context.Context, rdb redis.Cmdable, ev any) error {
	raw, err := jsjson.Marshal(ev)
	if err != nil {
		return err
	}
	parsed, err := ParseOps(raw)
	if err != nil {
		return fmt.Errorf("realtime: event ops tidak valid: %w", err)
	}
	payload, err := jsjson.Marshal(parsed)
	if err != nil {
		return err
	}
	return rdb.XAdd(ctx, &redis.XAddArgs{
		Stream: StreamOps, MaxLen: StreamMaxLenOps, Approx: true, Values: []any{StreamDataField, payload},
	}).Err()
}

// PublishSim sends a simulator command to cmd:sim.
func PublishSim(ctx context.Context, rdb redis.Cmdable, cmd any) error {
	payload, err := jsjson.Marshal(cmd)
	if err != nil {
		return err
	}
	return rdb.Publish(ctx, ChannelSimCommand, payload).Err()
}
