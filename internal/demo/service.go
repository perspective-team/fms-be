// Package demo is the Demo Panel of the control room (M:demo/*): the scenario list, running a scenario, the simulator
// speed, the weather and the reset to the seeded state. The routes answer 404 when DEMO_PANEL_ENABLED is false.
package demo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/chat"
	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/road"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
	"github.com/perspective-team/fms-be/internal/weather"
)

// simScenarios run in the simulator (a physical event on a unit): SIM_SCENARIOS of the old service.
var simScenarios = []string{"SCN-01", "SCN-02", "SCN-03", "SCN-07", "SCN-10"}

// Names and fixed values of the old service.
const (
	blastZone       = "GF-RZ-BLAST"
	rainSeconds     = 180
	blastSeconds    = 240
	blastNoticeMins = 15
	offlineSeconds  = 90
	resetTxTimeout  = 30 * time.Second
	condRain        = "hujan_lebat"
	condClear       = "cerah"
	targetAll       = "all"
	sourceDispatch  = "dispatcher"
	statusStandby   = "standby"
	statusOperating = "operating"
	reasonBlast     = "S08"

	opsGeofenceChanged    = "geofence_changed"
	opsStatusSet          = "status_set"
	opsSuggestionEvaluate = "suggestion_evaluate"
	opsBreakdownUpdated   = "breakdown_updated"
	opsRoadChanged        = "road_changed"
	opsDemoReset          = "demo_reset"

	uiZone         = "zone"
	uiOrderUpdated = "order_updated"
	kindRoad       = "road"
	kindFleets     = "fleets"
	kindGeofence   = "geofence"
	kindReset      = "reset"
	zoneEnter      = "enter"
	zoneExit       = "exit"
	statusResolved = "resolved"

	simRunScenario = "run_scenario"
	simOffline     = "offline"
	simSetStatus   = "set_status"
	simPause       = "pause"
	simResume      = "resume"
	simSetSpeed    = "set_speed"
	simReset       = "reset"
)

// The cmd:sim commands (simCommandSchema, S:events.ts:113), fields in schema order.
type (
	simCmd struct {
		Cmd string `json:"cmd"`
	}
	simScenarioCmd struct {
		Cmd        string `json:"cmd"`
		ScenarioID string `json:"scenarioId"`
	}
	simOfflineCmd struct {
		Cmd     string `json:"cmd"`
		UnitID  string `json:"unitId"`
		Seconds int    `json:"seconds"`
	}
	simStatusCmd struct {
		Cmd        string  `json:"cmd"`
		UnitID     string  `json:"unitId"`
		Status     string  `json:"status"`
		ReasonCode *string `json:"reasonCode"`
	}
	simSpeedCmd struct {
		Cmd   string     `json:"cmd"`
		Speed jsjson.Num `json:"speed"`
	}
)

// zoneData is `data` of the zone UI event of setGeofence.
type zoneData struct {
	UnitID     string `json:"unitId"`
	GeofenceID string `json:"geofenceId"`
	Kind       string `json:"kind"`
	TS         string `json:"ts"`
}

type kindData struct {
	Kind string `json:"kind"`
}

// Service is the demo service.
type Service struct {
	pool     *pgxpool.Pool
	rdb      redis.Cmdable
	dispatch *dispatch.APIService
	chat     *chat.Service
	weather  *weather.Service
	roads    *road.GraphCache
	// after runs f after d, like setTimeout (tests replace it).
	after func(d time.Duration, f func())
}

// NewService returns the service.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable, d *dispatch.APIService, c *chat.Service, w *weather.Service,
	roads *road.GraphCache,
) *Service {
	return &Service{
		pool: pool, rdb: rdb, dispatch: d, chat: c, weather: w, roads: roads,
		after: func(d time.Duration, f func()) { time.AfterFunc(d, f) },
	}
}

func profile(ctx context.Context) string { return profileOf(sitestate.From(ctx).Profile) }

// Scenarios is scenarios(): the scenarios of the profile's file, as the old route sent them.
func (s *Service) Scenarios(ctx context.Context) ([]any, error) {
	f, err := loadScenarios(profile(ctx))
	if err != nil {
		return nil, err
	}
	return f.list, nil
}

// simSpeed is HGET sim:clock speed as a positive number, else 1.
func (s *Service) simSpeed(ctx context.Context) (float64, error) {
	v, err := s.rdb.HGet(ctx, realtime.KeySimClock, "speed").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return 0, err
	}
	n := jsstr.ToNumber(v) // Number(null) is 0 too
	if errors.Is(err, redis.Nil) || math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 {
		return 1, nil
	}
	return n, nil
}

