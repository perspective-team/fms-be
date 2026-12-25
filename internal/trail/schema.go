package trail

import (
	"math"
	"net/url"
	"regexp"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

const (
	locHours     = "query.hours" // zod path of the field
	msgFleetID   = "Fleet tidak valid"
	msgTrailSpan = "Jendela jejak harus 1, 8, 24, 72, atau 168 jam"
)

// windows are the windows the page offers, in hours (TRAIL_HOURS): 1, 8, 24 hours, 3 days, 7 days.
var windows = []float64{1, 8, 24, 72, 168}

func queryOf(ctx huma.Context) url.Values {
	u := ctx.URL()
	return u.Query()
}

// fleetIDRe is the pattern of fleetIdSchema (M:dispatch/dispatch.schema.ts).
var fleetIDRe = regexp.MustCompile(`^F\d{1,3}$`)

// Input is GET /api/site/trail?hours=1|8|24|72|168&fleetId=F1.
type Input struct {
	Hours   string `query:"hours" doc:"Window in hours back from the site clock: 1, 8, 24, 72 or 168 (required)."`
	FleetID string `query:"fleetId" doc:"Only the haulers of this fleet, for example F1. Empty means all."`
	hours   int
	fleetID *string
}

// Resolve is `trailQuerySchema.parse({ hours: q.get('hours') ?? undefined, fleetId: q.get('fleetId') || undefined })`:
// `hours` is z.coerce.number() refined to 1, 8, 24, 72 or 168, then the fleet; the first problem is reported, with the field as
// the path. A missing hours is Number(undefined), NaN. The first value of a repeated key counts (searchParams.get).
func (in *Input) Resolve(ctx huma.Context) []error {
	v := queryOf(ctx)
	n := math.NaN() // Number(undefined)
	if v.Has("hours") {
		n = jsstr.ToNumber(v.Get("hours"))
	}
	switch {
	case math.IsNaN(n):
		return []error{&huma.ErrorDetail{Location: locHours, Message: "invalid number", Value: "not a number"}} // httpx: expected number, received NaN
	case math.IsInf(n, 0):
		return []error{&huma.ErrorDetail{Location: locHours, Message: "expected number", Value: float64(0)}} // httpx: received number
	case !slices.Contains(windows, n):
		msg := i18n.Tr(ctx.Context(), msgTrailSpan)
		// the old zodMessage re-renders a refine whose text is not in the dictionary with zod's English locale
		if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN && msg == msgTrailSpan {
			msg = "Invalid input"
		}
		return []error{&huma.ErrorDetail{Location: locHours, Message: msg}}
	}
	in.hours = int(n)
	if f := v.Get("fleetId"); f != "" {
		if !fleetIDRe.MatchString(f) {
			return []error{&huma.ErrorDetail{Location: "query.fleetId", Message: i18n.Tr(ctx.Context(), msgFleetID)}}
		}
		in.fleetID = &f
	}
	return nil
}
