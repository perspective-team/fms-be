package main

// The hand-written part of the OpenAPI document (docs/api/openapi.json): security schemes, the two SSE streams (plain
// mux handlers Huma does not see) and, per tablet operation, a description, its security and the error codes it can
// return. The codes come from the handler, its service and the middleware (internal/tablet, internal/auth,
// internal/breakdown, internal/chat, internal/dispatch); keep them in step when a handler changes.

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
)

// errDoc is one error code an operation can return and when.
type errDoc struct {
	code apperr.Code
	when string
}

// opDoc documents one operation. session: the tablet session middleware runs first (cookie fms_tablet or Bearer);
// tokenOptional: the token is read when sent, but none is needed.
type opDoc struct {
	session       bool
	tokenOptional bool
	desc          string
	errs          []errDoc
}

const (
	whenBadJSON    = "the body is not valid JSON"
	whenValidation = "a field is missing or invalid (the message names the field)"
	whenPhoto      = "the operator has no photo"

	// security scheme names
	schemeBearer  = "bearer"
	schemeTablet  = "tabletCookie"
	schemeControl = "controlCookie"
)

var (
	errBadJSON    = errDoc{apperr.CodeBadRequest, whenBadJSON}
	errValidation = errDoc{apperr.CodeValidation, whenValidation}
)