// later is the old later(seconds, fn): fn runs after `seconds` of site time (follows the simulation speed), on a context
// that outlives the request; a failure is only logged.
func (s *Service) later(ctx context.Context, seconds float64, fn func(context.Context) error) error {
	speed, err := s.simSpeed(ctx)
	if err != nil {
		return err
	}
	bg := context.WithoutCancel(ctx)
	s.after(time.Duration(seconds*float64(time.Second)/speed), func() {
		if err := fn(bg); err != nil {
			slog.ErrorContext(bg, "langkah skenario gagal", "err", err)
		}
	})
	return nil
}

func (s *Service) broadcast(ctx context.Context, code string, vars map[string]string, actor string) error {
	text, err := quick(profile(ctx), code, vars)
	if err != nil {
		return err
	}
	in := chat.BroadcastInput{TargetID: targetAll}
	in.Body, in.QuickCode = text, &code
	_, err = s.chat.Broadcast(ctx, in, actor)
	return err
}

// setGeofence switches a zone on or off and tells the worker and the map. The zone event carries the wall clock
// (`new Date()` in the old code), the ops event the site time.
func (s *Service) setGeofence(ctx context.Context, id string, active bool, actor string) error {
	if err := setGeofenceActive(ctx, s.pool, id, active); err != nil {
		return err
	}
	err := unitops.PublishOps(ctx, s.rdb, realtime.OpsGeofenceChanged{
		OpsBase: realtime.OpsBase{TS: jsjson.ISO(siteclock.Now(ctx, s.rdb)), Actor: actor, Type: opsGeofenceChanged}, GeofenceID: id,
	})
	if err != nil {
		return err
	}
	kind := zoneExit
	if active {
		kind = zoneEnter
	}
	return realtime.Publish(ctx, s.rdb, realtime.Event{
		Type: uiZone, Data: zoneData{GeofenceID: id, Kind: kind, TS: jsjson.ISO(time.Now())},
	}, "")
}

func (s *Service) setStatus(ctx context.Context, units []string, at time.Time, status string, reason *string, actor string) error {
	for _, u := range units {
		err := unitops.PublishOps(ctx, s.rdb, realtime.OpsStatusSet{
			OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsStatusSet},
			UnitID:  u, Status: status, ReasonCode: reason, Source: sourceDispatch,
		})
		if err != nil {
			return err
		}
		if err := unitops.SendSim(ctx, s.rdb, simStatusCmd{Cmd: simSetStatus, UnitID: u, Status: status, ReasonCode: reason}); err != nil {
			return err
		}
	}
	return nil
}

// RunResult is `{ id, started }` of run().
type RunResult struct {
	ID      string
	Started time.Time
}

// Run is run(id, actor): a simulator scenario goes to the simulator; the others run here through the same paths as the
// real actions (broadcast, weather, fleet switch, zone, status). Later steps run on a timer that follows the simulation
// speed.
func (s *Service) Run(ctx context.Context, id, actor string) (RunResult, error) {
	f, err := loadScenarios(profile(ctx))
	if err != nil {
		return RunResult{}, err
	}
	if !slices.Contains(f.ids, id) {
		return RunResult{}, apperr.NotFound(ctx, i18n.Tr(ctx, "Skenario"))
	}
	at := siteclock.Now(ctx, s.rdb)
	res := RunResult{ID: id, Started: at}
	if slices.Contains(simScenarios, id) {
		return res, unitops.SendSim(ctx, s.rdb, simScenarioCmd{Cmd: simRunScenario, ScenarioID: id})
	}
	switch id {
	case "SCN-04":
		err = s.rain(ctx, actor)
	case "SCN-05":
		err = unitops.PublishOps(ctx, s.rdb, realtime.OpsSuggestionEvaluate{
			OpsBase: realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsSuggestionEvaluate},
		})
	case "SCN-06":
		_, err = s.dispatch.SetFleet(ctx, "F5", true, actor, []string{"DT-305", "DT-306"})
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.GetStatus() == 409 {
			err = apperr.Conflict(i18n.Tr(ctx, "EX-05 sudah aktif. Reset demo dulu untuk mengulang."))
		}
	case "SCN-08":
		err = unitops.SendSim(ctx, s.rdb, simOfflineCmd{Cmd: simOffline, UnitID: "DT-302", Seconds: offlineSeconds})
	case "SCN-09":
		err = s.blast(ctx, at, actor)
	default:
		err = apperr.BadRequest(i18n.Tr(ctx, "Skenario ini belum bisa dijalankan dari panel."))
	}
	if err != nil {
		return RunResult{}, err
	}
	return res, nil
}

