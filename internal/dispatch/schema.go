package dispatch

// The zod schemas of M:dispatch/dispatch.schema.ts as Huma inputs. Huma checks the JSON types and the bounds its tags
// express (httpx renders them as zod text); Resolve reports what zod said in its own words: a missing key, a custom
// message, a check after .trim(), the refine messages. Huma's issues come first, then the first Resolve issue in key
// order, so a body with several bad fields can name another field than zod did (normal clients never send one).

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
)

// UnitIDRe and FleetIDRe are unitIdSchema and fleetIdSchema (S:domain-enums.ts UNIT_ID_RE, `^F\d{1,3}$`); the other
// control-room schemas (fleets, routes, replacements) reuse them with MsgUnitID and MsgFleetID.
var (
	UnitIDRe  = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)
	FleetIDRe = regexp.MustCompile(`^F\d{1,3}$`)
	// geofenceIDRe is geofenceIdSchema of M:geofences/geofences.schema.ts (the fleet package has its own copy).
	geofenceIDRe = regexp.MustCompile(`^GF-[A-Z0-9-]+$`)
)

// Custom zod messages of dispatch.schema.ts (Indonesian ids; the catalogue has the English).
const (
	MsgUnitID      = "Kode unit tidak valid"
	MsgFleetID     = "Fleet tidak valid"
	msgGeofenceID  = "ID geofence tidak valid"
	msgPickFleet   = "Pilih fleet tujuan"
	msgPickRoute   = "Pilih rute"
	msgPickPoint   = "Pilih titik tujuan"
	msgPickLoading = "Pilih front loading tujuan" // not in the old dictionary: English says "Invalid input" (refineIssue)
	msgPickDumping = "Pilih area dumping tujuan"  // idem
)

// Limits of dispatch.schema.ts.
const (
	maxActivateUnits = 12
	maxNoteLen       = 300
	maxSafeInt       = 1<<53 - 1 // Number.MAX_SAFE_INTEGER
	// orderKindEnum is ORDER_KINDS (mining.OrderKinds), also in the `enum` tag of CreateOrderBody.Kind.
	orderKindEnum = "assign_fleet,go_to,follow_route,standby,resume,go_to_workshop,refuel,next_dump,next_load,load_now,dump_now"
	missingKey    = "undefined"
	missingQuery  = "null" // URLSearchParams.get of an absent key
)

// zodMissing is zod's own invalid_type text for a value that is not there, in the request language. English always says
// undefined: the old zodMessage re-rendered the issue without its input (see httpx invalidType).
func zodMissing(loc i18n.Locale, received string) string {
	if loc == i18n.LocaleEN {
		return "Invalid input: expected string, received undefined"
	}
	return "Input tidak valid: diharapkan string, diterima " + received
}

// stringRule is one zod `z.string().regex(re, msg)` check.
type stringRule struct {
	location string // Huma location; "" for a bare schema.parse (the old message then has no "(path)")
	value    *string
	missing  string // what zod reports as received when value is nil
	re       *regexp.Regexp
	msg      string
}

// firstIssue is zod's first issue over the rules in order, as one Huma error detail (nil when all pass). The message
// is final (translated); httpx keeps a message it does not recognise.
func firstIssue(ctx huma.Context, rules ...stringRule) []error {
	for _, r := range rules {
		var text string
		switch {
		case r.value == nil:
			text = zodMissing(i18n.LocaleFrom(ctx.Context()), r.missing)
		case !r.re.MatchString(*r.value):
			text = i18n.Tr(ctx.Context(), r.msg)
		default:
			continue
		}
		return []error{&huma.ErrorDetail{Location: r.location, Message: text}}
	}
	return nil
}

// issue is one zod issue at a body path with a custom message, the text through the dictionary.
func issue(ctx huma.Context, path, text string) []error {
	return []error{&huma.ErrorDetail{Location: "body." + path, Message: i18n.Tr(ctx.Context(), text)}}
}

// refineIssue is issue for a refine: the old zodMessage re-rendered a custom issue whose message is not in the dictionary
// with zod's English locale, which says "Invalid input".
func refineIssue(ctx huma.Context, path, text string) []error {
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN && i18n.Tr(ctx.Context(), text) == text {
		return []error{&huma.ErrorDetail{Location: "body." + path, Message: "Invalid input"}}
	}
	return issue(ctx, path, text)
}

