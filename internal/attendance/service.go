package attendance

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Service is the Kehadiran module (M:attendance/attendance.service.ts).
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
}

// NewService returns a Service; rdb gives the site clock.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb}
}

// AttendanceShift is the shift of a view (old AttendanceShift).
type AttendanceShift struct {
	Code  shift.Code  `json:"code"`
	Name  string      `json:"name"`
	Date  string      `json:"date"`
	Start jsjson.Time `json:"start"`
	End   jsjson.Time `json:"end"`
	Crew  shift.Crew  `json:"crew"`
}

func shiftView(ctx context.Context, s shift.Info) AttendanceShift {
	return AttendanceShift{
		Code: s.Code, Name: i18n.TrData(ctx, s.Name), Date: s.ShiftDate, Start: jsjson.Time(s.Start), End: jsjson.Time(s.End),
		Crew: shift.CrewOf(s.Code),
	}
}

// AttendanceView is the screen of one shift (old AttendanceView).
type AttendanceView struct {
	Shift   AttendanceShift   `json:"shift"`
	Now     jsjson.Time       `json:"now"`
	Summary AttendanceSummary `json:"summary"`
	Rows    []Row             `json:"rows"`
}

// pick is pickShift: the shift of the date and code, or the running one. A date that has no such shift in the schedule
// is an error (the old shiftByDate threw, a 500).
func pick(q Query, now time.Time, cal shift.Calendar) (shift.Info, error) {
	if !q.set() {
		return cal.At(now), nil
	}
	return cal.ByDate(q.Date, shift.Code(q.Shift))
}

func rowContext(s shift.Info, now time.Time) RowContext {
	return RowContext{ShiftStart: s.Start, ShiftEnd: s.End, ShiftCrew: shift.CrewOf(s.Code), Now: now}
}

func (s *Service) view(ctx context.Context, info shift.Info, now time.Time) (AttendanceView, error) {
	raws, err := loadRaw(ctx, s.pool, RawParams{ShiftDate: info.ShiftDate, ShiftCode: info.Code, Crew: shift.CrewOf(info.Code)})
	if err != nil {
		return AttendanceView{}, err
	}
	rows := Rows(raws, rowContext(info, now))
	return AttendanceView{Shift: shiftView(ctx, info), Now: jsjson.Time(now), Summary: Summarize(rows), Rows: rows}, nil
}

// View is attendance(): one shift (without a date and shift: the running shift by the site clock).
func (s *Service) View(ctx context.Context, cal shift.Calendar, q Query) (AttendanceView, error) {
	now := siteclock.Now(ctx, s.rdb)
	info, err := pick(q, now, cal)
	if err != nil {
		return AttendanceView{}, err
	}
	return s.view(ctx, info, now)
}

// SummaryJSON is a stored or computed session summary sent as it is (null when there is none).
type SummaryJSON struct{ b []byte }

// MarshalJSON writes the stored JSON; the encoder compacts it.
func (r SummaryJSON) MarshalJSON() ([]byte, error) {
	if len(r.b) == 0 {
		return []byte("null"), nil
	}
	return r.b, nil
}

// Schema documents the summary as a free object that may be null (huma has no nullable tag for a struct).
func (SummaryJSON) Schema(_ huma.Registry) *huma.Schema {
	return &huma.Schema{Type: huma.TypeObject, Nullable: true, AdditionalProperties: true}
}

// AttendanceP2H is the P2H of a session in the drawer: the state and the X items (stop and may-go).
type AttendanceP2H struct {
	State    string           `json:"state"`
	Failed   []P2HFindingView `json:"failed"`
	Warnings []P2HFindingView `json:"warnings"`
}

// AttendanceSessionDetail is one session of the drawer (old AttendanceSessionDetail), in the key order of the service.
type AttendanceSessionDetail struct {
	ID             int64          `json:"id"`
	UnitID         string         `json:"unitId"`
	Source         string         `json:"source"`
	LoginAt        jsjson.Time    `json:"loginAt"`
	LogoutAt       *jsjson.Time   `json:"logoutAt"`
	EndReason      *string        `json:"endReason"`
	Note           AttendanceNote `json:"note"`
	HmLogin        *jsjson.Num    `json:"hmLogin"`
	HmLogout       *jsjson.Num    `json:"hmLogout"`
	HmLogoutSource *string        `json:"hmLogoutSource"`
	P2H            AttendanceP2H  `json:"p2h"`
	FitRisks       []string       `json:"fitRisks" doc:"Risky answers of the fit form (empty: fit), null: not filled in."`
	Summary        SummaryJSON    `json:"summary" doc:"Session summary: frozen when closed, computed up to now while open, null when none."`
	SummaryLive    bool           `json:"summaryLive"`
}

// AttendanceDetail is the drawer of one operator (old AttendanceDetail).
type AttendanceDetail struct {
	Shift    AttendanceShift           `json:"shift"`
	Row      Row                       `json:"row"`
	Sessions []AttendanceSessionDetail `json:"sessions"`
}

