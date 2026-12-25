// Package opsession ports the operator sessions as the old worker handles them: W:sessions.ts (attribution and
// the timeout close) and the DB:sessions.ts helpers it calls (simulated sessions, close with summary).
package opsession

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/shift"
)

// Unit kinds of a summary (S:session.ts SESSION_UNIT_KINDS).
const (
	KindLoader  = "loader"
	KindHauler  = "hauler"
	KindSupport = "support"
)

// End reasons the worker writes.
const (
	ReasonTimeout  = "timeout"
	ReasonShiftEnd = "shift_end"
	ReasonReplaced = "replaced"
)

// Session sources.
const (
	SourceTablet = "tablet"
	SourceSim    = "sim"
)

const msPerSecond = 1000

// OpenSession is a session without logout (old OpenSessionRow). LoginAt is truncated to the millisecond.
type OpenSession struct {
	ID         int64
	UnitID     string
	OperatorID string
	ShiftDate  string
	ShiftCode  shift.Code
	LoginAt    time.Time
	HmLogin    *float64
	Source     string
}

// Production is one material line of a summary.
type Production struct {
	Material string     `json:"material"`
	Qty      jsjson.Num `json:"qty"`
	Unit     string     `json:"unit"`
}

// Summary is the old SessionSummary (S:session.ts), stored in operator_session.summary. Field order is the
// object literal of DB:sessions.ts sessionSummary.
type Summary struct {
	WorkSeconds   int64                `json:"workSeconds"`
	StatusSeconds jsjson.Object[int32] `json:"statusSeconds"`
	Cycles        *int64               `json:"cycles"`
	// Production is nil (JSON null) for support units, a non-nil slice otherwise.
	Production []Production `json:"production"`
	UnitKind   string       `json:"unitKind"`
	HmStart    *jsjson.Num  `json:"hmStart"`
	HmEnd      *jsjson.Num  `json:"hmEnd"`
}

// TimedOut is a session closed by CloseTimedOut (old TimedOutSession).
type TimedOut struct {
	Session OpenSession
	Summary Summary
}

// OperatorChanged is the `operator_changed` UI event data (S:ui-events.ts:134), fields in the emit order of
// W:processor.ts:939. At is a string because the old worker forwards the raw event `ts` for sim sessions and
// toISOString() otherwise.
type OperatorChanged struct {
	UnitID       string  `json:"unitId"`
	OperatorID   *string `json:"operatorId"`
	OperatorName *string `json:"operatorName"`
	SessionID    *int64  `json:"sessionId"`
	At           string  `json:"at"`
}

// simP2H is the always-passed P2H of a simulated session (DB:sessions.ts simP2h).
type simP2H struct {
	Items   jsjson.Object[string] `json:"items"`
	Reasons jsjson.Object[string] `json:"reasons"`
	HM      *jsjson.Num           `json:"hm"`
	Note    *string               `json:"note"`
	At      jsjson.Time           `json:"at"`
	Failed  []string              `json:"failed"`
	Source  string                `json:"source"`
}

func newSimP2H(at time.Time) simP2H {
	return simP2H{At: jsjson.Time(at), Failed: []string{}, Source: SourceSim}
}

func ms(t time.Time) time.Time { return t.Truncate(time.Millisecond).UTC() }

func numPtr(f *float64) *jsjson.Num {
	if f == nil {
		return nil
	}
	n := jsjson.Num(*f)
	return &n
}

// SummaryParams is the old SessionSummaryParams.
type SummaryParams struct {
	UnitID         string
	From, To       time.Time
	HmStart, HmEnd *float64
}

// SessionSummary summarises [From, To]: seconds per status (clipped to the range, an open interval counts up to
// To), valid cycles and production per material (load_end_at in [From, To)). A To before From is clamped to From.
func SessionSummary(ctx context.Context, db DBTX, p SummaryParams) (Summary, error) {
	from, to := ms(p.From), ms(p.To)
	if to.Before(from) {
		to = from
	}
	kind, err := UnitKind(ctx, db, p.UnitID)
	if err != nil {
		return Summary{}, err
	}
	rows, err := statusSeconds(ctx, db, p.UnitID, from, to)
	if err != nil {
		return Summary{}, err
	}
	s := Summary{UnitKind: kind, HmStart: numPtr(p.HmStart), HmEnd: numPtr(p.HmEnd)}
	for _, r := range rows {
		s.StatusSeconds.Set(r.Status, r.Secs)
	}
	if kind != KindSupport {
		prod, err := production(ctx, db, kind, p.UnitID, from, to)
		if err != nil {
			return Summary{}, err
		}
		cycles := int64(0)
		s.Production = make([]Production, 0, len(prod))
		for _, r := range prod {
			cycles += r.N
			s.Production = append(s.Production, Production{Material: r.Material, Qty: jsjson.Num(r.Qty), Unit: r.Unit})
		}
		s.Cycles = &cycles
	}
	s.WorkSeconds = int64(max(0, jsmath.Round(float64(to.UnixMilli()-from.UnixMilli())/msPerSecond)))
	return s, nil
}