// queryValue is URLSearchParams.get: nil when the key is absent.
func queryValue(ctx huma.Context, key string) *string {
	u := ctx.URL()
	q := u.Query()
	if !q.Has(key) {
		return nil
	}
	v := q.Get(key)
	return &v
}

// CreateOrderInput is createOrderSchema after the parse (old CreateOrderInput): what CreateOrder, PrepareOrder and the
// replacement and route services pass in. A nil pointer is "not sent". FleetID nil also stands for `fleetId: null`
// (the old service read both as `?? null`).
type CreateOrderInput struct {
	UnitID     string
	Kind       string
	FleetID    *string
	ReasonCode *string
	NodeID     *string
	Lon        *float64
	Lat        *float64
	Label      *string
	Note       *string
	RouteID    *string
	// DumpGeofenceID is the dumping area of next_dump and dump_now.
	DumpGeofenceID *string
}

// CreateOrderBody is createOrderSchema. Every field is optional to Huma so a missing key and the custom messages are
// reported by Resolve in zod's words.
type CreateOrderBody struct {
	UnitID     *string  `json:"unitId,omitempty" doc:"Required. Unit code, for example DT-101 (UNIT_ID_RE)."`
	Kind       *string  `json:"kind,omitempty" enum:"assign_fleet,go_to,follow_route,standby,resume,go_to_workshop,refuel,next_dump,next_load,load_now,dump_now" doc:"Required. Kind of order."`
	FleetID    *string  `json:"fleetId,omitempty" nullable:"true" doc:"Destination fleet, for example F2 (^F\\d{1,3}$). Required for assign_fleet, next_load and load_now; null takes the truck out of its fleet."`
	ReasonCode *string  `json:"reasonCode,omitempty" pattern:"^S\\d{2}$" doc:"Standby reason code, for example S06."`
	NodeID     *string  `json:"nodeId,omitempty" maxLength:"20" doc:"Road node to go to. go_to needs a node or lon and lat."`
	Lon        *float64 `json:"lon,omitempty" minimum:"116.8" maximum:"116.9" doc:"Longitude of a free point."`
	Lat        *float64 `json:"lat,omitempty" minimum:"-0.65" maximum:"-0.59" doc:"Latitude of a free point."`
	Label      *string  `json:"label,omitempty" maxLength:"80" doc:"Name of the destination."`
	Note       *string  `json:"note,omitempty" doc:"Note for the operator, trimmed, at most 300 characters."`
	RouteID    *string  `json:"routeId,omitempty" pattern:"^R-[A-Z0-9-]+$" doc:"Route to follow, for example R-C-01. Required for follow_route."`
	// DumpGeofenceID has its custom zod message, so it is checked in Resolve, not with a pattern tag.
	DumpGeofenceID *string `json:"dumpGeofenceId,omitempty" doc:"Dumping area (^GF-[A-Z0-9-]+$), for example GF-DZ-B1. Required for next_dump and dump_now."`
}

// CreateOrderRequest is POST /api/dispatch/orders; the raw body tells a missing fleetId (zod: undefined) from null.
type CreateOrderRequest struct {
	RawBody []byte
	Body    CreateOrderBody
}

// Resolve reports the zod issues Huma's tags cannot: a missing unitId or kind, the custom unit and fleet messages, the
// note after the trim, then the three refine messages (which zod runs only when the fields themselves passed).
func (in *CreateOrderRequest) Resolve(ctx huma.Context) []error {
	b := &in.Body
	if errs := firstIssue(ctx, stringRule{"body.unitId", b.UnitID, missingKey, UnitIDRe, MsgUnitID}); errs != nil {
		return errs
	}
	if b.Kind == nil {
		return []error{&huma.ErrorDetail{
			Location: "body.kind", Message: `expected value to be one of "` + strings.ReplaceAll(orderKindEnum, ",", ", ") + `"`, Value: "",
		}}
	}
	if b.FleetID != nil && !FleetIDRe.MatchString(*b.FleetID) {
		return issue(ctx, "fleetId", MsgFleetID)
	}
	if b.Note != nil {
		*b.Note = jsstr.Trim(*b.Note)
		if jsstr.CodePoints(*b.Note) > maxNoteLen {
			return []error{&huma.ErrorDetail{Location: "body.note", Message: "expected length <= " + strconv.Itoa(maxNoteLen)}}
		}
	}
	if b.DumpGeofenceID != nil && !geofenceIDRe.MatchString(*b.DumpGeofenceID) {
		return issue(ctx, "dumpGeofenceId", msgGeofenceID)
	}
	return in.refine(ctx)
}

