package unitcontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/opsession"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/tablet"
	"github.com/perspective-team/fms-be/internal/unitops"
)

const (
	txTimeout = 20 * time.Second
	// expectedTTL is one shift: a choice nobody used does not reach the next one.
	expectedTTL = 12 * time.Hour
)

// Service is the old unit-control.service.ts.
type Service struct {
	pool          *pgxpool.Pool
	rdb           redis.Cmdable
	tablets       *tablet.Service
	chats         *chat.Service
	openBreakdown unitops.OpenBreakdown
}

// NewService builds the service; openBreakdown is breakdown.Service.OpenForUnit.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, tablets *tablet.Service, chats *chat.Service, openBreakdown unitops.OpenBreakdown) *Service {
	return &Service{pool: pool, rdb: rdb, tablets: tablets, chats: chats, openBreakdown: openBreakdown}
}

// liveUnit is the part of live:unit:<id> read here; the zero value stands for no live state.
type liveUnit struct {
	Status     *string  `json:"st"`
	ReasonCode *string  `json:"rs"`
	LoggedIn   bool     `json:"loggedIn"`
	HM         *float64 `json:"hm"`
}

func (s *Service) live(ctx context.Context, unitID string) (liveUnit, error) {
	var u liveUnit
	l, err := s.tablets.Live(ctx, unitID)
	if err != nil || l == nil {
		return u, err
	}
	if err := json.Unmarshal(l.Raw, &u); err != nil {
		return u, wrap("live "+unitID, err)
	}
	return u, nil
}

func (s *Service) requireUnit(ctx context.Context, unitID string) error {
	ok, err := unitActive(ctx, s.pool, unitID)
	if err == nil && !ok {
		return apperr.NotFound(ctx, i18n.Tr(ctx, "Unit {0}", unitID))
	}
	return err
}

// tellTablet tells the operator with an ordinary message. The change already applies, so a failed send is only logged.
func (s *Service) tellTablet(ctx context.Context, unitID, body, actor string) {
	if _, err := s.chats.SendFromControl(ctx, chat.UnitConversationPrefix+unitID, chat.SendInput{Body: body}, actor); err != nil {
		slog.WarnContext(ctx, "pesan perubahan dari control room gagal dikirim ke tablet", "err", err, "unitId", unitID)
	}
}

func eq(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }

// auditStatus is the from and to of a status change.
type auditStatus struct {
	Status     *string `json:"status"`
	ReasonCode *string `json:"reasonCode"`
}

// SetStatus sets the unit status at once, writes it down and tells the operator on the tablet.
func (s *Service) SetStatus(ctx context.Context, unitID string, in statusSet, actor string) (UnitStatusSetDTO, error) {
	var out UnitStatusSetDTO
	if err := s.requireUnit(ctx, unitID); err != nil {
		return out, err
	}
	open, err := s.openBreakdown(ctx, unitID)
	if err != nil {
		return out, err
	}
	if open != nil {
		return out, apperr.Conflict(i18n.Tr(ctx, "Unit masih breakdown. Selesaikan dulu di papan Breakdown."))
	}
	now, err := s.live(ctx, unitID)
	if err != nil {
		return out, err
	}
	label, err := s.checkStatus(ctx, unitID, in, now.LoggedIn)
	if err != nil {
		return out, err
	}
	status := string(in.Status)
	if eq(now.Status, &status) && eq(now.ReasonCode, in.ReasonCode) {
		return out, apperr.Conflict(i18n.Tr(ctx, "Status unit ini sudah sama. Tidak ada yang diubah."))
	}
	at := siteclock.Now(ctx, s.rdb)
	err = audit(ctx, s.pool, actor, "unit_status_set", unitID, change{
		auditStatus{now.Status, now.ReasonCode}, auditStatus{&status, in.ReasonCode}, in.Note,
	})
	if err != nil {
		return out, err
	}
	eventID := uuid.New().String()
	err = unitops.PublishOps(ctx, s.rdb, realtime.OpsStatusSet{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: "status_set"},
		UnitID:  unitID, Status: status, ReasonCode: in.ReasonCode, Source: "dispatcher", EventID: &eventID,
	})
	if err != nil {
		return out, err
	}
	if err := unitops.SendSimStatus(ctx, s.rdb, unitID, status, in.ReasonCode); err != nil {
		return out, err
	}
	body := "Status unit diubah control room menjadi " + label + "."
	if in.Note != nil {
		body += " Catatan: " + *in.Note
	}
	s.tellTablet(ctx, unitID, body, actor)
	return UnitStatusSetDTO{Status: status, ReasonCode: in.ReasonCode}, nil
}

