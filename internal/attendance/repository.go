package attendance

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/platform/pgnum"
	"github.com/perspective-team/fms-be/internal/shift"
)

// queryTimeout bounds the attendance query (one pass over the roster and the shift's sessions).
const queryTimeout = 10 * time.Second

// ms cuts an instant to the millisecond, like the JS Date the old code made of the jsonb text.
func ms(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }

// RawParams selects the operators of one shift: the shift date and code, the crew that works it and, for the drawer,
// one operator.
type RawParams struct {
	ShiftDate  string
	ShiftCode  shift.Code
	Crew       shift.Crew
	OperatorID *string
}

// loadRaw is attendanceRaw: the scheduled operators (roster of the crew on active units with a tablet, active operators)
// joined with every session of the shift.
func loadRaw(ctx context.Context, db dbgen.DBTX, p RawParams) ([]RawAttendance, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).AttendanceRaw(ctx, dbgen.AttendanceRawParams{
		OperatorID: p.OperatorID, Crew: string(p.Crew), ShiftDate: pgnum.Date(p.ShiftDate), ShiftCode: string(p.ShiftCode),
	})
	if err != nil {
		return nil, fmt.Errorf("attendance: query: %w", err)
	}
	out := make([]RawAttendance, len(rows))
	for i, r := range rows {
		var sessions []RawSession
		if err := json.Unmarshal(r.Sessions, &sessions); err != nil {
			return nil, fmt.Errorf("attendance: sessions of %s: %w", r.OperatorID, err)
		}
		for j := range sessions {
			s := &sessions[j]
			s.LoginAt = ms(s.LoginAt)
			if s.LogoutAt != nil {
				t := ms(*s.LogoutAt)
				s.LogoutAt = &t
			}
		}
		out[i] = RawAttendance{
			OperatorID: r.OperatorID, Name: r.Name, EmployeeNo: r.EmployeeNo, Crew: shift.Crew(r.Crew), Role: r.Role,
			ScheduledUnitID: r.ScheduledUnitID, Sessions: sessions,
		}
	}
	return out, nil
}
