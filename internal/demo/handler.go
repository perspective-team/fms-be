package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/weather"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// Handler serves the demo routes.
type Handler struct{ svc *Service }

// NewHandler returns a Handler on the service.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// DemoScenariosOutput is `ok(scenarios())`: each scenario as in demo-scenarios.json (id, title, kind first).
type DemoScenariosOutput struct {
	Body struct {
		Data []any `json:"data" doc:"The demo scenarios of the site profile, as in demo-scenarios.json."`
	}
}

// Scenarios is GET /api/demo/scenarios: any logged-in user (demo.controller.ts guard).
func (h *Handler) Scenarios(ctx context.Context, _ *struct{}) (*DemoScenariosOutput, error) {
	list, err := h.svc.Scenarios(ctx)
	if err != nil {
		return nil, err
	}
	out := &DemoScenariosOutput{}
	out.Body.Data = list
	return out, nil
}

// scenarioIDSource is the RegExp.source of the old `z.string().regex(/^SCN-\d{2}$/)`.
const scenarioIDSource = `^SCN-\d{2}$`

var scenarioIDRe = regexp.MustCompile(scenarioIDSource)

// DemoRunRequest is POST /api/demo/scenarios/{id}/run.
type DemoRunRequest struct {
	ID string `path:"id" doc:"Scenario id, SCN- and two digits."`
}

// Resolve is the zod parse of the id, after the access check (a bare parse: no path in the message).
func (r *DemoRunRequest) Resolve(ctx huma.Context) []error {
	if !scenarioIDRe.MatchString(r.ID) {
		return zodx.Pattern(scenarioIDSource).At(ctx.Context(), "", "")
	}
	return nil
}

// DemoRunDTO is `{ id, started }`.
type DemoRunDTO struct {
	ID      string      `json:"id"`
	Started jsjson.Time `json:"started"`
}

// DemoRunOutput is `ok(run(...))`.
type DemoRunOutput struct {
	Body struct {
		Data DemoRunDTO `json:"data"`
	}
}

// Run is POST /api/demo/scenarios/{id}/run: access `dispatch`.
func (h *Handler) Run(ctx context.Context, in *DemoRunRequest) (*DemoRunOutput, error) {
	r, err := h.svc.Run(ctx, in.ID, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &DemoRunOutput{}
	out.Body.Data = DemoRunDTO{ID: r.ID, Started: jsjson.Time(r.Started)}
	return out, nil
}

// DemoSpeedRequest is POST /api/demo/speed: `z.object({ speed: z.number().min(0.25).max(60).optional(), paused:
// z.boolean().optional() })`, parsed by hand so the issues read like zod (first issue wins, speed before paused).
type DemoSpeedRequest struct {
	RawBody []byte
	in      SpeedInput
}

// Speed bounds of the old schema.
const (
	speedMin = 0.25
	speedMax = 60
)

// Resolve parses the body: 400 BAD_REQUEST for a body that is not JSON, else the first zod issue.
func (r *DemoSpeedRequest) Resolve(hctx huma.Context) []error {
	var errs []error
	r.in, errs = parseSpeed(hctx.Context(), r.RawBody)
	return errs
}

func parseSpeed(ctx context.Context, body []byte) (SpeedInput, []error) {
	var in SpeedInput
	// shortcut: a number past the float64 range (JS Infinity, which zod refuses as a number) is answered as a body that
	// is not JSON; no client sends one.
	dec := json.NewDecoder(bytes.NewReader(body))
	var v any
	if err := dec.Decode(&v); err != nil {
		return in, []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // text after the value
		return in, []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return in, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(ctx, zodx.Body, "")
	}
	if raw, given := m["speed"]; given {
		f, ok := raw.(float64)
		switch {
		case !ok:
			return in, zodx.InvalidType(zodx.TypeNumber, zodx.JSType(raw)).At(ctx, zodx.Body, "speed")
		case f < speedMin:
			return in, zodx.NumBound(zodx.TypeNumber, ">=", "0.25").At(ctx, zodx.Body, "speed")
		case f > speedMax:
			return in, zodx.NumBound(zodx.TypeNumber, "<=", "60").At(ctx, zodx.Body, "speed")
		}
		in.Speed = &f
	}
	if raw, given := m["paused"]; given {
		b, ok := raw.(bool)
		if !ok {
			return in, zodx.InvalidType("boolean", zodx.JSType(raw)).At(ctx, zodx.Body, "paused")
		}
		in.Paused = &b
	}
	return in, nil
}

// DemoSpeedDTO is the parsed body sent back (keys left out when not sent).
type DemoSpeedDTO struct {
	Speed  *jsjson.Num `json:"speed,omitempty"`
	Paused *bool       `json:"paused,omitempty"`
}

// DemoSpeedOutput is `ok(speed(b))`.
type DemoSpeedOutput struct {
	Body struct {
		Data DemoSpeedDTO `json:"data"`
	}
}

// Speed is POST /api/demo/speed: access `dispatch`.
func (h *Handler) Speed(ctx context.Context, in *DemoSpeedRequest) (*DemoSpeedOutput, error) {
	r, err := h.svc.Speed(ctx, in.in)
	if err != nil {
		return nil, err
	}
	out := &DemoSpeedOutput{}
	if r.Speed != nil {
		n := jsjson.Num(*r.Speed)
		out.Body.Data.Speed = &n
	}
	out.Body.Data.Paused = r.Paused
	return out, nil
}

// DemoWeatherDTO is `{ condition }`.
type DemoWeatherDTO struct {
	Condition string `json:"condition" enum:"cerah,berawan,hujan_ringan,hujan_lebat,kabut"`
}

// DemoWeatherOutput is `ok(weather(...))`.
type DemoWeatherOutput struct {
	Body struct {
		Data DemoWeatherDTO `json:"data"`
	}
}

// Weather is POST /api/demo/weather: access `dispatch`; the body is the one of POST /api/weather.
func (h *Handler) Weather(ctx context.Context, in *weather.SetInput) (*DemoWeatherOutput, error) {
	c := in.Body.Condition.(string) //nolint:forcetypeassert // weather.SetInput.Resolve checked it
	if err := h.svc.Weather(ctx, c, auth.UserFrom(ctx).UserID); err != nil {
		return nil, err
	}
	out := &DemoWeatherOutput{}
	out.Body.Data.Condition = c
	return out, nil
}

// DemoResetDTO is `{ reset: true, breakdowns }`.
type DemoResetDTO struct {
	Reset      bool `json:"reset"`
	Breakdowns int  `json:"breakdowns" doc:"Open breakdowns announced as resolved."`
}

// DemoResetOutput is `ok(reset(...))`.
type DemoResetOutput struct {
	Body struct {
		Data DemoResetDTO `json:"data"`
	}
}

// Reset is POST /api/demo/reset: access `dispatch`.
func (h *Handler) Reset(ctx context.Context, _ *struct{}) (*DemoResetOutput, error) {
	n, err := h.svc.Reset(ctx, auth.UserFrom(ctx).UserID)
	if err != nil {
		return nil, err
	}
	out := &DemoResetOutput{}
	out.Body.Data = DemoResetDTO{Reset: true, Breakdowns: n}
	return out, nil
}
