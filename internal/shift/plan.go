package shift

import "time"

// Limits of a schedule change (old shift-plan.ts).
const (
	StepMin        = 15 // every hour is a multiple of this many minutes
	MinH           = 8  // shortest DS or NS
	MaxH           = 16 // longest DS or NS
	TransitionMinH = 6  // shortest transition shift
	TransitionMaxH = 18 // longest transition shift
)

const dayMin = 24 * 60

// ChangeInput is a requested schedule: site wall-clock `HH:MM`.
type ChangeInput struct {
	DSStart       string `json:"dsStart"`
	NSStart       string `json:"nsStart"`
	DSIshomaStart string `json:"dsIshomaStart"`
	NSIshomaStart string `json:"nsIshomaStart"`
}

// PlanErrorCode says why a change was refused.
type PlanErrorCode string

// Plan error codes.
const (
	PlanFormat     PlanErrorCode = "format"
	PlanStep       PlanErrorCode = "step"
	PlanOrder      PlanErrorCode = "order"
	PlanLength     PlanErrorCode = "length"
	PlanIshomaDS   PlanErrorCode = "ishoma_ds"
	PlanIshomaNS   PlanErrorCode = "ishoma_ns"
	PlanUnchanged  PlanErrorCode = "unchanged"
	PlanTransition PlanErrorCode = "transition"
	PlanDate       PlanErrorCode = "date"
)

// PlanMessages are the user-facing texts of the error codes, verbatim from the old domain.
var PlanMessages = map[PlanErrorCode]string{
	PlanFormat:     "Format jam HH:MM, contoh 06:00.",
	PlanStep:       "Jam harus kelipatan 15 menit.",
	PlanOrder:      "Shift Siang harus mulai lebih awal dari Shift Malam di hari yang sama.",
	PlanLength:     "Panjang tiap shift harus 8 sampai 16 jam.",
	PlanIshomaDS:   "ISHOMA Shift Siang harus di dalam jam Shift Siang.",
	PlanIshomaNS:   "ISHOMA Shift Malam harus di dalam jam Shift Malam.",
	PlanUnchanged:  "Jadwal baru sama dengan jadwal yang berlaku.",
	PlanTransition: "Geser jam shift maksimal 6 jam sekali ubah.",
	PlanDate:       "Shift transisi jadi pindah tanggal. Geser jam lebih sedikit.",
}

// Plan is the old ShiftPlan: OK with Version, Transition and ReplacesScheduled, or a refusal with
// Code, Field (a ChangeInput JSON name, "" for null) and Message.
type Plan struct {
	OK                bool
	Version           Version
	Transition        Info
	ReplacesScheduled bool
	Code              PlanErrorCode
	Field             string
	Message           string
}

func fail(code PlanErrorCode, field string) Plan {
	return Plan{Code: code, Field: field, Message: PlanMessages[code]}
}

// validHHMM is the old /^([01]\d|2[0-3]):[0-5]\d$/.
func validHHMM(s string) bool {
	if len(s) != len("00:00") || s[2] != ':' {
		return false
	}
	for _, k := range []int{0, 1, 3, 4} {
		if s[k] < '0' || s[k] > '9' {
			return false
		}
	}
	return s[:2] <= "23" && s[3] <= '5'
}

func minutes(hhmm string) int {
	hm := splitInts(hhmm, ":", 2) //nolint:mnd // hours, minutes
	return hm[0]*60 + hm[1]
}

// checkInput validates the hours alone; ok false carries the refusal.
func checkInput(in ChangeInput, w int) (refusal Plan, ok bool) {
	fields := []struct{ name, v string }{
		{"dsStart", in.DSStart}, {"nsStart", in.NSStart}, {"dsIshomaStart", in.DSIshomaStart}, {"nsIshomaStart", in.NSIshomaStart},
	}
	for _, f := range fields {
		if !validHHMM(f.v) {
			return fail(PlanFormat, f.name), false
		}
	}
	for _, f := range fields {
		if minutes(f.v)%StepMin != 0 {
			return fail(PlanStep, f.name), false
		}
	}

	ds, ns := minutes(in.DSStart), minutes(in.NSStart)
	if ds >= ns {
		return fail(PlanOrder, "nsStart"), false
	}
	if ns-ds < MinH*60 || ns-ds > MaxH*60 {
		return fail(PlanLength, "nsStart"), false
	}
	if dsIsh := minutes(in.DSIshomaStart); dsIsh < ds || dsIsh+w > ns {
		return fail(PlanIshomaDS, "dsIshomaStart"), false
	}
	nsIsh := minutes(in.NSIshomaStart)
	if nsIsh < ns {
		nsIsh += dayMin
	}
	if nsIsh+w > ds+dayMin {
		return fail(PlanIshomaNS, "nsIshomaStart"), false
	}
	return Plan{}, true
}

// PlanChange plans a schedule change saved at now (old planShiftChange). The change starts with one
// transition shift: the shift after the running one, starting at its old hour and ending at the first
// boundary of the new schedule. A scheduled change that has not started is replaced.
func (c Calendar) PlanChange(now time.Time, in ChangeInput, ishomaWindowMin int) Plan {
	now = ms(now)
	if refusal, ok := checkInput(in, ishomaWindowMin); !ok {
		return refusal
	}

	s := c.schedule()
	st := s.StatusAt(now)
	base := s
	if st.Scheduled != nil {
		base = s[:len(s)-1] // the scheduled version is always the last one
	}
	last := base[len(base)-1]
	if last.DSStart == in.DSStart && last.NSStart == in.NSStart && last.DSIshomaStart == in.DSIshomaStart && last.NSIshomaStart == in.NSIshomaStart {
		return fail(PlanUnchanged, "")
	}

	bc := Calendar{Schedule: base, Loc: c.Loc}
	t := bc.At(now).End
	next := bc.At(t)
	field, target := "dsStart", minutes(in.DSStart) // shift after the transition: DS after NS, NS after DS
	if next.Code == DS {
		field, target = "nsStart", minutes(in.NSStart)
	}
	// first instant after t whose site hour is the new start of that shift
	delta := target - siteMinuteOfDay(t, c.Loc)
	if delta <= 0 {
		delta += dayMin
	}
	e := t.Add(time.Duration(delta) * time.Minute)

	if l := e.Sub(t); l < TransitionMinH*time.Hour || l > TransitionMaxH*time.Hour {
		return fail(PlanTransition, field)
	}
	expectedDate := SiteDate(t, c.Loc)
	if next.Code == NS {
		expectedDate = PlusDays(expectedDate, 1)
	}
	if SiteDate(e, c.Loc) != expectedDate {
		return fail(PlanDate, field)
	}

	ts := t
	return Plan{
		OK: true,
		Version: Version{
			EffectiveFrom: e, TransitionStart: &ts,
			DSStart: in.DSStart, NSStart: in.NSStart, DSIshomaStart: in.DSIshomaStart, NSIshomaStart: in.NSIshomaStart,
		},
		Transition:        c.info(next.Code, t, e),
		ReplacesScheduled: st.Scheduled != nil,
	}
}
