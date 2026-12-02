package shift

import "time"

// LateGraceMin is how long after the shift start a first login still counts as on time.
const LateGraceMin = 15

// AttendanceStatus is an operator's attendance in one shift.
type AttendanceStatus string

// Attendance statuses.
const (
	OnTime      AttendanceStatus = "on_time"
	Late        AttendanceStatus = "late"
	NotYet      AttendanceStatus = "not_yet"
	Absent      AttendanceStatus = "absent"
	OffSchedule AttendanceStatus = "off_schedule"
)

// AttendanceResult: LateMin is minutes late rounded up (nil when not late).
type AttendanceResult struct {
	Status       AttendanceStatus
	LateMin      *int
	FirstLoginAt *time.Time
}

// AttendanceOf is one operator's attendance in one shift from all their logins (old attendanceStatus).
func AttendanceOf(scheduled bool, logins []time.Time, shiftStart, shiftEnd, now time.Time) AttendanceResult {
	var first *time.Time
	for _, l := range logins {
		if l = ms(l); first == nil || l.Before(*first) {
			first = &l
		}
	}
	switch {
	case !scheduled:
		return AttendanceResult{Status: OffSchedule, FirstLoginAt: first}
	case first == nil && ms(now).Before(ms(shiftEnd)):
		return AttendanceResult{Status: NotYet}
	case first == nil:
		return AttendanceResult{Status: Absent}
	}
	diff := first.UnixMilli() - shiftStart.UnixMilli()
	if diff <= LateGraceMin*minMs {
		return AttendanceResult{Status: OnTime, FirstLoginAt: first}
	}
	late := int((diff + minMs - 1) / minMs) // Math.ceil, diff is positive here
	return AttendanceResult{Status: Late, LateMin: &late, FirstLoginAt: first}
}

// AttendanceTag is an extra label on an attendance row.
type AttendanceTag string

// Attendance tags.
const (
	TagMoved       AttendanceTag = "moved"
	TagSubstitute  AttendanceTag = "substitute"
	TagOffSchedule AttendanceTag = "off_schedule"
)

// TagOf labels a row: moved unit, substitute (spare of the same crew) or off schedule; nil for none.
// An empty usedUnitID counts as none, like the falsy JS string.
func TagOf(scheduled bool, scheduledUnitID, usedUnitID *string, spare bool, operatorCrew, shiftCrew Crew) *AttendanceTag {
	tag := func(t AttendanceTag) *AttendanceTag { return &t }
	if scheduled {
		if usedUnitID != nil && *usedUnitID != "" && (scheduledUnitID == nil || *usedUnitID != *scheduledUnitID) {
			return tag(TagMoved)
		}
		return nil
	}
	if spare && operatorCrew == shiftCrew {
		return tag(TagSubstitute)
	}
	return tag(TagOffSchedule)
}