// tabletDocs covers every operation tagged tablet; documentAPI panics on one that is missing (TestOpenAPI*).
var tabletDocs = map[string]opDoc{
	"tablet-units": {desc: "Active units that carry a tablet, for the unit picker of a tablet that is not paired yet. " +
		"No session needed."},
	"tablet-roster": {desc: "The login list of a unit: operators of the crew on shift (both crews in the 60 minutes " +
		"before the next shift) and crew members working on other units. `expected` is the operator the control room picked for this unit: first in " +
		"the list, also from another crew. No session needed.", errs: []errDoc{
		{apperr.CodeValidation, "`unit` is missing or not a unit code"},
		{apperr.CodeNotFound, "the unit has no tablet"},
	}},
	"tablet-roster-photo": {desc: "Photo of an operator on the unit's login list (image bytes, Content-Type from the " +
		"upload, cached for a day). No session needed; only operators on the list of `unit`.", errs: []errDoc{
		{apperr.CodeValidation, "`unit` or the operator id is not valid"},
		{apperr.CodeNotFound, "the unit has no tablet, the operator is not on its list, or " + whenPhoto},
	}},
	"tablet-login": {desc: "Operator login with the PIN. Closes older open sessions of the unit and of the operator, " +
		"puts the unit on Standby (S04) unless it is in breakdown, and sets the fms_tablet cookie (13 h; renewed by the later calls, at most once " +
		"an hour, up to 2 hours after the end of the next shift, then the PIN is needed again). With header " +
		"`X-FMS-Client: android` the body also carries `token`: send it as `Authorization: Bearer <token>` on every " +
		"later call. After 5 wrong PINs the operator waits 30 seconds (PIN_COOLDOWN).", errs: []errDoc{
		errBadJSON,
		{apperr.CodeValidation, "unitId, operatorId or pin is missing or has the wrong format"},
		{apperr.CodeNotFound, "the unit has no tablet"},
		{apperr.CodeInvalidPin, "wrong PIN, or the operator is unknown or inactive (the message says how many tries are left)"},
		{apperr.CodePinCooldown, "5 wrong PINs: wait the seconds the message names"},
	}},
	"tablet-logout": {tokenOptional: true, desc: "Technical logout (not Shift end): closes the session of the token, if still open, " +
		"without HM end, holds the unit and revokes the token. Always answers `loggedOut: true`, also without a " +
		"session, so a retry is safe. A token of another site is left alone and the cookie stays."},
	"tablet-map": {session: true, desc: "The active base map (id, version, bounds, zoom range; null for the built-in " +
		"map) and the visible design overlays. Tiles: GET /api/map/tiles/{id}/{z}/{x}/{y}?v=<version> with the fms_tablet " +
		"cookie (no Bearer yet). Refetch after a `site_changed` event of kind basemap or overlay."},
	"tablet-photo": {session: true, desc: "Photo of the session's operator (image bytes).", errs: []errDoc{
		{apperr.CodeNotFound, whenPhoto},
	}},
	"tablet-state": {session: true, desc: "Everything the tablet screen needs in one call: shift, session, unit, " +
		"operator, fleet and route steps, the live unit, the ritase of the operator this shift (`ritase`, all units), delay codes, quick messages, breakdown categories, messages, " +
		"broadcasts, the open breakdown, open orders and their route, the assignment, the P2H form (while the P2H is " +
		"not done) and the fit check state. Call it after login, after every reconnect of the stream and whenever an " +
		"event says to refetch."},
	"tablet-p2h": {session: true, desc: "Send the P2H (pre-start check) once per session. Every item of the unit's " +
		"form must be answered; an X item needs a reason. Passed: the unit goes Standby S06. An X item with a stop code " +
		"opens a breakdown (B09) and `ok` is false. Without `hm` the HM start is the system HM (`p2h.lastHm` of the state). A resend (lost response, double tap) gets the stored answer and " +
		"changes nothing.", errs: []errDoc{
		{apperr.CodeBadRequest, whenBadJSON + "; an X item has no reason; the answers do not match the unit's form " +
			"(reload the state); or a typed HM start is below the unit's last HM"},
		errValidation,
	}},
	"tablet-fit-check": {session: true, desc: "Send the fit to work form once, after the P2H. Risky answers do not " +
		"block work: the control room gets a warning alert.", errs: []errDoc{
		errBadJSON, errValidation,
		{apperr.CodeP2HRequired, "the P2H of the session is not sent yet"},
		{apperr.CodeFitCheckDone, "already sent this session (a double tap): treat it as success"},
	}},
	"tablet-shift-summary": {session: true, desc: "The session so far (work time, ritase, status times) for the " +
		"Shift end dialog; the session stays open. `liveHm` is the unit's last HM from telemetry, " +
		"`hmEnd` the system HM: the first value of the HM end field."},
	"tablet-shift-end": {
		session: true, desc: "Shift end: checks the typed HM end (without `hm`, or without a body, it is " +
			"the system HM and nothing is checked), closes the session with its summary, " +
			"holds the unit (Standby S07 unless breakdown), revokes the token and clears the cookie. A second call (double " +
			"tap, lost response) gets 401 TABLET_LOGIN_REQUIRED: the session is already closed, go to the login screen.",
		errs: []errDoc{
			errBadJSON, errValidation,
			{apperr.CodeHMBelowStart, "the typed HM end is below the HM start (or the unit's last HM)"},
			{apperr.CodeHMLargeGap, "the HM gap is much larger than the work time: ask the operator, then resend with " +
				"`confirmLargeGap: true`"},
			{apperr.CodeTabletLoginRequired, "no open session, also on the second call of a Shift end that went through"},
		},
	},
	"tablet-status": {
		session: true, desc: "Set the unit status from the tablet. Standby and delay need a " +
			"`reasonCode` of that category; offline and breakdown cannot be chosen. `operating` is Mulai kerja (same " +
			"checks as start-work, the answer then has `acknowledgedAt`), or nothing when the unit already operates. " + resendDoc,
		errs: []errDoc{
			{apperr.CodeBadRequest, whenBadJSON + "; no reason for standby or delay; unknown reason; or the reason " +
				"does not belong to the status"},
			errValidation,
			{apperr.CodeConflict, "the unit is in breakdown; or this `clientId` was only recorded because a newer status applies"},
			{apperr.CodeP2HRequired, "`operating` before the P2H"},
			{apperr.CodeNoAssignment, "`operating` without an assignment"},
			{apperr.CodeAlreadyOperating, "`operating` while another request just started work (a race): treat it as success"},
		},
	},
	"tablet-start-work": {
		session: true, desc: "Mulai kerja from the assignment card: records the accept time " +
			"(once per session) and sets the unit Operating. No body. A second call answers ALREADY_OPERATING.",
		errs: []errDoc{
			{apperr.CodeP2HRequired, "the P2H is not sent yet"},
			{apperr.CodeUnitBreakdown, "the unit is in breakdown"},
			{apperr.CodeAlreadyOperating, "the unit already operates (a double tap): treat it as success"},
			{apperr.CodeNoAssignment, "no assignment yet: wait for the dispatcher"},
		},
	},
	"tablet-breakdown": {session: true, desc: "Report a breakdown of the unit (201). B09 (Lainnya) needs a note of " +
		"at least 3 characters. A second report while one is open answers 409. " + resendDoc + " `data` is null when that " +
		"breakdown is resolved by now.", errs: []errDoc{
		{apperr.CodeBadRequest, whenBadJSON + "; or the category is unknown"},
		{apperr.CodeValidation, whenValidation + "; also a note over 500 characters"},
		{apperr.CodeNoteRequired, "B09 without a note of 3 characters"},
		{apperr.CodeConflict, "the unit already has an open breakdown: refetch the state"},
	}},
	"tablet-message": {
		session: true, desc: "Send a message to the dispatcher (201). Free text is refused while the " +
			"unit moves faster than the site limit; a quick message (`quickCode`) is always allowed. Send a `clientId` " +
			"made once per message: a resend with the same id returns the same message and publishes nothing again.",
		errs: []errDoc{
			errBadJSON, errValidation,
			{apperr.CodeConflict, "free text while the unit moves: use a quick message"},
			{apperr.CodeNotFound, "the unit has no conversation"},
		},
	},
	"tablet-messages-read": {session: true, desc: "Mark the dispatcher's messages in the unit's conversation read. " +
		"No body; safe to repeat (`read` is the number newly marked)."},
	"tablet-order-ack": {
		session: true, desc: "Accept a dispatcher order of this unit. The worker records it; the " +
			"unit status follows the kind of order. Once the order is no longer `sent` the call answers 409.",
		errs: []errDoc{
			{apperr.CodeValidation, "the id is not a positive integer"},
			{apperr.CodeNotFound, "no such order for this unit"},
			{apperr.CodeConflict, "the order was already accepted or cancelled: drop it and refetch the state"},
		},
	},
	"tablet-geofences": {session: true, desc: "Active geofences as a GeoJSON FeatureCollection for the map and the " +
		"zone banners. Refetch on a stream reconnect; retry every 30 s while it fails."},
	"tablet-roads": {session: true, desc: "Road segments and signs (two FeatureCollections) for the map. Refetch on " +
		"`site_changed` kind `road` and on a stream reconnect."},
	"tablet-sync": {
		tokenOptional: true, desc: "Send the taps that waited for the network, newest first in effect: the newest valid status " +
			"applies, older ones are only recorded. The cookie (or Bearer) names the operator; its session may be closed or " +
			"expired by now, then the items are kept as a record. Drop every item that has a result; one without a result " +
			"failed on the server, keep it and send it again. Safe to resend: a `clientId` is applied once.",
		errs: []errDoc{
			errBadJSON,
			{apperr.CodeValidation, "`items` is empty or over 100, or an item has no valid `clientId`"},
			{apperr.CodeTabletLoginRequired, "no tablet cookie of this site: go to the login screen"},
			{apperr.CodeUnavailable, "Redis is down: keep the items and try again later"},
		},
	},
	"tablet-stream": {session: true, desc: tabletStreamDesc},
}

