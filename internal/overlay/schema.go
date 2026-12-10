package overlay

// The request schemas of the overlay routes (M:site-map/overlay.schema.ts): createOverlaySchema (with
// overlayDataSchema), updateOverlaySchema, overlayEpsgSchema and overlayIdSchema. The zod parse is done by hand in schema
// order and the first issue wins like `err.issues[0]`; each issue is a huma.ErrorDetail with the final text in the
// request language, so httpx prints "Data yang dikirim tidak valid (path): text." Proven by testdata/zod.json (the real
// zod 4.6.7 of the old repo). The helpers follow internal/road/signs_schema.go.
//
// zod 4 order rules the oracle showed: an array over its max answers too_big alone (items are not read); otherwise the
// items come first and too_small after them. A tuple checks its length before its items.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Epsgs is OVERLAY_EPSG: the UTM zones a design may use, 50N..53N and 50S..53S, in the old order (suggestZone tries
// them in this order).
var Epsgs = []int{32650, 32651, 32652, 32653, 32750, 32751, 32752, 32753}

// Limits and names of the schemas.
const (
	DefaultEpsg  = 32752 // .default(32752)
	maxItems     = 100_000
	nameMax      = 80
	fileNameMax  = 255
	lineMinVerts = 2
	tupleLen     = 2
	maxSafeInt   = 9007199254740991

	geomLine  = "LineString"
	geomPoint = "Point"
	typeFC    = "FeatureCollection"
	typeFeat  = "Feature"

	zBody      = "body"
	zObject    = "object"
	zNumber    = "number"
	zString    = "string"
	zBoolean   = "boolean"
	zArray     = "array"
	zTuple     = "tuple"
	zInt       = "int"
	zNull      = "null"
	zUndefined = "undefined"
	keyType    = "type"
	keyCoords  = "coordinates"

	msgEpsg = "Sistem koordinat tidak didukung"
	msgID   = "ID overlay tidak valid"
)

var idRe = regexp.MustCompile(`^OV-\d{4,}$`)

// Geometry is a LineString (two or more coordinates) or a Point (one), [lon, lat] each.
type Geometry struct {
	Type   string
	Coords [][2]float64
}

// Feature is one feature of a design: its elevation (nil for null) and its geometry.
type Feature struct {
	Elev     *float64
	Geometry Geometry
}

// CreateInput is CreateOverlayInput after zod: name and fileName trimmed, epsg coerced, unknown keys dropped.
type CreateInput struct {
	Name     string
	Epsg     int
	FileName string
	Features []Feature
}

type zodCtx struct {
	ctx context.Context
	loc i18n.Locale
}

func newZod(ctx context.Context) zodCtx { return zodCtx{ctx: ctx, loc: i18n.LocaleFrom(ctx)} }

func (z zodCtx) issue(path, id, en string) *huma.ErrorDetail {
	loc := zBody
	if path != "" {
		loc += "." + path
	}
	text := id
	if z.loc == i18n.LocaleEN {
		text = en
	}
	return &huma.ErrorDetail{Location: loc, Message: text}
}

func (z zodCtx) custom(path, msg string) *huma.ErrorDetail {
	t := i18n.Tr(z.ctx, msg)
	return z.issue(path, t, t)
}

func received(v any, present bool) string {
	switch v.(type) {
	case nil:
		if !present {
			return zUndefined
		}
		return zNull
	case string:
		return zString
	case bool:
		return zBoolean
	case float64:
		return zNumber
	case []any:
		return zArray
	default:
		return zObject
	}
}

// invalidTypeText is invalid_type; English always says "received undefined" (the old zodMessage re-rendered the issue
// without its input).
func (z zodCtx) invalidTypeText(path, expected, got string) *huma.ErrorDetail {
	return z.issue(path,
		fmt.Sprintf("Input tidak valid: diharapkan %s, diterima %s", expected, got),
		fmt.Sprintf("Invalid input: expected %s, received undefined", expected))
}