// rain is SCN-04: broadcast, heavy rain (the simulated operators stand by S01), clear again after 3 minutes.
func (s *Service) rain(ctx context.Context, actor string) error {
	if err := s.broadcast(ctx, "BC01", nil, actor); err != nil {
		return err
	}
	if err := s.weather.SetWeather(ctx, condRain, actor); err != nil {
		return err
	}
	return s.later(ctx, rainSeconds, func(ctx context.Context) error {
		if err := s.weather.SetWeather(ctx, condClear, actor); err != nil {
			return err
		}
		return s.broadcast(ctx, "BC06", nil, actor)
	})
}

// blast is SCN-09: blasting zone on, broadcast, the units of Pit Utara stand by S08 for 240 seconds.
func (s *Service) blast(ctx context.Context, at time.Time, actor string) error {
	jam := format.Time(i18n.LocaleFrom(ctx), sitestate.DisplayLocation(ctx, nil), at.Add(blastNoticeMins*time.Minute))
	if err := s.setGeofence(ctx, blastZone, true, actor); err != nil {
		return err
	}
	if err := s.broadcast(ctx, "BC03", map[string]string{"jam": jam}, actor); err != nil {
		return err
	}
	units, err := blastUnits(ctx, s.pool)
	if err != nil {
		return err
	}
	reason := reasonBlast
	if err := s.setStatus(ctx, units, at, statusStandby, &reason, actor); err != nil {
		return err
	}
	return s.later(ctx, blastSeconds, func(ctx context.Context) error {
		t2 := siteclock.Now(ctx, s.rdb)
		if err := s.setGeofence(ctx, blastZone, false, actor); err != nil {
			return err
		}
		if err := s.setStatus(ctx, units, t2, statusOperating, nil, actor); err != nil {
			return err
		}
		return s.broadcast(ctx, "BC06", nil, actor)
	})
}

// SpeedInput is the speed body after its zod parse; nil fields were not sent.
type SpeedInput struct {
	Speed  *float64
	Paused *bool
}

// Speed is speed(input): pause or resume, then the speed; the input is the answer.
func (s *Service) Speed(ctx context.Context, in SpeedInput) (SpeedInput, error) {
	switch {
	case in.Paused != nil && *in.Paused:
		if err := unitops.SendSim(ctx, s.rdb, simCmd{Cmd: simPause}); err != nil {
			return in, err
		}
	case in.Paused != nil:
		if err := unitops.SendSim(ctx, s.rdb, simCmd{Cmd: simResume}); err != nil {
			return in, err
		}
	}
	if in.Speed != nil && *in.Speed != 0 { // `if (input.speed)`
		if err := unitops.SendSim(ctx, s.rdb, simSpeedCmd{Cmd: simSetSpeed, Speed: jsjson.Num(*in.Speed)}); err != nil {
			return in, err
		}
	}
	return in, nil
}

// Weather is weather(condition, actor).
func (s *Service) Weather(ctx context.Context, condition, actor string) error {
	return s.weather.SetWeather(ctx, condition, actor)
}