// resendDoc: the direct calls that may also wait in the tablet (tablet-sync).
const resendDoc = "Send a `clientId` made once per tap: a resend with the same id changes nothing and gets the answer of " +
	"the call that took effect."

const sseIntro = "Server-Sent Events. The session is checked before the stream opens: without one the answer is the " +
	"JSON error. The stream starts with `retry: 3000`. Every event is one " +
	"`data:` line holding `{\"type\": ..., \"data\": ...}` (there is no `event:` field). A `: ping` comment comes " +
	"every 15 s. A client that falls more than 1 MiB behind is dropped; reconnect and refetch. "

const tabletStreamDesc = sseIntro + "First `snapshot` `{units: UnitLive[], kpi: null}` (when the live snapshot " +
	"exists) and `clock` `{simTime, speed, paused, weather?}`, then:\n\n" +
	"- `units`: UnitLite[] of the own unit and units within 500 m on every tick, farther units every 5th tick\n" +
	"- `clock`: the site clock\n" +
	"- `message`: a new message (MessageDTO; a `conversationId` starting `broadcast:` is a broadcast), or " +
	"`{kind: \"read\", conversationId, ids, readAt, reader}`\n" +
	"- `order`, `order_updated`: dispatcher orders of the unit (`order_updated` kind `assignment` or `fleet`: refetch " +
	"the state)\n" +
	"- `breakdown_updated`: the unit's breakdown changed; status `resolved` means log in again\n" +
	"- `cycle`: a ritase was recorded `{unitId, rit, operatorId, operatorRit, status, shiftDate, shiftCode, operatorDayRit, unitDayRit}` " +
	"(`operatorRit`: the trips of that operator this shift, or null; `*DayRit`: the trips of the production day)\n" +
	"- `zone`: `{unitId, geofenceId, kind: enter|exit, ts}`\n" +
	"- `alert`, `alert_updated`: alerts of the unit\n" +
	"- `site_changed`: `{kind: road|basemap|overlay|cutover}` (refetch the roads, the map, or the state)\n" +
	"- `heartbeat`: `{at}` (server time) every 5 s; none for 15 s means the connection is dead\n\n" +
	"Ignore unknown types. The server checks the session every minute and ends the stream once it is closed " +
	"(Shift end, another login, timeout), past its longest time, or the site is switched off: the reconnect then gets " +
	"401 TABLET_LOGIN_REQUIRED, or 404 for the site. Nothing missed while " +
	"disconnected is replayed: refetch `/api/tablet/state` and `/api/tablet/roads` after every reconnect."

