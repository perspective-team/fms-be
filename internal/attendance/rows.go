// Package attendance serves the Kehadiran screen: one row per operator of a shift, the drawer of one operator and the
// Excel of a date. rows.go is the pure part (M:attendance/attendance.rows.ts); the unit tabs use P2HState and
// P2HFindingViews from p2h.go.
package attendance

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"time"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/shift"
)

const msPerSecond = 1000

// EndReasonReplaced is the end_reason of a session closed because someone logged in on the unit (or the operator on
// another unit).
const EndReasonReplaced = "replaced"

// Next is the session that starts exactly when a `replaced` session closes, on the same unit or of the same operator.
type Next struct {
	OperatorID string `json:"operatorId"`
	Name       string `json:"name"`
	UnitID     string `json:"unitId"`
}

// RawSession is one operator_session of the shift (old RawSession). Times are cut to the millisecond by the repository.
type RawSession struct {
	ID             int64           `json:"id"`
	UnitID         string          `json:"unitId"`
	Source         string          `json:"source"`
	LoginAt        time.Time       `json:"loginAt"`
	LogoutAt       *time.Time      `json:"logoutAt"`
	EndReason      *string         `json:"endReason"`
	HmLogin        *float64        `json:"hmLogin"`
	HmLogout       *float64        `json:"hmLogout"`
	HmLogoutSource *string         `json:"hmLogoutSource"`
	P2H            *RawP2h         `json:"p2h"`
	Summary        json.RawMessage `json:"summary"` // the frozen summary jsonb; empty or null while the session is open
	Next           *Next           `json:"next"`
	// FitRisks are the risky answers of the fit form (empty: fit); nil: the form was not filled in.
	FitRisks []string `json:"fitRisks"`
}

// workSeconds is `summary?.workSeconds`: nil when there is no summary or it has no number there.
func (s RawSession) workSeconds() *float64 {
	var v struct {
		WorkSeconds *float64 `json:"workSeconds"`
	}
	if json.Unmarshal(s.Summary, &v) != nil {
		return nil
	}
	return v.WorkSeconds
}

// RawAttendance is one operator of the shift with the sessions (old RawAttendance). ScheduledUnitID is nil when the
// operator is not on the roster of the crew.
type RawAttendance struct {
	OperatorID      string
	Name            string
	EmployeeNo      *string
	Crew            shift.Crew
	Role            string
	ScheduledUnitID *string
	Sessions        []RawSession
}

// RowContext is what a row needs besides the raw data.
type RowContext struct {
	ShiftStart, ShiftEnd time.Time
	ShiftCrew            shift.Crew
	Now                  time.Time
}

// Note kinds of AttendanceNote.
const (
	NoteWorking  = "working"
	NoteReplaced = "replaced"
	NoteLogout   = "logout"
	// NoteRepaired is a kind of the old AttendanceNote type that no end_reason produces today; the Excel text handles it.
	NoteRepaired = "repaired"
)

// AttendanceNote says how a session ended (old AttendanceNote). Working has only a kind; the other kinds also have
// At (the logout time), and `replaced` also ByName (who took the unit) and ToUnitID (where the same operator went),
// each possibly null.
type AttendanceNote struct {
	Kind     string    `json:"kind"`
	At       time.Time `json:"at,omitempty"`
	ByName   *string   `json:"byName,omitempty"`
	ToUnitID *string   `json:"toUnitId,omitempty"`
}

// MarshalJSON writes the three shapes of the old union: {kind}, {kind, at}, {kind, at, byName, toUnitId}.
func (n AttendanceNote) MarshalJSON() ([]byte, error) {
	switch n.Kind {
	case NoteWorking:
		return []byte(`{"kind":"working"}`), nil
	case NoteReplaced:
		return jsjson.Marshal(struct {
			Kind     string  `json:"kind"`
			At       string  `json:"at"`
			ByName   *string `json:"byName"`
			ToUnitID *string `json:"toUnitId"`
		}{n.Kind, jsjson.ISO(n.At), n.ByName, n.ToUnitID})
	}
	return jsjson.Marshal(struct {
		Kind string `json:"kind"`
		At   string `json:"at"`
	}{n.Kind, jsjson.ISO(n.At)})
}

// SessionNote is sessionNote: working while open; else why it ended. A `replaced` session says who took the unit
// (another operator: ByName) or where the same operator went (ToUnitID).
func SessionNote(s RawSession, operatorID string) AttendanceNote {
	if s.LogoutAt == nil {
		return AttendanceNote{Kind: NoteWorking}
	}
	n := AttendanceNote{Kind: NoteLogout, At: *s.LogoutAt}
	if s.EndReason != nil {
		n.Kind = *s.EndReason
	}
	if n.Kind == NoteReplaced && s.Next != nil {
		if s.Next.OperatorID == operatorID {
			n.ToUnitID = &s.Next.UnitID
		} else {
			n.ByName = &s.Next.Name
		}
	}
	return n
}

// Row is one line of the screen (old AttendanceRow), in the key order of buildRow.
type Row struct {
	OperatorID      string                 `json:"operatorId"`
	Name            string                 `json:"name"`
	EmployeeNo      *string                `json:"employeeNo"`
	Crew            shift.Crew             `json:"crew"`
	Scheduled       bool                   `json:"scheduled"`
	ScheduledUnitID *string                `json:"scheduledUnitId"`
	UsedUnitID      *string                `json:"usedUnitId"`
	Status          shift.AttendanceStatus `json:"status"`
	LateMin         *int                   `json:"lateMin"`
	Tag             *shift.AttendanceTag   `json:"tag"`
	FirstLoginAt    *jsjson.Time           `json:"firstLoginAt"`
	LastLogoutAt    *jsjson.Time           `json:"lastLogoutAt"`
	P2H             string                 `json:"p2h"`
	HmStart         *jsjson.Num            `json:"hmStart"`
	HmEnd           *jsjson.Num            `json:"hmEnd"`
	WorkSeconds     *int64                 `json:"workSeconds"`
	Note            *AttendanceNote        `json:"note"`
	SessionCount    int                    `json:"sessionCount"`
}