func (z zodCtx) invalidType(path, expected string, v any, present bool) *huma.ErrorDetail {
	return z.invalidTypeText(path, expected, received(v, present))
}

// bound is too_small (small) or too_big of an inclusive limit; origin string counts characters, array items.
func (z zodCtx) bound(path string, small bool, origin, limit string) *huma.ErrorDetail {
	idHead, enHead, op := "Terlalu besar", "Too big", "<="
	if small {
		idHead, enHead, op = "Terlalu kecil", "Too small", ">="
	}
	switch origin {
	case zString:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan string memiliki %s%s karakter", idHead, op, limit),
			fmt.Sprintf("%s: expected string to have %s%s characters", enHead, op, limit))
	case zArray:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan array memiliki %s%s item", idHead, op, limit),
			fmt.Sprintf("%s: expected array to have %s%s items", enHead, op, limit))
	}
	return z.issue(path,
		fmt.Sprintf("%s: diharapkan %s menjadi %s%s", idHead, origin, op, limit),
		fmt.Sprintf("%s: expected %s to be %s%s", enHead, origin, op, limit))
}

// literal is z.literal(want): anything else (a missing key too) is invalid_value.
func (z zodCtx) literal(path string, v any, want string) *huma.ErrorDetail {
	if s, ok := v.(string); ok && s == want {
		return nil
	}
	q := strconv.Quote(want)
	return z.issue(path, "Input tidak valid: diharapkan "+q, "Invalid input: expected "+q)
}

func join(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func (z zodCtx) object(path string, v any, present bool) (map[string]any, *huma.ErrorDetail) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, z.invalidType(path, zObject, v, present)
	}
	return m, nil
}

// body reads the request body as a JSON object (parseJson: a body that is not JSON is a 400).
func (z zodCtx) body(raw []byte) (map[string]any, []error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, []error{apperr.BadRequest(i18n.Tr(z.ctx, "Body permintaan bukan JSON yang valid."))}
	}
	m, e := z.object("", v, true)
	if e != nil {
		return nil, []error{e}
	}
	return m, nil
}

// text is z.string().trim().min(1).max(hi).
func (z zodCtx) text(path string, v any, present bool, hi int) (string, *huma.ErrorDetail) {
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(path, zString, v, present)
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < 1:
		return "", z.bound(path, true, zString, "1")
	case n > hi:
		return "", z.bound(path, false, zString, strconv.Itoa(hi))
	}
	return s, nil
}

