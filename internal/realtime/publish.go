package realtime

import (
	"context"
	"errors"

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

// PublishSim sends a simulator command to cmd:sim.
func PublishSim(ctx context.Context, rdb redis.Cmdable, cmd any) error {
	payload, err := jsjson.Marshal(cmd)
	if err != nil {
		return err
	}
	return rdb.Publish(ctx, ChannelSimCommand, payload).Err()
}
