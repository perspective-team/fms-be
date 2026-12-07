package report

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/attendance"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// The P2H and fitness report (M:reports/p2h-report.ts on old dev): rows and summary from the raw rows, and the detail of
// one session (GET /api/reports/p2h/{id}).

// storedP2H is StoredP2h of A:lib/p2h.ts with the fields the report reads on top of attendance.RawP2h.
type storedP2H struct {
	attendance.RawP2h
	At    *string             `json:"at"`
	Items jsjson.Object[bool] `json:"items"`
	Hm    *float64            `json:"hm"`
	Note  *string             `json:"note"`
}

// parseP2H reads the p2h jsonb; nil for SQL NULL or a JSON null (both falsy in the old code).
func parseP2H(b []byte) (*storedP2H, error) {
	if len(b) == 0 {
		return nil, nil //nolint:nilnil // no P2H is not an error
	}
	var p *storedP2H
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("report: p2h json: %w", err)
	}
	return p, nil
}

func (p *storedP2H) raw() *attendance.RawP2h {
	if p == nil {
		return nil
	}
	return &p.RawP2h
}

// fitState is `fitRisks === null ? 'none' : fitRisks.length === 0 ? 'fit' : 'unfit'`.
func fitState(risks *[]string) string {
	switch {
	case risks == nil:
		return fitNone
	case len(*risks) == 0:
		return fitOK
	}
	return fitUnfit
}

// Fit form states of a row.
const (
	fitOK    = "fit"
	fitUnfit = "unfit"
	fitNone  = "none"
)

var (
	p2hResultLabel = map[string]string{attendance.P2HPass: "Lulus", attendance.P2HFail: "Gagal", attendance.P2HNone: "Belum P2H"}
	fitResultLabel = map[string]string{fitOK: "Fit", fitUnfit: "Belum fit", fitNone: "Belum isi"}
)

// fitRiskLabel is fitRiskLabel of A:lib/fit-check.ts: the risk text of a question key, the key when unknown.
func fitRiskLabel(key string) string {
	for _, q := range mining.FitQuestions {
		if q.Key == key {
			return q.Risk
		}
	}
	return key
}

// findingViews is `[...p2hFindingViews(p, 'failed'), ...p2hFindingViews(p, 'warnings')]`.
func findingViews(p *attendance.RawP2h) []attendance.P2HFindingView {
	return append(attendance.P2HFindingViews(p, attendance.P2HFailed), attendance.P2HFindingViews(p, attendance.P2HWarnings)...)
}

// p2hFacts is what the summary counts of one row (p2hState, fitState, findingCount).
type p2hFacts struct {
	state, fit string
	findings   int
}

// p2hReportRow is p2hReportRow: the row in the old key order, and its facts for the summary.
func (b reportBuilder) p2hReportRow(r P2HShiftRow) (row, p2hFacts, error) {
	p, err := parseP2H(r.P2H)
	if err != nil {
		return row{}, p2hFacts{}, err
	}
	state := attendance.P2HState(p.raw())
	views := findingViews(p.raw())
	fit := fitState(r.FitRisks)
	var risks []string
	if r.FitRisks != nil {
		for _, k := range *r.FitRisks {
			risks = append(risks, b.tr(fitRiskLabel(k)))
		}
	}
	var out row
	out.Set("date", r.ShiftDate)
	out.Set("shift", b.trData(shift.Names[shift.Code(r.ShiftCode)]))
	out.Set("crew", r.Crew)
	out.Set("name", r.Name)
	out.Set("employeeNo", strOrNil(r.EmployeeNo))
	out.Set("unitId", strOrNil(r.UnitID))
	out.Set("p2h", b.tr(p2hResultLabel[state]))
	out.Set("findingCount", int64(len(views)))
	out.Set("findings", b.findingsText(views))
	out.Set("p2hAt", p2hAtOf(p, r.LoginAt))
	out.Set("fit", b.tr(fitResultLabel[fit]))
	out.Set("fitRisks", strings.Join(risks, ", "))
	if r.FitAt != nil {
		out.Set("fitAt", jsjson.Time(*r.FitAt))
	} else {
		out.Set("fitAt", nil)
	}
	out.Set("p2hState", state)
	out.Set("fitState", fit)
	if r.SessionID != nil {
		out.Set("sessionId", *r.SessionID)
	} else {
		out.Set("sessionId", nil)
	}
	return out, p2hFacts{state: state, fit: fit, findings: len(views)}, nil
}