// Detail is operatorDetail: every session of the operator in the shift; an open session is summarised up to now.
// 404 "Operator {id} di shift ini" when the operator has no row in that shift.
func (s *Service) Detail(ctx context.Context, cal shift.Calendar, operatorID string, q Query) (AttendanceDetail, error) {
	now := siteclock.Now(ctx, s.rdb)
	info, err := pick(q, now, cal)
	if err != nil {
		return AttendanceDetail{}, err
	}
	raws, err := loadRaw(ctx, s.pool, RawParams{
		ShiftDate: info.ShiftDate, ShiftCode: info.Code, Crew: shift.CrewOf(info.Code), OperatorID: &operatorID,
	})
	if err != nil {
		return AttendanceDetail{}, err
	}
	rows := Rows(raws, rowContext(info, now))
	if len(raws) == 0 || len(rows) == 0 {
		return AttendanceDetail{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Operator {0} di shift ini", operatorID))
	}
	raw := raws[0]
	sorted := append([]RawSession(nil), raw.Sessions...)
	slices.SortStableFunc(sorted, ByLogin)
	out := AttendanceDetail{Shift: shiftView(ctx, info), Row: rows[0], Sessions: make([]AttendanceSessionDetail, len(sorted))}
	for i, x := range sorted {
		d, err := s.sessionDetail(ctx, x, raw.OperatorID, now)
		if err != nil {
			return AttendanceDetail{}, err
		}
		out.Sessions[i] = d
	}
	return out, nil
}

func (s *Service) sessionDetail(ctx context.Context, x RawSession, operatorID string, now time.Time) (AttendanceSessionDetail, error) {
	live := x.LogoutAt == nil
	summary := SummaryJSON{}
	if len(x.Summary) > 0 && string(x.Summary) != "null" {
		summary.b = x.Summary
	}
	if live {
		sum, err := opsession.SessionSummary(ctx, s.pool, opsession.SummaryParams{UnitID: x.UnitID, From: x.LoginAt, To: now, HmStart: x.HmLogin})
		if err != nil {
			return AttendanceSessionDetail{}, err
		}
		b, err := jsjson.Marshal(sum)
		if err != nil {
			return AttendanceSessionDetail{}, fmt.Errorf("attendance: summary of session %d: %w", x.ID, err)
		}
		summary.b = b
	}
	return AttendanceSessionDetail{
		ID: x.ID, UnitID: x.UnitID, Source: x.Source, LoginAt: jsjson.Time(x.LoginAt), LogoutAt: timePtr(x.LogoutAt),
		EndReason: x.EndReason, Note: SessionNote(x, operatorID), HmLogin: numPtr(x.HmLogin), HmLogout: numPtr(x.HmLogout),
		HmLogoutSource: x.HmLogoutSource,
		P2H: AttendanceP2H{
			State: P2HState(x.P2H), Failed: P2HFindingViews(x.P2H, P2HFailed), Warnings: P2HFindingViews(x.P2H, P2HWarnings),
		},
		FitRisks: x.FitRisks, Summary: summary, SummaryLive: live,
	}, nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Export is exportAttendance: the Excel of one date, a sheet for the day shift and one for the night shift, with the
// rows and texts of the screen. It returns the file and its name.
func (s *Service) Export(ctx context.Context, cal shift.Calendar, date string) (file []byte, filename string, err error) {
	now := siteclock.Now(ctx, s.rdb)
	title := i18n.Tr(ctx, "Laporan Kehadiran Operator")
	t := textFor{ctx: ctx, loc: sitestate.DisplayLocation(ctx, nil), l: i18n.LocaleFrom(ctx)}
	var sheets []xlsx.Sheet
	for _, code := range []shift.Code{shift.DS, shift.NS} {
		info, err := cal.ByDate(date, code)
		if err != nil {
			return nil, "", err
		}
		v, err := s.view(ctx, info, now)
		if err != nil {
			return nil, "", err
		}
		sheets = append(sheets, t.sheet(v))
	}
	day, err := time.Parse(time.DateOnly, date) // fmtDate(date) reads the text as UTC midnight
	if err != nil {
		return nil, "", fmt.Errorf("attendance: export date %q: %w", date, err)
	}
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return nil, "", err
	}
	file, err = xlsx.Build(ctx, title, format.Date(t.l, t.loc, day), cfg.Site.Name, sheets)
	if err != nil {
		return nil, "", err
	}
	return file, slugRe.ReplaceAllString(strings.ToLower(title), "-") + "-" + date + ".xlsx", nil
}

// textFor renders the screen texts of a row (A:lib/attendance.ts) in the request language and display zone.
type textFor struct {
	ctx context.Context
	loc *time.Location
	l   i18n.Locale
}

func (t textFor) tr(id string, args ...any) string { return i18n.Tr(t.ctx, id, args...) }

func (t textFor) clock(at time.Time) string { return format.Time(t.l, t.loc, at) }

var (
	statusLabel = map[shift.AttendanceStatus]string{
		shift.OnTime: "Tepat waktu", shift.Late: "Terlambat", shift.NotYet: "Belum hadir", shift.Absent: "Tidak hadir",
		shift.OffSchedule: "Di luar jadwal",
	}
	tagLabel = map[shift.AttendanceTag]string{
		shift.TagMoved: "Pindah unit", shift.TagSubstitute: "Pengganti", shift.TagOffSchedule: "Di luar jadwal",
	}
	p2hLabel = map[string]string{P2HPass: "Lolos", P2HFail: "Tidak lolos", P2HNone: "Belum"}
)

// status is statusText: late rows carry the minutes, "Terlambat (+23 mnt)".
func (t textFor) status(r Row) string {
	label := t.tr(statusLabel[r.Status])
	if r.Status == shift.Late && r.LateMin != nil {
		return label + " (" + t.tr("+{0} mnt", *r.LateMin) + ")"
	}
	return label
}

// note is noteText.
func (t textFor) note(n *AttendanceNote) string {
	if n == nil {
		return "-"
	}
	switch n.Kind {
	case NoteWorking:
		return t.tr("Masih bekerja")
	case "shift_end":
		return t.tr("Pulang {0}", t.clock(n.At))
	case NoteLogout:
		return t.tr("Keluar {0}", t.clock(n.At))
	case "timeout":
		return t.tr("Ditutup otomatis")
	case NoteRepaired:
		return t.tr("Keluar setelah perbaikan {0}", t.clock(n.At))
	case NoteReplaced:
		switch {
		case n.ByName != nil && *n.ByName != "":
			return t.tr("Diganti {0} {1}", *n.ByName, t.clock(n.At))
		case n.ToUnitID != nil && *n.ToUnitID != "":
			return t.tr("Pindah ke {0} {1}", *n.ToUnitID, t.clock(n.At))
		}
		return t.tr("Diganti {0}", t.clock(n.At))
	}
	return "" // end_reason has no other value (table CHECK), so this is unreachable like the old switch fallthrough
}

// dash is `v ? v : '-'`.
func dash(v *string) string {
	if v == nil || *v == "" {
		return "-"
	}
	return *v
}

func clockOrDash(t textFor, at *jsjson.Time) string {
	if at == nil {
		return "-"
	}
	return t.clock(time.Time(*at))
}

func num(f *jsjson.Num) any {
	if f == nil {
		return nil
	}
	return float64(*f)
}

// sheet is one sheet of the export: the columns and rows of the screen.
func (t textFor) sheet(v AttendanceView) xlsx.Sheet {
	cols := []xlsx.Column{
		{Header: t.tr("Operator"), Key: "name", Width: colName},
		{Header: t.tr("NIK"), Key: "employeeNo", Width: colNIK},
		{Header: t.tr("Unit terjadwal"), Key: "scheduledUnitId", Width: colSched},
		{Header: t.tr("Unit dipakai"), Key: "usedUnitId", Width: colUsed},
		{Header: t.tr("Label"), Key: "tag", Width: colTag},
		{Header: t.tr("Masuk|jam"), Key: "in", Width: colIn},
		{Header: t.tr("Status"), Key: "status", Width: colStatus},
		{Header: t.tr("P2H"), Key: "p2h", Width: colP2H},
		{Header: t.tr("HM awal"), Key: "hmStart", NumFmt: xlsx.FmtDec1, Width: colHMStart},
		{Header: t.tr("Pulang|jam"), Key: "out", Width: colOut},
		{Header: t.tr("HM akhir"), Key: "hmEnd", NumFmt: xlsx.FmtDec1, Width: colHMEnd},
		{Header: t.tr("Durasi (jam)"), Key: "hours", NumFmt: xlsx.FmtDec1, Width: colHours},
		{Header: t.tr("Keterangan"), Key: "note", Width: colNote},
	}
	rows := make([]map[string]any, len(v.Rows))
	for i, r := range v.Rows {
		tag := ""
		if r.Tag != nil {
			tag = t.tr(tagLabel[*r.Tag])
		}
		var hours any
		if r.WorkSeconds != nil {
			hours = jsmath.Round(float64(*r.WorkSeconds)/secondsPerHour*roundTenths) / roundTenths
		}
		rows[i] = map[string]any{
			"name": r.Name, "employeeNo": dash(r.EmployeeNo), "scheduledUnitId": dash(r.ScheduledUnitID),
			"usedUnitId": dash(r.UsedUnitID), "tag": tag, "in": clockOrDash(t, r.FirstLoginAt), "status": t.status(r),
			"p2h": t.tr(p2hLabel[r.P2H]), "hmStart": num(r.HmStart), "out": clockOrDash(t, r.LastLogoutAt),
			"hmEnd": num(r.HmEnd), "hours": hours, "note": t.note(r.Note),
		}
	}
	return xlsx.Sheet{Name: v.Shift.Name, Columns: cols, Rows: rows}
}

// Hours are shown with one decimal: Math.round((seconds / 3600) * 10) / 10.
const (
	secondsPerHour = 3600
	roundTenths    = 10
)

// Column widths of the old export.
const (
	colName    = 26
	colNIK     = 14
	colSched   = 14
	colUsed    = 13
	colTag     = 15
	colIn      = 9
	colStatus  = 22
	colP2H     = 12
	colHMStart = 11
	colOut     = 9
	colHMEnd   = 11
	colHours   = 12
	colNote    = 32
)
