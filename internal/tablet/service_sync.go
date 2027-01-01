package tablet

// Port of M:tablet/tablet-sync.ts: the taps that waited in the tablet for the network, and the direct calls that carry a
// client id. Every outcome is stored per operator session and client id, so nothing runs twice.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/breakdown"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Codes of an item that is only recorded or not accepted. They are part of a result, not an API error.
const (
	codeInvalid         = "INVALID"
	codeSessionMismatch = "SESSION_MISMATCH"
	codeSessionClosed   = "SESSION_CLOSED"
	codeShiftClosed     = "SHIFT_CLOSED"
	codeSuperseded      = "SUPERSEDED"
	codeNewerStatus     = "NEWER_STATUS"
	codeWorkNotStarted  = "WORK_NOT_STARTED"
)

func withReason(outcome, code, message string) syncOutcome {
	return syncOutcome{Outcome: outcome, Code: &code, Message: &message}
}

// syncRun is one POST /api/tablet/sync.
type syncRun struct {
	*Service
	cal     shift.Calendar
	t       auth.TabletSession
	loginAt time.Time
	live    bool // the session may still be used; else every item is only a record
}

// Sync takes the items that waited in the tablet for the operator session of the token, which may be closed or past its
// limit by now. Newest first: the newest valid status applies, older ones are only recorded. An item that failed on the
// server has no result, so the tablet keeps it and tries again. The effect runs first, then its outcome is stored: every
// effect is safe to repeat when the server dies in between.
func (s *Service) Sync(ctx context.Context, cal shift.Calendar, t auth.TabletSession, raw []syncRaw) ([]TabletSyncResultDTO, error) {
	// Without Redis the site clock falls back to the server clock: the session could wrongly count as over and that outcome
	// would be stored. The tablet tries again.
	if _, err := redisx.Race(ctx, pinRedisTimeout, func(ctx context.Context) (string, error) { return s.rdb.Ping(ctx).Result() }); err != nil {
		return nil, apperr.New(apperr.CodeUnavailable, i18n.Tr(ctx, "Server sedang terganggu. Coba lagi sebentar lagi."), err)
	}
	info, err := sessionInfo(ctx, s.pool, t.SessionID)
	if err != nil {
		return nil, err
	}
	if info == nil {
		return nil, auth.TabletLoginRequired(ctx)
	}
	r := syncRun{Service: s, cal: cal, t: t, loginAt: info.LoginAt}
	if r.live, err = s.store.LiveTablet(ctx, t.SessionID); err != nil {
		return nil, err
	}
	if r.live {
		if err := s.store.TouchTablet(ctx, t.SessionID); err != nil {
			return nil, err
		}
	}
	results := make([]TabletSyncResultDTO, 0, len(raw))
	items := make([]syncItem, 0, len(raw))
	for _, x := range raw {
		it, ok := parseSyncItem(x)
		if !ok {
			results = append(results, syncResult(x.clientID, withReason(outcomeRejected, codeInvalid,
				i18n.Tr(ctx, "Isi kiriman tidak dikenal. Kirim ulang dari layar utama."))))
			continue
		}
		items = append(items, it)
	}
	return append(results, r.all(ctx, items)...), nil
}

func syncResult(clientID string, o syncOutcome) TabletSyncResultDTO {
	return TabletSyncResultDTO{ClientID: clientID, Outcome: o.Outcome, Code: o.Code, Message: o.Message}
}

func (r syncRun) all(ctx context.Context, items []syncItem) (results []TabletSyncResultDTO) {
	// same time: the later one in the queue counts as newer (stable sort after the reverse)
	slices.Reverse(items)
	slices.SortStableFunc(items, func(a, b syncItem) int { return b.at.Compare(a.at) })
	ownApplied, held := false, false
	for _, it := range items {
		// a newer item failed: an older status waits, or it would take the place of that one
		if held && it.kind == syncStatus {
			continue
		}
		o, err := r.receive(ctx, it, ownApplied)
		if err != nil {
			slog.ErrorContext(ctx, "kiriman tertunda tablet gagal diproses, menunggu dikirim ulang", "kind", it.kind,
				"session_id", r.t.SessionID, "err", err)
			held = held || it.kind != syncMessage
			continue
		}
		ownApplied = ownApplied || (it.kind != syncMessage && o.Outcome == outcomeApplied)
		results = append(results, syncResult(it.clientID, o))
	}
	return results
}

