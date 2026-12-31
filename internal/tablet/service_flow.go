package tablet

// The tablet work flow (M:tablet/tablet.service.ts:342-696): P2H, fit check, shift summary and Shift end, status,
// Mulai kerja, breakdown, messages and the order accept. Every function keeps the order of the old checks and publishes.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/material"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// P2HBreakdownCategory is the breakdown category of a failed P2H: "Lainnya", the items are in the note
// (tablet.service.ts:594). A tablet report under it needs a note too.
const P2HBreakdownCategory = "B09"

const (
	// p2hNoteMax is `.slice(0, 1000)` of p2hBreakdownNote (UTF-16 units).
	p2hNoteMax = 1000
	// msPerSecond and secondsPerHour turn the shift-end work time into hours like the old code.
	msPerSecond    = 1000
	secondsPerHour = 3600
	// otherNoteMin is `(note ?? '').length < 3` of reportBreakdown (UTF-16 units).
	otherNoteMin = 3
	// HM sources: typed by the operator, or the system HM (also when the operator left it as it was filled in).
	hmSourceOperator = "operator"
	hmSourceSystem   = "system"
	// Alert and UI event names of the flow.
	alertFitToWork  = "fit_to_work"
	alertWarning    = "warning"
	refTableSession = "operator_session"
	dispatcher      = "dispatcher" // role of an alert, source of a status
	uiAlert         = "alert"
	uiShiftEnded    = "shift_ended"
	opsHmFilled     = "session_hm_filled"
)

// flowDeps are the sibling services the work flow and State call (old imports of chat, dispatch, materials and
// master). They are built from the pool and Redis, so NewService keeps its signature.
type flowDeps struct {
	chat      *chat.Service
	dispatch  *dispatch.APIService
	materials *material.Service
	master    *master.Service
}

func newFlowDeps(pool *pgxpool.Pool, rdb redis.Cmdable, bd *breakdown.Service) flowDeps {
	return flowDeps{
		chat: chat.NewService(pool, rdb), dispatch: dispatch.NewAPIService(pool, rdb, bd.OpenForUnit),
		materials: material.NewService(pool), master: master.NewService(pool),
	}
}

// tapTime is when the operator tapped: queuedAt for an item that waited for the network (the server has limited it), else now.
func (s *Service) tapTime(ctx context.Context, queuedAt *time.Time) time.Time {
	if queuedAt != nil {
		return *queuedAt
	}
	return siteclock.Now(ctx, s.rdb)
}

func (s *Service) publishStatus(ctx context.Context, t auth.TabletSession, queuedAt *time.Time, at time.Time, status mining.UnitStatus, reason *string) error {
	return unitops.PublishTabletStatus(ctx, s.rdb, unitops.StatusChange{
		UnitID: t.UnitID, Actor: t.OperatorID, At: at, Queued: queuedAt != nil, StatusPair: mining.StatusPair{Status: status, ReasonCode: reason},
	})
}

// ---- P2H ----

// P2HInput is the parsed p2hSchema body (reasons and note already trimmed).
type P2HInput struct {
	Items   map[string]bool
	Reasons map[string]string
	HM      *float64 // HM start typed by the operator; nil: the system HM
	Note    *string
}

// P2HResult is the old p2h result.
type P2HResult struct {
	OK          bool
	Failed      []string
	Warnings    []string
	BreakdownID *int64
}

// p2hTemplate is the decoded part of a template the P2H decision needs.
type p2hTemplate struct {
	row   *P2HTemplateRow
	items []p2hTemplateItem
	codes mining.P2HDangerCodes
}

type p2hTemplateItem struct {
	Key        string `json:"key"`
	Label      string `json:"label"`
	DangerCode string `json:"dangerCode"`
}

func (s *Service) template(ctx context.Context, unitID string) (p2hTemplate, error) {
	row, err := p2hTemplateForUnit(ctx, s.pool, unitID)
	if err != nil || row == nil {
		return p2hTemplate{}, err
	}
	tpl := p2hTemplate{row: row}
	if err := json.Unmarshal(row.Items, &tpl.items); err != nil {
		return tpl, fmt.Errorf("tablet: p2h items of %s: %w", row.ID, err)
	}
	if err := json.Unmarshal(row.DangerCodes, &tpl.codes); err != nil {
		return tpl, fmt.Errorf("tablet: p2h danger codes of %s: %w", row.ID, err)
	}
	return tpl, nil
}