// ByLogin orders sessions by login time, then id.
func ByLogin(a, b RawSession) int {
	return cmp.Or(cmp.Compare(a.LoginAt.UnixMilli(), b.LoginAt.UnixMilli()), cmp.Compare(a.ID, b.ID))
}

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// BuildRow is buildRow: one row per operator. The status comes from the first login; the unit used, P2H, HM and the
// note from the last session; the duration is the sum of all sessions (a closed one counts its summary, an open one
// runs up to now).
func BuildRow(raw RawAttendance, c RowContext) Row {
	sessions := slices.SortedStableFunc(slices.Values(raw.Sessions), ByLogin)
	var last *RawSession
	logins := make([]time.Time, len(sessions))
	for i := range sessions {
		logins[i] = sessions[i].LoginAt
		last = &sessions[i]
	}
	scheduled := raw.ScheduledUnitID != nil
	st := shift.AttendanceOf(scheduled, logins, c.ShiftStart, c.ShiftEnd, c.Now)
	r := Row{
		OperatorID: raw.OperatorID, Name: raw.Name, EmployeeNo: raw.EmployeeNo, Crew: raw.Crew, Scheduled: scheduled,
		ScheduledUnitID: raw.ScheduledUnitID, Status: st.Status, LateMin: st.LateMin, FirstLoginAt: timePtr(st.FirstLoginAt),
		P2H: P2HNone, SessionCount: len(sessions),
	}
	if last != nil {
		r.UsedUnitID = &last.UnitID
		r.LastLogoutAt = timePtr(last.LogoutAt)
		r.P2H = P2HState(last.P2H)
		r.HmStart, r.HmEnd = numPtr(last.HmLogin), numPtr(last.HmLogout)
		note := SessionNote(*last, raw.OperatorID)
		r.Note = &note
		r.WorkSeconds = workSeconds(sessions, c.Now)
	}
	r.Tag = shift.TagOf(scheduled, raw.ScheduledUnitID, r.UsedUnitID, raw.Role == "operator_spare", raw.Crew, c.ShiftCrew)
	return r
}

// workSeconds is the rounded sum of the sessions' seconds, nil without a session.
func workSeconds(sessions []RawSession, now time.Time) *int64 {
	total := 0.0
	for _, s := range sessions {
		if s.LogoutAt == nil {
			total += max(0, float64(now.UnixMilli()-s.LoginAt.UnixMilli())/msPerSecond)
		} else if ws := s.workSeconds(); ws != nil {
			total += *ws
		} else {
			total += float64(s.LogoutAt.UnixMilli()-s.LoginAt.UnixMilli()) / msPerSecond
		}
	}
	n := int64(jsmath.Round(total))
	return &n
}

// AttendanceSummary counts the rows per status (old AttendanceSummary).
type AttendanceSummary struct {
	Scheduled   int `json:"scheduled"`
	OnTime      int `json:"onTime"`
	Late        int `json:"late"`
	NotYet      int `json:"notYet"`
	Absent      int `json:"absent"`
	OffSchedule int `json:"offSchedule"`
}

// Summarize is summarize: `scheduled` counts the scheduled rows, the others the status of every row.
func Summarize(rows []Row) AttendanceSummary {
	var out AttendanceSummary
	for _, r := range rows {
		if r.Scheduled {
			out.Scheduled++
		}
		switch r.Status {
		case shift.OnTime:
			out.OnTime++
		case shift.Late:
			out.Late++
		case shift.NotYet:
			out.NotYet++
		case shift.Absent:
			out.Absent++
		default:
			out.OffSchedule++
		}
	}
	return out
}

// OrderRows is orderRows: the scheduled rows by scheduled unit (numeric order, `DT-2` before `DT-10`) then name (Indonesian
// collation), then the rows off schedule by first login, then name. The sort is stable, like Array#sort.
func OrderRows(rows []Row) []Row {
	unit := collate.New(language.English, collate.Numeric) // JS localeCompare(b, 'en', { numeric: true })
	name := collate.New(language.Indonesian)               // JS localeCompare(b, 'id')
	var sched, off []Row
	for _, r := range rows {
		if r.Scheduled {
			sched = append(sched, r)
		} else {
			off = append(off, r)
		}
	}
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	slices.SortStableFunc(sched, func(a, b Row) int {
		return cmp.Or(unit.CompareString(str(a.ScheduledUnitID), str(b.ScheduledUnitID)), name.CompareString(a.Name, b.Name))
	})
	// The ISO strings of the old sort have one fixed format, so they order like the instants; no login sorts first.
	slices.SortStableFunc(off, func(a, b Row) int {
		return cmp.Or(cmpTime(a.FirstLoginAt, b.FirstLoginAt), name.CompareString(a.Name, b.Name))
	})
	return append(sched, off...)
}

func cmpTime(a, b *jsjson.Time) int {
	ms := func(t *jsjson.Time) int64 {
		if t == nil {
			return math.MinInt64 // an empty string sorts before any time
		}
		return time.Time(*t).UnixMilli()
	}
	return cmp.Compare(ms(a), ms(b))
}

// Rows is rowsFor: one row per operator, in screen order.
func Rows(raws []RawAttendance, c RowContext) []Row {
	rows := make([]Row, len(raws))
	for i, r := range raws {
		rows[i] = BuildRow(r, c)
	}
	return OrderRows(rows)
}