// p2hAtOf is `r.p2h ? (r.p2h.at ? new Date(r.p2h.at) : r.loginAt) : null`.
func p2hAtOf(p *storedP2H, loginAt *time.Time) any {
	switch {
	case p == nil:
		return nil
	case p.At != nil && *p.At != "":
		// shortcut: a text JS Date cannot read is an Invalid Date there (null in JSON); here it is null too
		if t, err := time.Parse(time.RFC3339Nano, *p.At); err == nil {
			return jsjson.Time(t)
		}
		return nil
	case loginAt != nil:
		return jsjson.Time(*loginAt)
	}
	return nil
}

// findingsText is "label [code]: reason" of every finding, joined with "; ".
func (b reportBuilder) findingsText(views []attendance.P2HFindingView) string {
	parts := make([]string, len(views))
	for i, f := range views {
		s := b.trData(f.Label)
		if f.Code != nil && *f.Code != "" {
			s += " [" + *f.Code + "]"
		}
		if f.Reason != nil && *f.Reason != "" {
			s += ": " + *f.Reason
		}
		parts[i] = s
	}
	return strings.Join(parts, "; ")
}

func strOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// p2hSummary is p2hSummary: one row of counts in the old key order.
func p2hSummary(facts []p2hFacts) row {
	var done, failed, unfit, fitMissing, findings int64
	for _, f := range facts {
		if f.state != attendance.P2HNone {
			done++
		}
		if f.state == attendance.P2HFail {
			failed++
		}
		if f.fit == fitUnfit {
			unfit++
		}
		if f.fit == fitNone {
			fitMissing++
		}
		findings += int64(f.findings)
	}
	total := int64(len(facts))
	var r row
	r.Set("total", total)
	r.Set("done", done)
	if total > 0 {
		r.Set("donePct", num(float64(done)/float64(total)))
	} else {
		r.Set("donePct", nil)
	}
	r.Set("failed", failed)
	r.Set("notDone", total-done)
	r.Set("unfit", unfit)
	r.Set("fitMissing", fitMissing)
	r.Set("findings", findings)
	return r
}

// p2h is the `p2h` case of buildReport: p2hSheets(service.p2h(p)).
func (b reportBuilder) p2h() ([]ReportSheetDTO, error) {
	raws, err := b.s.P2H(b.ctx, b.p)
	if err != nil {
		return nil, err
	}
	rows := make([]row, len(raws))
	facts := make([]p2hFacts, len(raws))
	for i, r := range raws {
		if rows[i], facts[i], err = b.p2hReportRow(r); err != nil {
			return nil, err
		}
	}
	tz := format.TZLabel(sitestate.DisplayLocation(b.ctx, nil).String())
	return []ReportSheetDTO{
		{
			Name: b.tr("Ringkasan"), Summary: true,
			Columns: []ReportColumnDTO{
				numCol(b.tr("Operator per shift"), "total", xlsx.FmtInt, w18), numCol(b.tr("P2H selesai"), "done", xlsx.FmtInt, w12),
				numCol(b.tr("% P2H selesai"), "donePct", xlsx.FmtPct, w14), numCol(b.tr("P2H gagal"), "failed", xlsx.FmtInt, w11),
				numCol(b.tr("Belum P2H"), "notDone", xlsx.FmtInt, w11), numCol(b.tr("Total temuan"), "findings", xlsx.FmtInt, w13),
				numCol(b.tr("Belum fit"), "unfit", xlsx.FmtInt, w11), numCol(b.tr("Belum isi form bugar"), "fitMissing", xlsx.FmtInt, w20),
			},
			Rows: []row{p2hSummary(facts)},
		},
		{
			Name: b.tr("P2H per operator"),
			Note: b.tr("Sesi terakhir operator di tiap shift. Jam dalam {0}.", tz),
			Columns: []ReportColumnDTO{
				textCol(b.tr("Tanggal"), "date", w12), textCol("Shift", "shift", w12), textCol("Crew", "crew", w6),
				textCol(hOperator, "name", w24), textCol(b.tr("NIK"), "employeeNo", w14), textCol(hUnit, kUnitID, w9),
				textCol(b.tr("Hasil P2H"), "p2h", w11), numCol(b.tr("Jumlah temuan"), "findingCount", xlsx.FmtInt, w10),
				textCol(b.tr("Temuan"), "findings", w40), numCol(b.tr("Waktu P2H ({0})", tz), "p2hAt", xlsx.FmtDT, w18),
				textCol(b.tr("Kesiapan kerja"), "fit", w13), textCol(b.tr("Jawaban berisiko"), "fitRisks", w30),
				numCol(b.tr("Waktu form bugar ({0})", tz), "fitAt", xlsx.FmtDT, w18),
			},
			Rows: rows,
		},
	}, nil
}