// p2hFinding is one entry of `findings` in the stored P2H.
type p2hFinding struct {
	Label  string  `json:"label"`
	Code   string  `json:"code"`
	Action string  `json:"action"`
	Due    *string `json:"due"`
}

// p2hRecord is the stored operator_session.p2h (jsonb: the key order is not kept anyway).
type p2hRecord struct {
	TemplateID *string               `json:"templateId"`
	DocNo      *string               `json:"docNo"`
	Revision   *string               `json:"revision"`
	Items      map[string]bool       `json:"items"`
	Reasons    map[string]string     `json:"reasons"`
	Findings   map[string]p2hFinding `json:"findings"`
	HM         *jsjson.Num           `json:"hm"`
	HMSource   *string               `json:"hmSource"`
	Note       *string               `json:"note"`
	At         jsjson.Time           `json:"at"`
	Failed     []string              `json:"failed"`
	Warnings   []string              `json:"warnings"`
}

// P2H stores the P2H of the session once (tablet.service.ts:436): X items need a reason; a resend (lost LTE response,
// double tap) gets the stored answer without side effects; the answers must match the unit's form; a typed HM start may
// not be below the unit's last HM, without one the HM start is the system HM. Passed: Standby S06 unless breakdown. An X item with a stop code: the unit goes to
// breakdown (B09) like the Lapor breakdown button, an open breakdown is reused with the P2H detail appended.
func (s *Service) P2H(ctx context.Context, t auth.TabletSession, in P2HInput) (P2HResult, error) {
	crossed, noReason := crossedItems(in)
	if noReason > 0 {
		return P2HResult{}, apperr.BadRequest(i18n.Tr(ctx,
			"{0} poin ditandai X tanpa alasan. Tulis alasan tiap poin X dulu.", strconv.Itoa(noReason)))
	}
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return P2HResult{}, err
	}
	if info.Done {
		return s.p2hReplay(ctx, t)
	}
	tpl, err := s.template(ctx, t.UnitID)
	if err != nil {
		return P2HResult{}, err
	}
	if err := p2hFormGaps(ctx, tpl.keys(), in.Items); err != nil {
		return P2HResult{}, err
	}
	failed, warnings := mining.P2HFindings(tpl.decisionItems(), in.Items, tpl.codes)
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return P2HResult{}, err
	}
	system := shift.SystemHM(info.PrevHm, u.hm())
	if err := p2hCheckHM(ctx, in.HM, info.PrevHm); err != nil {
		return P2HResult{}, err
	}
	rec := tpl.record(in, crossed, failed, warnings, siteclock.Now(ctx, s.rdb))
	hm := cmp.Or(in.HM, system)
	rec.HM, rec.HMSource = numPtr(hm), hmSourceOf(in.HM, system)
	raw, err := json.Marshal(rec)
	if err != nil {
		return P2HResult{}, err
	}
	saved, err := saveP2h(ctx, s.pool, t.SessionID, raw, hm)
	if err != nil {
		return P2HResult{}, err
	}
	if !saved { // another request of the same session won first: its side effects ran there
		return s.p2hReplay(ctx, t)
	}
	if hm != nil {
		if err := s.fillPreviousHmEnd(ctx, t, *hm); err != nil {
			return P2HResult{}, err
		}
	}
	if len(failed) == 0 {
		return P2HResult{OK: true, Failed: failed, Warnings: warnings}, s.p2hReady(ctx, t)
	}
	id, err := s.breakdowns.EnsureForUnit(ctx, breakdown.EnsureInput{
		UnitID: t.UnitID, CategoryCode: P2HBreakdownCategory, Note: p2hBreakdownNote(failed, in.Reasons, tpl.label),
	}, t.OperatorID, breakdown.SourceTablet, t.OperatorID)
	if err != nil {
		return P2HResult{}, err
	}
	return P2HResult{OK: false, Failed: failed, Warnings: warnings, BreakdownID: &id}, nil
}

