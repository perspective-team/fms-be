package shift

import (
	"math"
	"time"

	"github.com/perspective-team/fms-be/internal/jsmath"
)

// Tablet session rules (old session.ts).
const (
	EarlyLoginMin               = 60  // a login may start this long before the next shift and counts for it
	SessionTimeoutAfterShiftMin = 120 // a session closes this long after its shift ends (if the tablet is idle)
	TabletIdleMin               = 30  // a tablet not seen for this long is idle (wall clock)
	HMGapToleranceH             = 1   // HM end may exceed HM start + work hours by this much before it is flagged
)

const (
	minMs       = int64(time.Minute / time.Millisecond)
	secPerHour  = 3600
	hmPerDecile = 10 // HM resolution is 0.1 h
)

// Crew is an operator crew.
type Crew string

// Crews: day shift crew A, night shift crew B.
const (
	CrewA Crew = "A"
	CrewB Crew = "B"
)

// CrewOf is the crew working a shift: DS crew A, NS crew B (same as the simulator).
func CrewOf(code Code) Crew {
	if code == DS {
		return CrewA
	}
	return CrewB
}

// InEarlyLoginWindow reports whether the next shift starts within EarlyLoginMin of at.
func (c Calendar) InEarlyLoginWindow(at time.Time) bool {
	at = ms(at)
	next := c.At(c.At(at).End)
	return next.Start.Sub(at) < EarlyLoginMin*time.Minute
}

// SessionShiftFor picks, between the current shift and the next one (when it starts within
// EarlyLoginMin), the one whose crew is the operator's; neither matches: the current shift.
// A nil crewOf means CrewOf.
func (c Calendar) SessionShiftFor(at time.Time, operatorCrew Crew, crewOf func(Code) Crew) Info {
	if crewOf == nil {
		crewOf = CrewOf
	}
	current := c.At(at)
	if crewOf(current.Code) == operatorCrew || !c.InEarlyLoginWindow(at) {
		return current
	}
	if next := c.At(current.End); crewOf(next.Code) == operatorCrew {
		return next
	}
	return current
}

// TabletShift is the shift whose ritase the tablet shows: the later of the shift running at now and the session's own. An
// early login counts for the shift worked later; one login that goes on into the next shift moves along.
func (c Calendar) TabletShift(shiftDate string, code Code, now time.Time) (Info, error) {
	own, err := c.ByDate(shiftDate, code)
	if err != nil {
		return Info{}, err
	}
	if current := c.At(now); !own.Start.After(current.Start) {
		return current, nil
	}
	return own, nil
}

// SessionExpiresAt is how long one tablet login lasts at most: to the end of the shift after its own (a double shift) plus
// the timeout of the worker. After it the operator types the PIN again, also when the page stayed open.
func (c Calendar) SessionExpiresAt(shiftDate string, code Code) (time.Time, error) {
	own, err := c.ByDate(shiftDate, code)
	if err != nil {
		return time.Time{}, err
	}
	return c.At(own.End).End.Add(SessionTimeoutAfterShiftMin * time.Minute), nil
}

// HMEndCheck is the old HmEndCheck: !OK has Code "below_start" and Min; OK has GapHours and LargeGap.
type HMEndCheck struct {
	OK       bool
	Code     string
	Min      float64
	GapHours float64
	LargeGap bool
}

// CheckHMEnd refuses an HM end below the HM start and flags a gap well above the work time.
func CheckHMEnd(hmEnd float64, hmStart *float64, workSeconds float64) HMEndCheck {
	if hmStart == nil {
		return HMEndCheck{OK: true}
	}
	if hmEnd < *hmStart {
		return HMEndCheck{Code: "below_start", Min: *hmStart}
	}
	// rounded to 0.1 (HM resolution) so 13.1 vs 13 compares stably
	gap := jsmath.Round(float64((hmEnd-*hmStart)*hmPerDecile)) / hmPerDecile
	return HMEndCheck{OK: true, GapHours: gap, LargeGap: gap > workSeconds/secPerHour+HMGapToleranceH}
}

// SystemHM is the HM the system proposes: the highest known value of the sources (last recorded HM, telemetry HM, HM
// start), rounded to 0.1. Only finite numbers from 0 count; nil when no source has one (old systemHm).
func SystemHM(values ...*float64) *float64 {
	highest := -1.0
	for _, v := range values {
		if v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) {
			highest = max(highest, *v)
		}
	}
	if highest < 0 {
		return nil
	}
	hm := jsmath.Round(float64(highest*hmPerDecile)) / hmPerDecile
	return &hm
}

// SessionTimedOut: SessionTimeoutAfterShiftMin past the shift end (sim clock) and the tablet idle
// or never seen (wall clock, ms).
func SessionTimedOut(shiftEnd, simNow time.Time, lastSeenMs *int64, wallNowMs int64) bool {
	if simNow.UnixMilli() < shiftEnd.UnixMilli()+SessionTimeoutAfterShiftMin*minMs {
		return false
	}
	return lastSeenMs == nil || wallNowMs-*lastSeenMs >= TabletIdleMin*minMs
}

// WorkWindowEnd is the end of a session's work window: shift_end uses the logout time, any other
// reason stops at the last time the tablet was seen if that is earlier.
func WorkWindowEnd(reason string, logoutAt time.Time, lastSeenAt *time.Time) time.Time {
	logoutAt = ms(logoutAt)
	if reason == "shift_end" || lastSeenAt == nil {
		return logoutAt
	}
	if seen := ms(*lastSeenAt); seen.Before(logoutAt) {
		return seen
	}
	return logoutAt
}