// checkStatus refuses a status that is not allowed now and gives its label for the message.
func (s *Service) checkStatus(ctx context.Context, unitID string, in statusSet, loggedIn bool) (string, error) {
	if in.Status == mining.StatusOperating {
		return "Operasi", s.checkOperating(ctx, unitID, loggedIn)
	}
	code, err := findDelayCode(ctx, s.pool, *in.ReasonCode)
	if err != nil {
		return "", err
	}
	if code.Category != string(in.Status) {
		return "", apperr.BadRequest(i18n.Tr(ctx, "Alasan tidak cocok dengan status yang dipilih."))
	}
	if in.Status == mining.StatusStandby {
		return "Standby, " + code.Name, nil
	}
	return "Delay, " + code.Name, nil
}

// checkOperating: Operating from the control room must not skip the P2H, nor start a tablet unit without an operator.
func (s *Service) checkOperating(ctx context.Context, unitID string, loggedIn bool) error {
	sessions, err := opsession.OpenSessions(ctx, s.pool, opsession.Filter{UnitID: unitID, Source: opsession.SourceTablet})
	if err != nil {
		return err
	}
	if len(sessions) > 0 {
		done, err := s.tablets.P2HDone(ctx, sessions[0].ID, unitID)
		if err == nil && !done {
			return apperr.Conflict(i18n.Tr(ctx, "Operator belum mengirim P2H. Unit baru bisa Operasi setelah P2H dikirim."))
		}
		return err
	}
	if loggedIn {
		return nil
	}
	hasTablet, err := s.tablets.HasTablet(ctx, unitID)
	if err == nil && hasTablet {
		return apperr.Conflict(i18n.Tr(ctx, "Belum ada operator yang login di unit ini. Pilih operatornya dulu."))
	}
	return err
}

// swapped is what the transaction of SetOperator did.
type swapped struct {
	sim    bool    // the unit is driven by a simulated operator
	closed bool    // a tablet session was closed
	before *string // operator of the first open session
}

// SetOperator chooses the operator. A unit with a tablet: the old session is closed and the unit held until the chosen
// operator logs in (PIN and P2H stay required). A unit with a simulated operator: the operator changes at once.
func (s *Service) SetOperator(ctx context.Context, unitID, operatorID string, reason *string, actor string) (UnitOperatorSetDTO, error) {
	var out UnitOperatorSetDTO
	if err := s.requireUnit(ctx, unitID); err != nil {
		return out, err
	}
	op, err := s.tablets.LoginOperatorByID(ctx, operatorID)
	if err != nil {
		return out, err
	}
	if op == nil || !op.IsActive {
		return out, apperr.BadRequest(i18n.Tr(ctx, "Operator ini tidak aktif. Pilih operator lain."))
	}
	hasTablet, err := s.tablets.HasTablet(ctx, unitID)
	if err != nil {
		return out, err
	}
	at := siteclock.Now(ctx, s.rdb)
	var done swapped
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		done, err = s.swap(ctx, tx, unitID, op, hasTablet, at)
		if err != nil {
			return err
		}
		return audit(ctx, tx, actor, "unit_operator_set", unitID, change{done.before, op.ID, reason})
	})
	if err != nil {
		return out, err
	}
	if done.sim {
		_ = s.rdb.Del(ctx, realtime.KeyTabletExpected(unitID)).Err() // it only expires later (old .catch(() => 0))
		return out, unitops.PublishOps(ctx, s.rdb, realtime.OpsSimOperatorSession{
			OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: "sim_operator_session"},
			UnitID:  unitID, OperatorID: op.ID, Action: "login",
		})
	}
	if err := s.rdb.Set(ctx, realtime.KeyTabletExpected(unitID), op.ID, expectedTTL).Err(); err != nil {
		return out, wrap("expected operator", err)
	}
	if done.closed {
		err = unitops.HoldUnit(ctx, s.rdb, s.openBreakdown, unitops.HoldParams{UnitID: unitID, Actor: actor, At: at})
	} else {
		err = unitops.NotifyOperatorChanged(ctx, s.rdb, unitops.OperatorChange{UnitID: unitID, At: at})
	}
	if err != nil {
		return out, err
	}
	s.tellTablet(ctx, unitID, "Control room memilih "+op.Name+" untuk unit ini. Masuk dengan PIN lalu isi P2H.", actor)
	return UnitOperatorSetDTO{WaitingLogin: true}, nil
}

