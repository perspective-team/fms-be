package worker

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
)

// simCommandSchedule is `cmd:sim {cmd:'shift_schedule'}`: a signal only, the simulator reads shift:schedule.
type simCommandSchedule struct {
	Cmd string `json:"cmd"`
}

// LoadScheduleIntoProcess loads the active shift schedule (W:shift-schedule.ts): the versions not cancelled, ordered,
// with `-infinity` as shift.Origin and instants truncated to ms (JS Dates); an empty table is the initial schedule.
// It writes the wire copy to shift:schedule for the simulator (no DB there) and, with notifySim, tells a running
// simulator to reload it. The caller puts the result in its shift.Calendar.
func LoadScheduleIntoProcess(ctx context.Context, db dbtx, rdb redis.Cmdable, notifySim bool) (shift.Schedule, error) {
	rows, err := shiftScheduleRows(ctx, db)
	if err != nil {
		return nil, err
	}
	s := shift.InitialSchedule
	if len(rows) > 0 {
		s = make(shift.Schedule, len(rows))
		for i, r := range rows {
			v := shift.Version{
				EffectiveFrom: shift.Origin, DSStart: r.DsStart, NSStart: r.NsStart, DSIshomaStart: r.DsIshomaStart,
				NSIshomaStart: r.NsIshomaStart,
			}
			// -infinity comes back NULL and stays shift.Origin, the old SCHEDULE_ORIGIN (Phase 4 TODO rule)
			if t, ok := r.EffectiveFrom.(time.Time); ok {
				v.EffectiveFrom = time.UnixMilli(t.UnixMilli()).UTC()
			}
			if r.TransitionStart != nil {
				t := time.UnixMilli(r.TransitionStart.UnixMilli()).UTC()
				v.TransitionStart = &t
			}
			s[i] = v
		}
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