const controlStreamDesc = sseIntro + "First `snapshot` and `clock`, then every `ui:events` event the role may see " +
	"(units, clock, kpi, alerts, orders, messages, site changes). The access is checked again every 30 s: `site_changed` `{kind: \"access\"}` when the role " +
	"changed, the end of the stream when the account may no longer open the site."

// documentAPI adds the hand-written parts to the spec. It panics on a tablet operation without a doc entry, so a new
// route cannot ship undocumented (the openapi tests and `make openapi` run it).
func documentAPI(oapi *huma.OpenAPI) {
	if oapi.Components.SecuritySchemes == nil {
		oapi.Components.SecuritySchemes = map[string]*huma.SecurityScheme{}
	}
	oapi.Components.SecuritySchemes[schemeTablet] = &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: "fms_tablet", Description: "Tablet session cookie (web tablet).",
	}
	oapi.Components.SecuritySchemes[schemeControl] = &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: "fms_session", Description: "Control room session cookie.",
	}
	oapi.Components.SecuritySchemes[schemeBearer] = &huma.SecurityScheme{
		Type: "http", Scheme: schemeBearer, Description: "The session token (Android: `token` of the tablet login with " +
			"header `X-FMS-Client: android`). Accepted wherever the cookie of the same kind is; wins over the cookie.",
	}
	oapi.AddOperation(streamOperation("tablet-stream", "/api/tablet/stream", "Live events of the logged-in unit (SSE)",
		[]string{"tablet"}))
	oapi.AddOperation(streamOperation("control-stream", "/api/stream", "Live events of the control room (SSE)",
		[]string{"stream"}))
	documentControl(oapi.Paths["/api/stream"].Get)
	if me := oapi.Paths["/api/auth/me"]; me != nil && me.Get != nil {
		documentControl(me.Get)
	}

	documentServers(oapi)
	for _, item := range oapi.Paths {
		for _, op := range []*huma.Operation{item.Get, item.Post} {
			if op == nil || !slices.Contains(op.Tags, "tablet") {
				continue
			}
			doc, ok := tabletDocs[op.OperationID]
			if !ok {
				// also panics at api boot (registerRoutes): fail fast on purpose, never serve an undocumented tablet op
				panic(fmt.Sprintf("tablet operation %s has no entry in tabletDocs (cmd/api/apidoc.go)", op.OperationID))
			}
			documentTablet(op, doc)
		}
	}
}