// p2hFormGaps refuses answers that do not match the unit's P2H form (a missing or an unknown item).
func p2hFormGaps(ctx context.Context, keys []string, items map[string]bool) error {
	missing, unknown := mining.P2HAnswerGaps(keys, items)
	if len(unknown) > 0 || len(missing) > 0 {
		return apperr.BadRequest(i18n.Tr(ctx,
			"Isian P2H tidak cocok dengan formulir unit ini. Muat ulang tablet lalu isi lagi."))
	}
	return nil
}

// p2hCheckHM refuses a typed HM start below the unit's last HM.
func p2hCheckHM(ctx context.Context, typed, prev *float64) error {
	if typed != nil && prev != nil && *typed < *prev {
		return apperr.BadRequest(i18n.Tr(ctx,
			"HM awal {0} lebih kecil dari HM terakhir unit ini ({1}). Cek lagi angka di HM meter.",
			format.HmInput(*typed), format.HmInput(*prev)))
	}
	return nil
}

// hmSourceOf is where a stored HM comes from: a typed HM that differs from the system HM is the operator's, the same
// number means the operator left the filled-in value; no HM at all has no source.
func hmSourceOf(typed, system *float64) *string {
	src := hmSourceSystem
	switch {
	case typed != nil && (system == nil || *typed != *system):
		src = hmSourceOperator
	case typed == nil && system == nil:
		return nil
	}
	return &src
}

// crossedItems is the keys answered X and how many of them have no reason. The old order was the JSON key order; only
// the count and the stored objects (jsonb) use it, so it is sorted here.
func crossedItems(in P2HInput) (crossed []string, noReason int) {
	for k, ok := range in.Items {
		if !ok {
			crossed = append(crossed, k)
			if in.Reasons[k] == "" {
				noReason++
			}
		}
	}
	slices.Sort(crossed)
	return crossed, noReason
}

// p2hReady: P2H passed = ready (Standby S06 "Menunggu perintah") unless breakdown; work starts from the assignment card.
func (s *Service) p2hReady(ctx context.Context, t auth.TabletSession) error {
	open, err := s.openBreakdown(ctx, t.UnitID)
	if err != nil || open != nil {
		return err
	}
	ready := mining.ReadyReason
	return s.publishStatus(ctx, t, nil, siteclock.Now(ctx, s.rdb), mining.StatusStandby, &ready)
}

func (tpl p2hTemplate) keys() []string {
	out := make([]string, len(tpl.items))
	for i, it := range tpl.items {
		out[i] = it.Key
	}
	return out
}

func (tpl p2hTemplate) decisionItems() []mining.P2HItem {
	out := make([]mining.P2HItem, len(tpl.items))
	for i, it := range tpl.items {
		out[i] = mining.P2HItem{Key: it.Key, DangerCode: it.DangerCode}
	}
	return out
}

// item is byKey.get(k): the template item of a key (keys are unique per template, the table's primary key).
func (tpl p2hTemplate) item(k string) (p2hTemplateItem, bool) {
	i := slices.IndexFunc(tpl.items, func(it p2hTemplateItem) bool { return it.Key == k })
	if i < 0 {
		return p2hTemplateItem{}, false
	}
	return tpl.items[i], true
}

// label is `byKey.get(k)?.label ?? k`.
func (tpl p2hTemplate) label(k string) string {
	if it, ok := tpl.item(k); ok {
		return it.Label
	}
	return k
}

// record is the stored P2H: reasons, labels and codes of the X items are a snapshot, so the history stays readable when
// the template changes.
func (tpl p2hTemplate) record(in P2HInput, crossed, failed, warnings []string, at time.Time) p2hRecord {
	rec := p2hRecord{
		Items: in.Items, Reasons: map[string]string{}, Findings: map[string]p2hFinding{},
		Note: in.Note, At: jsjson.Time(at), Failed: failed, Warnings: warnings,
	}
	if tpl.row != nil {
		rec.TemplateID, rec.DocNo, rec.Revision = &tpl.row.ID, tpl.row.DocNo, tpl.row.Revision
	}
	for _, k := range crossed {
		rec.Reasons[k] = in.Reasons[k]
		it, _ := tpl.item(k)
		f := p2hFinding{Label: tpl.label(k), Code: it.DangerCode, Action: string(mining.P2HStop)}
		if dc, ok := tpl.codes[it.DangerCode]; ok {
			f.Action, f.Due = string(dc.Action), &dc.Label
		}
		rec.Findings[k] = f
	}
	return rec
}

