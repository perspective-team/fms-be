package route

// The request schemas of the custom routes (M:routes/routes.schema.ts: routeIdSchema, routeStopsSchema,
// createRouteSchema, sendRouteSchema, plus unitIdSchema and fleetIdSchema of M:dispatch/dispatch.schema.ts). The old zod
// parse is done by hand, field by field in schema order, and the first issue wins like `err.issues[0]`; testdata/zod.json
// (made from the old schemas by testdata/zod-oracle.mjs) pins the path and the text of every case. Each issue is a
// huma.ErrorDetail with the final text in the request language, so httpx prints it as "Data yang dikirim tidak valid
// (path): text." The body is read from RawBody and not by Huma, because zod's own texts differ from Huma's.
//
// Two zod 4 facts the oracle showed: an array's `.max` is checked before its items (a list of 9 with a bad item says
// "Maksimal 8 waypoint"), and the object refine runs only when no field had an issue.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Patterns of the schemas. unitIdSchema and fleetIdSchema are copies of dispatch.UnitIDRe and dispatch.FleetIDRe: this
// package cannot import dispatch (dispatch imports route), so TestIDPatterns in routes_test.go checks they still agree.
const (
	routeIDPattern = `^R-[A-Z0-9-]+$`
	nodePattern    = `^[A-Z0-9_]{2,12}$`
	unitIDPattern  = `^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`
	fleetIDPattern = `^F\d{1,3}$`
)

var (
	routeIDRe = regexp.MustCompile(routeIDPattern)
	nodeRe    = regexp.MustCompile(nodePattern)
	unitIDRe  = regexp.MustCompile(unitIDPattern)
	fleetIDRe = regexp.MustCompile(fleetIDPattern)
)

// Custom zod messages of the schemas (Indonesian ids; the catalogue has the English).
const (
	msgRouteID    = "ID rute tidak valid"
	msgNode       = "Titik tidak valid"
	msgMaxVia     = "Maksimal 8 waypoint"
	msgSameStops  = "Asal dan tujuan sama. Pilih tujuan lain atau tambah waypoint"
	msgName       = "Nama minimal 3 huruf"
	msgPickTarget = "Pilih unit atau fleet tujuan"
	msgUnitID     = "Kode unit tidak valid"
	msgFleetID    = "Fleet tidak valid"
)

// Limits of the schemas.
const (
	maxVia   = 8
	maxUnits = 40
	nameMin  = 3
	nameMax  = 80
	noteMax  = 300

	keyPrefix   = "body"
	typeObject  = "object"
	typeArray   = "array"
	typeNumber  = "number"
	typeString  = "string"
	typeBoolean = "boolean"
)

// Stops is routeStopsSchema after the parse: `via` is the empty list when the body had none.
type Stops struct {
	From string   `json:"from"`
	To   string   `json:"to"`
	Via  []string `json:"via"`
}

// CreateInput is createRouteSchema after the parse: the name is trimmed.
type CreateInput struct {
	Name  string `json:"name"`
	Stops Stops  `json:"stops"`
}

// SendTarget is sendRouteSchema after the parse: where to send the route. Note is trimmed; nil when not sent.
type SendTarget struct {
	UnitIDs []string `json:"unitIds"`
	FleetID *string  `json:"fleetId,omitempty"`
	Note    *string  `json:"note,omitempty"`
}

// zod makes the issues of one request, in its language.
type zod struct {
	ctx context.Context
	loc i18n.Locale
}

func newZod(ctx context.Context) zod { return zod{ctx: ctx, loc: i18n.LocaleFrom(ctx)} }

// issue is one finished text. path is the zod path joined with dots, empty for the root.
func (z zod) issue(path, id, en string) *huma.ErrorDetail {
	loc := keyPrefix
	if path != "" {
		loc += "." + path
	}
	text := id
	if z.loc == i18n.LocaleEN {
		text = en
	}
	return &huma.ErrorDetail{Location: loc, Message: text}
}

