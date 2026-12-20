package road

// The request schemas of the Site Editor roads and road points: createRoadSchema, updateRoadSchema, roadIdSchema
// (M:roads/roads.schema.ts) and createStaSchema, updateStaSchema, staIdSchema (M:roads/road-points.schema.ts). The old
// zod parse is done by hand, field by field in schema order, and the first issue wins like `err.issues[0]`. Each issue
// is a huma.ErrorDetail with the final text in the request language, so httpx prints it as "Data yang dikirim tidak
// valid (path): text." The body is read from RawBody and not by Huma, because zod's own texts differ from Huma's.
// testdata/editor-zod.json (made by testdata/editor-zod-oracle.mjs from the old schemas run with zod 4.6.7) checks
// every rule below. Gaps against JS, none reachable by a client that sends JSON: a UTF-8 BOM before the body is refused
// here (Request.json() strips it), and a lone surrogate escape ("\ud800") is replaced here, JS keeps it.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/geo"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// zod's names of the JS types and the root of an issue location.
const (
	edTypeObject  = "object"
	edTypeArray   = "array"
	edTypeNumber  = "number"
	edTypeString  = "string"
	edTypeBoolean = "boolean"
	edTypeTuple   = "tuple"
	edTypeInt     = "int"
	edBodyPath    = "body"
	edMaxSafeInt  = 9007199254740991 // Number.MAX_SAFE_INTEGER, the bound of zod's .int()
)

// Limits of the schemas.
const (
	roadNameMin      = 1
	roadNameMax      = 60
	roadSpeedMin     = 5
	roadSpeedMax     = 80
	widthMin         = 4
	widthMax         = 60
	coordsMin        = 2
	coordsMax        = 200  // a drawn road
	coordsEditMax    = 2000 // the hinges of a road moved in the editor (updateRoadSchema)
	edPointLen       = 2    // [lon, lat]
	staLabelMin      = 1
	staLabelMax      = 30
	roadDefaultKind  = "access"
	roadDefaultSpeed = 20
	roadDefaultWidth = 15
)

// The site box of the bodies (site-meta.json bounds plus some slack, like the geofences), as zod prints the limits.
const (
	lonMin, lonMax = 116.81, 116.89
	latMin, latMax = -0.65, -0.59
	lonMinText     = "116.81"
	lonMaxText     = "116.89"
	latMinText     = "-0.65"
	latMaxText     = "-0.59"
)

// ROAD_KINDS (M:roads/roads.schema.ts:4).
var roadKinds = []string{"haul", "rim", "ramp", "dump_ramp", "access"}

// Messages of the schemas (Indonesian source texts, translated through the catalogue).
const (
	msgRoadCode   = "Kode road 2 sampai 16 huruf/angka/strip, mis. JC-01"
	msgNothing    = "Tidak ada yang diubah"
	msgRoadID     = "ID ruas tidak valid"
	msgStaID      = "ID STA tidak valid"
	msgNodeID     = "ID simpul tidak valid"
	msgLonLat     = "Isi lon dan lat sekaligus"
	roadCodeRe    = `^[A-Z0-9][A-Z0-9-]{1,15}$`
	roadIDPattern = `^E[\w-]{1,10}$`
	staIDPattern  = `^STA-\d{4}$`
	nodeIDPattern = `^[A-Z0-9_-]{1,20}$`

	keyCoordinates  = "coordinates"
	keyConfirmRoute = "confirmRouteChange"
	keyColor        = "color"
)

var (
	roadCodeRegexp = regexp.MustCompile(roadCodeRe)
	roadIDRegexp   = regexp.MustCompile(roadIDPattern)
	staIDRegexp    = regexp.MustCompile(staIDPattern)
	nodeIDRegexp   = regexp.MustCompile(nodeIDPattern)
)

// WaypointColors is WAYPOINT_COLORS (M:shared/domain-enums.ts): the token names a way point may be drawn in,
// "gf-waypoint" is the default.
var WaypointColors = []string{"gf-waypoint", "chart-1", "chart-2", "chart-3", "chart-4", "chart-5", "chart-6"}

