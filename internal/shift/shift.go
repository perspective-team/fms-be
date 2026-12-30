// Package shift is the versioned shift calendar ported from the old domain (packages/domain/src/shift.ts).
//
// Shift hours are site wall-clock times in the calendar's zone (bka WITA, wbn WIT). A night shift's
// shiftDate is the site date it starts on. A schedule change runs through one transition shift
// [TransitionStart, EffectiveFrom) whose code is the old version's shift running at TransitionStart,
// so shifts never leave a gap or overlap. Every input instant is truncated to milliseconds first,
// because the old code saw JS Dates (ms) where Go gets Postgres microseconds.
package shift

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Code is a shift code.
type Code string

// Shift codes.
const (
	DS Code = "DS"
	NS Code = "NS"
)

// Names are the display names of the shift codes.
var Names = map[Code]string{DS: "Shift Siang", NS: "Shift Malam"}

// Info is one shift. The json tags decode test vectors; MarshalJSON writes times like JS Date#toISOString.
type Info struct {
	Code      Code      `json:"code"`
	Name      string    `json:"name"`
	ShiftDate string    `json:"shiftDate"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}

// MarshalJSON writes start and end in UTC with 3 ms digits and Z (isoLayout), not time.Time's RFC 3339.
func (i Info) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Code      Code   `json:"code"`
		Name      string `json:"name"`
		ShiftDate string `json:"shiftDate"`
		Start     string `json:"start"`
		End       string `json:"end"`
	}{i.Code, i.Name, i.ShiftDate, i.Start.UTC().Format(isoLayout), i.End.UTC().Format(isoLayout)})
}

// Version is one schedule version; hours are site wall-clock `HH:MM`.
type Version struct {
	EffectiveFrom   time.Time
	TransitionStart *time.Time
	DSStart         string
	NSStart         string
	DSIshomaStart   string
	NSIshomaStart   string
}

// Schedule is sorted by EffectiveFrom; the first version has EffectiveFrom Origin and no TransitionStart.
type Schedule []Version

// Origin is the start of time (old SCHEDULE_ORIGIN): `-infinity` in the database, null on the wire.
var Origin = time.UnixMilli(-8_640_000_000_000_000).UTC()

// InitialSchedule is the schedule before any change: DS 06:00, NS 18:00.
var InitialSchedule = Schedule{{EffectiveFrom: Origin, DSStart: "06:00", NSStart: "18:00", DSIshomaStart: "11:30", NSIshomaStart: "23:30"}}

// Calendar is a schedule in a site zone (old currentShiftSchedule() plus siteTimeZone()).
type Calendar struct {
	Schedule Schedule
	Loc      *time.Location
}

// NewCalendar checks the zone: a Calendar with a nil Loc panics inside package time on first use.
func NewCalendar(s Schedule, loc *time.Location) (Calendar, error) {
	if loc == nil {
		return Calendar{}, errors.New("shift: calendar needs a site time zone")
	}
	return Calendar{Schedule: s, Loc: loc}, nil
}

// Day is one production day: DS start to the next DS start.
type Day struct {
	Date       string
	Start, End time.Time
}

// Status is the old scheduleStatus result.
type Status struct {
	Active       Version
	InTransition *Version
	Scheduled    *Version
}

// VersionWire is a Version as JSON; a nil EffectiveFrom means Origin.
type VersionWire struct {
	EffectiveFrom   *string `json:"effectiveFrom"`
	TransitionStart *string `json:"transitionStart"`
	DSStart         string  `json:"dsStart"`
	NSStart         string  `json:"nsStart"`
	DSIshomaStart   string  `json:"dsIshomaStart"`
	NSIshomaStart   string  `json:"nsIshomaStart"`
}

const (
	dateLayout = "2006-01-02"
	isoLayout  = "2006-01-02T15:04:05.000Z" // JS Date#toISOString
)

func ms(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }

// splitInts reads the first n parts of s like JS `s.split(sep).map(Number)` with `?? 0`, for
// well-formed input: "06:30:00" (Postgres time as text) is 6, 30.
func splitInts(s, sep string, n int) []int {
	out := make([]int, n)
	for k, p := range strings.Split(s, sep) {
		if k == n {
			break
		}
		out[k], _ = strconv.Atoi(p)
	}
	return out
}

// atLocal is the instant of site date `date` (YYYY-MM-DD) at `hhmm`, dayOffset days later.
// time.Date normalises day overflow like TZDate.
func atLocal(loc *time.Location, date, hhmm string, dayOffset int) time.Time {
	d := splitInts(date, "-", 3)  //nolint:mnd // year, month, day
	hm := splitInts(hhmm, ":", 2) //nolint:mnd // hours, minutes
	return time.Date(d[0], time.Month(d[1]), d[2]+dayOffset, hm[0], hm[1], 0, 0, loc).UTC()
}

// PlusDays adds calendar days to a YYYY-MM-DD date.
func PlusDays(date string, days int) string {
	d := splitInts(date, "-", 3) //nolint:mnd // year, month, day
	return time.Date(d[0], time.Month(d[1]), d[2]+days, 0, 0, 0, 0, time.UTC).Format(dateLayout)
}

// siteMinuteOfDay is minutes since site midnight (0..1439).
func siteMinuteOfDay(t time.Time, loc *time.Location) int {
	l := ms(t).In(loc)
	return int((time.Duration(l.Hour())*time.Hour + time.Duration(l.Minute())*time.Minute) / time.Minute)
}

// SiteDate is the site calendar date (YYYY-MM-DD) of an instant.
func SiteDate(t time.Time, loc *time.Location) string { return ms(t).In(loc).Format(dateLayout) }

// StartOfSiteDay is site midnight of the instant's site date.
func StartOfSiteDay(t time.Time, loc *time.Location) time.Time {
	l := ms(t).In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc).UTC()
}

func startOf(v Version, code Code) string {
	if code == DS {
		return v.DSStart
	}
	return v.NSStart
}

func (c Calendar) info(code Code, start, end time.Time) Info {
	return Info{Code: code, Name: Names[code], ShiftDate: SiteDate(start, c.Loc), Start: start.UTC(), End: end.UTC()}
}

func (c Calendar) schedule() Schedule { return c.Schedule.orInitial() }

// orInitial is the old currentShiftSchedule() default: an empty schedule means no change was ever made.
func (s Schedule) orInitial() Schedule {
	if len(s) == 0 {
		return InitialSchedule
	}
	return s
}

// versionIndexAt is the index of the last version with EffectiveFrom <= at.
func (s Schedule) versionIndexAt(at time.Time) int {
	i := 0
	for k := 1; k < len(s); k++ {
		if s[k].EffectiveFrom.After(at) {
			break
		}
		i = k
	}
	return i
}

// regularShiftAt is the shift of one version, ignoring the others.
func (c Calendar) regularShiftAt(v Version, at time.Time) Info {
	today := SiteDate(at, c.Loc)
	var (
		found     bool
		bestCode  Code
		bestDate  string
		bestStart time.Time
	)
	for _, code := range []Code{DS, NS} {
		for _, off := range []int{0, -1} {
			date := PlusDays(today, off)
			start := atLocal(c.Loc, date, startOf(v, code), 0)
			// strict After: on a tie the first candidate (DS, then today) wins, like the old loop
			if !start.After(at) && (!found || start.After(bestStart)) {
				found, bestCode, bestDate, bestStart = true, code, date, start
			}
		}
	}
	if !found {
		panic("shift: Definisi shift tidak lengkap") // unreachable for HH:MM below 24:00
	}
	end := atLocal(c.Loc, bestDate, v.DSStart, 1)
	if bestCode == DS {
		end = atLocal(c.Loc, bestDate, v.NSStart, 0)
	}
	return c.info(bestCode, bestStart, end)
}

// At is the shift running at t (old shiftAtIn, without its cache).
func (c Calendar) At(t time.Time) Info {
	at := ms(t)
	s := c.schedule()
	i := s.versionIndexAt(at)
	v := s[i]
	if i+1 < len(s) {
		next := s[i+1]
		if ts := next.TransitionStart; ts != nil && !at.Before(*ts) {
			return c.info(c.regularShiftAt(v, *ts).Code, *ts, next.EffectiveFrom)
		}
	}
	return c.regularShiftAt(v, at)
}

// ByDate is the shift with this date and code (old shiftByDateIn).
func (c Calendar) ByDate(shiftDate string, code Code) (Info, error) {
	s := c.schedule()
	for k := len(s) - 1; k >= 0; k-- {
		start := atLocal(c.Loc, shiftDate, startOf(s[k], code), 0)
		x := c.At(start)
		if x.Code == code && x.ShiftDate == shiftDate && x.Start.Equal(start) {
			return x, nil
		}
	}
	return Info{}, fmt.Errorf("Shift %s %s tidak ada di jadwal", code, shiftDate) //nolint:staticcheck,revive // message kept verbatim from the old domain
}

// ProductionDay is DS start to NS end of a date (23, 24 or 25 hours around a change).
func (c Calendar) ProductionDay(date string) (start, end time.Time, err error) {
	ds, err := c.ByDate(date, DS)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	ns, err := c.ByDate(date, NS)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	return ds.Start, ns.End, nil
}

// ProductionDaysBetween lists the production days overlapping [from, to), in order.
func (c Calendar) ProductionDaysBetween(from, to time.Time) ([]Day, error) {
	from, to = ms(from), ms(to)
	out := []Day{}
	if !to.After(from) {
		return out, nil
	}
	for date := c.At(from).ShiftDate; ; date = PlusDays(date, 1) {
		start, end, err := c.ProductionDay(date)
		if err != nil {
			return nil, err
		}
		if !start.Before(to) {
			return out, nil
		}
		if end.After(from) {
			out = append(out, Day{Date: date, Start: start, End: end})
		}
	}
}

// Between lists the shifts overlapping [from, to), in order.
func (c Calendar) Between(from, to time.Time) []Info {
	from, to = ms(from), ms(to)
	out := []Info{}
	if !to.After(from) {
		return out
	}
	for x := c.At(from); x.Start.Before(to); x = c.At(x.End) {
		out = append(out, x)
		if !x.End.After(x.Start) {
			break // no progress: only bad schedule data gets here, the old loop never ended
		}
	}
	return out
}

// StatusAt reports the version active at now, the next version while its transition shift runs,
// and the last version while its transition shift has not started.
func (s Schedule) StatusAt(now time.Time) Status {
	now = ms(now)
	s = s.orInitial()
	i := s.versionIndexAt(now)
	st := Status{Active: s[i]}
	if i+1 < len(s) {
		if next := s[i+1]; next.TransitionStart != nil && !next.TransitionStart.After(now) {
			st.InTransition = &next
		}
	}
	if last := s[len(s)-1]; last.TransitionStart != nil && last.TransitionStart.After(now) {
		st.Scheduled = &last
	}
	return st
}

// Trim makes the version active at `at` the initial version and drops the history before it.
func (s Schedule) Trim(at time.Time) Schedule {
	s = s.orInitial()
	i := s.versionIndexAt(ms(at))
	first := s[i]
	first.EffectiveFrom, first.TransitionStart = Origin, nil
	return append(Schedule{first}, s[i+1:]...)
}

// Wire is the JSON form; Origin becomes null.
func (v Version) Wire() VersionWire {
	w := VersionWire{DSStart: v.DSStart, NSStart: v.NSStart, DSIshomaStart: v.DSIshomaStart, NSIshomaStart: v.NSIshomaStart}
	if v.EffectiveFrom.Equal(Origin) {
		return w
	}
	ef := v.EffectiveFrom.UTC().Format(isoLayout)
	w.EffectiveFrom = &ef
	if v.TransitionStart != nil {
		ts := v.TransitionStart.UTC().Format(isoLayout)
		w.TransitionStart = &ts
	}
	return w
}

// Wire is the JSON form of every version.
func (s Schedule) Wire() []VersionWire {
	out := make([]VersionWire, len(s))
	for k, v := range s {
		out[k] = v.Wire()
	}
	return out
}

// IshomaWindow is the ISHOMA window of a shift, windowMin wide and cut at the shift end (old ishomaWindowFor). A
// transition shift uses the ISHOMA hour of the old version. ok is false when ISHOMA starts at or after the shift end.
func (c Calendar) IshomaWindow(x Info, windowMin int) (start, end time.Time, ok bool) {
	s := c.schedule()
	v := s[s.versionIndexAt(ms(x.Start))]
	hhmm := v.NSIshomaStart
	if x.Code == DS {
		hhmm = v.DSIshomaStart
	}
	if start = atLocal(c.Loc, x.ShiftDate, hhmm, 0); start.Before(x.Start) {
		start = atLocal(c.Loc, x.ShiftDate, hhmm, 1)
	}
	if !start.Before(x.End) {
		return time.Time{}, time.Time{}, false
	}
	if end = start.Add(time.Duration(windowMin) * time.Minute); end.After(x.End) {
		end = x.End
	}
	return start, end, true
}