// fillPreviousHmEnd: the HM start is also the HM end of the unit's previous session when that one was left without.
func (s *Service) fillPreviousHmEnd(ctx context.Context, t auth.TabletSession, hm float64) error {
	filled, err := opsession.FillMissingHmEnd(ctx, s.pool, t.UnitID, t.SessionID, hm)
	if err != nil || filled == nil {
		return err
	}
	return unitops.PublishOps(ctx, s.rdb, realtime.OpsSessionHMFilled{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: t.OperatorID, Type: opsHmFilled},
		UnitID:  t.UnitID, SessionID: *filled,
	})
}

// p2hReplay is the stored answer: failed and warnings of the saved P2H, the open breakdown when it failed.
func (s *Service) p2hReplay(ctx context.Context, t auth.TabletSession) (P2HResult, error) {
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return P2HResult{}, err
	}
	r := P2HResult{Failed: []string{}, Warnings: []string{}}
	if err := json.Unmarshal(info.Failed, &r.Failed); err != nil {
		return r, fmt.Errorf("tablet: stored p2h failed: %w", err)
	}
	if err := json.Unmarshal(info.Warnings, &r.Warnings); err != nil {
		return r, fmt.Errorf("tablet: stored p2h warnings: %w", err)
	}
	r.OK = len(r.Failed) == 0
	if !r.OK {
		if r.BreakdownID, err = s.openBreakdown(ctx, t.UnitID); err != nil {
			return r, err
		}
	}
	return r, nil
}

// p2hBreakdownNote is "P2H tidak lolos (2 poin): Level oli engine (oli kurang); Fungsi steering (berat)" (stop items).
func p2hBreakdownNote(failed []string, reasons map[string]string, label func(string) string) string {
	parts := make([]string, len(failed))
	for i, k := range failed {
		parts[i] = label(k) + " (" + reasons[k] + ")"
	}
	return jsstr.Slice(fmt.Sprintf("P2H tidak lolos (%d poin): %s", len(failed), strings.Join(parts, "; ")), p2hNoteMax)
}

// ---- fit check ----

// FitCheck stores the fit-to-work form once per session after the P2H (tablet.service.ts:562). Risky answers do not
// lock the tablet (decision D-1 (a)): the control room gets a warning alert and the supervisor decides.
func (s *Service) FitCheck(ctx context.Context, t auth.TabletSession, a FitAnswers) (fit bool, risks []string, err error) {
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return false, nil, err
	}
	if !info.Done {
		return false, nil, apperr.New(apperr.CodeP2HRequired, i18n.Tr(ctx, "Kirim P2H dulu sebelum form bugar selamat."), nil)
	}
	at := siteclock.Now(ctx, s.rdb)
	risks = mining.FitRisks(map[string]bool{"slept6h": a.Slept6h, "medication": a.Medication, "problem": a.Problem, "ready": a.Ready})
	saved, err := saveFitCheck(ctx, s.pool, fitCheckParams{
		SessionID: t.SessionID, OperatorID: t.OperatorID, UnitID: t.UnitID, Answers: a, Risks: risks, At: at,
	})
	if err != nil {
		return false, nil, err
	}
	if !saved {
		return false, nil, apperr.New(apperr.CodeFitCheckDone, i18n.Tr(ctx, "Form bugar selamat sesi ini sudah dikirim."), nil)
	}
	if len(risks) > 0 {
		if err := s.fitAlert(ctx, t, risks, at); err != nil {
			return false, nil, err
		}
	}
	return len(risks) == 0, risks, nil
}