// editorZod makes the issues of one request, in its language.
type editorZod struct {
	ctx context.Context
	loc i18n.Locale
}

func newEditorZod(ctx context.Context) editorZod {
	return editorZod{ctx: ctx, loc: i18n.LocaleFrom(ctx)}
}

// issue is one finished text. path is the zod path joined with dots, empty for the root.
func (z editorZod) issue(path, id, en string) *huma.ErrorDetail {
	loc := edBodyPath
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
func (z editorZod) custom(path, msg string) *huma.ErrorDetail {
	t := i18n.Tr(z.ctx, msg)
	return z.issue(path, t, t)
}

// edReceived is zod's name of the JS type of a value; present is false for a missing key (undefined).
func edReceived(v any, present bool) string {
	switch v.(type) {
	case nil:
		if !present {
			return "undefined"
		}
		return "null"
	case string:
		return edTypeString
	case bool:
		return edTypeBoolean
	case float64:
		return edTypeNumber
	case []any:
		return edTypeArray
	default:
		return edTypeObject
	}
}

// invalidType is zod's invalid_type. English always says "received undefined": the old zodMessage re-rendered the
// issue without its input (see httpx invalidType).
func (z editorZod) invalidType(path, expected string, v any, present bool) *huma.ErrorDetail {
	return z.issue(path,
		fmt.Sprintf("Input tidak valid: diharapkan %s, diterima %s", expected, edReceived(v, present)),
		fmt.Sprintf("Invalid input: expected %s, received undefined", expected))
}

// bound is too_small (small true) or too_big of an inclusive limit. origin string counts characters, array counts items.
func (z editorZod) bound(path string, small bool, origin, limit string) *huma.ErrorDetail {
	idHead, enHead, op := "Terlalu besar", "Too big", "<="
	if small {
		idHead, enHead, op = "Terlalu kecil", "Too small", ">="
	}
	switch origin {
	case edTypeString:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan string memiliki %s%s karakter", idHead, op, limit),
			fmt.Sprintf("%s: expected string to have %s%s characters", enHead, op, limit))
	case edTypeArray:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan array memiliki %s%s item", idHead, op, limit),
			fmt.Sprintf("%s: expected array to have %s%s items", enHead, op, limit))
	}
	return z.issue(path,
		fmt.Sprintf("%s: diharapkan %s menjadi %s%s", idHead, origin, op, limit),
		fmt.Sprintf("%s: expected %s to be %s%s", enHead, origin, op, limit))
}

// invalidOption is zod's invalid_value of z.enum: the values are JSON quoted, joined with "|".
func (z editorZod) invalidOption(path string, values []string) *huma.ErrorDetail {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	list := strings.Join(quoted, "|")
	return z.issue(path, "Pilihan tidak valid: diharapkan salah satu dari "+list, "Invalid option: expected one of "+list)
}

// editorBadJSON is parseJson's 400 for a body that is not JSON (an empty body too).
func editorBadJSON(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
}

// object reads the body as a JSON object (z.object: anything else is invalid_type). Numbers are read like JSON.parse:
// one past the float64 range is +Infinity or -Infinity (the rules then refuse it), not a body that is not JSON.
func (z editorZod) object(raw []byte) (map[string]any, []error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, []error{editorBadJSON(z.ctx)}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // text after the value
		return nil, []error{editorBadJSON(z.ctx)}
	}
	v = edJSNumbers(v)
	m, ok := v.(map[string]any)
	if !ok {
		return nil, []error{z.invalidType("", edTypeObject, v, true)}
	}
	return m, nil
}

// edJSNumbers turns every json.Number of a decoded value into the float64 JS would hold (ParseFloat gives +-Inf with a
// range error).
func edJSNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, _ := strconv.ParseFloat(string(x), 64) //nolint:errcheck // a range error still returns +-Inf, like JS
		return f
	case []any:
		for i := range x {
			x[i] = edJSNumbers(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = edJSNumbers(x[k])
		}
	}
	return v
}

