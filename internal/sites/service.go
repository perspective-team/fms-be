package sites

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/kpi"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/site"
)

const (
	// staleAfterS is SITE_STALE_S: a last telemetry older than this means the data stopped.
	staleAfterS = 120
	// maxMaterials is KPI_MATERIAL_MAX.
	maxMaterials = 3
)

// States of a site card.
const (
	stateLive        = "live"
	stateStale       = "stale"
	stateEmpty       = "empty"
	stateUnavailable = "unavailable"
)

// Open gives the database (site account) and the Redis number of one site. It must not dial.
type Open func(ctx context.Context, row site.Row) (*pgxpool.Pool, *redis.Client, error)

// Service reads the figures of many sites side by side (M:sites/sites.service.ts, tv.service.ts). A site that does not
// answer costs only its own card. Safe for concurrent use.
type Service struct {
	access *auth.AccessCache
	open   Open
	reads  reads
	now    func() time.Time

	mu     sync.Mutex
	hourly map[string]hourlyEntry
}

// NewService returns a Service.
func NewService(roles *auth.AccessCache, open Open) *Service {
	return &Service{
		access: roles, open: open, now: time.Now, reads: reads{open: map[string]*read{}}, hourly: map[string]hourlyEntry{},
	}
}

// shiftKPI is the part of KpiShift the cards show.
type shiftKPI struct {
	Start      time.Time                 `json:"start"`
	End        time.Time                 `json:"end"`
	ShiftName  string                    `json:"shiftName"`
	Production map[string]kpi.Production `json:"production"`
	Units      kpi.UnitCounts            `json:"units"`
	OpenAlerts int                       `json:"openAlerts"`
}

type kpiMaterial struct {
	code string
	kpi.Production
}

// materials is pickKpiMaterials: active and with a target or production, by sort then code, at most three.
func (k shiftKPI) materials() []kpiMaterial {
	out := []kpiMaterial{}
	for code, p := range k.Production {
		if p.Active && (p.Target > 0 || p.Actual > 0) {
			out = append(out, kpiMaterial{code, p})
		}
	}
	slices.SortFunc(out, func(a, b kpiMaterial) int {
		return cmp.Or(cmp.Compare(a.Sort, b.Sort), strings.Compare(a.code, b.code))
	})
	return out[:min(len(out), maxMaterials)]
}

// lastTelemetry is lastTelemetryMs: the server time (ms) of the last telemetry the worker took, 0 when there was none. Not
// KpiShift.updatedAt: that is the simulation clock, and the KPI is written even when telemetry stops.
func lastTelemetry(ctx context.Context, rdb redis.Cmdable) (int64, error) {
	groups, err := rdb.XInfoGroups(ctx, realtime.StreamTelemetryRaw).Result()
	if err != nil {
		if strings.Contains(err.Error(), "no such key") {
			return 0, nil
		}
		return 0, fmt.Errorf("sites: telemetry group: %w", err)
	}
	for _, g := range groups {
		if g.Name == realtime.GroupWorker {
			ms, _, _ := strings.Cut(g.LastDeliveredID, "-")
			n, err := strconv.ParseInt(ms, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("sites: last delivered id: %w", err)
			}
			return n, nil
		}
	}
	return 0, nil
}

// readKPI is the KPI of the running shift, nil when it is not written yet.
func readKPI(ctx context.Context, rdb redis.Cmdable) (*shiftKPI, error) {
	b, err := rdb.Get(ctx, realtime.KeyLiveKpiShift).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("sites: read %s: %w", realtime.KeyLiveKpiShift, err)
	}
	k := &shiftKPI{}
	if err := json.Unmarshal(b, k); err != nil {
		return nil, fmt.Errorf("sites: parse %s: %w", realtime.KeyLiveKpiShift, err)
	}
	return k, nil
}

func noFigures(state string) SiteSummaryDTO {
	return SiteSummaryDTO{State: state, Production: []SiteProductionDTO{}}
}

// figures is the card of one site without its name and link.
func (s *Service) figures(ctx context.Context, row site.Row) (SiteSummaryDTO, error) {
	_, rdb, err := s.open(ctx, row)
	if err != nil {
		return SiteSummaryDTO{}, err
	}
	last, err := lastTelemetry(ctx, rdb)
	if err != nil {
		return SiteSummaryDTO{}, err
	}
	if last == 0 {
		return noFigures(stateEmpty), nil
	}
	age := max(0, s.now().UnixMilli()-last) / int64(time.Second/time.Millisecond)
	if age > staleAfterS {
		out := noFigures(stateStale)
		out.AgeS = &age
		return out, nil
	}
	k, err := readKPI(ctx, rdb)
	if err != nil {
		return SiteSummaryDTO{}, err
	}
	if k == nil {
		out := noFigures(stateEmpty)
		out.AgeS = &age
		return out, nil
	}
	units := SiteUnitCountsDTO(k.Units)
	out := noFigures(stateLive)
	out.AgeS, out.Units, out.OpenAlerts = &age, &units, &k.OpenAlerts
	for _, m := range k.materials() {
		out.Production = append(out.Production, SiteProductionDTO{Label: m.Label, Unit: m.Unit, Actual: m.Actual, Target: m.Target})
	}
	return out, nil
}

// Overview is one card per site in the order of list. A site that cannot be read becomes unavailable.
func (s *Service) Overview(ctx context.Context, list []auth.AccountSite) ([]SiteSummaryDTO, error) {
	roles, err := s.access.Get(ctx)
	if err != nil {
		return nil, err
	}
	return s.overview(ctx, roles, list), nil
}

func (s *Service) overview(ctx context.Context, roles access.Map, list []auth.AccountSite) []SiteSummaryDTO {
	out := make([]SiteSummaryDTO, len(list))
	var wg sync.WaitGroup
	for i, x := range list {
		wg.Go(func() {
			d, ok := bounded(ctx, &s.reads, x.ID, "overview", func(ctx context.Context) (SiteSummaryDTO, error) {
				return s.figures(ctx, x.Row)
			})
			if !ok {
				d = noFigures(stateUnavailable)
			}
			d.ID, d.Name = x.ID, x.Name
			if home, ok := access.HomeFor(roles, x.RoleID); ok {
				href := site.WithSite(x.ID, home)
				d.Href = &href
			}
			out[i] = d
		})
	}
	wg.Wait()
	return out
}
