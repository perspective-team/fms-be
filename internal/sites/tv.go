package sites

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/alert"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/site"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/siteconfig"
)

const (
	// hourlyTTL: the chart shows only hours that are over, so it need not be counted again at every load.
	hourlyTTL = time.Minute
	// freshFor is TV_FRESH_S: an alert this young comes first.
	freshFor   = 20 * time.Second
	wallAlerts = 3
)

var (
	// alertKeys are the menus that may read GET /api/alerts; hourlyKeys the ones that show production per hour.
	alertKeys  = []string{access.KeyAlerts, access.KeyLive, access.KeySafety, access.KeyMaintenance}
	hourlyKeys = []string{access.KeyOverview, access.KeyPerformance, access.KeyProduction, access.KeyReports}
)

type hourlyEntry struct {
	at    time.Time
	start time.Time
	value *TVHourlyDTO
}

// hourlyChart is hourly: the first material per hour of the shift, nil without a material.
func (s *Service) hourlyChart(ctx context.Context, row site.Row, loc *time.Location, k *shiftKPI, now time.Time) (*TVHourlyDTO, error) {
	s.mu.Lock()
	hit := s.hourly[row.ID]
	s.mu.Unlock()
	if hit.start.Equal(k.Start) && s.now().Sub(hit.at) < hourlyTTL {
		return hit.value, nil
	}
	var value *TVHourlyDTO
	slots := int(k.End.Sub(k.Start).Round(time.Hour) / time.Hour)
	if mats := k.materials(); len(mats) > 0 && slots > 0 {
		pool, _, err := s.open(ctx, row)
		if err != nil {
			return nil, err
		}
		rows, err := report.NewRepository(pool).ProductionHourly(ctx, k.Start, k.End, "")
		if err != nil {
			return nil, err
		}
		value = chart(mats[0], rows, loc, k.Start, slots, now)
	}
	s.mu.Lock()
	s.hourly[row.ID] = hourlyEntry{at: s.now(), start: k.Start, value: value}
	s.mu.Unlock()
	return value, nil
}

func chart(m kpiMaterial, rows []report.HourlyProductionRow, loc *time.Location, start time.Time, slots int, now time.Time) *TVHourlyDTO {
	per := []mining.SlotRow{}
	for _, r := range rows {
		if r.MaterialCode == m.code && !r.Hour.Before(start) {
			per = append(per, mining.SlotRow{ShiftStart: start, Slot: int(r.Hour.Sub(start) / time.Hour), Volume: r.Volume})
		}
	}
	d := &TVHourlyDTO{Label: m.Label, Unit: m.Unit, Plan: m.Target / jsjson.Num(slots), Hours: make([]TVHourDTO, slots)}
	labels := mining.HourSlotLabels(loc, start, slots)
	for i, v := range mining.PerHourSlots(per, []time.Time{start}, slots, now) {
		d.Hours[i] = TVHourDTO{Hour: labels[i][:2], Volume: (*jsjson.Num)(v)}
	}
	return d
}

// liveRead is what one read of the live part gives; the text of the clock follows the language of each caller.
type liveRead struct {
	kpi   *shiftKPI // nil: not written yet
	now   time.Time
	units [][]any
}

func (s *Service) readLive(ctx context.Context, row site.Row) (liveRead, error) {
	_, rdb, err := s.open(ctx, row)
	if err != nil {
		return liveRead{}, err
	}
	out := liveRead{now: siteclock.Now(ctx, rdb), units: [][]any{}}
	if out.kpi, err = readKPI(ctx, rdb); err != nil || out.kpi == nil {
		return out, err
	}
	b, err := rdb.Get(ctx, realtime.KeyLiveSnapshot).Bytes()
	if errors.Is(err, redis.Nil) {
		return out, nil
	}
	if err != nil {
		return liveRead{}, fmt.Errorf("sites: read %s: %w", realtime.KeyLiveSnapshot, err)
	}
	var units []struct {
		ID  string
		Lon jsjson.Num
		Lat jsjson.Num
		St  string
	}
	if err := json.Unmarshal(b, &units); err != nil {
		return liveRead{}, fmt.Errorf("sites: parse %s: %w", realtime.KeyLiveSnapshot, err)
	}
	for _, u := range units {
		out.units = append(out.units, []any{u.ID, u.Lon, u.Lat, u.St})
	}
	return out, nil
}

