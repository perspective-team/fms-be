// Package shiftplan is the shift schedule screen (menu Jam shift): the list of schedule versions, the preview of a
// change, saving it as a scheduled change, cancelling it, and the trimmed schedule the browser reads. Port of
// M:shifts/* and R:site/shift-schedule of the old backend. The calendar rules (planning, status, wire form) are in
// internal/shift; the loader is sitectx.ShiftSchedule.
package shiftplan

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// notifyTimeout is NOTIFY_TIMEOUT_MS: how long each message after a save may take. The rows are saved by then; the
// other processes catch up through the schedule version.
const notifyTimeout = time.Second

// Names written to Redis, the audit log and the UI events.
const (
	opsShiftScheduleChanged = "shift_schedule_changed"
	simShiftSchedule        = "shift_schedule"
	eventSiteChanged        = "site_changed"
	siteKindShifts          = "shifts"
	auditUpdate             = "shift_schedule_update"
	auditCancel             = "shift_schedule_cancel"
)

// Status of a version row (old ShiftVersionStatus).
const (
	StatusActive     = "active"     // in force now
	StatusTransition = "transition" // its transition shift is running
	StatusScheduled  = "scheduled"  // not started yet
	StatusPast       = "past"       // replaced by a later version
	StatusCancelled  = "cancelled"  // cancelled before it took effect
)

// Fallback of the ISHOMA numbers when the site config has no DS entry (old `?? 60`, `?? 1`).
const (
	defaultIshomaDurationMin = 60
	defaultIshomaGroups      = 1
)

// Service reads and writes the shift schedule. Safe for concurrent use.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
	site *sitestate.Provider
}

// NewService returns a Service; site is told to reload after every save or cancel.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, site *sitestate.Provider) *Service {
	return &Service{pool: pool, rdb: rdb, site: site}
}

// Row is a version row with its status.
type Row struct {
	VersionRow
	Status string
}

// Ishoma is the ISHOMA break of the day shift, shown next to the form.
type Ishoma struct {
	DurationMin int
	Groups      int
}

// Overview is the old ShiftsOverview.
type Overview struct {
	Now             time.Time
	IshomaWindowMin int
	Ishoma          Ishoma
	Versions        []Row // newest first
}

// Preview is the old PreviewResult: the plan and, when it is refused, the translated message.
type Preview struct {
	Now     time.Time
	Plan    shift.Plan
	Message string
}

// SaveParams is a change plus what the user saw when they previewed it.
type SaveParams struct {
	shift.ChangeInput
	// ExpectTransitionStart is the start of the transition shift in the preview; nil when it did not parse (never equal).
	ExpectTransitionStart *time.Time
	// ExpectScheduledID is the id of the scheduled change the user saw, nil for none.
	ExpectScheduledID *int64
}

func (s *Service) ishomaConfig(ctx context.Context) (siteconfig.Schedule, error) {
	cfg, err := siteconfig.Load(sitestate.From(ctx).Profile)
	if err != nil {
		return siteconfig.Schedule{}, fmt.Errorf("shiftplan: site config: %w", err)
	}
	return cfg.Schedule, nil
}

// versionStatus is the old versionStatus.
func versionStatus(row VersionRow, st shift.Status) string {
	if row.CancelledAt != nil {
		return StatusCancelled
	}
	var at *int64
	if row.EffectiveFrom != nil {
		ms := row.EffectiveFrom.UnixMilli()
		at = &ms
	}
	same := func(v *shift.Version) bool {
		if v == nil {
			return false
		}
		if v.TransitionStart == nil { // the first version: effective_from is -infinity
			return at == nil
		}
		return at != nil && v.EffectiveFrom.UnixMilli() == *at
	}
	switch {
	case same(st.InTransition):
		return StatusTransition
	case same(st.Scheduled):
		return StatusScheduled
	case same(&st.Active):
		return StatusActive
	}
	return StatusPast
}

// Overview is overview: every version with its status, the site clock and the ISHOMA numbers.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	rows, err := listVersions(ctx, s.pool)
	if err != nil {
		return Overview{}, err
	}
	schedule, err := sitectx.ShiftSchedule(ctx, s.pool)
	if err != nil {
		return Overview{}, err
	}
	now := siteclock.Now(ctx, s.rdb)
	sc, err := s.ishomaConfig(ctx)
	if err != nil {
		return Overview{}, err
	}
	st := schedule.StatusAt(now)
	ishoma := Ishoma{DurationMin: defaultIshomaDurationMin, Groups: defaultIshomaGroups}
	for _, i := range sc.Ishoma {
		if i.Shift == string(shift.DS) {
			ishoma = Ishoma{DurationMin: i.DurationMin, Groups: i.StaggeredGroups}
			break
		}
	}
	out := Overview{Now: now, IshomaWindowMin: sc.IshomaWindowMin(), Ishoma: ishoma, Versions: make([]Row, len(rows))}
	for i, r := range rows {
		out.Versions[i] = Row{VersionRow: r, Status: versionStatus(r, st)}
	}
	return out, nil
}