// ---- field rules ----

// str is z.string(): a missing key and another type are invalid_type.
func (z editorZod) str(m map[string]any, key string) (string, *huma.ErrorDetail) {
	v, present := m[key]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(key, edTypeString, v, present)
	}
	return s, nil
}

// trimmed is z.string().trim().min(lo).max(hi) with zod's own texts (lengths in code points).
func (z editorZod) trimmed(m map[string]any, key string, lo, hi int) (string, *huma.ErrorDetail) {
	s, e := z.str(m, key)
	if e != nil {
		return "", e
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < lo:
		return "", z.bound(key, true, edTypeString, strconv.Itoa(lo))
	case n > hi:
		return "", z.bound(key, false, edTypeString, strconv.Itoa(hi))
	}
	return s, nil
}

// roadCode is `z.string().trim().transform(toUpperCase).pipe(z.string().regex(RE, msg))`. Upper case is JS toUpperCase
// (full case mapping: "ß" is "SS"), not the simple mapping of strings.ToUpper.
func (z editorZod) roadCode(m map[string]any) (string, *huma.ErrorDetail) {
	s, e := z.str(m, "roadCode")
	if e != nil {
		return "", e
	}
	s = cases.Upper(language.Und).String(jsstr.Trim(s))
	if !roadCodeRegexp.MatchString(s) {
		return "", z.custom("roadCode", msgRoadCode)
	}
	return s, nil
}

