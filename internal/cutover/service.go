package cutover

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/shiftclose"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

const (
	// daysBack is how far back a shift can be chosen.
	daysBack = 31
	// txTimeout bounds one correction; a writer may first wait for the lock of the shift.
	txTimeout = 20 * time.Second
	// fkViolation is the Postgres error code foreign_key_violation.
	fkViolation = "23503"
)

// reopenRoles may open a closed shift again: the role, not a menu key an admin can give to others.
var reopenRoles = []string{access.RoleAdmin, access.RoleCentralAdmin, access.RoleDeveloper}

func canReopen(role string) bool { return slices.Contains(reopenRoles, role) }

// entityID is the entity_id of the audit rows of a shift.
func entityID(k shiftclose.Key) string { return k.Date + ":" + k.Code }

// StatusSeconds is report.Repository.StatusSecondsByUnit: one way of counting status seconds for every page.
type StatusSeconds interface {
	StatusSecondsByUnit(ctx context.Context, from, to time.Time) ([]report.StatusSecondsRow, error)
}

// Service is the old cutover.service.ts.
type Service struct {
	pool    *pgxpool.Pool
	core    *pgxpool.Pool // accounts of every site: names of the central admins
	rdb     redis.Cmdable
	seconds StatusSeconds
}

// NewService builds the service; core is the pool of the core account.
func NewService(pool, core *pgxpool.Pool, rdb redis.Cmdable, seconds StatusSeconds) *Service {
	return &Service{pool: pool, core: core, rdb: rdb, seconds: seconds}
}

// shiftOf is a shift that has started; a date outside the schedule or in the future is refused.
func shiftOf(ctx context.Context, k shiftclose.Key, now time.Time) (shift.Info, error) {
	info, err := sitestate.From(ctx).Calendar.ByDate(k.Date, shift.Code(k.Code))
	if err != nil {
		return info, apperr.NotFound(ctx, i18n.Tr(ctx, "Shift"))
	}
	if info.Start.After(now) {
		return info, apperr.BadRequest(i18n.Tr(ctx, "Shift ini belum mulai."))
	}
	return info, nil
}

func (s *Service) shiftNow(ctx context.Context, k shiftclose.Key) (shift.Info, time.Time, error) {
	now := siteclock.Now(ctx, s.rdb)
	info, err := shiftOf(ctx, k, now)
	return info, now, err
}

// Shifts is listShifts: newest first.
func (s *Service) Shifts(ctx context.Context) ([]CutoverShiftDTO, error) {
	now := siteclock.Now(ctx, s.rdb)
	shifts := sitestate.From(ctx).Calendar.Between(now.Add(-daysBack*24*time.Hour), now)
	out := make([]CutoverShiftDTO, 0, len(shifts))
	if len(shifts) == 0 {
		return out, nil
	}
	closes, err := closesSince(ctx, s.pool, shifts[0].ShiftDate)
	if err != nil {
		return nil, err
	}
	names, err := s.names(ctx, len(closes))
	if err != nil {
		return nil, err
	}
	for _, sh := range slices.Backward(shifts) {
		d := CutoverShiftDTO{
			ShiftDate: sh.ShiftDate, ShiftCode: string(sh.Code), Name: sh.Name,
			Start: jsjson.Time(sh.Start), End: jsjson.Time(sh.End), Ended: !sh.End.After(now),
		}
		if c, ok := closes[shiftclose.Key{Date: sh.ShiftDate, Code: string(sh.Code)}]; ok {
			by := nameOf(names, c.by)
			d.ClosedAt, d.ClosedBy = msPtr(&c.at), &by
		}
		out = append(out, d)
	}
	return out, nil
}

// names is nil without rows to name.
func (s *Service) names(ctx context.Context, rows int) (map[string]string, error) {
	if rows == 0 {
		return nil, nil //nolint:nilnil // nothing to name
	}
	return accountNames(ctx, s.core)
}

func nameOf(names map[string]string, id string) string {
	if n, ok := names[id]; ok {
		return n
	}
	return id
}