// globalPaths are the routes without a site in the address; everything else is served at /{site}/api/... only.
var globalPaths = []string{"/api/auth/", "/api/health", "/api/brand/", "/api/users", "/api/sites"}

// uiContextPath is served at both addresses.
const uiContextPath = "/api/ui/context"

func isGlobalPath(path string) bool {
	return slices.ContainsFunc(globalPaths, func(g string) bool {
		return path == g || strings.HasPrefix(path, strings.TrimSuffix(g, "/")+"/")
	})
}

// documentServers says per path at which address it is served: the paths themselves stay `/api/...`.
func documentServers(oapi *huma.OpenAPI) {
	global := &huma.Server{URL: "/", Description: "Without a site."}
	site := &huma.Server{
		URL: "/{site}", Description: "Under the address of a site; 404 NOT_FOUND for a site that is unknown, inactive or not " +
			"open to the account.",
		Variables: map[string]*huma.ServerVariable{"site": {Default: "site", Description: "Site id, for example mbma."}},
	}
	for path, item := range oapi.Paths {
		switch {
		case path == uiContextPath:
			item.Servers = []*huma.Server{global, site}
		case isGlobalPath(path):
			item.Servers = []*huma.Server{global}
		default:
			item.Servers = []*huma.Server{site}
		}
	}
}

func streamOperation(id, path, summary string, tags []string) *huma.Operation {
	return &huma.Operation{
		OperationID: id, Method: http.MethodGet, Path: path, Summary: summary, Tags: tags,
		Responses: map[string]*huma.Response{"200": {
			Description: "The event stream (it stays open).",
			Content:     map[string]*huma.MediaType{"text/event-stream": {Schema: &huma.Schema{Type: huma.TypeString}}},
		}},
	}
}

// documentControl: control room session (cookie or Bearer), 401 UNAUTHORIZED.
func documentControl(op *huma.Operation) {
	op.Security = []map[string][]string{{schemeControl: {}}, {schemeBearer: {}}}
	if op.OperationID == "control-stream" {
		op.Description = controlStreamDesc
	}
	addErrors(op, []errDoc{{apperr.CodeUnauthorized, "no valid control room session: log in again"}})
}

func documentTablet(op *huma.Operation, doc opDoc) {
	op.Description = doc.desc
	errs := doc.errs
	if doc.tokenOptional {
		op.Security = []map[string][]string{{}, {schemeTablet: {}}, {schemeBearer: {}}}
	}
	if doc.session {
		op.Security = []map[string][]string{{schemeTablet: {}}, {schemeBearer: {}}}
		if !slices.ContainsFunc(errs, func(e errDoc) bool { return e.code == apperr.CodeTabletLoginRequired }) {
			errs = append([]errDoc{{
				apperr.CodeTabletLoginRequired,
				"no open tablet session (missing, expired or revoked token; the session was closed by Shift end, another " +
					"login or a timeout): go to the login screen",
			}}, errs...)
		}
	}
	if strings.HasSuffix(op.Path, "/photo") {
		op.Responses["200"] = &huma.Response{
			Description: "The photo.",
			Content:     map[string]*huma.MediaType{"image/*": {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}},
		}
	}
	addErrors(op, errs)
}

// addErrors writes one response per HTTP status listing its codes, plus 500 INTERNAL.
func addErrors(op *huma.Operation, errs []errDoc) {
	errs = append(errs, errDoc{apperr.CodeInternal, "unexpected server failure: retry later"})
	if op.Responses == nil {
		op.Responses = map[string]*huma.Response{}
	}
	body := map[string]*huma.MediaType{"application/json": {Schema: (*apperr.Error)(nil).Schema(nil)}}
	byStatus := map[int][]string{}
	for _, e := range errs {
		s := apperr.Status(e.code)
		byStatus[s] = append(byStatus[s], fmt.Sprintf("- `%s`: %s", e.code, e.when))
	}
	for s, lines := range byStatus {
		op.Responses[strconv.Itoa(s)] = &huma.Response{
			Description: http.StatusText(s) + ". `error.code`:\n\n" + strings.Join(lines, "\n"), Content: body,
		}
	}
}