// custom is an issue with a message of the schema, translated by the catalogue.
func (z zod) custom(path, msg string) *huma.ErrorDetail {
	t := i18n.Tr(z.ctx, msg)
	return z.issue(path, t, t)
}

// received is zod's name of the JS type of a value; present is false for a missing key (undefined).
func received(v any, present bool) string {
	switch v.(type) {
	case nil:
		if !present {
			return "undefined"
		}
		return "null"
	case string:
		return typeString
	case bool:
		return typeBoolean
	case float64:
		return typeNumber
	case []any:
		return typeArray
	default:
		return typeObject
	}
}

// invalidType is zod's invalid_type. English always says "received undefined": the old zodMessage re-rendered the
// issue without its input (see httpx invalidType).
func (z zod) invalidType(path, expected string, v any, present bool) *huma.ErrorDetail {
	return z.issue(path,
		fmt.Sprintf("Input tidak valid: diharapkan %s, diterima %s", expected, received(v, present)),
		fmt.Sprintf("Invalid input: expected %s, received undefined", expected))
}

// tooBig is zod's too_big of a string (unit "karakter") or an array (unit "item"), inclusive limit.
func (z zod) tooBig(path, origin string, limit int) *huma.ErrorDetail {
	idUnit, enUnit := "karakter", "characters"
	if origin == typeArray {
		idUnit, enUnit = "item", "items"
	}
	return z.issue(path,
		fmt.Sprintf("Terlalu besar: diharapkan %s memiliki <=%d %s", origin, limit, idUnit),
		fmt.Sprintf("Too big: expected %s to have <=%d %s", origin, limit, enUnit))
}

// badJSON is parseJson's 400 for a body that is not JSON (an empty body too).
func badJSON(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
}

// object reads the body as a JSON object (z.object: anything else is invalid_type).
// shortcut: reading with encoding/json differs from JS for a number out of float64 range ("1e400") and a UTF-8 BOM; no
// real client sends them (same limit as material/schema.go).
func (z zod) object(raw []byte) (map[string]any, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, []error{badJSON(z.ctx)}
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, []error{z.invalidType("", typeObject, v, true)}
	}
	return m, nil
}

// pattern is z.string().regex(re, msg) of the value under key.
func (z zod) pattern(path string, m map[string]any, key string, re *regexp.Regexp, msg string) (string, *huma.ErrorDetail) {
	v, present := m[key]
	return z.matches(path, v, present, re, msg)
}

// matches is z.string().regex(re, msg) of a value: a missing value and another type are invalid_type.
func (z zod) matches(path string, v any, present bool, re *regexp.Regexp, msg string) (string, *huma.ErrorDetail) {
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(path, typeString, v, present)
	}
	if !re.MatchString(s) {
		return "", z.custom(path, msg)
	}
	return s, nil
}

// routeID is routeIdSchema.parse(id): a bare parse, so the old message has no "(path)".
func (z zod) routeID(raw string) []error {
	if routeIDRe.MatchString(raw) {
		return nil
	}
	return []error{z.custom("", msgRouteID)}
}

// via is `z.array(nodeId).max(8, msg).default([])`: the length is checked before the items.
func (z zod) via(m map[string]any, base string) ([]string, *huma.ErrorDetail) {
	v, present := m["via"]
	if !present {
		return []string{}, nil
	}
	path := base + "via"
	list, ok := v.([]any)
	if !ok {
		return nil, z.invalidType(path, typeArray, v, true)
	}
	if len(list) > maxVia {
		return nil, z.custom(path, msgMaxVia)
	}
	out := make([]string, len(list))
	for i, item := range list {
		s, e := z.matches(path+"."+strconv.Itoa(i), item, true, nodeRe, msgNode)
		if e != nil {
			return nil, e
		}
		out[i] = s
	}
	return out, nil
}