// refine is the five `.refine` checks of createOrderSchema, in order (each kind fails at most one). They add their
// message at the field's path.
func (in *CreateOrderRequest) refine(ctx huma.Context) []error {
	b := &in.Body
	if errs := assignRefine(ctx, b); errs != nil {
		return errs
	}
	switch *b.Kind {
	case "assign_fleet":
		var keys map[string]json.RawMessage
		if json.Unmarshal(in.RawBody, &keys) == nil {
			if _, sent := keys["fleetId"]; !sent {
				return issue(ctx, "fleetId", msgPickFleet)
			}
		}
	case "follow_route":
		if b.RouteID == nil || *b.RouteID == "" {
			return issue(ctx, "routeId", msgPickRoute)
		}
	case "go_to":
		if (b.NodeID == nil || *b.NodeID == "") && (b.Lon == nil || b.Lat == nil) {
			return issue(ctx, "nodeId", msgPickPoint)
		}
	}
	return nil
}

// assignRefine is the first two refines: a load Assign needs a fleet, a dump Assign a dumping area.
func assignRefine(ctx huma.Context, b *CreateOrderBody) []error {
	switch *b.Kind {
	case mining.OrderNextLoad, mining.OrderLoadNow:
		if b.FleetID == nil { // `o.fleetId` falsy: absent or null ("" fails the fleet regex before)
			return refineIssue(ctx, "fleetId", msgPickLoading)
		}
	case mining.OrderNextDump, mining.OrderDumpNow:
		if b.DumpGeofenceID == nil {
			return refineIssue(ctx, "dumpGeofenceId", msgPickDumping)
		}
	}
	return nil
}

// Input is the parsed order. Call it after Resolve found no issue.
func (in *CreateOrderRequest) Input() CreateOrderInput {
	b := in.Body
	return CreateOrderInput{
		UnitID: *b.UnitID, Kind: *b.Kind, FleetID: b.FleetID, ReasonCode: b.ReasonCode, NodeID: b.NodeID,
		Lon: b.Lon, Lat: b.Lat, Label: b.Label, Note: b.Note, RouteID: b.RouteID, DumpGeofenceID: b.DumpGeofenceID,
	}
}

// PreviewInput is GET /api/dispatch/preview?unit=&fleet=: `unitIdSchema.parse(searchParams.get('unit'))`, then the
// fleet when it is not empty, both bare parses (no "(path)" in the message).
type PreviewInput struct {
	Unit  string `query:"unit" doc:"Unit code (required), for example DT-101."`
	Fleet string `query:"fleet" doc:"Destination fleet, for example F2. Empty or absent: the preview of taking the truck out of its fleet."`
	to    *string
}

// Resolve checks the unit, then the fleet.
func (in *PreviewInput) Resolve(ctx huma.Context) []error {
	if errs := firstIssue(ctx, stringRule{"", queryValue(ctx, "unit"), missingQuery, UnitIDRe, MsgUnitID}); errs != nil {
		return errs
	}
	if to := queryValue(ctx, "fleet"); to != nil && *to != "" {
		if errs := firstIssue(ctx, stringRule{"", to, missingQuery, FleetIDRe, MsgFleetID}); errs != nil {
			return errs
		}
		in.to = to
	}
	return nil
}

// To is the destination fleet, nil for the preview without one. Valid after Resolve.
func (in *PreviewInput) To() *string { return in.to }

// DecisionInput is POST /api/dispatch/suggestions/{id}/{decision}: `idSchema.parse(id)` (after the access check), then
// the decision name is checked by the handler.
type DecisionInput struct {
	ID       string `path:"id" doc:"Suggestion id (a positive integer)."`
	Decision string `path:"decision" doc:"approve or reject."`
	id       int64
}

// SuggestionID is the parsed id. Valid after Resolve.
func (in *DecisionInput) SuggestionID() int64 { return in.id }

// Resolve is `z.coerce.number().int().positive()`: Number(id), then the int and positive checks, in the Huma words
// httpx renders as zod text without a path.
func (in *DecisionInput) Resolve(_ huma.Context) []error {
	id, errs := parseID(in.ID)
	in.id = id
	return errs
}