// card is readCard: nil when the live part cannot be read. The chart has its own time limit, so a slow database only
// costs the chart.
func (s *Service) card(ctx context.Context, row site.Row, withHourly bool) *TVLiveDTO {
	r, ok := bounded(ctx, &s.reads, row.ID, "tv-live", func(ctx context.Context) (liveRead, error) { return s.readLive(ctx, row) })
	if !ok || r.kpi == nil {
		return nil
	}
	cfg, err := siteconfig.Load(row.ID)
	if err != nil {
		return nil
	}
	loc, err := time.LoadLocation(cfg.Site.Timezone)
	if err != nil {
		return nil
	}
	d := &TVLiveDTO{
		Now: jsjson.Time(r.now), Clock: format.Time(i18n.LocaleFrom(ctx), loc, r.now), TZ: format.TZLabel(cfg.Site.Timezone),
		ShiftName: r.kpi.ShiftName, Units: r.units,
	}
	if length := r.kpi.End.Sub(r.kpi.Start); length > 0 {
		d.Progress = jsjson.Num(min(1, max(0, float64(r.now.Sub(r.kpi.Start))/float64(length))))
	}
	if withHourly {
		d.Hourly, _ = bounded(ctx, &s.reads, row.ID, "tv-hourly", func(ctx context.Context) (*TVHourlyDTO, error) {
			return s.hourlyChart(ctx, row, loc, r.kpi, r.now)
		})
	}
	return d
}

// alerts is readAlerts: nil when they cannot be read. A role sees only the alerts aimed at its base role.
func (s *Service) alerts(ctx context.Context, x auth.AccountSite) []TVAlertDTO {
	out, _ := bounded(ctx, &s.reads, x.ID, "tv-alerts:"+x.BaseRole, func(ctx context.Context) ([]TVAlertDTO, error) {
		pool, rdb, err := s.open(ctx, x.Row)
		if err != nil {
			return nil, err
		}
		return topAlerts(ctx, pool, x.BaseRole, siteclock.Now(ctx, rdb))
	})
	return out
}

func topAlerts(ctx context.Context, pool *pgxpool.Pool, role string, now time.Time) ([]TVAlertDTO, error) {
	rows, err := alert.TopOpen(ctx, pool, role, now.Add(-freshFor), wallAlerts)
	if err != nil {
		return nil, err
	}
	out := make([]TVAlertDTO, len(rows))
	for i, a := range rows {
		out[i] = TVAlertDTO{
			ID: a.ID, Severity: a.Severity, Title: a.Title, Location: a.LocationLabel,
			AgeS: int64(max(0, now.Sub(time.Time(a.CreatedAt))) / time.Second),
		}
	}
	return out, nil
}

// Wall is the Sites overview in the order of list. A part that cannot be read becomes null; the other parts and sites stay.
func (s *Service) Wall(ctx context.Context, list []auth.AccountSite) ([]TVSiteDTO, error) {
	roles, err := s.access.Get(ctx)
	if err != nil {
		return nil, err
	}
	return s.wall(ctx, roles, list), nil
}

func (s *Service) wall(ctx context.Context, roles access.Map, list []auth.AccountSite) []TVSiteDTO {
	out := make([]TVSiteDTO, len(list))
	var rows []SiteSummaryDTO
	var wg sync.WaitGroup
	wg.Go(func() { rows = s.overview(ctx, roles, list) })
	for i, x := range list {
		may := func(keys []string) bool {
			return slices.ContainsFunc(keys, func(k string) bool { return access.CanAccess(roles, x.RoleID, k) })
		}
		// a deleted role gets no positions, like the stream of the control room
		if _, ok := roles[x.RoleID]; ok {
			wg.Go(func() { out[i].Live = s.card(ctx, x.Row, may(hourlyKeys)) })
		}
		out[i].Alerts = []TVAlertDTO{}
		if may(alertKeys) {
			wg.Go(func() { out[i].Alerts = s.alerts(ctx, x) })
		}
	}
	wg.Wait()
	for i, row := range rows {
		out[i].SiteSummaryDTO = row
		if row.State != stateLive {
			out[i].Live = nil
		}
	}
	return out
}