// calendar is the loaded schedule in the site zone of the request.
func calendar(ctx context.Context, schedule shift.Schedule) shift.Calendar {
	return shift.Calendar{Schedule: schedule, Loc: sitestate.From(ctx).Calendar.Loc}
}

// Preview is preview: the plan without saving it (computed here so it is exactly what Save stores).
func (s *Service) Preview(ctx context.Context, in shift.ChangeInput) (Preview, error) {
	schedule, err := sitectx.ShiftSchedule(ctx, s.pool)
	if err != nil {
		return Preview{}, err
	}
	now := siteclock.Now(ctx, s.rdb)
	sc, err := s.ishomaConfig(ctx)
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Now: now, Plan: calendar(ctx, schedule).PlanChange(now, in, sc.IshomaWindowMin())}
	if !p.Plan.OK {
		p.Message = i18n.Tr(ctx, p.Plan.Message)
	}
	return p, nil
}

func stale(ctx context.Context, msg string) *apperr.Error {
	return apperr.New(apperr.CodeShiftPlanStale, i18n.Tr(ctx, msg), nil)
}

// Save is save: stores the change as a scheduled change (replacing the one that has not started), then tells the
// worker, the simulator and the browsers. A shift that changed since the preview, or a scheduled change the user did
// not see, is a 409 and nothing is written.
func (s *Service) Save(ctx context.Context, in SaveParams, actor string) (Overview, error) {
	now := siteclock.Now(ctx, s.rdb)
	sc, err := s.ishomaConfig(ctx)
	if err != nil {
		return Overview{}, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return saveTx(ctx, tx, in, actor, now, sc.IshomaWindowMin()) })
	if err != nil {
		return Overview{}, err
	}
	if err := s.afterChange(ctx, now, actor); err != nil {
		return Overview{}, err
	}
	return s.Overview(ctx)
}

// saveTx is the transaction of Save; an error rolls everything back, also the cancel of the scheduled change.
func saveTx(ctx context.Context, tx pgx.Tx, in SaveParams, actor string, now time.Time, ishomaWindowMin int) error {
	if err := lock(ctx, tx); err != nil {
		return err
	}
	schedule, err := sitectx.ShiftSchedule(ctx, tx)
	if err != nil {
		return err
	}
	// check for a stale preview first: whether the plan is valid can depend on the shift that is running
	base := schedule
	if schedule.StatusAt(now).Scheduled != nil {
		base = schedule[:len(schedule)-1] // the scheduled version is always the last one
	}
	if in.ExpectTransitionStart == nil || calendar(ctx, base).At(now).End.UnixMilli() != in.ExpectTransitionStart.UnixMilli() {
		return stale(ctx, "Shift sudah berganti sejak pratinjau dibuat. Cek pratinjau baru, lalu simpan lagi.")
	}
	plan := calendar(ctx, schedule).PlanChange(now, in.ChangeInput, ishomaWindowMin)
	if !plan.OK {
		return apperr.New(apperr.CodeShiftInvalid, i18n.Tr(ctx, plan.Message), nil)
	}
	// cancel the scheduled one first: the partial unique index only covers rows that are not cancelled
	replaced, wasScheduled, err := cancelPending(ctx, tx, now, actor)
	if err != nil {
		return err
	}
	// a scheduled change of another admin that this user has not seen must not be thrown away silently
	if wasScheduled != (in.ExpectScheduledID != nil) || (wasScheduled && int64(replaced) != *in.ExpectScheduledID) {
		return stale(ctx, "Ada perubahan jadwal baru dari pengguna lain. Muat ulang lalu cek pratinjau lagi.")
	}
	id, err := insertVersion(ctx, tx, plan.Version, actor, now)
	if err != nil {
		return err
	}
	var replacedID *int32
	if wasScheduled {
		replacedID = &replaced
	}
	data, err := jsjson.Marshal(updateAudit{
		Version: plan.Version.Wire(), ReplacedID: replacedID,
		Transition: auditTransition{Code: plan.Transition.Code, Start: jsjson.ISO(plan.Transition.Start), End: jsjson.ISO(plan.Transition.End)},
	})
	if err != nil {
		return fmt.Errorf("shiftplan: audit data: %w", err)
	}
	return audit(ctx, tx, actor, auditUpdate, id, data)
}

