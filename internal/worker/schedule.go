package worker

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitectx"
)

// simCommandSchedule is `cmd:sim {cmd:'shift_schedule'}`: a signal only, the simulator reads shift:schedule.
type simCommandSchedule struct {
	Cmd string `json:"cmd"`
}

// LoadScheduleIntoProcess loads the active shift schedule (W:shift-schedule.ts) through sitectx.ShiftSchedule.
// It writes the wire copy to shift:schedule for the simulator (no DB there) and, with notifySim, tells a running
// simulator to reload it. The caller puts the result in its shift.Calendar.
func LoadScheduleIntoProcess(ctx context.Context, db dbtx, rdb redis.Cmdable, notifySim bool) (shift.Schedule, error) {
	s, err := sitectx.ShiftSchedule(ctx, db)
	if err != nil {
		return nil, err
	}
	wire, err := jsjson.Marshal(s.Wire())
	if err != nil {
		return nil, err
	}
	if err := rdb.Set(ctx, realtime.KeyShiftSchedule, wire, 0).Err(); err != nil {
		return nil, fmt.Errorf("worker: tulis %s: %w", realtime.KeyShiftSchedule, err)
	}
	if notifySim {
		if err := realtime.PublishSim(ctx, rdb, simCommandSchedule{Cmd: "shift_schedule"}); err != nil {
			return nil, fmt.Errorf("worker: kirim cmd:sim shift_schedule: %w", err)
		}
	}
	return s, nil
}
