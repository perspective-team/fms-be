package dispatch

// The zod schemas of M:dispatch/dispatch.schema.ts as Huma inputs. Huma checks the JSON types and the bounds its tags
// express (httpx renders them as zod text); Resolve reports what zod said in its own words: a missing key, a custom
// message, a check after .trim(), the refine messages. Huma's issues come first, then the first Resolve issue in key
// order, so a body with several bad fields can name another field than zod did (normal clients never send one).

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/zodx"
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
	msgPickDumping = "Pilih dumping point tujuan" // idem
	msgTrucksMax   = "Satu fleet maksimal 200 hauler."
)

// Limits of dispatch.schema.ts.
const (
	maxTruckIDs = 200 // FLEET_TRUCKS_CEILING
	maxNoteLen  = 300
	// orderKindEnum is ORDER_KINDS (mining.OrderKinds), also in the `enum` tag of CreateOrderBody.Kind.
	orderKindEnum = "assign_fleet,go_to,follow_route,standby,resume,go_to_workshop,refuel,next_dump,next_load,load_now,dump_now"
)

// refineIssue is zodx.BodyIssue for a refine: the old zodMessage re-rendered a custom issue whose message is not in the
// dictionary with zod's English locale, which says "Invalid input".
func refineIssue(ctx huma.Context, path, text string) []error {
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN && i18n.Tr(ctx.Context(), text) == text {
		return []error{&huma.ErrorDetail{Location: "body." + path, Message: "Invalid input"}}
	}
	return zodx.BodyIssue(ctx, path, text)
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
	Lon        *float64 `json:"lon,omitempty" doc:"Longitude of a free point, inside the map of the active site (about 1 km of slack)."`
	Lat        *float64 `json:"lat,omitempty" doc:"Latitude of a free point, inside the map of the active site (about 1 km of slack)."`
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

// Resolve reports the zod issues Huma's tags cannot: a missing unitId or kind, the custom unit and fleet messages, a point
// outside the site, the note after the trim, then the three refine messages (which zod runs only when the fields themselves passed).
func (in *CreateOrderRequest) Resolve(ctx huma.Context) []error {
	b := &in.Body
	if errs := zodx.FirstIssue(ctx, zodx.StringRule{Location: "body.unitId", Value: b.UnitID, Missing: zodx.MissingKey, Re: UnitIDRe, Msg: MsgUnitID}); errs != nil {
		return errs
	}
	if b.Kind == nil {
		return []error{&huma.ErrorDetail{
			Location: "body.kind", Message: `expected value to be one of "` + strings.ReplaceAll(orderKindEnum, ",", ", ") + `"`, Value: "",
		}}
	}
	if b.FleetID != nil && !FleetIDRe.MatchString(*b.FleetID) {
		return zodx.BodyIssue(ctx, "fleetId", MsgFleetID)
	}
	if b.Lon != nil && !sitestate.LonInSite(ctx.Context(), *b.Lon) {
		return sitestate.OutsideSite.At(ctx.Context(), zodx.Body, "lon")
	}
	if b.Lat != nil && !sitestate.LatInSite(ctx.Context(), *b.Lat) {
		return sitestate.OutsideSite.At(ctx.Context(), zodx.Body, "lat")
	}
	if b.Note != nil {
		*b.Note = jsstr.Trim(*b.Note)
		if jsstr.CodePoints(*b.Note) > maxNoteLen {
			return []error{&huma.ErrorDetail{Location: "body.note", Message: "expected length <= " + strconv.Itoa(maxNoteLen)}}
		}
	}
	if b.DumpGeofenceID != nil && !geofenceIDRe.MatchString(*b.DumpGeofenceID) {
		return zodx.BodyIssue(ctx, "dumpGeofenceId", msgGeofenceID)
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
				return zodx.BodyIssue(ctx, "fleetId", msgPickFleet)
			}
		}
	case "follow_route":
		if b.RouteID == nil || *b.RouteID == "" {
			return zodx.BodyIssue(ctx, "routeId", msgPickRoute)
		}
	case "go_to":
		if (b.NodeID == nil || *b.NodeID == "") && (b.Lon == nil || b.Lat == nil) {
			return zodx.BodyIssue(ctx, "nodeId", msgPickPoint)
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
	if errs := zodx.FirstIssue(ctx, zodx.StringRule{Value: zodx.QueryValue(ctx, "unit"), Missing: zodx.MissingQuery, Re: UnitIDRe, Msg: MsgUnitID}); errs != nil {
		return errs
	}
	if to := zodx.QueryValue(ctx, "fleet"); to != nil && *to != "" {
		if errs := zodx.FirstIssue(ctx, zodx.StringRule{Value: to, Missing: zodx.MissingQuery, Re: FleetIDRe, Msg: MsgFleetID}); errs != nil {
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
	id, errs := zodx.PositiveID(in.ID)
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
	id, errs := zodx.PositiveID(in.ID)
	in.id = id
	return errs
}

// UnitAssignInput is GET /api/dispatch/assign/{unitId}: `unitIdSchema.parse(unitId)` (a bare parse).
type UnitAssignInput struct {
	UnitID string `path:"unitId" doc:"Unit code, for example DT-101."`
}

// Resolve checks the unit code.
func (in *UnitAssignInput) Resolve(ctx huma.Context) []error {
	return zodx.FirstIssue(ctx, zodx.StringRule{Value: &in.UnitID, Missing: zodx.MissingKey, Re: UnitIDRe, Msg: MsgUnitID})
}

// FleetActionInput is POST /api/fleets/{id}/{action}. The body of `activate` is optional (parseJsonOrEmpty) and the one
// of `deactivate` is never read. Huma refuses an empty body when the input has a `RawBody`, so the route middleware
// (actionGuard) reads it into the context (activateBodyKey) and Resolve takes it from there.
type FleetActionInput struct {
	ID      string `path:"id" doc:"Fleet id, for example F2 (^F\\d{1,3}$)."`
	Action  string `path:"action" doc:"activate or deactivate."`
	unitIDs []string
}

// activateBodyKey is the context key of the raw body of an `activate` request.
type activateBodyKey struct{}

// UnitIDs are the trucks to give an order when the fleet is activated; empty for deactivate. Valid after Resolve.
func (in *FleetActionInput) UnitIDs() []string { return in.unitIDs }

// Resolve is `fleetIdSchema.parse(id)` (a bare parse), then the activateFleetSchema of `activate`.
func (in *FleetActionInput) Resolve(ctx huma.Context) []error {
	if errs := zodx.FirstIssue(ctx, zodx.StringRule{Value: &in.ID, Missing: zodx.MissingKey, Re: FleetIDRe, Msg: MsgFleetID}); errs != nil {
		return errs
	}
	in.unitIDs = []string{}
	if in.Action != actionActivate {
		return nil
	}
	raw, _ := ctx.Context().Value(activateBodyKey{}).([]byte)
	ids, err := activateUnitIDs(ctx.Context(), raw)
	if err != nil {
		return []error{err}
	}
	in.unitIDs = ids
	return nil
}

// activateUnitIDs is `z.object({ unitIds: truckIdsSchema.default([]) })` over the raw body; a blank body is {}.
func activateUnitIDs(ctx context.Context, raw []byte) ([]string, error) {
	if jsstr.Trim(string(raw)) == "" {
		return []string{}, nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil, apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).Detail(ctx, zodx.Body, "")
	}
	ids, issue := TruckIDs(ctx, obj, "unitIds")
	if issue != nil {
		return nil, issue
	}
	return ids, nil
}

// TruckIDs is `truckIdsSchema.default([])` of the key of a decoded body. It only guards the input; the limit of the site
// is checked by the services. The length is checked before the items (zod reports too_big first even when an item is bad).
func TruckIDs(ctx context.Context, body map[string]any, key string) ([]string, *huma.ErrorDetail) {
	v, present := body[key]
	if !present {
		return []string{}, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, zodx.InvalidType("array", zodx.JSType(v)).Detail(ctx, zodx.Body, key)
	}
	if len(list) > maxTruckIDs {
		return nil, zodx.Custom(ctx, msgTrucksMax).Detail(ctx, zodx.Body, key)
	}
	out := make([]string, len(list))
	for i, item := range list {
		path := key + "." + strconv.Itoa(i)
		if out[i], ok = item.(string); !ok {
			return nil, zodx.InvalidType(zodx.TypeString, zodx.JSType(item)).Detail(ctx, zodx.Body, path)
		}
		if !UnitIDRe.MatchString(out[i]) {
			return nil, zodx.Custom(ctx, MsgUnitID).Detail(ctx, zodx.Body, path)
		}
	}
	return out, nil
}
