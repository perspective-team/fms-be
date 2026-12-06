package attendance

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/shift"
)

// Port of attendance.rows.test.ts. The shift is DS of 2020-03-02 (06:00 to 18:00 WITA, the initial schedule).
var (
	wita    = time.FixedZone("WITA", 8*3600)
	testCal = shift.Calendar{Schedule: shift.InitialSchedule, Loc: wita}
)

func at(hhmm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", "2020-03-02 "+hhmm, wita)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func str(s string) *string { return &s }

func f64(f float64) *float64 { return &f }

func tp(t time.Time) *time.Time { return &t }

func testCtx() RowContext {
	ds, err := testCal.ByDate("2020-03-02", shift.DS)
	if err != nil {
		panic(err)
	}
	return RowContext{ShiftStart: ds.Start, ShiftEnd: ds.End, ShiftCrew: shift.CrewA, Now: at("12:00")}
}

var nextID int64

func sess(unit string, login time.Time, mod func(*RawSession)) RawSession {
	nextID++
	s := RawSession{ID: nextID, UnitID: unit, Source: "tablet", LoginAt: login, HmLogin: f64(100), P2H: &RawP2h{Failed: []string{}}}
	if mod != nil {
		mod(&s)
	}
	return s
}

func rawOp(mod func(*RawAttendance), sessions ...RawSession) RawAttendance {
	r := RawAttendance{
		OperatorID: "OPR-1001", Name: "Agus Setiawan", EmployeeNo: str("BKA-192803"), Crew: shift.CrewA, Role: "operator",
		ScheduledUnitID: str("DT-101"), Sessions: sessions,
	}
	if mod != nil {
		mod(&r)
	}
	return r
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := jsjson.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBuildRowTwoSessionsSameUnit(t *testing.T) {
	closed := sess("DT-101", at("06:05"), func(s *RawSession) {
		s.LogoutAt, s.EndReason = tp(at("06:40")), str("replaced")
		s.Next = &Next{OperatorID: "OPR-1001", Name: "Agus Setiawan", UnitID: "DT-101"}
		s.Summary = json.RawMessage(`{"workSeconds":2000,"statusSeconds":{},"cycles":0,"production":[],"unitKind":"hauler","hmStart":100,"hmEnd":null}`)
	})
	open := sess("DT-101", at("06:40"), func(s *RawSession) { s.HmLogin = f64(120) })
	r := BuildRow(rawOp(nil, open, closed), testCtx()) // given out of order: the row sorts them
	if r.Status != shift.OnTime || r.FirstLoginAt == nil || !time.Time(*r.FirstLoginAt).Equal(at("06:05")) {
		t.Errorf("status %s first login %v", r.Status, r.FirstLoginAt)
	}
	if got := jsonOf(t, r.Note); got != `{"kind":"working"}` {
		t.Errorf("note %s", got)
	}
	if r.UsedUnitID == nil || *r.UsedUnitID != "DT-101" || r.Tag != nil {
		t.Errorf("used %v tag %v", r.UsedUnitID, r.Tag)
	}
	if r.HmStart == nil || float64(*r.HmStart) != 120 || r.SessionCount != 2 {
		t.Errorf("hmStart %v sessions %d", r.HmStart, r.SessionCount)
	}
	// 2000 s of the closed session + 06:40 to 12:00 of the open one
	if want := int64(2000 + (5*60+20)*60); r.WorkSeconds == nil || *r.WorkSeconds != want {
		t.Errorf("workSeconds %v, want %d", r.WorkSeconds, want)
	}
}

func TestBuildRowMovedUnit(t *testing.T) {
	r := BuildRow(rawOp(func(r *RawAttendance) { r.OperatorID, r.ScheduledUnitID = "OPR-1003", str("DT-103") },
		sess("DT-103", at("06:08"), func(s *RawSession) {
			s.Source, s.LogoutAt, s.EndReason = "sim", tp(at("07:00")), str("replaced")
			s.Next = &Next{OperatorID: "OPR-1003", Name: "Dedi Kurniawan", UnitID: "DT-305"}
		}),
		sess("DT-305", at("07:00"), nil)), testCtx())
	if r.UsedUnitID == nil || *r.UsedUnitID != "DT-305" || r.Tag == nil || *r.Tag != shift.TagMoved || r.Status != shift.OnTime {
		t.Errorf("used %v tag %v status %s", r.UsedUnitID, r.Tag, r.Status)
	}
}

func TestBuildRowNoSessions(t *testing.T) {
	r := BuildRow(rawOp(nil), testCtx())
	want := Row{
		OperatorID: "OPR-1001", Name: "Agus Setiawan", EmployeeNo: str("BKA-192803"), Crew: shift.CrewA, Scheduled: true,
		ScheduledUnitID: str("DT-101"), Status: shift.NotYet, P2H: P2HNone,
	}
	if !reflect.DeepEqual(r, want) {
		t.Errorf("got %s\nwant %s", jsonOf(t, r), jsonOf(t, want))
	}
}

func TestBuildRowP2H(t *testing.T) {
	for _, c := range []struct {
		p2h  *RawP2h
		want string
	}{
		{nil, P2HNone}, {&RawP2h{Failed: []string{}}, P2HPass}, {&RawP2h{Failed: []string{"ban"}, Reasons: map[string]*string{"ban": str("gundul")}}, P2HFail},
	} {
		r := BuildRow(rawOp(nil, sess("DT-101", at("06:00"), func(s *RawSession) { s.P2H = c.p2h })), testCtx())
		if r.P2H != c.want {
			t.Errorf("p2h %v: %s, want %s", c.p2h, r.P2H, c.want)
		}
	}
}

func TestBuildRowSubstitute(t *testing.T) {
	r := BuildRow(rawOp(func(r *RawAttendance) { r.OperatorID, r.Role, r.ScheduledUnitID = "OPR-1073", "operator_spare", nil },
		sess("DT-106", at("06:40"), nil)), testCtx())
	if r.Scheduled || r.Status != shift.OffSchedule || r.Tag == nil || *r.Tag != shift.TagSubstitute || r.LateMin != nil {
		t.Errorf("row %s", jsonOf(t, r))
	}
}

func TestSessionNote(t *testing.T) {
	closed := func(mod func(*RawSession)) RawSession {
		return sess("DT-101", at("06:00"), func(s *RawSession) {
			s.LogoutAt = tp(at("18:00"))
			if mod != nil {
				mod(s)
			}
		})
	}
	logout := "2020-03-02T10:00:00.000Z"
	for name, c := range map[string]struct {
		s    RawSession
		want string
	}{
		"open":      {sess("DT-101", at("06:00"), nil), `{"kind":"working"}`},
		"shift_end": {closed(func(s *RawSession) { s.EndReason = str("shift_end") }), `{"kind":"shift_end","at":"` + logout + `"}`},
		"logout":    {closed(func(s *RawSession) { s.EndReason = str("logout") }), `{"kind":"logout","at":"` + logout + `"}`},
		"timeout":   {closed(func(s *RawSession) { s.EndReason = str("timeout") }), `{"kind":"timeout","at":"` + logout + `"}`},
		"repaired":  {closed(func(s *RawSession) { s.EndReason = str("repaired") }), `{"kind":"repaired","at":"` + logout + `"}`},
		"no reason": {closed(nil), `{"kind":"logout","at":"` + logout + `"}`},
		"replaced by another operator": {closed(func(s *RawSession) {
			s.EndReason, s.Next = str("replaced"), &Next{OperatorID: "OPR-1003", Name: "Dedi Kurniawan", UnitID: "DT-101"}
		}), `{"kind":"replaced","at":"` + logout + `","byName":"Dedi Kurniawan","toUnitId":null}`},
		"replaced, same operator on another unit": {closed(func(s *RawSession) {
			s.EndReason, s.Next = str("replaced"), &Next{OperatorID: "OPR-1001", Name: "Agus", UnitID: "DT-305"}
		}), `{"kind":"replaced","at":"` + logout + `","byName":null,"toUnitId":"DT-305"}`},
		"replaced, nobody found": {closed(func(s *RawSession) { s.EndReason = str("replaced") }), `{"kind":"replaced","at":"` + logout + `","byName":null,"toUnitId":null}`},
	} {
		if got := jsonOf(t, SessionNote(c.s, "OPR-1001")); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func row(mod func(*Row)) Row {
	r := Row{OperatorID: "X", Name: "X", Crew: shift.CrewA, Scheduled: true, ScheduledUnitID: str("DT-101"), Status: shift.NotYet, P2H: P2HNone}
	if mod != nil {
		mod(&r)
	}
	return r
}

func TestSummarize(t *testing.T) {
	rows := []Row{
		row(func(r *Row) { r.Status = shift.OnTime }), row(func(r *Row) { r.Status = shift.OnTime }),
		row(func(r *Row) { r.Status = shift.Late }), row(func(r *Row) { r.Status = shift.Absent }), row(nil),
		row(func(r *Row) { r.Status, r.Scheduled, r.ScheduledUnitID = shift.OffSchedule, false, nil }),
	}
	if got, want := Summarize(rows), (AttendanceSummary{Scheduled: 5, OnTime: 2, Late: 1, NotYet: 1, Absent: 1, OffSchedule: 1}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func ids(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.OperatorID
	}
	return out
}

func TestOrderRows(t *testing.T) {
	login := func(s string) *jsjson.Time { v := jsjson.Time(mustTime(s)); return &v }
	out := OrderRows([]Row{
		row(func(r *Row) {
			r.OperatorID, r.Scheduled, r.ScheduledUnitID, r.FirstLoginAt = "c", false, nil, login("2020-03-01T23:00:00.000Z")
		}),
		row(func(r *Row) { r.OperatorID, r.ScheduledUnitID, r.Name = "b", str("DT-102"), "B" }),
		row(func(r *Row) {
			r.OperatorID, r.Scheduled, r.ScheduledUnitID, r.FirstLoginAt = "d", false, nil, login("2020-03-01T22:30:00.000Z")
		}),
		row(func(r *Row) { r.OperatorID, r.ScheduledUnitID, r.Name = "a", str("DT-101"), "A" }),
		row(func(r *Row) { r.OperatorID, r.ScheduledUnitID, r.Name = "e", str("DT-101"), "C" }),
	})
	if got, want := ids(out), []string{"a", "e", "b", "d", "c"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

// The sort keys of the old code are JS localeCompare (ICU): numeric for the unit, Indonesian for the name. The wants are
// what node v24 (ICU 78) prints for the same inputs, `names.sort((a, b) => a.localeCompare(b, 'id'))` and
// `units.sort((a, b) => a.localeCompare(b, 'en', { numeric: true }))` (stable, so equal keys keep their input order).
func TestCollationMatchesNode(t *testing.T) {
	names := []string{"Agus Setiawan", "agus", "Budi", "Dedi Kurniawan", "Édi", "Eka", "Ahmad", "ahmad", "A. Rahman", "Ari-Wibowo", "Siti Aminah", "Zainal", "Edi", "Ée", "Ari Wibowo", "Ari_Wibowo", "Dewi", "dewi", "Agus Setiawan 2"}
	wantNames := []string{"A. Rahman", "agus", "Agus Setiawan", "Agus Setiawan 2", "ahmad", "Ahmad", "Ari Wibowo", "Ari_Wibowo", "Ari-Wibowo", "Budi", "Dedi Kurniawan", "dewi", "Dewi", "Edi", "Édi", "Ée", "Eka", "Siti Aminah", "Zainal"}
	units := []string{"DT-101", "DT-1010", "DT-99", "DT-110", "ADT 108", "ADT 28", "dt-101", "DT-101A", "DT-9", "DT-09", "DT-2", "HD-7", "EX-10", "EX-9"}
	wantUnits := []string{"ADT 28", "ADT 108", "DT-2", "DT-9", "DT-09", "DT-99", "dt-101", "DT-101", "DT-101A", "DT-110", "DT-1010", "EX-9", "EX-10", "HD-7"}

	var byName, byUnit []Row
	for _, n := range names {
		byName = append(byName, row(func(r *Row) { r.OperatorID, r.Name, r.ScheduledUnitID = n, n, str("DT-1") }))
	}
	for _, u := range units {
		byUnit = append(byUnit, row(func(r *Row) { r.OperatorID, r.Name, r.ScheduledUnitID = u, "x", str(u) }))
	}
	if got := ids(OrderRows(byName)); !slices.Equal(got, wantNames) {
		t.Errorf("names\ngot  %q\nwant %q", got, wantNames)
	}
	if got := ids(OrderRows(byUnit)); !slices.Equal(got, wantUnits) {
		t.Errorf("units\ngot  %q\nwant %q", got, wantUnits)
	}
}

func TestP2HFindingViews(t *testing.T) {
	label := "Level oli (snapshot)"
	p := &RawP2h{
		Failed:   []string{"a01", "x9", "t1"},
		Warnings: []string{"b03"},
		Reasons:  map[string]*string{"a01": str("oli kurang"), "t1": nil},
		Findings: map[string]P2HFinding{"a01": {Label: &label, Code: str("S1"), Action: str("stop")}},
	}
	want := `[{"key":"a01","label":"Level oli (snapshot)","code":"S1","action":"stop","reason":"oli kurang"},` +
		`{"key":"x9","label":"x9","code":null,"action":null,"reason":null},` +
		`{"key":"t1","label":"t1","code":null,"action":null,"reason":null}]`
	if got := jsonOf(t, P2HFindingViews(p, P2HFailed)); got != want {
		t.Errorf("failed\n%s\nwant %s", got, want)
	}
	// no snapshot: the label of the old fixed checklist
	if got, want := jsonOf(t, P2HFindingViews(p, P2HWarnings)), `[{"key":"b03","label":"Fungsi steering","code":null,"action":null,"reason":null}]`; got != want {
		t.Errorf("warnings %s, want %s", got, want)
	}
	for _, in := range []*RawP2h{nil, {}} {
		if got := jsonOf(t, P2HFindingViews(in, P2HFailed)); got != `[]` {
			t.Errorf("empty list %s", got)
		}
	}
	if len(legacyLabels) != 39 {
		t.Errorf("%d legacy labels, the old checklist has 39", len(legacyLabels))
	}
}

// The Excel note texts of every kind, in both languages (noteText of A:lib/attendance.ts). `repaired` is not an end_reason
// the table accepts (CHECK), so the export test cannot hold such a row; this tests the text the old switch had for it.
func TestNoteText(t *testing.T) {
	loc := time.FixedZone("WITA", 8*3600)
	logout := at("18:00")
	for _, c := range []struct {
		l    i18n.Locale
		n    *AttendanceNote
		want string
	}{
		{i18n.LocaleID, nil, "-"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteWorking}, "Masih bekerja"},
		{i18n.LocaleID, &AttendanceNote{Kind: "shift_end", At: logout}, "Pulang 18.00"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteLogout, At: logout}, "Keluar 18.00"},
		{i18n.LocaleID, &AttendanceNote{Kind: "timeout", At: logout}, "Ditutup otomatis"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteRepaired, At: logout}, "Keluar setelah perbaikan 18.00"},
		{i18n.LocaleEN, &AttendanceNote{Kind: NoteRepaired, At: logout}, "Logged out after repair 18:00"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteReplaced, At: logout, ByName: str("Dedi")}, "Diganti Dedi 18.00"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteReplaced, At: logout, ToUnitID: str("DT-305")}, "Pindah ke DT-305 18.00"},
		{i18n.LocaleID, &AttendanceNote{Kind: NoteReplaced, At: logout}, "Diganti 18.00"},
	} {
		ctx := i18n.WithLocale(t.Context(), c.l)
		if got := (textFor{ctx: ctx, loc: loc, l: c.l}).note(c.n); got != c.want {
			t.Errorf("%s %+v: %q, want %q", c.l, c.n, got, c.want)
		}
	}
}