// CancelOrderInput is POST /api/dispatch/orders/{id}/cancel: `idSchema.parse(id)` after the access check.
type CancelOrderInput struct {
	ID string `path:"id" doc:"Order id (a positive integer) of a next_dump or next_load order that has not applied yet."`
	id int64
}

// Resolve parses the id.
func (in *CancelOrderInput) Resolve(_ huma.Context) []error {
	id, errs := parseID(in.ID)
	in.id = id
	return errs
}

// UnitAssignInput is GET /api/dispatch/assign/{unitId}: `unitIdSchema.parse(unitId)` (a bare parse).
type UnitAssignInput struct {
	UnitID string `path:"unitId" doc:"Unit code, for example DT-101."`
}

// Resolve checks the unit code.
func (in *UnitAssignInput) Resolve(ctx huma.Context) []error {
	return firstIssue(ctx, stringRule{"", &in.UnitID, missingKey, UnitIDRe, MsgUnitID})
}

// parseID is idSchema (`z.coerce.number().int().positive()`).
// shortcut: JS Number also reads hex ("0x1A") and "Infinity"; those are NaN here. Upgrade if a client sends them.
func parseID(raw string) (int64, []error) {
	s := jsstr.Trim(raw)
	n, err := strconv.ParseFloat(s, 64)
	switch {
	case s == "":
		n, err = 0, nil
	case err != nil || math.IsInf(n, 0) || strings.ContainsAny(s, "xXnN_"):
		return 0, []error{&huma.ErrorDetail{Message: "invalid integer", Value: "not a number"}} // httpx: received NaN
	}
	switch {
	case n != math.Trunc(n):
		return 0, []error{&huma.ErrorDetail{Message: "invalid integer", Value: s}}
	case n > maxSafeInt: // zod .int() is a safe-integer check, before .positive()
		return 0, []error{&huma.ErrorDetail{Message: "expected number <= 9007199254740991"}}
	case n < -maxSafeInt:
		return 0, []error{&huma.ErrorDetail{Message: "expected number >= -9007199254740991"}}
	case n <= 0:
		return 0, []error{&huma.ErrorDetail{Message: "expected number > 0"}}
	}
	return int64(n), nil
}

// FleetActionInput is POST /api/fleets/{id}/{action}. The body is optional and lenient: the old controller swallowed
// every body error of `activate` (`parseJson(...).catch(() => ({ unitIds: [] }))`) and never read the body of
// `deactivate`. Huma refuses an empty body when the input has a `RawBody`, so the route middleware (actionGuard) reads
// it into the context (activateBodyKey) and Resolve takes it from there.
type FleetActionInput struct {
	ID      string `path:"id" doc:"Fleet id, for example F2 (^F\\d{1,3}$)."`
	Action  string `path:"action" doc:"activate or deactivate."`
	unitIDs []string
}

// activateBodyKey is the context key of the raw body of an `activate` request.
type activateBodyKey struct{}

// UnitIDs are the trucks to give an order when the fleet is activated; empty for deactivate and for any body zod
// refused. Valid after Resolve.
func (in *FleetActionInput) UnitIDs() []string { return in.unitIDs }

// Resolve is `fleetIdSchema.parse(id)` (a bare parse), then the lenient `activateFleetSchema` of `activate`.
func (in *FleetActionInput) Resolve(ctx huma.Context) []error {
	if errs := firstIssue(ctx, stringRule{"", &in.ID, missingKey, FleetIDRe, MsgFleetID}); errs != nil {
		return errs
	}
	in.unitIDs = []string{}
	if in.Action == actionActivate {
		raw, _ := ctx.Context().Value(activateBodyKey{}).([]byte)
		in.unitIDs = activateUnitIDs(raw)
	}
	return nil
}

// activateUnitIDs is `z.object({ unitIds: z.array(unitIdSchema).max(12).default([]) })` over the raw body: any failure
// (not JSON, not an object, unitIds not an array of up to 12 valid codes) gives the empty list, like the old catch.
func activateUnitIDs(raw []byte) []string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return []string{}
	}
	v, ok := obj["unitIds"]
	if !ok {
		return []string{}
	}
	var items []*string
	if json.Unmarshal(v, &items) != nil || items == nil || len(items) > maxActivateUnits {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s == nil || !UnitIDRe.MatchString(*s) {
			return []string{}
		}
		out = append(out, *s)
	}
	return out
}