// updateAudit is the data of the `shift_schedule_update` audit row, keys in the order of the old object literal.
type updateAudit struct {
	Version    shift.VersionWire `json:"version"`
	ReplacedID *int32            `json:"replacedId"`
	Transition auditTransition   `json:"transition"`
}

type auditTransition struct {
	Code  shift.Code `json:"code"`
	Start string     `json:"start"`
	End   string     `json:"end"`
}

// Cancel is cancelScheduled: cancels the change whose transition shift has not started.
func (s *Service) Cancel(ctx context.Context, actor string) (Overview, error) {
	now := siteclock.Now(ctx, s.rdb)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lock(ctx, tx); err != nil {
			return err
		}
		id, ok, err := cancelPending(ctx, tx, now, actor)
		if err != nil {
			return err
		}
		if !ok {
			schedule, err := sitectx.ShiftSchedule(ctx, tx)
			if err != nil {
				return err
			}
			if schedule.StatusAt(now).InTransition != nil {
				return apperr.New(apperr.CodeShiftTransitionStarted, i18n.Tr(ctx,
					"Shift transisi sudah mulai, perubahan tidak bisa dibatalkan lagi. Simpan jadwal baru kalau perlu."), nil)
			}
			return apperr.New(apperr.CodeShiftNothingScheduled, i18n.Tr(ctx,
				"Tidak ada perubahan jadwal yang terjadwal. Muat ulang halaman untuk melihat jadwal terbaru."), nil)
		}
		return audit(ctx, tx, actor, auditCancel, id, json.RawMessage(`{}`))
	})
	if err != nil {
		return Overview{}, err
	}
	if err := s.afterChange(ctx, now, actor); err != nil {
		return Overview{}, err
	}
	return s.Overview(ctx)
}

// notify runs one message after a save with the notifyTimeout; a failure is logged and does not fail the request.
func notify(ctx context.Context, what string, fn func(context.Context) error) {
	_, err := redisx.Race(ctx, notifyTimeout, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	if err != nil {
		slog.WarnContext(ctx, "jadwal shift tersimpan, "+what+" gagal", "err", err)
	}
}

// afterChange is afterChange: spreads the new schedule, in this order: the Redis version goes up, the JSON copy for the
// simulator, the worker through evt:ops, the simulator through cmd:sim, the browsers through site_changed, and this
// process reloads.
func (s *Service) afterChange(ctx context.Context, now time.Time, actor string) error {
	sched, err := sitectx.ShiftSchedule(ctx, s.pool)
	if err != nil {
		return err
	}
	s.site.InvalidateSchedule()
	notify(ctx, "naikkan versi", func(ctx context.Context) error {
		return s.rdb.Incr(ctx, realtime.KeyShiftScheduleVersion).Err()
	})
	notify(ctx, "tulis salinan", func(ctx context.Context) error {
		b, err := jsjson.Marshal(sched.Wire())
		if err != nil {
			return err
		}
		return s.rdb.Set(ctx, realtime.KeyShiftSchedule, b, 0).Err()
	})
	notify(ctx, "kirim ke worker", func(ctx context.Context) error {
		return realtime.PublishOps(ctx, s.rdb, realtime.OpsShiftScheduleChanged{
			OpsBase: realtime.OpsBase{TS: jsjson.ISO(now), Actor: actor, Type: opsShiftScheduleChanged},
		})
	})
	notify(ctx, "kirim ke simulator", func(ctx context.Context) error {
		return unitops.SendSim(ctx, s.rdb, struct {
			Cmd string `json:"cmd"`
		}{simShiftSchedule})
	})
	notify(ctx, "kirim event", func(ctx context.Context) error {
		return realtime.Publish(ctx, s.rdb, realtime.Event{
			Type: eventSiteChanged,
			Data: struct {
				Kind string `json:"kind"`
			}{siteKindShifts},
		}, "")
	})
	return nil
}

// Client is clientSchedule: the version in force now and the ones after it, as the browser reads them.
func (s *Service) Client(ctx context.Context) []shift.VersionWire {
	return sitestate.From(ctx).Calendar.Schedule.Trim(siteclock.Now(ctx, s.rdb)).Wire()
}