func (r syncRun) receive(ctx context.Context, it syncItem, ownApplied bool) (syncOutcome, error) {
	// a token may only send for its own session: an item made in another operator's session is never booked on this one
	if it.sessionID != r.t.SessionID || it.unitID != r.t.UnitID {
		return withReason(outcomeRejected, codeSessionMismatch,
			i18n.Tr(ctx, "Kiriman ini milik sesi operator lain, jadi tidak dikirim.")), nil
	}
	if saved, err := savedOutcome(ctx, r.pool, r.t.SessionID, it.clientID); err != nil || saved != nil {
		return deref(saved), err
	}
	now := siteclock.Now(ctx, r.rdb)
	// the tablet clock can be off: never before the login or in the future
	at := it.at
	if at.After(now) {
		at = now
	}
	if at.Before(r.loginAt) {
		at = r.loginAt
	}
	out, err := r.decide(ctx, it, at, now, ownApplied)
	if err != nil {
		return syncOutcome{}, err
	}
	return r.keep(ctx, it, at, now, out)
}

// keep stores the outcome and raises the alert of a breakdown that is only recorded; it returns what is stored.
func (r syncRun) keep(ctx context.Context, it syncItem, at, now time.Time, out syncOutcome) (syncOutcome, error) {
	var missed *alert.New
	if it.kind == syncBreakdown && out.Outcome == outcomeRecorded {
		var err error
		if missed, err = r.missedBreakdown(ctx, it, at, now); err != nil {
			return syncOutcome{}, err
		}
	}
	if missed != nil {
		msg := i18n.Tr(ctx, "Laporan telat sampai, status unit tidak diubah jadi Breakdown. Control room dapat peringatan, kabari juga lewat radio.")
		out.Message = &msg
	}
	raised, err := saveOutcome(ctx, r.pool, syncRecord{
		SessionID: r.t.SessionID, ClientID: it.clientID, Kind: it.kind, Payload: it.payload(), At: at, ReceivedAt: now, syncOutcome: out,
	}, missed)
	if err != nil {
		return syncOutcome{}, err
	}
	if raised != nil { // stored already: a failed publish must not make the tablet send it again
		if err := r.publishUI(ctx, uiAlert, raised, ""); err != nil {
			slog.ErrorContext(ctx, "alert breakdown telat gagal disiarkan", "err", err)
		}
	}
	// a twin request that was first wins: answer what is stored
	if saved, err := savedOutcome(ctx, r.pool, r.t.SessionID, it.clientID); err != nil || saved != nil {
		return deref(saved), err
	}
	return out, nil
}

func deref(o *syncOutcome) syncOutcome {
	if o == nil {
		return syncOutcome{}
	}
	return *o
}

// decide runs the item when it still counts, or says why it is only a record.
func (r syncRun) decide(ctx context.Context, it syncItem, at, now time.Time, ownApplied bool) (syncOutcome, error) {
	if it.kind == syncMessage { // it arrived by the direct call, only the answer got lost
		sent, err := r.flow.chat.MessageSent(ctx, r.t.UnitID, it.clientID)
		if err != nil || sent {
			return syncOutcome{Outcome: outcomeApplied}, err
		}
	}
	if !r.live {
		return withReason(outcomeRecorded, codeSessionClosed,
			i18n.Tr(ctx, "Sesi sudah ditutup sebelum ini terkirim. Hanya jadi catatan, control room tidak menerimanya.")), nil
	}
	if it.kind != syncMessage {
		if o, err := r.outdated(ctx, it, at, now, ownApplied); err != nil || o != nil {
			return deref(o), err
		}
	}
	o, err := r.apply(ctx, it, at)
	var e *apperr.Error
	if errors.As(err, &e) && e.GetStatus() < http.StatusInternalServerError {
		return withReason(outcomeRejected, string(e.Code), e.Message), nil
	}
	return o, err
}