// CloseParams closes one session (old closeSessionWithSummary parameters).
type CloseParams struct {
	Session    OpenSession
	At         time.Time
	Reason     string
	HM         *float64
	HMSource   *string // "operator", "system" or nil
	LastSeenAt *time.Time
}

// CloseWithSummary closes one session with its summary: the work window ends at shift.WorkWindowEnd, the summary
// runs from login to that end. closed is false when someone else closed the session first; the summary is still
// returned.
func CloseWithSummary(ctx context.Context, db DBTX, p CloseParams) (closed bool, s Summary, err error) {
	p.At = ms(p.At)
	to := shift.WorkWindowEnd(p.Reason, p.At, p.LastSeenAt)
	s, err = SessionSummary(ctx, db, SummaryParams{
		UnitID: p.Session.UnitID, From: p.Session.LoginAt, To: to, HmStart: p.Session.HmLogin, HmEnd: p.HM,
	})
	if err != nil {
		return false, s, err
	}
	b, err := jsjson.Marshal(s)
	if err != nil {
		return false, s, fmt.Errorf("opsession: summary of session %d: %w", p.Session.ID, err)
	}
	closed, err = closeRow(ctx, db, p, b)
	return closed, s, err
}

// OpenSimParams opens a simulated session.
type OpenSimParams struct {
	UnitID     string
	OperatorID string
	At         time.Time
	ShiftDate  string
	ShiftCode  shift.Code
}

// SimOpened is the old openSimSession result.
type SimOpened struct {
	ID           int64
	Created      bool
	OperatorName string
}

// OpenSim opens a simulated operator session (old openSimSession), idempotently: nil when the operator does not
// exist or the unit or operator holds a tablet session; an open sim session of (unit, operator), or one with the
// same login_at, is reused (Created false); other open sim sessions of the unit or operator are closed `replaced`
// at At; else a new session without HM and with a passed P2H.
func OpenSim(ctx context.Context, db DBTX, p OpenSimParams) (*SimOpened, error) {
	p.At = ms(p.At)
	name, ok, err := operatorName(ctx, db, p.OperatorID)
	if err != nil || !ok {
		return nil, err
	}
	open, err := openOfUnitOrOperator(ctx, db, p.UnitID, p.OperatorID)
	if err != nil {
		return nil, err
	}
	for _, s := range open {
		if s.Source == SourceTablet {
			return nil, nil //nolint:nilnil // held by a tablet (old null)
		}
	}
	id, ok, err := sameSim(ctx, db, p)
	if err != nil {
		return nil, err
	}
	if ok {
		return &SimOpened{ID: id, OperatorName: name}, nil
	}
	for _, s := range open {
		if _, _, err := CloseWithSummary(ctx, db, CloseParams{Session: s, At: p.At, Reason: ReasonReplaced}); err != nil {
			return nil, err
		}
	}
	p2h, err := jsjson.Marshal(newSimP2H(p.At))
	if err != nil {
		return nil, fmt.Errorf("opsession: sim p2h: %w", err)
	}
	id, err = insertSim(ctx, db, p, p2h)
	if err != nil {
		return nil, err
	}
	return &SimOpened{ID: id, Created: true, OperatorName: name}, nil
}

// CloseSim closes the open sim session of (unit, operator) with shift_end and no HM (old closeSimSession). nil when
// none is open or it was closed by someone else first.
func CloseSim(ctx context.Context, db DBTX, unitID, operatorID string, at time.Time) (*OpenSession, error) {
	s, err := latestOpenSim(ctx, db, unitID, operatorID)
	if err != nil || s == nil {
		return nil, err
	}
	closed, _, err := CloseWithSummary(ctx, db, CloseParams{Session: *s, At: at, Reason: ReasonShiftEnd})
	if err != nil || !closed {
		return nil, err
	}
	return s, nil
}