// enum is z.enum(values): a missing key, another type and another value are all invalid_value.
func (z editorZod) enum(m map[string]any, key string, values []string) (string, *huma.ErrorDetail) {
	if s, ok := m[key].(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	return "", z.invalidOption(key, values)
}

// boolean is z.boolean().
func (z editorZod) boolean(m map[string]any, path, key string) (bool, *huma.ErrorDetail) {
	v, present := m[key]
	b, ok := v.(bool)
	if !ok {
		return false, z.invalidType(path, edTypeBoolean, v, present)
	}
	return b, nil
}

// number is z.number(): another type, a missing key and a number that is not finite are invalid_type.
func (z editorZod) number(path string, v any, present bool) (float64, *huma.ErrorDetail) {
	f, ok := v.(float64)
	if !ok || math.IsInf(f, 0) {
		return 0, z.invalidType(path, edTypeNumber, v, present)
	}
	return f, nil
}

// intRange is z.number().int().min(lo).max(hi) with zod's own texts, in zod 4's order of checks: the integer check
// (also the safe integer bounds), then min, then max.
func (z editorZod) intRange(m map[string]any, key string, lo, hi int) (int16, *huma.ErrorDetail) {
	v, present := m[key]
	f, e := z.number(key, v, present)
	switch {
	case e != nil:
		return 0, e
	case f != math.Trunc(f):
		return 0, z.invalidType(key, edTypeInt, v, true)
	case f > edMaxSafeInt:
		return 0, z.bound(key, false, edTypeInt, strconv.FormatInt(edMaxSafeInt, 10))
	case f < -edMaxSafeInt:
		return 0, z.bound(key, true, edTypeInt, strconv.FormatInt(-edMaxSafeInt, 10))
	case f < float64(lo):
		return 0, z.bound(key, true, edTypeNumber, strconv.Itoa(lo))
	case f > float64(hi):
		return 0, z.bound(key, false, edTypeNumber, strconv.Itoa(hi))
	}
	return int16(f), nil
}

// inBox is z.number().min(lo).max(hi) of a longitude or latitude at path.
func (z editorZod) inBox(path string, v any, present bool, lo, hi float64, loText, hiText string) (float64, *huma.ErrorDetail) {
	f, e := z.number(path, v, present)
	switch {
	case e != nil:
		return 0, e
	case f < lo:
		return 0, z.bound(path, true, edTypeNumber, loText)
	case f > hi:
		return 0, z.bound(path, false, edTypeNumber, hiText)
	}
	return f, nil
}

func (z editorZod) lon(path string, v any, present bool) (float64, *huma.ErrorDetail) {
	return z.inBox(path, v, present, lonMin, lonMax, lonMinText, lonMaxText)
}

func (z editorZod) lat(path string, v any, present bool) (float64, *huma.ErrorDetail) {
	return z.inBox(path, v, present, latMin, latMax, latMinText, latMaxText)
}

// coordinates is `z.array(z.tuple([lon, lat])).min(2).max(hi)`. The issues of the elements come before those of the
// length (zod parses the items first), and a tuple of the wrong length stops at its own issue.
func (z editorZod) coordinates(m map[string]any, hi int) ([]geo.LonLat, *huma.ErrorDetail) {
	v, present := m[keyCoordinates]
	list, ok := v.([]any)
	if !ok {
		return nil, z.invalidType(keyCoordinates, edTypeArray, v, present)
	}
	out := make([]geo.LonLat, 0, len(list))
	for i, item := range list {
		path := keyCoordinates + "." + strconv.Itoa(i)
		pt, ok := item.([]any)
		switch {
		case !ok:
			return nil, z.invalidType(path, edTypeTuple, item, true)
		case len(pt) < edPointLen:
			return nil, z.bound(path, true, edTypeArray, strconv.Itoa(edPointLen))
		case len(pt) > edPointLen:
			return nil, z.bound(path, false, edTypeArray, strconv.Itoa(edPointLen))
		}
		lon, e := z.lon(path+".0", pt[0], true)
		if e != nil {
			return nil, e
		}
		lat, e := z.lat(path+".1", pt[1], true)
		if e != nil {
			return nil, e
		}
		out = append(out, geo.LonLat{lon, lat})
	}
	switch n := len(out); {
	case n < coordsMin:
		return nil, z.bound(keyCoordinates, true, edTypeArray, strconv.Itoa(coordsMin))
	case n > hi:
		return nil, z.bound(keyCoordinates, false, edTypeArray, strconv.Itoa(hi))
	}
	return out, nil
}

// createRoad is createRoadSchema.parse: fields in schema order.
func (z editorZod) createRoad(raw []byte) (CreateRoadInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateRoadInput{}, errs
	}
	in := CreateRoadInput{Kind: roadDefaultKind, SpeedLimitKmh: roadDefaultSpeed, WidthM: roadDefaultWidth, TwoWay: true}
	var e *huma.ErrorDetail
	steps := []func(){
		func() { in.RoadCode, e = z.roadCode(m) },
		func() { in.RoadName, e = z.trimmed(m, "roadName", roadNameMin, roadNameMax) },
		func() {
			if _, given := m["kind"]; given {
				in.Kind, e = z.enum(m, "kind", roadKinds)
			}
		},
		func() {
			if _, given := m[keySpeedLimit]; given {
				in.SpeedLimitKmh, e = z.intRange(m, keySpeedLimit, roadSpeedMin, roadSpeedMax)
			}
		},
		func() {
			if _, given := m["widthM"]; given {
				in.WidthM, e = z.intRange(m, "widthM", widthMin, widthMax)
			}
		},
		func() {
			if _, given := m["twoWay"]; given {
				in.TwoWay, e = z.boolean(m, "twoWay", "twoWay")
			}
		},
		func() { in.Coordinates, e = z.coordinates(m, coordsMax) },
	}
	for _, step := range steps {
		if step(); e != nil {
			return CreateRoadInput{}, []error{e}
		}
	}
	return in, nil
}