func (s *Service) fitAlert(ctx context.Context, t auth.TabletSession, risks []string, at time.Time) error {
	op, err := operatorForLogin(ctx, s.pool, t.OperatorID)
	if err != nil {
		return err
	}
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return err
	}
	name := t.OperatorID
	if op != nil {
		name = op.Name
	}
	payload, err := json.Marshal(struct {
		OperatorID string   `json:"operatorId"`
		Risks      []string `json:"risks"`
	}{t.OperatorID, risks})
	if err != nil {
		return err
	}
	unitID, ref, refID := t.UnitID, refTableSession, t.SessionID
	a := alert.New{
		Type: alertFitToWork, Severity: alertWarning, UnitID: &unitID, RefTable: &ref, RefID: &refID,
		Title: mining.FitAlertTitle(t.UnitID, risks), Message: &name, TargetRoles: []string{dispatcher, "safety"}, CreatedAt: at,
		Payload: payload, Actor: t.OperatorID,
	}
	if u != nil {
		a.LocationLabel, a.Lon, a.Lat = u.Loc, u.Lon, u.Lat
	}
	lite, err := alert.Insert(ctx, s.pool, a)
	if err != nil {
		return err
	}
	return s.publishUI(ctx, uiAlert, lite, t.UnitID)
}

func (s *Service) publishUI(ctx context.Context, typ string, data any, unitID string) error {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	if err := realtime.Publish(ctx, s.rdb, realtime.Event{Type: typ, Data: data}, unitID); err != nil {
		return fmt.Errorf("tablet: ui %s: %w", typ, err)
	}
	return nil
}

// ---- shift summary and Shift end ----

// ShiftSummary is the old shiftSummary result.
type ShiftSummary struct {
	Summary   opsession.Summary
	LoginAt   time.Time
	EndsAt    time.Time
	Shift     shift.Info // the session's shift, not the current one: overtime still shows its own shift
	HmStart   *float64
	PrevHm    *float64
	LiveHm    *float64
	HmEnd     *float64 // the HM Shift end stores when the operator types none
	Materials []material.MaterialDTO
}

// ShiftSummary is the session so far for the Shift end dialog (the session stays open).
func (s *Service) ShiftSummary(ctx context.Context, cal shift.Calendar, t auth.TabletSession) (ShiftSummary, error) {
	row, err := s.OpenSessionOf(ctx, t)
	if err != nil {
		return ShiftSummary{}, err
	}
	now := siteclock.Now(ctx, s.rdb)
	sum, err := opsession.SessionSummary(ctx, s.pool, opsession.SummaryParams{
		UnitID: row.UnitID, From: row.LoginAt, To: now, HmStart: row.HmLogin,
	})
	if err != nil {
		return ShiftSummary{}, err
	}
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return ShiftSummary{}, err
	}
	materials, err := s.flow.materials.List(ctx)
	if err != nil {
		return ShiftSummary{}, err
	}
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return ShiftSummary{}, err
	}
	sh, err := cal.ByDate(row.ShiftDate, row.ShiftCode)
	if err != nil {
		return ShiftSummary{}, err
	}
	out := ShiftSummary{
		Summary: sum, LoginAt: row.LoginAt, EndsAt: sh.End, Shift: sh, HmStart: row.HmLogin, PrevHm: info.PrevHm,
		LiveHm: u.hm(), HmEnd: shift.SystemHM(info.PrevHm, u.hm(), row.HmLogin), Materials: materials,
	}
	return out, nil
}

