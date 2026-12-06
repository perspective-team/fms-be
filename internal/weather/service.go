package weather

import (
	"context"
	"slices"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsmath"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteclock"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/unitops"
)

// Conditions is WEATHER_CONDITIONS (S:domain-enums.ts). Read only.
var Conditions = []string{"cerah", "berawan", "hujan_ringan", "hujan_lebat", "kabut"}

// Names written to Redis and the default condition of an empty weather log.
const (
	opsWeatherChanged = "weather_changed"
	simWeather        = "weather"
	condClear         = "cerah"
)

// simWeatherCmd is `{cmd:'weather'}` of simCommandSchema (S:events.ts:155).
type simWeatherCmd struct {
	Cmd       string `json:"cmd"`
	Condition string `json:"condition"`
}

// Change is what setWeather returns: the condition and the site time it was recorded.
type Change struct {
	Condition string
	Since     time.Time
}

// Set is setWeather: the simulator is told first (cmd:sim, it makes the simulated operators stop in the rain), then the
// worker (evt:ops weather_changed), which closes the old weather_log row and opens the new one. The weather menu of the
// topbar, the Demo Panel and SCN-04 all come through here. condition must be one of Conditions (the ops event is
// refused otherwise, and nothing is sent to the simulator or the worker: the old sendSim parsed the command with zod
// first).
func (s *Service) Set(ctx context.Context, condition, actor string) (Change, error) {
	if !slices.Contains(Conditions, condition) {
		return Change{}, apperr.New(apperr.CodeValidation,
			i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", i18n.Tr(ctx, "cek isian")), nil)
	}
	at := siteclock.Now(ctx, s.rdb)
	if err := unitops.SendSim(ctx, s.rdb, simWeatherCmd{Cmd: simWeather, Condition: condition}); err != nil {
		return Change{}, err
	}
	ev := realtime.OpsWeatherChanged{
		OpsBase:   realtime.OpsBase{TS: jsjson.ISO(at), Actor: actor, Type: opsWeatherChanged},
		Condition: condition,
	}
	if err := unitops.PublishOps(ctx, s.rdb, ev); err != nil {
		return Change{}, err
	}
	return Change{Condition: condition, Since: at}, nil
}

// SetWeather is Set without the result, for the callers that only want the effect (Demo Panel, scenarios).
func (s *Service) SetWeather(ctx context.Context, condition, actor string) error {
	_, err := s.Set(ctx, condition, actor)
	return err
}

// RainSpan is one rain span of the shift in State.
type RainSpan struct {
	Condition string
	StartedAt time.Time
	EndedAt   *time.Time
}

// StateView is state(): the weather now and since when, the rain time of the running shift and its rain spans.
type StateView struct {
	Condition  string
	Since      *time.Time
	ShiftStart time.Time
	Now        time.Time
	RainS      float64
	Rains      []RainSpan
}

// State is state(). The shift is the one of the request's calendar (sitestate.Middleware).
func (s *Service) State(ctx context.Context) (StateView, error) {
	now := siteclock.Now(ctx, s.rdb)
	sh := sitestate.From(ctx).Calendar.At(now)
	list, err := spans(ctx, s.pool, sh.Start, now)
	if err != nil {
		return StateView{}, err
	}
	v := StateView{
		Condition: condClear, ShiftStart: sh.Start, Now: now,
		RainS: jsmath.Round(mining.RainSeconds(list, sh.Start, now)), Rains: []RainSpan{},
	}
	for i := len(list) - 1; i >= 0; i-- { // findLast
		if list[i].EndedAt == nil {
			v.Condition, v.Since = list[i].Condition, &list[i].StartedAt
			break
		}
	}
	for _, sp := range list {
		if mining.IsRain(sp.Condition) {
			v.Rains = append(v.Rains, RainSpan{Condition: sp.Condition, StartedAt: sp.StartedAt, EndedAt: sp.EndedAt})
		}
	}
	return v, nil
}