var (
	decimalRe = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$`)
	radixRe   = regexp.MustCompile(`^0[xXoObB][0-9a-fA-F]+$`)
	radixBase = map[byte]int{'x': 16, 'X': 16, 'o': 8, 'O': 8, 'b': 2, 'B': 2} //nolint:mnd // number literal bases
)

// stringNumber is Number(s): white space trimmed, "" is 0, Infinity, 0x 0o 0b literals, decimals; else NaN.
func stringNumber(s string) float64 {
	s = jsstr.Trim(s)
	switch {
	case s == "":
		return 0
	case s == "Infinity" || s == "+Infinity":
		return math.Inf(1)
	case s == "-Infinity":
		return math.Inf(-1)
	case radixRe.MatchString(s):
		n, err := strconv.ParseUint(s[2:], radixBase[s[1]], 64)
		if err != nil {
			return math.NaN()
		}
		return float64(n)
	case decimalRe.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64) // an overflow gives +-Inf, like JS
		return f
	}
	return math.NaN()
}

// jsonNumber is Number(v) of a JSON value (z.coerce.number): null 0, booleans 1 and 0, an array through its string
// (empty "" is 0, one item its own string, more items have a comma: NaN), an object NaN.
func jsonNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		return stringNumber(x)
	case bool:
		if x {
			return 1
		}
		return 0
	case nil:
		return 0
	case []any:
		switch len(x) {
		case 0:
			return 0
		case 1:
			if s, ok := x[0].(string); ok {
				return stringNumber(s)
			}
			if x[0] == nil {
				return 0
			}
			if _, ok := x[0].(bool); ok { // String(true) is "true": NaN
				return math.NaN()
			}
			return jsonNumber(x[0]) // a number round-trips, a nested array recurses, an object is NaN
		}
	}
	return math.NaN()
}

// epsgNumber is overlayEpsgSchema after the coercion: z.number().int().refine(in Epsgs).
func (z zodCtx) epsgNumber(path string, f float64) (int, *huma.ErrorDetail) {
	switch {
	case math.IsNaN(f):
		return 0, z.invalidTypeText(path, zNumber, "NaN")
	case math.IsInf(f, 0):
		return 0, z.invalidTypeText(path, zNumber, zNumber) // zod names an infinite number "number"
	case f != math.Trunc(f):
		return 0, z.invalidTypeText(path, zInt, zNumber)
	case f > maxSafeInt:
		return 0, z.bound(path, false, zInt, strconv.FormatInt(maxSafeInt, 10))
	case f < -maxSafeInt:
		return 0, z.bound(path, true, zInt, strconv.FormatInt(-maxSafeInt, 10))
	case !slices.Contains(Epsgs, int(f)):
		return 0, z.custom(path, msgEpsg)
	}
	return int(f), nil
}

// FormEpsg is overlayEpsgSchema.parse(form.get('epsg') ?? undefined). raw is nil when the field is missing; isFile says
// the field was a file part (Number(file) is NaN). The issue has no path.
func FormEpsg(ctx context.Context, raw *string, isFile bool) (int, *apperr.Error) {
	if raw == nil && !isFile {
		return DefaultEpsg, nil
	}
	f := math.NaN()
	if !isFile {
		f = stringNumber(*raw)
	}
	n, e := newZod(ctx).epsgNumber("", f)
	if e != nil {
		return 0, validation(ctx, e)
	}
	return n, nil
}

// validation turns an issue of a parse outside Resolve into the old VALIDATION error (no path).
func validation(ctx context.Context, d *huma.ErrorDetail) *apperr.Error {
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", d.Message), nil)
}

// coord is z.tuple([z.number(), z.number()]): the length first, then the two numbers.
func (z zodCtx) coord(path string, v any, present bool) ([2]float64, *huma.ErrorDetail) {
	list, ok := v.([]any)
	if !ok {
		return [2]float64{}, z.invalidType(path, zTuple, v, present)
	}
	switch {
	case len(list) < tupleLen:
		return [2]float64{}, z.bound(path, true, zArray, strconv.Itoa(tupleLen))
	case len(list) > tupleLen:
		return [2]float64{}, z.bound(path, false, zArray, strconv.Itoa(tupleLen))
	}
	var c [2]float64
	for i, item := range list {
		f, ok := item.(float64)
		if !ok {
			return c, z.invalidType(join(path, strconv.Itoa(i)), zNumber, item, true)
		}
		c[i] = f
	}
	return c, nil
}

// geometry is the discriminated union on `type`: LineString (2 to 100000 coordinates) or Point.
func (z zodCtx) geometry(path string, v any, present bool) (Geometry, *huma.ErrorDetail) {
	m, e := z.object(path, v, present)
	if e != nil {
		return Geometry{}, e
	}
	t, _ := m[keyType].(string)
	cv, cp := m[keyCoords]
	cpath := join(path, keyCoords)
	switch t {
	case geomPoint:
		c, e := z.coord(cpath, cv, cp)
		return Geometry{Type: geomPoint, Coords: [][2]float64{c}}, e
	case geomLine:
		list, ok := cv.([]any)
		if !ok {
			return Geometry{}, z.invalidType(cpath, zArray, cv, cp)
		}
		if len(list) > maxItems {
			return Geometry{}, z.bound(cpath, false, zArray, strconv.Itoa(maxItems))
		}
		g := Geometry{Type: geomLine, Coords: make([][2]float64, len(list))}
		for i, item := range list {
			c, e := z.coord(join(cpath, strconv.Itoa(i)), item, true)
			if e != nil {
				return Geometry{}, e
			}
			g.Coords[i] = c
		}
		if len(list) < lineMinVerts {
			return Geometry{}, z.bound(cpath, true, zArray, strconv.Itoa(lineMinVerts))
		}
		return g, nil
	}
	return Geometry{}, z.issue(join(path, keyType), "Input tidak valid", "Invalid discriminator value. Expected 'LineString' | 'Point'")
}

// feature is one item of features: type "Feature", properties { elev: number | null }, geometry.
func (z zodCtx) feature(path string, v any) (Feature, *huma.ErrorDetail) {
	m, e := z.object(path, v, true)
	if e != nil {
		return Feature{}, e
	}
	if e := z.literal(join(path, keyType), m[keyType], typeFeat); e != nil {
		return Feature{}, e
	}
	ppath := join(path, "properties")
	pv, pp := m["properties"]
	props, e := z.object(ppath, pv, pp)
	if e != nil {
		return Feature{}, e
	}
	var f Feature
	switch ev, ep := props["elev"]; x := ev.(type) {
	case float64:
		f.Elev = &x
	case nil:
		if !ep {
			return Feature{}, z.invalidType(join(ppath, "elev"), zNumber, ev, ep)
		}
	default:
		return Feature{}, z.invalidType(join(ppath, "elev"), zNumber, ev, ep)
	}
	gv, gp := m["geometry"]
	f.Geometry, e = z.geometry(join(path, "geometry"), gv, gp)
	return f, e
}

// data is overlayDataSchema: type "FeatureCollection", features (at most 100000).
func (z zodCtx) data(v any, present bool) ([]Feature, *huma.ErrorDetail) {
	m, e := z.object("data", v, present)
	if e != nil {
		return nil, e
	}
	if e := z.literal("data.type", m[keyType], typeFC); e != nil {
		return nil, e
	}
	fv, fp := m["features"]
	list, ok := fv.([]any)
	if !ok {
		return nil, z.invalidType("data.features", zArray, fv, fp)
	}
	if len(list) > maxItems {
		return nil, z.bound("data.features", false, zArray, strconv.Itoa(maxItems))
	}
	out := make([]Feature, len(list))
	for i, item := range list {
		f, e := z.feature("data.features."+strconv.Itoa(i), item)
		if e != nil {
			return nil, e
		}
		out[i] = f
	}
	return out, nil
}

// create is createOverlaySchema.parse: name, epsg (coerced, default 32752), fileName, data.
func (z zodCtx) create(raw []byte) (CreateInput, []error) {
	m, errs := z.body(raw)
	if errs != nil {
		return CreateInput{}, errs
	}
	var in CreateInput
	var e *huma.ErrorDetail
	nv, np := m["name"]
	if in.Name, e = z.text("name", nv, np, nameMax); e != nil {
		return CreateInput{}, []error{e}
	}
	in.Epsg = DefaultEpsg
	if ev, ep := m["epsg"]; ep {
		if in.Epsg, e = z.epsgNumber("epsg", jsonNumber(ev)); e != nil {
			return CreateInput{}, []error{e}
		}
	}
	fv, fp := m["fileName"]
	if in.FileName, e = z.text("fileName", fv, fp, fileNameMax); e != nil {
		return CreateInput{}, []error{e}
	}
	dv, dp := m["data"]
	if in.Features, e = z.data(dv, dp); e != nil {
		return CreateInput{}, []error{e}
	}
	return in, nil
}

// patch is updateOverlaySchema.parse: { isVisible: boolean }.
func (z zodCtx) patch(raw []byte) (bool, []error) {
	m, errs := z.body(raw)
	if errs != nil {
		return false, errs
	}
	v, p := m["isVisible"]
	b, ok := v.(bool)
	if !ok {
		return false, []error{z.invalidType("isVisible", zBoolean, v, p)}
	}
	return b, nil
}

// id is overlayIdSchema.parse(rawId): z.string().regex(/^OV-\d{4,}$/), no path.
func (z zodCtx) id(id string) []error {
	if idRe.MatchString(id) {
		return nil
	}
	return []error{z.custom("", msgID)}
}