// ShiftEnd closes the session with its summary, holds the unit (Standby S07 unless breakdown), tells the control room
// and revokes the token; the caller deletes the cookie. The HM end is the one the operator typed (checked; the session
// stays open when refused), without one the system HM. A unit without any HM still closes, the HM start of the next
// operator fills the HM end. A session already closed (double tap) is the 401.
func (s *Service) ShiftEnd(ctx context.Context, t auth.TabletSession, typed *float64, confirmLargeGap bool) (opsession.Summary, error) {
	row, err := s.OpenSessionOf(ctx, t)
	if err != nil {
		return opsession.Summary{}, err
	}
	at := siteclock.Now(ctx, s.rdb)
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return opsession.Summary{}, err
	}
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return opsession.Summary{}, err
	}
	system := shift.SystemHM(info.PrevHm, u.hm(), row.HmLogin)
	if typed != nil {
		if err := checkTypedHMEnd(ctx, row, info.PrevHm, at, *typed, confirmLargeGap); err != nil {
			return opsession.Summary{}, err
		}
	}
	closed, sum, err := s.CloseWithSummary(ctx, s.pool, CloseInput{
		Session: row, At: at, Reason: opsession.ReasonShiftEnd, HM: cmp.Or(typed, system),
		HMSource: hmSourceOf(typed, system),
	})
	if err != nil {
		return opsession.Summary{}, err
	}
	if !closed { // closed by someone else between the check and the close: same as an already closed session
		return opsession.Summary{}, auth.TabletLoginRequired(ctx)
	}
	if err := unitops.HoldUnit(ctx, s.rdb, s.openBreakdown, unitops.HoldParams{UnitID: row.UnitID, Actor: t.OperatorID, At: at}); err != nil {
		return opsession.Summary{}, err
	}
	if err := s.publishShiftEnded(ctx, row.UnitID, row.OperatorID, at); err != nil {
		return opsession.Summary{}, err
	}
	// old session.destroy(). The shift is already closed and the token no longer resolves (operator_session closed), so
	// a failed revoke only loses the revoked_at mark: log it and still answer and clear the cookie.
	if err := s.store.Revoke(ctx, t.Token); err != nil {
		slog.ErrorContext(ctx, "tablet shift end: revoke session failed", "unit_id", t.UnitID, "session_id", t.SessionID, "err", err)
	}
	return sum, nil
}

// checkTypedHMEnd refuses a typed HM end below the lower bound, and a gap far above the work time until it is confirmed.
func checkTypedHMEnd(ctx context.Context, row opsession.OpenSession, prevHM *float64, at time.Time, hm float64, confirmLargeGap bool) error {
	// work time like the summary: login to the close time (shift_end uses the close time as it is)
	end := shift.WorkWindowEnd(opsession.ReasonShiftEnd, at, nil)
	workSeconds := max(0, jsmath.Round(float64(end.UnixMilli()-row.LoginAt.UnixMilli())/msPerSecond))
	// lower bound: this session's HM start, else the unit's last HM of another session; the gap check needs HM start
	check := shift.CheckHMEnd(hm, cmp.Or(row.HmLogin, prevHM), workSeconds)
	if !check.OK {
		msg := "HM akhir {0} lebih kecil dari HM terakhir unit ({1}). Cek lagi angka di HM meter."
		if row.HmLogin != nil {
			msg = "HM akhir {0} lebih kecil dari HM awal ({1}). Cek lagi angka di HM meter."
		}
		return apperr.New(apperr.CodeHMBelowStart, i18n.Tr(ctx, msg, format.HmInput(hm), format.HmInput(check.Min)), nil)
	}
	if row.HmLogin != nil && check.LargeGap && !confirmLargeGap {
		loc := i18n.LocaleFrom(ctx)
		return apperr.New(apperr.CodeHMLargeGap, i18n.Tr(ctx,
			"Selisih HM {0} jam, padahal kerja {1} jam. Cek lagi HM meter, lalu konfirmasi.",
			format.Number(loc, check.GapHours, 1), format.Number(loc, workSeconds/secondsPerHour, 1)), nil)
	}
	return nil
}

// publishShiftEnded tells the control room `{unitId, operatorName, at}` (the operator id when the name is unknown).
func (s *Service) publishShiftEnded(ctx context.Context, unitID, operatorID string, at time.Time) error {
	op, err := operatorForLogin(ctx, s.pool, operatorID)
	if err != nil {
		return err
	}
	name := operatorID
	if op != nil {
		name = op.Name
	}
	ended := struct {
		UnitID       string `json:"unitId"`
		OperatorName string `json:"operatorName"`
		At           string `json:"at"`
	}{unitID, name, jsjson.ISO(at)}
	return s.publishUI(ctx, uiShiftEnded, ended, "")
}

// ---- status and Mulai kerja ----

// StatusResult is the old setStatus result. AcknowledgedAt is nil (absent) unless the call became Mulai kerja; then
// it points at the accept time, itself nil when there is none.
type StatusResult struct {
	Status         string
	ReasonCode     *string
	AcknowledgedAt **time.Time
}