// updateRoad is updateRoadSchema.parse: every field optional, at least one given.
func (z editorZod) updateRoad(raw []byte) (UpdateRoadInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return UpdateRoadInput{}, errs
	}
	var p UpdateRoadInput
	var e *huma.ErrorDetail
	steps := []struct {
		key string
		run func()
	}{
		{"roadName", func() { p.RoadName, e = edPtrOf(z.trimmed(m, "roadName", roadNameMin, roadNameMax)) }},
		{"kind", func() { p.Kind, e = edPtrOf(z.enum(m, "kind", roadKinds)) }},
		{keySpeedLimit, func() { p.SpeedLimitKmh, e = edPtrOf(z.intRange(m, keySpeedLimit, roadSpeedMin, roadSpeedMax)) }},
		{"widthM", func() { p.WidthM, e = edPtrOf(z.intRange(m, "widthM", widthMin, widthMax)) }},
		{"twoWay", func() { p.TwoWay, e = edPtrOf(z.boolean(m, "twoWay", "twoWay")) }},
		{keyIsActive, func() { p.IsActive, e = edPtrOf(z.boolean(m, keyIsActive, keyIsActive)) }},
		{keyCoordinates, func() { p.Coordinates, e = z.coordinates(m, coordsEditMax) }},
		{keyConfirmRoute, func() { p.ConfirmRouteChange, e = z.boolean(m, keyConfirmRoute, keyConfirmRoute) }},
	}
	for _, st := range steps {
		if _, given := m[st.key]; !given {
			continue
		}
		if st.run(); e != nil {
			return UpdateRoadInput{}, []error{e}
		}
		if st.key != keyConfirmRoute { // the audit keeps every key but the confirmation
			p.Fields = append(p.Fields, st.key)
		}
	}
	if len(p.Fields) == 0 { // refine: at least one key besides confirmRouteChange
		return UpdateRoadInput{}, []error{z.custom("", msgNothing)}
	}
	return p, nil
}

// MoveNodeInput is moveNodeSchema after parse: a new place (both or neither), a new colour, or both. ColorSet false is a
// colour not sent; Color nil with ColorSet is null (back to the default).
type MoveNodeInput struct {
	Lon, Lat           *float64
	Color              *string
	ColorSet           bool
	ConfirmRouteChange bool
}

// CreateNodeInput is createNodeSchema after parse: a point on a road and an optional colour (nil: none or null).
type CreateNodeInput struct {
	Lon, Lat float64
	Color    *string
}

// waypointColor is `z.enum(WAYPOINT_COLORS).nullable().optional()`: set is false for a key not sent.
func (z editorZod) waypointColor(m map[string]any) (c *string, set bool, e *huma.ErrorDetail) {
	v, given := m[keyColor]
	if !given {
		return nil, false, nil
	}
	if v == nil {
		return nil, true, nil
	}
	s, e := z.enum(m, keyColor, WaypointColors)
	if e != nil {
		return nil, false, e
	}
	return &s, true, nil
}

// optCoord is `lon.optional()` or `lat.optional()`.
func (z editorZod) optCoord(m map[string]any, key string, rule func(string, any, bool) (float64, *huma.ErrorDetail)) (*float64, *huma.ErrorDetail) {
	v, given := m[key]
	if !given {
		return nil, nil
	}
	return edPtrOf(rule(key, v, true))
}

// moveNode is moveNodeSchema.parse: lon, lat, color, confirmRouteChange, then the two refines.
func (z editorZod) moveNode(raw []byte) (MoveNodeInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return MoveNodeInput{}, errs
	}
	var in MoveNodeInput
	var e *huma.ErrorDetail
	if in.Lon, e = z.optCoord(m, "lon", z.lon); e != nil {
		return MoveNodeInput{}, []error{e}
	}
	if in.Lat, e = z.optCoord(m, "lat", z.lat); e != nil {
		return MoveNodeInput{}, []error{e}
	}
	if in.Color, in.ColorSet, e = z.waypointColor(m); e != nil {
		return MoveNodeInput{}, []error{e}
	}
	if _, given := m[keyConfirmRoute]; given {
		if in.ConfirmRouteChange, e = z.boolean(m, keyConfirmRoute, keyConfirmRoute); e != nil {
			return MoveNodeInput{}, []error{e}
		}
	}
	if (in.Lon == nil) != (in.Lat == nil) {
		return MoveNodeInput{}, []error{z.custom("", msgLonLat)}
	}
	if in.Lon == nil && !in.ColorSet {
		return MoveNodeInput{}, []error{z.custom("", msgNothing)}
	}
	return in, nil
}

