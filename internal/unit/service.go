package unit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/master"
	"github.com/perspective-team/fms-be/internal/platform/redisx"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/weather"
)

const (
	msPerHour       = 3_600_000
	expectedTimeout = 300 * time.Millisecond
)

var errNoSite = errors.New("unit: no site state in the context")

// calendarOf is the shift calendar of the request (the old process-wide schedule and site zone).
func calendarOf(ctx context.Context) (shift.Calendar, error) {
	cal := sitestate.From(ctx).Calendar
	if cal.Loc == nil {
		return cal, errNoSite
	}
	return cal, nil
}

// Access is what the role of the caller may see in the list columns (columnAccess of the controller): production and
// fuel are left out of the summary and the Excel without their keys.
type Access struct{ Production, Fuel bool }

// Service is M:units (units.service, unit-tabs.service, history.service, units-export). It reads the report
// repository, the master lists and the rain time like the old services did.
type Service struct {
	repo    *Repository
	reports *report.Repository
	masters *master.Service
	weather *weather.Service
	rdb     redis.Cmdable
}

// NewService returns a Service; rdb is the live snapshot the Excel reads.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, masters *master.Service, weatherSvc *weather.Service) *Service {
	return &Service{repo: NewRepository(pool), reports: report.NewRepository(pool), masters: masters, weather: weatherSvc, rdb: rdb}
}

func notFound(ctx context.Context, id string) *apperr.Error { return apperr.NotFound(ctx, "Unit "+id) }

// List is getUnits: every active unit with its model, fleet and default operators.
func (s *Service) List(ctx context.Context) ([]UnitRowDTO, error) {
	rows, err := s.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]UnitRowDTO, len(rows))
	for i, r := range rows {
		out[i] = UnitRowDTO{
			ID: r.ID, Cls: r.Cls, ModelID: r.ModelID, Brand: r.Brand, Model: r.Model, Icon: r.Icon, Year: r.Year, Role: r.Role,
			FleetID: r.FleetID, HasTablet: r.HasTablet, HasDashcam: r.HasDashcam, PayloadSource: r.PayloadSource,
			RatedPayloadT: numPtr(r.RatedPayloadT), CrewAID: r.CrewAID, CrewAName: r.CrewAName, CrewBID: r.CrewBID, CrewBName: r.CrewBName,
		}
	}
	return out, nil
}

// Stats is getUnitShiftStats: the stats of the running shift of one unit (the detail panel), 404 for an unknown unit.
func (s *Service) Stats(ctx context.Context, id string, now time.Time) (UnitStatsDTO, error) {
	found, err := s.repo.Exists(ctx, id)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	if !found {
		return UnitStatsDTO{}, notFound(ctx, id)
	}
	cal, err := calendarOf(ctx)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	sh := cal.At(now)
	stats, err := s.repo.ShiftStats(ctx, id, sh.ShiftDate, string(sh.Code), sh.Start, sh.End)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	hm, err := s.repo.LastHm(ctx, &id)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	login, err := s.repo.OpenLoginAt(ctx, id)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	bd, err := s.repo.LastBreakdownHm(ctx, id)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	live, err := s.live(ctx, id)
	if err != nil {
		return UnitStatsDTO{}, err
	}
	out := UnitStatsDTO{
		ShiftDate: sh.ShiftDate, ShiftCode: string(sh.Code), Ritase: stats.Ritase, Volume: num(stats.Volume),
		AvgCycleS: numPtr(stats.AvgCycleS), AvgQueueS: numPtr(stats.AvgQueueS), FuelUsedL: num(stats.FuelUsedL), Overspeed: stats.Overspeed,
		LoginAt: timeOf(login), ExpectedOperatorID: s.expectedOperator(ctx, id), Live: live,
	}
	if len(hm) > 0 {
		out.HmLast = ptr(num(hm[0].Hm))
	}
	if bd != nil {
		out.HmBreakdown, out.HmBreakdownAt, out.HmBreakdownEngineSeconds = ptr(num(bd.HM)), timeOf(&bd.ReportedAt), bd.EngineSeconds
	}
	return out, nil
}

// expectedOperator is the operator the control room picked, waiting for the login on the tablet; Redis trouble is nil.
func (s *Service) expectedOperator(ctx context.Context, id string) *string {
	op, err := redisx.Race(ctx, expectedTimeout, func(ctx context.Context) (string, error) {
		return s.rdb.Get(ctx, realtime.KeyTabletExpected(id)).Result()
	})
	if err != nil {
		return nil
	}
	return &op
}

// live is liveUnit: what the worker last said about the unit, nil when the unit has not sent anything.
func (s *Service) live(ctx context.Context, id string) (*UnitLiveNowDTO, error) {
	raw, err := s.rdb.Get(ctx, realtime.KeyLiveUnit(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil //nolint:nilnil // nil means no live data
	}
	if err != nil {
		return nil, fmt.Errorf("unit: live %s: %w", id, err)
	}
	var out UnitLiveNowDTO
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("unit: live %s: %w", id, err)
	}
	return &out, nil
}

func ptr[T any](v T) *T { return &v }

// timeOf is a nullable instant as the ISO time of the response.
func timeOf(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	return ptr(jsjson.Time(*t))
}

// Track is the body of trackController: the GPS points, markers and activity spans of the window [from, to), for the
// playback. An unknown unit has no points (no 404, like the old controller).
func (s *Service) Track(ctx context.Context, id string, from, to time.Time) (UnitTrackDTO, error) {
	points, err := s.repo.Track(ctx, id, from, to)
	if err != nil {
		return UnitTrackDTO{}, err
	}
	events, err := s.repo.TrackEvents(ctx, id, from, to)
	if err != nil {
		return UnitTrackDTO{}, err
	}
	activity, err := s.repo.TrackActivity(ctx, id, from, to)
	if err != nil {
		return UnitTrackDTO{}, err
	}
	out := UnitTrackDTO{
		UnitID: id, From: jsjson.Time(from), To: jsjson.Time(to),
		Points:   make([]UnitTrackPointDTO, len(points)),
		Events:   make([]UnitTrackEventDTO, len(events)),
		Activity: make([]UnitTrackSpanDTO, 0, len(activity)),
	}
	for i, p := range points {
		out.Points[i] = UnitTrackPointDTO{T: p.Ts.UnixMilli(), Lon: num(p.Lon), Lat: num(p.Lat), Spd: num(float64(p.SpeedKmh)), Hdg: p.HeadingDeg}
	}
	for i, e := range events {
		out.Events[i] = UnitTrackEventDTO{Ts: jsjson.Time(e.Ts), Kind: e.Kind, Label: e.Label}
	}
	for _, a := range activity {
		if a.B.UnixMilli() > a.A.UnixMilli() { // .filter((r) => r.b > r.a) on Dates
			out.Activity = append(out.Activity, UnitTrackSpanDTO{From: a.A.UnixMilli(), To: a.B.UnixMilli(), St: a.Status, Act: a.Activity, Rs: a.ReasonCode, RsName: a.ReasonName})
		}
	}
	return out, nil
}