// outdated is why a status or breakdown is only recorded: its shift is closed, or something newer is in force; nil when it
// still counts.
func (r syncRun) outdated(ctx context.Context, it syncItem, at, now time.Time, ownApplied bool) (*syncOutcome, error) {
	for _, x := range []time.Time{at, now} {
		sh := r.cal.At(x)
		closed, err := shiftclose.IsClosed(ctx, r.pool, shiftclose.Key{Date: sh.ShiftDate, Code: string(sh.Code)})
		if err != nil {
			return nil, err
		}
		if closed {
			o := withReason(outcomeRecorded, codeShiftClosed, i18n.Tr(ctx, "Shift sudah ditutup control room. Hanya jadi catatan."))
			return &o, nil
		}
	}
	if it.kind == syncStatus { // a breakdown never loses to a status of the operator: the control room must know
		newer, err := newerOwnStatus(ctx, r.pool, r.t.SessionID, at)
		if err != nil {
			return nil, err
		}
		if newer || ownApplied {
			code := codeSuperseded
			return &syncOutcome{Outcome: outcomeRecorded, Code: &code}, nil
		}
	}
	changed, err := statusChangedAfter(ctx, r.pool, r.t.UnitID, r.t.OperatorID, it, at)
	if err != nil || !changed {
		return nil, err
	}
	o := withReason(outcomeRecorded, codeNewerStatus,
		i18n.Tr(ctx, "Status unit sudah diubah lagi setelah ini. Hanya jadi catatan, cek status sekarang."))
	return &o, nil
}

// apply does what the direct call does, with the time of the tap.
func (r syncRun) apply(ctx context.Context, it syncItem, at time.Time) (syncOutcome, error) {
	applied := syncOutcome{Outcome: outcomeApplied}
	switch it.kind {
	case syncMessage:
		_, err := r.flow.chat.SendFromOperator(ctx, r.t.UnitID, r.t.OperatorID,
			chat.SendInput{Body: it.message.Body, QuickCode: &it.message.QuickCode, ClientID: &it.clientID}, &at)
		return applied, err
	case syncBreakdown:
		_, err := r.ReportBreakdown(ctx, r.t, it.breakdown.CategoryCode, it.breakdown.Note, &at)
		return applied, err
	}
	if it.status.Status == string(mining.StatusOperating) {
		// the first Mulai kerja needs the P2H and an assignment the operator has seen: only on a connected screen
		info, err := sessionInfo(ctx, r.pool, r.t.SessionID)
		if err != nil {
			return syncOutcome{}, err
		}
		if info == nil || !info.WorkStarted {
			return withReason(outcomeRejected, codeWorkNotStarted, i18n.Tr(ctx, "Mulai kerja hanya bisa saat ada koneksi.")), nil
		}
	}
	_, err := r.SetStatus(ctx, r.t, it.status.Status, it.status.ReasonCode, &at)
	return applied, err
}