// stopsOf is routeStopsSchema over an object: from, to, via, then the refine (same start and end need a waypoint).
// base is "" for the preview body and "stops." inside the create body.
func (z zod) stopsOf(m map[string]any, base string) (Stops, *huma.ErrorDetail) {
	var s Stops
	var e *huma.ErrorDetail
	if s.From, e = z.pattern(base+"from", m, "from", nodeRe, msgNode); e != nil {
		return Stops{}, e
	}
	if s.To, e = z.pattern(base+"to", m, "to", nodeRe, msgNode); e != nil {
		return Stops{}, e
	}
	if s.Via, e = z.via(m, base); e != nil {
		return Stops{}, e
	}
	if s.From == s.To && len(s.Via) == 0 {
		return Stops{}, z.custom(base+"to", msgSameStops)
	}
	return s, nil
}

// stops is the body of POST /api/site/routes/preview.
func (z zod) stops(raw []byte) (Stops, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return Stops{}, errs
	}
	s, e := z.stopsOf(m, "")
	if e != nil {
		return Stops{}, []error{e}
	}
	return s, nil
}

// name is `z.string().trim().min(3, msg).max(80)`.
func (z zod) name(m map[string]any) (string, *huma.ErrorDetail) {
	v, present := m["name"]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType("name", typeString, v, present)
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < nameMin:
		return "", z.custom("name", msgName)
	case n > nameMax:
		return "", z.tooBig("name", typeString, nameMax)
	}
	return s, nil
}

// create is the body of POST /api/site/routes: name, then the nested stops.
func (z zod) create(raw []byte) (CreateInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateInput{}, errs
	}
	name, e := z.name(m)
	if e != nil {
		return CreateInput{}, []error{e}
	}
	v, present := m["stops"]
	sm, ok := v.(map[string]any)
	if !ok {
		return CreateInput{}, []error{z.invalidType("stops", typeObject, v, present)}
	}
	s, e := z.stopsOf(sm, "stops.")
	if e != nil {
		return CreateInput{}, []error{e}
	}
	return CreateInput{Name: name, Stops: s}, nil
}

// unitIDs is `z.array(unitIdSchema).max(40).default([])`: the length is checked before the items.
func (z zod) unitIDs(m map[string]any) ([]string, *huma.ErrorDetail) {
	v, present := m["unitIds"]
	if !present {
		return []string{}, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, z.invalidType("unitIds", typeArray, v, true)
	}
	if len(list) > maxUnits {
		return nil, z.tooBig("unitIds", typeArray, maxUnits)
	}
	out := make([]string, len(list))
	for i, item := range list {
		s, e := z.matches("unitIds."+strconv.Itoa(i), item, true, unitIDRe, msgUnitID)
		if e != nil {
			return nil, e
		}
		out[i] = s
	}
	return out, nil
}

// note is `z.string().trim().max(300).optional()`.
func (z zod) note(m map[string]any) (*string, *huma.ErrorDetail) {
	v, present := m["note"]
	if !present {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, z.invalidType("note", typeString, v, true)
	}
	s = jsstr.Trim(s)
	if jsstr.CodePoints(s) > noteMax {
		return nil, z.tooBig("note", typeString, noteMax)
	}
	return &s, nil
}

// send is the body of POST /api/site/routes/{id}/send: unitIds, fleetId, note, then the refine (a unit or a fleet).
func (z zod) send(raw []byte) (SendTarget, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return SendTarget{}, errs
	}
	var t SendTarget
	var e *huma.ErrorDetail
	if t.UnitIDs, e = z.unitIDs(m); e != nil {
		return SendTarget{}, []error{e}
	}
	if _, given := m["fleetId"]; given {
		var fleet string
		if fleet, e = z.pattern("fleetId", m, "fleetId", fleetIDRe, msgFleetID); e != nil {
			return SendTarget{}, []error{e}
		}
		t.FleetID = &fleet
	}
	if t.Note, e = z.note(m); e != nil {
		return SendTarget{}, []error{e}
	}
	if len(t.UnitIDs) == 0 && t.FleetID == nil {
		return SendTarget{}, []error{z.custom("unitIds", msgPickTarget)}
	}
	return t, nil
}