// Overview is everything the page shows of one shift.
func (s *Service) Overview(ctx context.Context, k shiftclose.Key) (CutoverDTO, error) {
	var d CutoverDTO
	sh, now, err := s.shiftNow(ctx, k)
	if err != nil {
		return d, err
	}
	if d.Units, err = s.units(ctx, sh, now); err != nil {
		return d, err
	}
	if d.Trips, err = tripsOf(ctx, s.pool, k, nil); err != nil {
		return d, err
	}
	if d.Sessions, err = sessionsOf(ctx, s.pool, k); err != nil {
		return d, err
	}
	if d.History, err = historyOf(ctx, s.pool, k); err != nil {
		return d, err
	}
	names, err := s.names(ctx, len(d.History))
	for i := range d.History {
		d.History[i].Actor = nameOf(names, d.History[i].Actor)
	}
	return d, err
}

func (s *Service) units(ctx context.Context, sh shift.Info, now time.Time) ([]CutoverUnitDTO, error) {
	units, err := unitsOf(ctx, s.pool, sh)
	if err != nil {
		return nil, err
	}
	until := sh.End
	if now.Before(until) {
		until = now
	}
	rows, err := s.seconds.StatusSecondsByUnit(ctx, sh.Start, until)
	if err != nil {
		return nil, err
	}
	byUnit := make(map[string]*CutoverUnitDTO, len(units))
	for i := range units {
		byUnit[units[i].UnitID] = &units[i]
	}
	for _, r := range rows {
		u, ok := byUnit[r.UnitID]
		if !ok {
			continue // a unit that is no longer active
		}
		switch mining.UnitStatus(r.Status) {
		case mining.StatusOperating:
			u.OperatingS += jsjson.Num(r.Seconds)
		case mining.StatusStandby, mining.StatusDelay:
			u.IdleS += jsjson.Num(r.Seconds)
		case mining.StatusBreakdown, mining.StatusMaintenance:
			u.BreakdownS += jsjson.Num(r.Seconds)
		default:
		}
	}
	return units, nil
}

// Trips are the trips of one unit in the shift.
func (s *Service) Trips(ctx context.Context, k shiftclose.Key, unitID string) ([]CutoverTripDTO, error) {
	if _, _, err := s.shiftNow(ctx, k); err != nil {
		return nil, err
	}
	return tripsOf(ctx, s.pool, k, &unitID)
}

// States are the status intervals of one unit in the shift.
func (s *Service) States(ctx context.Context, k shiftclose.Key, unitID string) ([]CutoverStateDTO, error) {
	if _, _, err := s.shiftNow(ctx, k); err != nil {
		return nil, err
	}
	return statesOf(ctx, s.pool, k, unitID)
}

// locked runs fn in a transaction that holds the lock of the shift, so closing and correcting never overlap. closed says
// whether the shift is closed, read after the lock.
func (s *Service) locked(ctx context.Context, k shiftclose.Key, fn func(ctx context.Context, tx pgx.Tx, closed bool) error) error {
	ctx, cancel := context.WithTimeout(ctx, txTimeout)
	defer cancel()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := shiftclose.Lock(ctx, tx, k); err != nil {
			return err
		}
		closed, err := shiftclose.IsClosed(ctx, tx, k)
		if err != nil {
			return err
		}
		return fn(ctx, tx, closed)
	})
}

// Correct applies one correction: in line per shift, refused once the shift is closed, old and new values in audit_log.
func (s *Service) Correct(ctx context.Context, c correction, actor string) (CutoverCorrectedDTO, error) {
	var out CutoverCorrectedDTO
	sh, now, err := s.shiftNow(ctx, c.Key)
	if err != nil {
		return out, err
	}
	var done applied
	err = s.locked(ctx, c.Key, func(ctx context.Context, tx pgx.Tx, closed bool) error {
		if closed {
			return apperr.Conflict(i18n.Tr(ctx, "Shift ini sudah ditutup. Minta admin membukanya lagi."))
		}
		if done, err = apply(ctx, tx, c, sh, now); err != nil {
			return err
		}
		if err := refreshAll(ctx, tx, c.Key, done); err != nil {
			return err
		}
		return audit(ctx, tx, c.Key, actor, done.action, struct {
			UnitID string  `json:"unitId"`
			From   any     `json:"from"`
			To     any     `json:"to"`
			Reason *string `json:"reason"`
		}{done.unitID, done.from, done.to, c.Reason})
	})
	if pg := (*pgconn.PgError)(nil); errors.As(err, &pg) && pg.Code == fkViolation {
		return out, apperr.BadRequest(i18n.Tr(ctx, "Pilihan sudah tidak ada. Muat ulang lalu pilih lagi."))
	}
	if err != nil {
		return out, err
	}
	out.UnitID = done.unitID
	return out, s.announce(ctx, c, done, actor, now)
}