// createNode is createNodeSchema.parse: lon, lat, color.
func (z editorZod) createNode(raw []byte) (CreateNodeInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateNodeInput{}, errs
	}
	var in CreateNodeInput
	var e *huma.ErrorDetail
	lonV, lonPresent := m["lon"]
	if in.Lon, e = z.lon("lon", lonV, lonPresent); e != nil {
		return CreateNodeInput{}, []error{e}
	}
	latV, latPresent := m["lat"]
	if in.Lat, e = z.lat("lat", latV, latPresent); e != nil {
		return CreateNodeInput{}, []error{e}
	}
	if in.Color, _, e = z.waypointColor(m); e != nil {
		return CreateNodeInput{}, []error{e}
	}
	return in, nil
}

// edPtrOf stores a parsed value for a patch field and passes the issue through, so a step reads `p.X, e = edPtrOf(rule())`.
func edPtrOf[T any](v T, e *huma.ErrorDetail) (*T, *huma.ErrorDetail) {
	if e != nil {
		return nil, e
	}
	return &v, nil
}

// createSta is createStaSchema.parse: lon, lat, then the optional label.
func (z editorZod) createSta(raw []byte) (CreateStaInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateStaInput{}, errs
	}
	var in CreateStaInput
	lonV, lonPresent := m["lon"]
	lon, e := z.lon("lon", lonV, lonPresent)
	if e != nil {
		return CreateStaInput{}, []error{e}
	}
	latV, latPresent := m["lat"]
	lat, e := z.lat("lat", latV, latPresent)
	if e != nil {
		return CreateStaInput{}, []error{e}
	}
	in.Lon, in.Lat = lon, lat
	if _, given := m["label"]; given {
		l, e := z.trimmed(m, "label", staLabelMin, staLabelMax)
		if e != nil {
			return CreateStaInput{}, []error{e}
		}
		in.Label = &l
	}
	return in, nil
}

// updateSta is updateStaSchema.parse: label and isActive, both optional, at least one given.
func (z editorZod) updateSta(raw []byte) (UpdateStaInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return UpdateStaInput{}, errs
	}
	var p UpdateStaInput
	if _, given := m["label"]; given {
		l, e := z.trimmed(m, "label", staLabelMin, staLabelMax)
		if e != nil {
			return UpdateStaInput{}, []error{e}
		}
		p.Label = &l
		p.Fields = append(p.Fields, "label")
	}
	if _, given := m[keyIsActive]; given {
		b, e := z.boolean(m, keyIsActive, keyIsActive)
		if e != nil {
			return UpdateStaInput{}, []error{e}
		}
		p.IsActive = &b
		p.Fields = append(p.Fields, keyIsActive)
	}
	if len(p.Fields) == 0 {
		return UpdateStaInput{}, []error{z.custom("", msgNothing)}
	}
	return p, nil
}

// idParam parses an id of the URL on its own, so the old message has no "(path)".
func (z editorZod) idParam(raw string, re *regexp.Regexp, msg string) []error {
	if re.MatchString(raw) {
		return nil
	}
	return []error{z.custom("", msg)}
}

// roadID is roadIdSchema.parse.
func (z editorZod) roadID(raw string) []error { return z.idParam(raw, roadIDRegexp, msgRoadID) }

// staID is staIdSchema.parse.
func (z editorZod) staID(raw string) []error { return z.idParam(raw, staIDRegexp, msgStaID) }

// nodeID is nodeIdSchema.parse.
func (z editorZod) nodeID(raw string) []error { return z.idParam(raw, nodeIDRegexp, msgNodeID) }
