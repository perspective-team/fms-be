package alert

// Request parsing of the control room alert routes. The old backend parsed the query with zod (listAlertsQuery over
// `Object.fromEntries(searchParams)`: a repeated key counts once and the last value wins, an empty value is a value) and
// the id with `z.coerce.number().int().positive()`, and showed the first issue as "Data yang dikirim tidak valid (path):
// text." (M:alerts/alerts.schema.ts, A:server/http.ts). Huma's tags cannot give zod's order or texts, so the query is read
// from the URL here and every check runs in zod's order (internal/zodx).

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/access"
	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// Limits and defaults of listAlertsQuery and alertActionSchema.
const (
	maxHours     = 24 * 31
	defaultLimit = 200
	maxLimit     = 500
	maxNote      = 500
	maxAssignee  = 80
	// maxActionBody is how much of an action body is read (1 MiB, Huma's own default for a JSON body). A longer body reads as
	// cut off, so it is not JSON and gives the empty input, like any body zod refused.
	maxActionBody = 1 << 20
	keyNote       = "note"
	keyAssignee   = "assignee"
)

// Wire values of the filters (A:S:domain-enums.ts ALERT_TYPES, ALERT_SEVERITIES, alerts.schema.ts ALERT_STATUSES).
var (
	statuses   = []string{"open", string(NextAcknowledged), "in_progress", "resolved", "dismissed"}
	alertTypes = []string{
		"breakdown", "overspeed", "fuel_anomaly", "geofence_violation", "idle", "offline", "dispatch_suggestion", "hm_missing",
		"fatigue", "fit_to_work", "left_dump_loaded", "system",
	}
	severities = []string{"info", "warning", "critical"}
	// unitIDRe is UNIT_ID_RE (S:domain-enums.ts).
	unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)
)

// lastValue is the value Object.fromEntries keeps: the last of a repeated key.
func lastValue(v url.Values, key string) (string, bool) {
	vals := v[key]
	if len(vals) == 0 {
		return "", false
	}
	return vals[len(vals)-1], true
}

// csv is `z.string().optional().transform(v => v ? v.split(',').filter(Boolean) : []).pipe(z.array(z.enum(values)))`: the
// list and, for a value that is not allowed, the issue at `<key>.<index>`.
func csv(ctx context.Context, v url.Values, key string, values []string) ([]string, []error) {
	raw, _ := lastValue(v, key)
	out := []string{}
	for _, item := range strings.Split(raw, ",") {
		if item == "" {
			continue
		}
		if !slices.Contains(values, item) {
			return nil, zodx.Enum(values).At(ctx, zodx.Query, key+"."+strconv.Itoa(len(out)))
		}
		out = append(out, item)
	}
	return out, nil
}

// bounded is `z.coerce.number().int().min(1).max(max)` with the default def (0 for `.optional()`): absent means def,
// anything present (an empty value too) is coerced and checked.
func bounded(ctx context.Context, v url.Values, key string, def, maximum int) (int, []error) {
	raw, ok := lastValue(v, key)
	if !ok {
		return def, nil
	}
	n, is := zodx.CoerceInt(raw, 1, false, float64(maximum))
	if is != nil {
		return 0, is.At(ctx, zodx.Query, key)
	}
	return int(n), nil
}

// parseListQuery is listAlertsQuery.parse: the period fields, status, type, severity, unit, hours, limit, then the two
// ranges of limitCustomRange; the first issue wins.
func parseListQuery(ctx context.Context, v url.Values) (ListQuery, []error) {
	var q ListQuery
	var errs []error
	if q.Period, errs = report.ParsePeriodFields(ctx, v, report.Presets); errs != nil {
		return q, errs
	}
	if q.Status, errs = csv(ctx, v, "status", statuses); errs != nil {
		return q, errs
	}
	if q.Type, errs = csv(ctx, v, "type", alertTypes); errs != nil {
		return q, errs
	}
	if q.Severity, errs = csv(ctx, v, "severity", severities); errs != nil {
		return q, errs
	}
	if unit, ok := lastValue(v, "unit"); ok {
		if !unitIDRe.MatchString(unit) {
			return q, zodx.Pattern(unitIDRe.String()).At(ctx, zodx.Query, "unit")
		}
		q.Unit = &unit
	}
	if q.Hours, errs = bounded(ctx, v, "hours", 0, maxHours); errs != nil {
		return q, errs
	}
	if q.Limit, errs = bounded(ctx, v, "limit", defaultLimit, maxLimit); errs != nil {
		return q, errs
	}
	return q, q.Period.CheckRange(ctx, zodx.Query)
}