// CloseEndedSim closes, with shift_end at the end of their shift, the sim sessions still open after that shift
// ended (old closeEndedSimSessions). It returns the sessions it closed. cal replaces the old global schedule.
func CloseEndedSim(ctx context.Context, db DBTX, cal shift.Calendar, now time.Time) ([]OpenSession, error) {
	open, err := openBySource(ctx, db, SourceSim)
	if err != nil {
		return nil, err
	}
	var out []OpenSession
	for _, s := range open {
		info, err := cal.ByDate(s.ShiftDate, s.ShiftCode)
		if err != nil {
			return nil, err
		}
		if info.End.UnixMilli() > now.UnixMilli() {
			continue
		}
		closed, _, err := CloseWithSummary(ctx, db, CloseParams{Session: s, At: info.End, Reason: ReasonShiftEnd})
		if err != nil {
			return nil, err
		}
		if closed {
			out = append(out, s)
		}
	}
	return out, nil
}

// CloseTimedOut closes the open tablet sessions past the timeout (shift end + 2 h on the sim clock, tablet idle
// 30 min on the wall clock) with reason timeout and no HM (W:sessions.ts closeTimedOutSessions). The wall time of
// tablet:seen decides idleness, its sim time cuts the work window. Sim sessions close in CloseEndedSim instead.
func CloseTimedOut(ctx context.Context, db *pgxpool.Pool, rdb redis.Cmdable, cal shift.Calendar, simNow time.Time,
	wallNowMs int64,
) ([]TimedOut, error) {
	open, err := openBySource(ctx, db, SourceTablet)
	if err != nil {
		return nil, err
	}
	var closed []TimedOut
	for _, s := range open {
		info, err := cal.ByDate(s.ShiftDate, s.ShiftCode)
		if err != nil {
			return nil, err
		}
		raw, err := tabletSeenRaw(ctx, rdb, s.ID)
		if err != nil {
			return nil, err
		}
		var (
			lastMs   *int64
			lastSeen *time.Time
		)
		if seen := ParseTabletSeen(raw); seen != nil {
			v := lastSeenMs(seen.WallMs)
			lastMs, lastSeen = &v, seen.Sim
		}
		if !shift.SessionTimedOut(info.End, simNow, lastMs, wallNowMs) {
			continue
		}
		ok, sum, err := CloseWithSummary(ctx, db, CloseParams{Session: s, At: simNow, Reason: ReasonTimeout, LastSeenAt: lastSeen})
		if err != nil {
			return nil, err
		}
		if ok {
			closed = append(closed, TimedOut{Session: s, Summary: sum})
		}
	}
	return closed, nil
}

// TabletSeen is a parsed tablet:seen value. Sim is nil when JS `new Date(sim)` is an Invalid Date, which
// workWindowEnd then ignores exactly like a missing value.
type TabletSeen struct {
	WallMs float64
	Sim    *time.Time
}

// maxDateMs is the largest JS Date time value (TimeClip).
const maxDateMs = 8.64e15

// ParseTabletSeen is the old parseTabletSeen (S:session.ts): nil when empty, broken, incomplete or the old
// format (a plain number).
func ParseTabletSeen(raw *string) *TabletSeen {
	if raw == nil {
		return nil
	}
	var v map[string]any
	if json.Unmarshal([]byte(*raw), &v) != nil {
		return nil // not JSON, or not an object (number, string, array); a number beyond float64 also fails here, like JS Infinity
	}
	wall, okW := v["wall"].(float64)
	sim, okS := v["sim"].(float64)
	if !okW || !okS {
		return nil
	}
	out := &TabletSeen{WallMs: wall}
	if math.Abs(sim) <= maxDateMs {
		t := time.UnixMilli(int64(math.Trunc(sim))).UTC() // TimeClip truncates toward zero
		out.Sim = &t
	}
	return out
}

// lastSeenMs turns the wall time (a JS number, maybe fractional) into the int64 shift.SessionTimedOut takes. With
// an integer wallNowMs, `wallNow - wall >= d` equals `wallNow - ceil(wall) >= d`; the clamp keeps the subtraction
// from overflowing for absurd values and keeps their outcome.
func lastSeenMs(wall float64) int64 {
	const limit = 1 << 62
	return int64(max(min(math.Ceil(wall), limit), -limit))
}