// missedBreakdown is the alert for a breakdown that is only recorded: the control room must know anyway. nil when it knows
// from another breakdown of the unit.
func (r syncRun) missedBreakdown(ctx context.Context, it syncItem, at, now time.Time) (*alert.New, error) {
	if known, err := breakdownKnown(ctx, r.pool, r.t.UnitID, at); err != nil || known {
		return nil, err
	}
	code := it.breakdown.CategoryCode
	cat, err := breakdownCategory(ctx, r.pool, code)
	if err != nil {
		return nil, err
	}
	name, roles := code, []string{dispatcher, "maintenance"}
	if cat != nil {
		name = cat.Name
		if cat.SafetyAlert {
			roles = append(roles, "safety")
		}
	}
	payload, err := json.Marshal(struct {
		CategoryCode string `json:"categoryCode"`
		OperatorID   string `json:"operatorId"`
		ReportedAt   string `json:"reportedAt"`
	}{code, r.t.OperatorID, jsjson.ISO(at)})
	if err != nil {
		return nil, err
	}
	// the alert text is stored in Indonesian (data) and translated when shown
	loc := i18n.LocaleFrom(ctx)
	message := fmt.Sprintf("Ditekan operator %s %s saat tablet putus. Status unit tidak diubah, cek unit lewat radio.",
		format.Date(loc, r.cal.Loc, at), format.Time(loc, r.cal.Loc, at))
	if n := it.breakdown.Note; n != nil && *n != "" {
		message += " Catatan: " + *n
	}
	unitID := r.t.UnitID
	return &alert.New{
		Type: syncBreakdown, Severity: alertWarning, UnitID: &unitID, Title: unitID + " laporan breakdown telat: " + name,
		Message: &message, TargetRoles: roles, CreatedAt: now, Payload: payload, Actor: r.t.OperatorID,
	}, nil
}

// once runs a direct call with a client id one time: its outcome is stored, so a resend after a lost answer gets replay,
// the answer of a call that took effect, and changes nothing. A resend of an item that is only recorded is a 409.
func once[T any](ctx context.Context, s *Service, t auth.TabletSession, clientID *string, kind string, payload any,
	run, replay func() (T, error),
) (T, error) {
	if clientID == nil {
		return run()
	}
	var none T
	saved, err := savedOutcome(ctx, s.pool, t.SessionID, *clientID)
	if err != nil {
		return none, err
	}
	if saved != nil {
		if saved.Outcome == outcomeApplied {
			return replay()
		}
		msg := i18n.Tr(ctx, "Status yang lebih baru sudah berlaku.")
		if saved.Message != nil {
			msg = *saved.Message
		}
		return none, apperr.Conflict(msg)
	}
	at := siteclock.Now(ctx, s.rdb)
	out, err := run()
	if err != nil {
		return none, err
	}
	_, err = saveOutcome(ctx, s.pool, syncRecord{
		SessionID: t.SessionID, ClientID: *clientID, Kind: kind, Payload: payload, At: at, ReceivedAt: at,
		syncOutcome: syncOutcome{Outcome: outcomeApplied},
	}, nil)
	return out, err
}

// SetStatusOnce is SetStatus for a direct call, once per client id.
func (s *Service) SetStatusOnce(ctx context.Context, t auth.TabletSession, clientID *string, status string, reasonCode *string) (StatusResult, error) {
	return once(ctx, s, t, clientID, syncStatus, syncStatusPayload{status, reasonCode},
		func() (StatusResult, error) { return s.SetStatus(ctx, t, status, reasonCode, nil) },
		func() (StatusResult, error) { return StatusResult{Status: status, ReasonCode: reasonCode}, nil })
}

// ReportBreakdownOnce is ReportBreakdown for a direct call, once per client id. The replay is the open breakdown of the
// unit, nil when it is resolved by now: the report did arrive.
func (s *Service) ReportBreakdownOnce(ctx context.Context, t auth.TabletSession, clientID *string, categoryCode string, note *string) (*breakdown.BreakdownDTO, error) {
	return once(ctx, s, t, clientID, syncBreakdown, syncBreakdownPayload{categoryCode, note},
		func() (*breakdown.BreakdownDTO, error) {
			b, err := s.ReportBreakdown(ctx, t, categoryCode, note, nil)
			return &b, err
		},
		func() (*breakdown.BreakdownDTO, error) {
			id, err := s.openBreakdown(ctx, t.UnitID)
			if err != nil || id == nil {
				return nil, err
			}
			b, err := s.breakdowns.Get(ctx, *id)
			if errors.Is(err, breakdown.ErrNotFound) {
				return nil, nil //nolint:nilnil // gone in between: old getBreakdown gave null
			}
			return &b, err
		})
}