// refreshAll counts the summaries again after a trip or status correction: of the unit and of the loaders before and after.
func refreshAll(ctx context.Context, tx pgx.Tx, k shiftclose.Key, done applied) error {
	if !done.trips && !done.states {
		return nil
	}
	ids := []string{done.unitID}
	for _, l := range done.loaders {
		if l != nil && !slices.Contains(ids, *l) {
			ids = append(ids, *l)
		}
	}
	for _, id := range ids {
		if err := refreshSummaries(ctx, tx, k, id); err != nil {
			return err
		}
	}
	return nil
}

// announce tells the worker to count again and the open pages to fetch again.
func (s *Service) announce(ctx context.Context, c correction, done applied, actor string, now time.Time) error {
	base := realtime.OpsBase{TS: jsjson.ISO(now), Actor: actor}
	if done.trips {
		base.Type = "cycles_corrected"
		if err := unitops.PublishOps(ctx, s.rdb, realtime.OpsCyclesCorrected{OpsBase: base}); err != nil {
			return err
		}
	}
	if c.Type == typeSessionHM && c.HmLogout != nil {
		base.Type = "session_hm_filled"
		ev := realtime.OpsSessionHMFilled{OpsBase: base, UnitID: done.unitID, SessionID: c.ID}
		if err := unitops.PublishOps(ctx, s.rdb, ev); err != nil {
			return err
		}
	}
	return s.siteChanged(ctx)
}

func (s *Service) siteChanged(ctx context.Context) error {
	return realtime.Publish(ctx, s.rdb, realtime.Event{
		Type: realtime.EventSiteChanged, Data: realtime.SiteChanged{Kind: realtime.SiteKindCutover},
	}, "")
}

// Close closes a shift that is over and has no tablet operator logged in any more.
func (s *Service) Close(ctx context.Context, k shiftclose.Key, actor string) (CutoverClosedDTO, error) {
	sh, now, err := s.shiftNow(ctx, k)
	if err != nil {
		return CutoverClosedDTO{}, err
	}
	if sh.End.After(now) {
		return CutoverClosedDTO{}, apperr.Conflict(i18n.Tr(ctx, "Shift ini masih berjalan. Tutup setelah jam shift selesai."))
	}
	err = s.locked(ctx, k, func(ctx context.Context, tx pgx.Tx, closed bool) error {
		if closed {
			return apperr.Conflict(i18n.Tr(ctx, "Shift ini sudah ditutup."))
		}
		units, err := openTabletUnits(ctx, tx, k)
		if err != nil {
			return err
		}
		if len(units) > 0 {
			return apperr.Conflict(i18n.Tr(ctx, "Masih ada operator yang login dari shift ini: {0}. Minta Shift selesai di tabletnya, atau ganti operatornya di Site Monitor, lalu tutup lagi.",
				strings.Join(units, ", ")))
		}
		if err := insertClose(ctx, tx, k, actor, now); err != nil {
			return err
		}
		return audit(ctx, tx, k, actor, "cutover_close", struct{}{})
	})
	if err != nil {
		return CutoverClosedDTO{}, err
	}
	return CutoverClosedDTO{Closed: true}, s.siteChanged(ctx)
}

// Reopen opens a closed shift again.
func (s *Service) Reopen(ctx context.Context, k shiftclose.Key, reason *string, actor, role string) (CutoverClosedDTO, error) {
	if !canReopen(role) {
		return CutoverClosedDTO{}, apperr.Forbidden(ctx)
	}
	err := s.locked(ctx, k, func(ctx context.Context, tx pgx.Tx, _ bool) error {
		deleted, err := deleteClose(ctx, tx, k)
		if err != nil {
			return err
		}
		if !deleted {
			return apperr.Conflict(i18n.Tr(ctx, "Shift ini belum ditutup."))
		}
		return audit(ctx, tx, k, actor, "cutover_reopen", struct {
			Reason *string `json:"reason"`
		}{reason})
	})
	if err != nil {
		return CutoverClosedDTO{}, err
	}
	return CutoverClosedDTO{}, s.siteChanged(ctx)
}