func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// swap checks the open sessions under the login locks and closes the tablet session of the unit.
func (s *Service) swap(ctx context.Context, tx pgx.Tx, unitID string, op *tablet.LoginOperator, hasTablet bool, at time.Time) (swapped, error) {
	var out swapped
	if err := tablet.LockLogin(ctx, tx, unitID, op.ID); err != nil {
		return out, err
	}
	open, err := opsession.OpenSessions(ctx, tx, opsession.Filter{UnitID: unitID})
	if err != nil {
		return out, err
	}
	if slices.ContainsFunc(open, func(o opsession.OpenSession) bool { return o.OperatorID == op.ID }) {
		return out, apperr.Conflict(i18n.Tr(ctx, "{0} sudah login di unit ini.", op.Name))
	}
	if len(open) > 0 {
		out.before = &open[0].OperatorID
	}
	i := slices.IndexFunc(open, func(o opsession.OpenSession) bool { return o.Source == opsession.SourceTablet })
	out.closed = i >= 0
	out.sim = !out.closed && slices.ContainsFunc(open, func(o opsession.OpenSession) bool { return o.Source == opsession.SourceSim })
	if !out.sim && !hasTablet {
		return out, apperr.Conflict(i18n.Tr(ctx, "Unit ini tidak punya tablet. Atur operatornya di Master Data."))
	}
	if out.closed {
		_, _, err := s.tablets.CloseWithSummary(ctx, tx, tablet.CloseInput{Session: open[i], At: at, Reason: opsession.ReasonReplaced})
		return out, err
	}
	if !out.sim {
		return out, nil
	}
	// a unit its simulated operator leaves keeps running without a session, so an operator at work is not moved
	elsewhere, err := opsession.OpenSessions(ctx, tx, opsession.Filter{OperatorID: op.ID})
	if err == nil && len(elsewhere) > 0 {
		return out, apperr.Conflict(i18n.Tr(ctx, "{0} sedang login di unit {1}. Pilih operator lain.", op.Name, elsewhere[0].UnitID))
	}
	return out, err
}

// tenth rounds an HM to one decimal like Math.round(x * 10) / 10.
func tenth(x float64) float64 {
	const perHour = 10
	return jsmath.Round(x*perHour) / perHour
}

// SetHM corrects the HM: the difference is kept on the unit and the worker adds it to every HM of the device.
// shortcut: the difference is taken from the live HM, which the worker moves a moment later, so two corrections within
// about a second can add up; keep the raw HM if that ever happens.
func (s *Service) SetHM(ctx context.Context, unitID string, hm float64, reason *string, actor string) (UnitHMSetDTO, error) {
	out := UnitHMSetDTO{HM: jsjson.Num(hm)}
	if err := s.requireUnit(ctx, unitID); err != nil {
		return out, err
	}
	live, err := s.live(ctx, unitID)
	if err != nil {
		return out, err
	}
	if live.HM == nil {
		return out, apperr.Conflict(i18n.Tr(ctx, "Unit ini belum mengirim HM. Betulkan HM sesi operatornya di halaman Koreksi & tutup shift."))
	}
	current := tenth(*live.HM)
	delta := tenth(hm - current)
	if delta == 0 {
		return out, apperr.Conflict(i18n.Tr(ctx, "HM sudah sama. Tidak ada yang diubah."))
	}
	at := siteclock.Now(ctx, s.rdb)
	err = s.tx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := setHM(ctx, tx, unitID, hm, delta, at); err != nil {
			return err
		}
		return audit(ctx, tx, actor, "unit_hm_set", unitID, change{jsjson.Num(current), jsjson.Num(hm), reason})
	})
	if err != nil {
		return out, err
	}
	err = unitops.PublishOps(ctx, s.rdb, realtime.OpsUnitsChanged{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: "units_changed"}, UnitID: unitID,
	})
	if err != nil {
		return out, err
	}
	err = realtime.Publish(ctx, s.rdb, realtime.Event{
		Type: realtime.EventSiteChanged, Data: realtime.SiteChanged{Kind: realtime.SiteKindCutover},
	}, "")
	if err != nil {
		return out, fmt.Errorf("unitcontrol: site_changed: %w", err)
	}
	return out, nil
}