// Reset is reset(actor): initial fleet assignments, F1 to F5 as seeded (F5 off), the blasting zone off, open alerts,
// suggestions and orders closed, site roads open again. Unit positions go on from where they are. It returns how many
// breakdowns were open (they are only announced resolved; the worker closes them).
func (s *Service) Reset(ctx context.Context, actor string) (int, error) {
	at := siteclock.Now(ctx, s.rdb)
	seed, err := loadSeed(profile(ctx))
	if err != nil {
		return 0, err
	}
	openBd, err := openBreakdowns(ctx, s.pool)
	if err != nil {
		return 0, err
	}
	var reopened []string
	var cancelled []openOrder
	txCtx, cancel := context.WithTimeout(ctx, resetTxTimeout)
	defer cancel()
	err = pgx.BeginFunc(txCtx, s.pool, func(tx pgx.Tx) error {
		// orders first, then assignments: the lock order of the worker and of Cari pengganti
		if cancelled, err = cancelOpenOrders(txCtx, tx); err != nil {
			return err
		}
		if err := resetAssignments(txCtx, tx, seed.initial, at, actor); err != nil {
			return err
		}
		// site roads closed in the Site Editor open again (the seed routes run there), then the edge lists of the
		// seed routes are joined again through the pieces of split segments
		if reopened, err = reopenSiteRoads(txCtx, tx); err != nil {
			return err
		}
		g, err := road.BuildGraph(txCtx, tx)
		if err != nil {
			return err
		}
		if err := restoreSeedFleets(txCtx, tx, seed, repairRoutes(g, seed.routes), nil, at, road.RebuildRouteGeom); err != nil {
			return err
		}
		return closeOpenWork(txCtx, tx, at, actor)
	})
	if err != nil {
		return 0, fmt.Errorf("demo: reset: %w", err)
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.announceCancelled(ctx, cancelled, at, actor); err != nil {
		return 0, err
	}
	return len(openBd), s.announceReset(ctx, seed.units, openBd, reopened, at, actor)
}

func (s *Service) announceCancelled(ctx context.Context, orders []openOrder, at time.Time, actor string) error {
	for _, o := range orders {
		if err := dispatch.AnnounceCancelled(ctx, s.rdb, o.ID, o.UnitID, actor, at); err != nil {
			return err
		}
	}
	return nil
}

// resetSimulator starts the simulator again. The operators the control room picked but who did not log in yet are
// forgotten first. The simulator throws away the orders made while the reset ran, so those are cancelled too: after
// `reset` is sent, when everything it can have dropped is saved.
func (s *Service) resetSimulator(ctx context.Context, units []string, at time.Time, actor string) error {
	keys := make([]string, len(units))
	for i, u := range units {
		keys[i] = realtime.KeyTabletExpected(u)
	}
	if len(keys) > 0 {
		if err := s.rdb.Del(ctx, keys...).Err(); err != nil {
			slog.WarnContext(ctx, "demo: operator pilihan tidak terhapus", "err", err)
		}
	}
	if err := unitops.SendSim(ctx, s.rdb, simCmd{Cmd: simReset}); err != nil {
		return err
	}
	late, err := cancelOpenOrders(ctx, s.pool)
	if err != nil {
		return err
	}
	return s.announceCancelled(ctx, late, at, actor)
}

// repairRoutes reconnects the edges of each fleet route of the file on the current graph (a route that cannot be
// repaired stays as in the file).
func repairRoutes(g *geo.RoadGraph, routes []seedRoute) []seedRoute {
	out := make([]seedRoute, len(routes))
	for i, r := range routes {
		out[i] = r
		if r.Fleet == nil {
			continue
		}
		if edges, ok := geo.RepairEdgeRefs(g, r.Edges, r.FromNode, r.ToNode); ok {
			out[i].Edges, out[i].Nodes = edges, g.NodeSequence(edges, r.FromNode)
		}
	}
	return out
}

// announceReset are the publishes after the commit, in the old order.
func (s *Service) announceReset(ctx context.Context, units []string, openBd []openBreakdown, reopened []string, at time.Time, actor string) error {
	base := func(typ string) realtime.OpsBase {
		return realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: typ}
	}
	for _, b := range openBd {
		id := b.ID
		err := unitops.PublishOps(ctx, s.rdb, realtime.OpsBreakdownUpdated{
			OpsBase: base(opsBreakdownUpdated), UnitID: b.UnitID, BreakdownID: &id, Status: statusResolved,
		})
		if err != nil {
			return err
		}
	}
	if len(reopened) > 0 {
		s.roads.Reset()
		if err := unitops.PublishOps(ctx, s.rdb, realtime.OpsRoadChanged{OpsBase: base(opsRoadChanged), SegmentIDs: reopened}); err != nil {
			return err
		}
		if err := s.ui(ctx, realtime.EventSiteChanged, kindData{Kind: kindRoad}); err != nil {
			return err
		}
	}
	if err := s.weather.SetWeather(ctx, condClear, actor); err != nil {
		return err
	}
	if err := s.resetSimulator(ctx, units, at, actor); err != nil {
		return err
	}
	if err := unitops.PublishOps(ctx, s.rdb, realtime.OpsDemoReset{OpsBase: base(opsDemoReset)}); err != nil {
		return err
	}
	for _, ev := range []struct {
		typ  string
		kind string
	}{{uiOrderUpdated, kindReset}, {realtime.EventSiteChanged, kindFleets}, {realtime.EventSiteChanged, kindGeofence}} {
		if err := s.ui(ctx, ev.typ, kindData{Kind: ev.kind}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ui(ctx context.Context, typ string, data any) error {
	return realtime.Publish(ctx, s.rdb, realtime.Event{Type: typ, Data: data}, "")
}