// P2H is p2h of the old service: every operator of every target shift of the period (the crew of the shift code).
func (s *Service) P2H(ctx context.Context, p Period) ([]P2HShiftRow, error) {
	cal, err := calendarOf(ctx)
	if err != nil {
		return nil, err
	}
	ts := TargetShifts(p, cal)
	shifts := make([]P2HShift, len(ts))
	for i, t := range ts {
		shifts[i] = P2HShift{ShiftDate: t.ShiftDate, ShiftCode: t.ShiftCode, Crew: string(shift.CrewOf(shift.Code(t.ShiftCode)))}
	}
	return s.repo.P2HByShifts(ctx, shifts)
}

// ---- detail of one session ----

// ReportP2HItemDTO is P2hItemAnswer: one checklist item with the operator's answer.
type ReportP2HItemDTO struct {
	Key     string  `json:"key"`
	Section *string `json:"section"`
	Label   string  `json:"label"`
	OK      *bool   `json:"ok"`
	Reason  *string `json:"reason"`
	Code    *string `json:"code"`
	Action  *string `json:"action"`
}

// ReportP2HFindingDTO is P2hFindingView: one X item with its label, danger code, action and the operator's reason.
type ReportP2HFindingDTO struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Code   *string `json:"code"`
	Action *string `json:"action"`
	Reason *string `json:"reason"`
}

// ReportP2HTemplateDTO is the template of the session.
type ReportP2HTemplateDTO struct {
	Title    string  `json:"title"`
	DocNo    *string `json:"docNo"`
	Revision *string `json:"revision"`
}

// ReportP2HDetailP2HDTO is `p2h` of P2hSessionDetail.
type ReportP2HDetailP2HDTO struct {
	State    string                `json:"state"`
	At       *string               `json:"at"`
	Hm       *jsjson.Num           `json:"hm"`
	Note     *string               `json:"note"`
	Template *ReportP2HTemplateDTO `json:"template"`
	Items    []ReportP2HItemDTO    `json:"items"`
	Findings []ReportP2HFindingDTO `json:"findings"`
}

// ReportP2HFitAnswersDTO is the four answers of the fit form.
type ReportP2HFitAnswersDTO struct {
	Slept6h    bool `json:"slept6h"`
	Medication bool `json:"medication"`
	Problem    bool `json:"problem"`
	Ready      bool `json:"ready"`
}

// ReportP2HFitDTO is `fit` of P2hSessionDetail; null when the form was not filled.
type ReportP2HFitDTO struct {
	At      jsjson.Time            `json:"at"`
	Answers ReportP2HFitAnswersDTO `json:"answers"`
}

// ReportP2HDetailDTO is P2hSessionDetail (A:lib/p2h.ts): the data of GET /api/reports/p2h/{id}.
type ReportP2HDetailDTO struct {
	SessionID    int64                 `json:"sessionId"`
	ShiftDate    string                `json:"shiftDate"`
	ShiftName    string                `json:"shiftName"`
	Crew         string                `json:"crew"`
	OperatorName string                `json:"operatorName"`
	EmployeeNo   *string               `json:"employeeNo"`
	UnitID       string                `json:"unitId"`
	Source       string                `json:"source"`
	P2H          ReportP2HDetailP2HDTO `json:"p2h"`
	Fit          *ReportP2HFitDTO      `json:"fit"`
}

// p2hTemplateItem is one element of the `items` jsonb of p2hSession.
type p2hTemplateItem struct {
	Key          string  `json:"key"`
	SectionCode  *string `json:"sectionCode"`
	SectionTitle *string `json:"sectionTitle"`
	Label        string  `json:"label"`
	DangerCode   string  `json:"dangerCode"`
}

// jsEntryKeys is the key order of Object.entries: integer keys first, ascending, then insertion order (the MarshalJSON
// order of jsjson.Object, read back).
func jsEntryKeys(o jsjson.Object[bool]) ([]string, error) {
	b, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	var back jsjson.Object[bool]
	if err := json.Unmarshal(b, &back); err != nil {
		return nil, err
	}
	return back.Keys(), nil
}