// ListInput is GET /api/alerts. The fields only describe the query to OpenAPI (they are strings so that Huma checks
// nothing); Resolve reads the URL.
type ListInput struct {
	Period   string `query:"period" doc:"One of shift, today, 7d, 30d, mtd, custom: the created time of the alerts, like the reports. Default today (the production day). Not used with hours, nor when status lists only open, acknowledged and in_progress (unfinished alerts always show)."`
	From     string `query:"from" doc:"Start date YYYY-MM-DD (production day), used by period=custom."`
	To       string `query:"to" doc:"End date YYYY-MM-DD, used by period=custom, needs from, at most 91 days after it."`
	FromAt   string `query:"fromAt" doc:"Start of a free range, ISO datetime with offset, used by period=custom instead of from and to. Needs toAt."`
	ToAt     string `query:"toAt" doc:"End of the free range, ISO datetime with offset, after fromAt and at most 92 days later; cut to now."`
	Status   string `query:"status" doc:"Comma list of open, acknowledged, in_progress, resolved, dismissed."`
	Type     string `query:"type" doc:"Comma list of alert types (breakdown, overspeed, fuel_anomaly, geofence_violation, idle, offline, dispatch_suggestion, hm_missing, fatigue, fit_to_work, left_dump_loaded, system)."`
	Severity string `query:"severity" doc:"Comma list of info, warning, critical."`
	Unit     string `query:"unit" doc:"Unit code, for example DT-101."`
	Hours    string `query:"hours" doc:"Hours back from now, 1 to 744, instead of the period (the bell of the top bar)."`
	Limit    string `query:"limit" doc:"Rows, 1 to 500. Default 200."`
	q        ListQuery
}

// Resolve is listAlertsQuery.parse over the raw query.
func (in *ListInput) Resolve(ctx huma.Context) []error {
	var errs []error
	u := ctx.URL()
	in.q, errs = parseListQuery(ctx.Context(), u.Query())
	return errs
}

// DetailInput is GET /api/alerts/{id}.
type DetailInput struct {
	ID string `path:"id" doc:"Alert id (a positive integer)."`
	id int64
}

// Resolve is alertIdSchema.parse(id): a bare parse, so no "(path)".
func (in *DetailInput) Resolve(ctx huma.Context) []error {
	id, is := zodx.ParseID(in.ID)
	if is != nil {
		return is.At(ctx.Context(), zodx.Body, "")
	}
	in.id = id
	return nil
}

// bodyKey is the context key of the raw body of an action request, read by actionGuard.
type bodyKey struct{}

// ActionRequest is POST /api/alerts/{id}/{action}. The body is optional and lenient: the old controller took `{}` for an
// empty body and for every body zod refused (`parseJson(...).catch(() => ({}))`). Huma refuses an empty body when the input
// has a RawBody, so the route middleware (actionGuard) reads it into the context and Resolve takes it from there.
type ActionRequest struct {
	ID     string `path:"id" doc:"Alert id (a positive integer)."`
	Action string `path:"action" doc:"ack, assign, note, resolve or dismiss."`
	id     int64
	in     ActionInput
}

// Resolve is the id again (actionGuard answered a bad one already) and the lenient body.
func (in *ActionRequest) Resolve(ctx huma.Context) []error {
	id, is := zodx.ParseID(in.ID)
	if is != nil {
		return is.At(ctx.Context(), zodx.Body, "")
	}
	in.id = id
	raw, _ := ctx.Context().Value(bodyKey{}).([]byte)
	in.in = lenientAction(raw)
	return nil
}

// lenientAction is `alertActionSchema.parse(body)` where any failure gives `{}`: a body that is not a JSON object, a
// `note` that is not a string or is over 500 characters after the trim, an `assignee` over 80. Either failing drops both.
func lenientAction(raw []byte) ActionInput {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return ActionInput{}
	}
	note, ok := optionalString(obj, keyNote, maxNote)
	if !ok {
		return ActionInput{}
	}
	assignee, ok := optionalString(obj, keyAssignee, maxAssignee)
	if !ok {
		return ActionInput{}
	}
	return ActionInput{Note: note, Assignee: assignee}
}

// optionalString is `z.string().trim().max(n).optional()` of one key: nil and true when the key is missing; ok is false for
// null (zod's optional is undefined only), another type, or a trimmed text over n characters.
func optionalString(obj map[string]json.RawMessage, key string, n int) (*string, bool) {
	raw, present := obj[key]
	if !present {
		return nil, true
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	s = jsstr.Trim(s)
	if jsstr.CodePoints(s) > n {
		return nil, false
	}
	return &s, true
}

// actionKeys are the access keys of the action route (alerts.controller.ts:23).
var actionKeys = []string{access.KeyAlerts, access.KeySafety, access.KeyMaintenance}

// actionGuard is the route and the controller of the action in the old order: the access check, the id (400), the action
// name (404), then the body is read. As a middleware it answers before Huma reads anything.
func actionGuard(store *auth.Store) func(huma.Context, func(huma.Context)) {
	requireAccess := auth.RequireAccess(store, actionKeys...)
	return func(ctx huma.Context, next func(huma.Context)) {
		requireAccess(ctx, func(c huma.Context) {
			if _, is := zodx.ParseID(c.Param("id")); is != nil {
				zodx.Refuse(c, *is)
				return
			}
			if !slices.Contains(Actions, c.Param("action")) {
				zodx.WriteError(c, apperr.NotFound(c.Context(), i18n.Tr(c.Context(), "Aksi alert")))
				return
			}
			raw, _ := io.ReadAll(io.LimitReader(c.BodyReader(), maxActionBody))
			next(huma.WithValue(c, bodyKey{}, raw))
		})
	}
}