// SetStatus is a status chosen on the tablet (tablet.service.ts:606): the reason must exist and match the status;
// standby and delay need one; not while the unit is in breakdown. Operating is Mulai kerja (no shortcut), or nothing
// when the unit already operates. queuedAt is the time of the tap of an item that waited for the network, nil for a direct
// call (here, in StartWork and in ReportBreakdown).
func (s *Service) SetStatus(ctx context.Context, t auth.TabletSession, status string, reasonCode *string, queuedAt *time.Time) (StatusResult, error) {
	if err := s.checkReason(ctx, status, reasonCode); err != nil {
		return StatusResult{}, err
	}
	open, err := s.openBreakdown(ctx, t.UnitID)
	if err != nil {
		return StatusResult{}, err
	}
	if open != nil {
		return StatusResult{}, apperr.Conflict(i18n.Tr(ctx,
			"Unit masih breakdown. Status kembali ke Operasi setelah control room menyelesaikan perbaikan."))
	}
	if status == string(mining.StatusOperating) {
		u, err := s.Live(ctx, t.UnitID)
		if err != nil {
			return StatusResult{}, err
		}
		if u != nil && u.St == status { // "Lanjut operasi" tapped again: nothing changes
			return StatusResult{Status: status}, nil
		}
		r, err := s.StartWork(ctx, t, queuedAt)
		if err != nil {
			return StatusResult{}, err
		}
		return StatusResult{Status: r.Status, AcknowledgedAt: &r.AcknowledgedAt}, nil
	}
	if err := s.publishStatus(ctx, t, queuedAt, s.tapTime(ctx, queuedAt), mining.UnitStatus(status), reasonCode); err != nil {
		return StatusResult{}, err
	}
	return StatusResult{Status: status, ReasonCode: reasonCode}, nil
}

// checkReason: a reason code must exist and belong to the chosen status; Standby and Delay need one.
func (s *Service) checkReason(ctx context.Context, status string, reasonCode *string) error {
	if reasonCode == nil || *reasonCode == "" {
		if status == string(mining.StatusStandby) || status == string(mining.StatusDelay) {
			return apperr.BadRequest(i18n.Tr(ctx, "Pilih alasan standby atau delay dulu."))
		}
		return nil
	}
	cat, err := reasonCategory(ctx, s.pool, *reasonCode)
	if err != nil {
		return err
	}
	if cat == nil {
		return apperr.BadRequest(i18n.Tr(ctx, "Alasan tidak dikenal."))
	}
	if *cat != status {
		return apperr.BadRequest(i18n.Tr(ctx, "Alasan tidak cocok dengan status yang dipilih."))
	}
	return nil
}

// StartWorkResult is `{status:'operating', reasonCode:null, acknowledgedAt}`.
type StartWorkResult struct {
	Status         string
	AcknowledgedAt *time.Time
}

func startWorkError(code apperr.Code, msg string) error { return apperr.New(code, msg, nil) }