// P2HSessionDetail is p2hSessionDetail: the P2H answers and the fit form of one session, 404 "Sesi P2H" when it does not
// exist.
func (s *Service) P2HSessionDetail(ctx context.Context, id int64) (ReportP2HDetailDTO, error) {
	r, err := s.repo.P2HSession(ctx, id)
	if err != nil {
		return ReportP2HDetailDTO{}, err
	}
	if r == nil {
		return ReportP2HDetailDTO{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Sesi P2H"))
	}
	return buildP2HSessionDetail(*r)
}

// buildP2HSessionDetail is p2hSessionDetail of p2h-report.ts: the template items with the answers (or, for a session
// without a template, the stored answer keys) and the fit form.
func buildP2HSessionDetail(r P2HSessionRow) (ReportP2HDetailDTO, error) {
	p, err := parseP2H(r.P2H)
	if err != nil {
		return ReportP2HDetailDTO{}, err
	}
	var tpl []p2hTemplateItem
	if err := json.Unmarshal(r.Items, &tpl); err != nil {
		return ReportP2HDetailDTO{}, fmt.Errorf("report: p2h items: %w", err)
	}
	var codes mining.P2HDangerCodes
	if len(r.DangerCodes) > 0 {
		if err := json.Unmarshal(r.DangerCodes, &codes); err != nil {
			return ReportP2HDetailDTO{}, fmt.Errorf("report: danger codes: %w", err)
		}
	}
	var answers jsjson.Object[bool]
	var raw attendance.RawP2h
	if p != nil {
		answers, raw = p.Items, p.RawP2h
	}
	var items []ReportP2HItemDTO
	if len(tpl) > 0 {
		items = templateItems(tpl, answers, raw, codes)
	} else if items, err = legacyItems(answers, raw); err != nil {
		return ReportP2HDetailDTO{}, err
	}
	views := findingViews(p.raw())
	findings := make([]ReportP2HFindingDTO, len(views))
	for i, v := range views {
		findings[i] = ReportP2HFindingDTO{Key: v.Key, Label: v.Label, Code: v.Code, Action: v.Action, Reason: v.Reason}
	}
	out := ReportP2HDetailDTO{
		SessionID: r.ID, ShiftDate: r.ShiftDate, ShiftName: shift.Names[shift.Code(r.ShiftCode)], Crew: r.Crew,
		OperatorName: r.OperatorName, EmployeeNo: r.EmployeeNo, UnitID: r.UnitID, Source: r.Source,
		P2H: ReportP2HDetailP2HDTO{State: attendance.P2HState(p.raw()), Items: items, Findings: findings},
	}
	if p != nil {
		at := jsjson.ISO(r.LoginAt)
		if p.At != nil {
			at = *p.At
		}
		out.P2H.At, out.P2H.Hm, out.P2H.Note = &at, numPtr(p.Hm), p.Note
	}
	if r.TemplateTitle != nil {
		out.P2H.Template = &ReportP2HTemplateDTO{Title: *r.TemplateTitle, DocNo: r.DocNo, Revision: r.Revision}
	}
	if r.FitAt != nil {
		out.Fit = &ReportP2HFitDTO{At: jsjson.Time(*r.FitAt), Answers: ReportP2HFitAnswersDTO{
			Slept6h: isTrue(r.Slept6h), Medication: isTrue(r.OnMedication), Problem: isTrue(r.HasProblem), Ready: isTrue(r.Ready),
		}}
	}
	return out, nil
}

func isTrue(b *bool) bool { return b != nil && *b }

// templateItems are the template items of the session with the answers; the action is the snapshot taken when the P2H
// was sent (the template can change later), else the template's danger code.
func templateItems(tpl []p2hTemplateItem, answers jsjson.Object[bool], raw attendance.RawP2h, codes mining.P2HDangerCodes) []ReportP2HItemDTO {
	items := make([]ReportP2HItemDTO, len(tpl))
	for n, i := range tpl {
		it := ReportP2HItemDTO{Key: i.Key, Section: i.SectionTitle, Label: i.Label, Reason: raw.Reasons[i.Key], Code: &i.DangerCode}
		if it.Section == nil {
			it.Section = i.SectionCode
		}
		if ok, has := answers.Get(i.Key); has {
			it.OK = &ok
		}
		if f, ok := raw.Findings[i.Key]; ok && f.Action != nil {
			it.Action = f.Action
		} else {
			a := string(codes.P2HAction(i.DangerCode))
			it.Action = &a
		}
		items[n] = it
	}
	return items
}

// legacyItems are the stored answers of a session without a template, in Object.entries order, labelled from the snapshot
// or the old checklist.
func legacyItems(answers jsjson.Object[bool], raw attendance.RawP2h) ([]ReportP2HItemDTO, error) {
	keys, err := jsEntryKeys(answers)
	if err != nil {
		return nil, err
	}
	items := make([]ReportP2HItemDTO, len(keys))
	for n, key := range keys {
		ok, _ := answers.Get(key)
		it := ReportP2HItemDTO{Key: key, Label: key, OK: &ok, Reason: raw.Reasons[key]}
		if l, known := attendance.LegacyP2HLabel(key); known {
			it.Label = l
		}
		if f, has := raw.Findings[key]; has {
			if f.Label != nil {
				it.Label = *f.Label
			}
			it.Code, it.Action = f.Code, f.Action
		}
		items[n] = it
	}
	return items, nil
}
