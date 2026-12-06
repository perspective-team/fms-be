package weather

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// Handler serves the weather routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// WeatherStateDTO is `data` of GET /api/weather (weather.service.ts state), keys in the order of the TS object literal.
type WeatherStateDTO struct {
	Condition  string               `json:"condition" enum:"cerah,berawan,hujan_ringan,hujan_lebat,kabut"`
	Since      *jsjson.Time         `json:"since" doc:"Start of the weather record that is still open, null without one."`
	ShiftStart jsjson.Time          `json:"shiftStart"`
	Now        jsjson.Time          `json:"now"`
	RainS      jsjson.Num           `json:"rainS" doc:"Rain seconds of the running shift, rounded."`
	Rains      []WeatherRainSpanDTO `json:"rains" doc:"The rain records that touch the running shift, in time order."`
}

// WeatherRainSpanDTO is one `rains` entry.
type WeatherRainSpanDTO struct {
	Condition string       `json:"condition"`
	StartedAt jsjson.Time  `json:"startedAt"`
	EndedAt   *jsjson.Time `json:"endedAt"`
}

// WeatherStateOutput is `ok(state())`.
type WeatherStateOutput struct {
	Body struct {
		Data WeatherStateDTO `json:"data"`
	}
}

func timePtr(t *time.Time) *jsjson.Time {
	if t == nil {
		return nil
	}
	v := jsjson.Time(*t)
	return &v
}

// State is GET /api/weather: every control room user may see it (the route middleware only needs a session).
func (h *Handler) State(ctx context.Context, _ *struct{}) (*WeatherStateOutput, error) {
	v, err := h.svc.State(ctx)
	if err != nil {
		return nil, err
	}
	out := &WeatherStateOutput{}
	d := WeatherStateDTO{
		Condition: v.Condition, Since: timePtr(v.Since), ShiftStart: jsjson.Time(v.ShiftStart), Now: jsjson.Time(v.Now),
		RainS: jsjson.Num(v.RainS), Rains: make([]WeatherRainSpanDTO, len(v.Rains)),
	}
	for i, r := range v.Rains {
		d.Rains[i] = WeatherRainSpanDTO{Condition: r.Condition, StartedAt: jsjson.Time(r.StartedAt), EndedAt: timePtr(r.EndedAt)}
	}
	out.Body.Data = d
	return out, nil
}

// WeatherSetBody is `z.object({ condition: z.enum(WEATHER_CONDITIONS) })`. The value is any JSON value that Resolve checks,
// because zod's enum says "invalid option" also for a wrong type (Huma would say "expected string").
type WeatherSetBody struct {
	Condition any `json:"condition,omitempty" doc:"Required. One of cerah, berawan, hujan_ringan, hujan_lebat, kabut."`
}

// SetInput is POST /api/weather.
type SetInput struct{ Body WeatherSetBody }

// Resolve reports a missing or unknown condition like the zod enum.
func (in *SetInput) Resolve(_ huma.Context) []error {
	if c, ok := in.Body.Condition.(string); !ok || !slices.Contains(Conditions, c) {
		// Value "" (a string) makes httpx quote the options, as zod does for a string input
		return []error{&huma.ErrorDetail{
			Location: "body.condition", Message: `expected value to be one of "` + strings.Join(Conditions, ", ") + `"`, Value: "",
		}}
	}
	return nil
}

// WeatherSetDTO is `{ condition, since }` of setWeather.
type WeatherSetDTO struct {
	Condition string      `json:"condition" enum:"cerah,berawan,hujan_ringan,hujan_lebat,kabut"`
	Since     jsjson.Time `json:"since" doc:"The site time the weather was recorded."`
}

// WeatherSetOutput is `ok(setWeather(...))`.
type WeatherSetOutput struct {
	Body struct {
		Data WeatherSetDTO `json:"data"`
	}
}

// Set is POST /api/weather: the dispatcher records rain or clear (access key dispatch, checked by the route middleware).
func (h *Handler) Set(ctx context.Context, in *SetInput) (*WeatherSetOutput, error) {
	c, err := h.svc.Set(ctx, in.Body.Condition.(string), auth.UserFrom(ctx).UserID) //nolint:forcetypeassert // Resolve checked it
	if err != nil {
		return nil, err
	}
	out := &WeatherSetOutput{}
	out.Body.Data = WeatherSetDTO{Condition: c.Condition, Since: jsjson.Time(c.Since)}
	return out, nil
}