// StartWork is Mulai kerja from the assignment card (tablet.service.ts:640): P2H sent, no open breakdown, not
// Operating yet and an assignment. The accept time is recorded (once per session), then Operating. A tap that waited for the
// network records no accept: the assignment can have changed while the tablet had no signal.
func (s *Service) StartWork(ctx context.Context, t auth.TabletSession, queuedAt *time.Time) (StartWorkResult, error) {
	info, err := p2hInfo(ctx, s.pool, t.SessionID, t.UnitID)
	if err != nil {
		return StartWorkResult{}, err
	}
	if !info.Done {
		return StartWorkResult{}, startWorkError(apperr.CodeP2HRequired, i18n.Tr(ctx, "Kirim P2H dulu sebelum mulai kerja."))
	}
	open, err := s.openBreakdown(ctx, t.UnitID)
	if err != nil {
		return StartWorkResult{}, err
	}
	if open != nil {
		return StartWorkResult{}, startWorkError(apperr.CodeUnitBreakdown,
			i18n.Tr(ctx, "Unit masih breakdown. Mulai kerja setelah control room menyelesaikan perbaikan."))
	}
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return StartWorkResult{}, err
	}
	if u != nil && u.St == string(mining.StatusOperating) {
		return StartWorkResult{}, startWorkError(apperr.CodeAlreadyOperating, i18n.Tr(ctx, "Unit sudah Operasi."))
	}
	a, err := dispatch.AssignmentFor(ctx, s.pool, t.UnitID)
	if err != nil {
		return StartWorkResult{}, err
	}
	if a.Kind == mining.KindNone {
		return StartWorkResult{}, startWorkError(apperr.CodeNoAssignment, i18n.Tr(ctx, "Belum ada penugasan. Tunggu dispatcher."))
	}
	at := s.tapTime(ctx, queuedAt)
	var ack *time.Time
	if queuedAt == nil {
		ack, err = dispatch.RecordAssignmentAck(ctx, s.rdb, s.pool, dispatch.RecordAckParams{
			UnitID: t.UnitID, OperatorID: t.OperatorID, SessionID: t.SessionID, At: at,
		})
		if err != nil {
			return StartWorkResult{}, err
		}
	}
	if err := s.publishStatus(ctx, t, queuedAt, at, mining.StatusOperating, nil); err != nil {
		return StartWorkResult{}, err
	}
	return StartWorkResult{Status: string(mining.StatusOperating), AcknowledgedAt: ack}, nil
}

// ---- breakdown, messages, order accept ----

// ReportBreakdown is the Lapor breakdown button: "Lainnya" needs a note of at least 3 characters.
func (s *Service) ReportBreakdown(ctx context.Context, t auth.TabletSession, categoryCode string, note *string, queuedAt *time.Time) (breakdown.BreakdownDTO, error) {
	if categoryCode == P2HBreakdownCategory && (note == nil || len(utf16.Encode([]rune(*note))) < otherNoteMin) {
		return breakdown.BreakdownDTO{}, apperr.New(apperr.CodeNoteRequired,
			i18n.Tr(ctx, "Tulis kerusakannya dulu untuk breakdown Lainnya, minimal 3 huruf."), nil)
	}
	return s.breakdowns.Create(ctx, breakdown.CreateInput{UnitID: t.UnitID, CategoryCode: categoryCode, Note: note, QueuedAt: queuedAt},
		t.OperatorID, breakdown.SourceTablet, t.OperatorID)
}

// SendMessage sends the operator's message; free text is refused while the unit moves faster than
// rules.chat.block_free_text_over_kmh (quick messages are allowed).
func (s *Service) SendMessage(ctx context.Context, t auth.TabletSession, in chat.SendInput) (chat.MessageDTO, error) {
	u, err := s.Live(ctx, t.UnitID)
	if err != nil {
		return chat.MessageDTO{}, err
	}
	cfg, err := siteconfig.Load(sitestate.From(ctx).Profile) // sitestate.Middleware always sets the profile
	if err != nil {
		return chat.MessageDTO{}, err
	}
	if (in.QuickCode == nil || *in.QuickCode == "") && u != nil && u.Spd > cfg.Rules.Chat.BlockFreeTextOverKmh {
		return chat.MessageDTO{}, apperr.Conflict(i18n.Tr(ctx, "Ketik pesan saat unit berhenti. Saat jalan pakai tombol pesan cepat."))
	}
	return s.flow.chat.SendFromOperator(ctx, t.UnitID, t.OperatorID, in, nil)
}

// ReadMessages marks the dispatcher's messages in the unit's conversation read.
func (s *Service) ReadMessages(ctx context.Context, t auth.TabletSession) (chat.ReadResult, error) {
	return s.flow.chat.Read(ctx, chat.UnitConversationPrefix+t.UnitID, chat.KindOperator)
}

// AckOrder is the operator accepting a dispatcher order (old ackFromTablet).
func (s *Service) AckOrder(ctx context.Context, t auth.TabletSession, orderID int64) (dispatch.AckResult, error) {
	return s.flow.dispatch.AckFromTablet(ctx, orderID, dispatch.TabletRef{
		UnitID: t.UnitID, OperatorID: t.OperatorID, SessionID: t.SessionID,
	})
}
