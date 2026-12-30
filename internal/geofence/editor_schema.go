package geofence

// The request schemas of the Site Editor geofences: createGeofenceSchema, updateGeofenceSchema and geofenceIdSchema
// (M:geofences/geofences.schema.ts). The old zod parse is done by hand, field by field in schema order, and the first
// issue wins like `err.issues[0]`. The two unions (geometry Polygon | MultiPolygon, shape polygon | circle) follow zod
// 4.6.7's rule: the issues of the one option that has only "continue" issues (number bounds, too few points, the
// closed-ring refine), otherwise one "Input tidak valid" at the union. An array that is too long, a wrong type or a tuple
// of the wrong length stops an option. testdata/editor-zod.json (made by testdata/editor-zod-oracle.mjs from the old
// schemas run with zod 4.6.7) checks every rule below. The body is read from RawBody, not by Huma, because zod's texts
// differ from Huma's.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// Geofence types (GEOFENCE_TYPES) and the id prefix of each (ID_PREFIX).
const (
	typeLoading     = "loading"
	typeDumping     = "dumping"
	typeSpeedZone   = "speed_zone"
	typeDestination = "destination"
)

var (
	geofenceTypes = []string{typeLoading, typeDumping, "checkpoint", typeSpeedZone, "restricted", "facility", typeDestination}
	// updateTypes is `fields.type.exclude(['destination'])`: a destination box is only made by create with a parentId.
	updateTypes = geofenceTypes[:len(geofenceTypes)-1]
	idPrefix    = map[string]string{
		typeLoading: "GF-LZ", typeDumping: "GF-DZ", "checkpoint": "GF-CP", typeSpeedZone: "GF-SZ",
		"restricted": "GF-RZ", "facility": "GF-FC", typeDestination: "GF-DS",
	}
)

// Limits of the schemas.
const (
	nameMin, nameMax         = 3, 80
	speedMin, speedMax       = 5, 80
	materialMax              = 20
	ringMin, ringMax         = 4, 201
	polygonsMin, polygonsMax = 1, 8
	radiusMin, radiusMax     = 10, 2000
	pointLen                 = 2 // [lon, lat]
	loadMinMin, loadMinMax   = 0.5, 30
	targetMax                = 1_000_000
)

// Messages of the schema (translated by the catalogue) and the patterns.
const (
	msgID        = "ID geofence tidak valid"
	msgOpenRing  = "Polygon belum tertutup. Tutup bentuk dengan klik titik pertama"
	msgName      = "Nama minimal 3 huruf"
	msgLoader    = "Excavator tidak valid"
	msgNeedLimit = "Zona batas kecepatan wajib punya batas kecepatan"
	msgParent    = "Kotak antrean wajib punya area kerja"
	msgNode      = "Titik tidak valid"
	msgNothing   = "Tidak ada yang diubah"
	msgLoadMin   = "Waktu muat minimal 0,5 menit"
	msgLoadMax   = "Waktu muat maksimal 30 menit"
	msgUrgType   = "Request material hanya untuk dumping point"
	msgUrgMat    = "Request material wajib punya material"
	msgUrgTarget = "Target hanya untuk request material"

	keyLoadMin  = "loadMin"
	keyUrgent   = "urgent"
	keyTarget   = "urgentTarget"
	keyMoveEnd  = "moveRoadEnd"
	keyParentID = "parentId"

	keyName     = "name"
	keyType     = "type"
	jsonNull    = "null"
	keySpeed    = "speedLimitKmh"
	keyMaterial = "materialCode"
	keyLoader   = "loaderUnitId"
	keyActive   = "isActive"
	keyGeometry = "geometry"
	keyShape    = "shape"
	keyNode     = "nodeId"
	keyConfirm  = "confirmRouteChange"
	keyExpect   = "expectUpdatedAt"
	keyKind     = "kind"

	geomPolygon = "Polygon"
	geomMulti   = "MultiPolygon"
	shapeCircle = "circle"
	shapePoly   = "polygon"
)

var (
	idRe     = regexp.MustCompile(`^GF-[A-Z0-9-]+$`)
	unitIDRe = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`) // UNIT_ID_RE (S:domain-enums.ts:52)
	nodeRe   = regexp.MustCompile(`^[A-Z0-9_]{2,12}$`)
	// z.iso.datetime({ offset: true }) of zod 4.6.7 (regexes.ts datetime): seconds required, Z or +hh:mm.
	datetimeRe      = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))T(?:(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|([+-](?:[01]\d|2[0-3]):[0-5]\d)))$`)
	invalidUnion    = zodx.Issue{ID: "Input tidak valid", EN: "Invalid input"}
	invalidDatetime = zodx.Issue{ID: "tanggal dan waktu format ISO tidak valid", EN: "Invalid ISO datetime"}
)

// Geometry is the parsed geometry (a Polygon has one polygon). Marshal gives what JSON.stringify gave the SQL.
type Geometry struct {
	Type        string
	Coordinates [][][][2]jsjson.Num // polygons > one ring > points
}

// MarshalJSON writes {"type", "coordinates"} with a Polygon's single polygon unwrapped.
func (g Geometry) MarshalJSON() ([]byte, error) {
	var coords any = g.Coordinates
	if g.Type == geomPolygon && len(g.Coordinates) == 1 {
		coords = g.Coordinates[0]
	}
	return json.Marshal(struct {
		Type        string `json:"type"`
		Coordinates any    `json:"coordinates"`
	}{g.Type, coords})
}

// Shape is props.shape: {kind: "polygon"} or {kind: "circle", center, radiusM}.
type Shape struct {
	Kind    string         `json:"kind"`
	Center  *[2]jsjson.Num `json:"center,omitempty"`
	RadiusM *jsjson.Num    `json:"radiusM,omitempty"`
}

// CreateInput is createGeofenceSchema after parse (defaults filled).
type CreateInput struct {
	Name          string
	Type          string
	SpeedLimitKmh *int16
	MaterialCode  *string
	LoaderUnitID  *string
	LoadMin       *jsjson.Num
	IsActive      bool
	Urgent        bool
	UrgentTarget  *Target
	Geometry      Geometry
	Shape         Shape
	ParentID      *string
}

// Target is urgentTarget after parse: {unit, value}, other keys dropped.
type Target struct {
	Unit  string     `json:"unit"`
	Value jsjson.Num `json:"value"`
}

// Opt is an optional nullable patch field: Set false when the key was not sent, Val nil for a sent null.
type Opt[T any] struct {
	Set bool
	Val *T
}

// UpdateInput is updateGeofenceSchema after parse. Keys are the sent keys of the patch in schema order (Object.keys of
// the zod result), without expectUpdatedAt, nodeId, confirmRouteChange and moveRoadEnd.
type UpdateInput struct {
	Name               *string
	Type               *string
	SpeedLimitKmh      Opt[int16]
	MaterialCode       Opt[string]
	LoaderUnitID       Opt[string]
	LoadMin            Opt[jsjson.Num]
	IsActive           *bool
	Urgent             *bool
	UrgentTarget       Opt[Target]
	Geometry           *Geometry
	Shape              *Shape
	NodeID             Opt[string]
	ConfirmRouteChange bool
	MoveRoadEnd        *bool
	ExpectUpdatedAt    *time.Time
	Keys               []string
}

// zIssue is one issue with its zod path; abort is an issue without `continue: true` (it stops a union option).
type zIssue struct {
	path  string
	is    zodx.Issue
	abort bool
}

// coll gathers the issues of one union option in zod's order. ctx carries the site whose box the points must lie in.
type coll struct {
	ctx    context.Context
	issues []zIssue
}

func (c *coll) add(path string, is zodx.Issue, abort bool) {
	c.issues = append(c.issues, zIssue{path, is, abort})
}

func (c *coll) aborted() bool {
	return slices.ContainsFunc(c.issues, func(i zIssue) bool { return i.abort })
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// typeOf is zod's `received` name; present false is a missing key.
func typeOf(v any, present bool) string {
	if !present {
		return "undefined"
	}
	return zodx.JSType(v)
}

// number is z.number(): another type or a number that is not finite stops the option.
func (c *coll) number(path string, v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsInf(f, 0) {
		c.add(path, zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v)), true)
		return 0, false
	}
	return f, true
}

// coord is siteLon or siteLat: a point outside the site continues.
func (c *coll) coord(path string, v any, inSite func(context.Context, float64) bool) (jsjson.Num, bool) {
	f, ok := c.number(path, v)
	if ok && !inSite(c.ctx, f) {
		c.add(path, sitestate.OutsideSite, false)
	}
	return jsjson.Num(f), ok
}

// num is z.number().min(lo).max(hi): the bounds continue.
func (c *coll) num(path string, v any, lo, hi float64) (jsjson.Num, bool) {
	f, ok := c.number(path, v)
	if !ok {
		return 0, false
	}
	switch {
	case f < lo:
		c.add(path, zodx.NumBound(zodx.TypeNumber, ">=", fmtNum(lo)), false)
	case f > hi:
		c.add(path, zodx.NumBound(zodx.TypeNumber, "<=", fmtNum(hi)), false)
	}
	return jsjson.Num(f), true
}

func fmtNum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// tupleLen is the length rule of z.tuple: not an array or another length stops the option.
func (c *coll) tupleLen(path string, v any, n int) ([]any, bool) {
	arr, ok := v.([]any)
	if !ok {
		c.add(path, zodx.InvalidType("tuple", zodx.JSType(v)), true)
		return nil, false
	}
	if len(arr) != n {
		c.add(path, invalidUnion, true) // the text is never shown: the union answers "Input tidak valid"
		return nil, false
	}
	return arr, true
}

// position is z.tuple([lon, lat]).
func (c *coll) position(path string, v any) ([2]jsjson.Num, bool) {
	arr, ok := c.tupleLen(path, v, pointLen)
	if !ok {
		return [2]jsjson.Num{}, false
	}
	lon, ok1 := c.coord(join(path, "0"), arr[0], sitestate.LonInSite)
	lat, ok2 := c.coord(join(path, "1"), arr[1], sitestate.LatInSite)
	return [2]jsjson.Num{lon, lat}, ok1 && ok2
}

// ring is ringSchema: every point, then min 4 (continues), max 201 (stops), then the closed-ring refine when nothing
// stopped so far.
func (c *coll) ring(path string, v any) [][2]jsjson.Num {
	arr, ok := v.([]any)
	if !ok {
		c.add(path, zodx.InvalidType("array", zodx.JSType(v)), true)
		return nil
	}
	start := len(c.issues)
	out := make([][2]jsjson.Num, len(arr))
	for i, p := range arr {
		out[i], _ = c.position(join(path, strconv.Itoa(i)), p)
	}
	if len(arr) < ringMin {
		c.add(path, arrBound(false, ringMin), false)
	}
	if len(arr) > ringMax {
		c.add(path, arrBound(true, ringMax), true)
	}
	if slices.ContainsFunc(c.issues[start:], func(i zIssue) bool { return i.abort }) {
		return out
	}
	if len(out) == 0 || out[0] != out[len(out)-1] {
		c.add(path, zodx.Issue{ID: msgOpenRing, EN: msgOpenRing}, false) // custom: translated when rendered
	}
	return out
}

// arrBound is too_small / too_big of an array length.
func arrBound(big bool, n int) zodx.Issue {
	op := strconv.Itoa(n)
	if big {
		return zodx.Issue{ID: "Terlalu besar: diharapkan array memiliki <=" + op + " item", EN: "Too big: expected array to have <=" + op + " items"}
	}
	return zodx.Issue{ID: "Terlalu kecil: diharapkan array memiliki >=" + op + " item", EN: "Too small: expected array to have >=" + op + " items"}
}

// polygon is z.tuple([ringSchema]).
func (c *coll) polygon(path string, v any) [][][2]jsjson.Num {
	arr, ok := c.tupleLen(path, v, 1)
	if !ok {
		return nil
	}
	return [][][2]jsjson.Num{c.ring(join(path, "0"), arr[0])}
}

// geometry is z.union([polygonSchema, multiPolygonSchema]). It returns the first issue (nil when it parses).
func geometry(ctx context.Context, path string, v any, present bool) (Geometry, *zIssue) {
	m, ok := v.(map[string]any)
	if !present || !ok {
		return Geometry{}, &zIssue{path: path, is: invalidUnion}
	}
	kind, _ := m[keyType].(string)
	c := coll{ctx: ctx}
	g := Geometry{Type: kind}
	cp := join(path, "coordinates")
	switch kind {
	case geomPolygon:
		g.Coordinates = [][][][2]jsjson.Num{c.polygon(cp, m["coordinates"])}
	case geomMulti:
		arr, ok := m["coordinates"].([]any)
		if !ok {
			return Geometry{}, &zIssue{path: path, is: invalidUnion}
		}
		for i, p := range arr {
			g.Coordinates = append(g.Coordinates, c.polygon(join(cp, strconv.Itoa(i)), p))
		}
		if len(arr) < polygonsMin {
			c.add(cp, arrBound(false, polygonsMin), false)
		}
		if len(arr) > polygonsMax {
			c.add(cp, arrBound(true, polygonsMax), true)
		}
	default:
		return Geometry{}, &zIssue{path: path, is: invalidUnion}
	}
	return g, c.first(path)
}

// first is the answer of a union whose other options stopped: nil, its first issue, or "Input tidak valid" at the
// union when this option stopped too.
func (c *coll) first(path string) *zIssue {
	switch {
	case len(c.issues) == 0:
		return nil
	case c.aborted():
		return &zIssue{path: path, is: invalidUnion}
	}
	return &c.issues[0]
}

// shape is shapeSchema: {kind: 'polygon'} | {kind: 'circle', center, radiusM}. Other keys are dropped.
func shape(ctx context.Context, path string, v any) (Shape, *zIssue) {
	m, ok := v.(map[string]any)
	if !ok {
		return Shape{}, &zIssue{path: path, is: invalidUnion}
	}
	switch m[keyKind] {
	case shapePoly:
		return Shape{Kind: shapePoly}, nil
	case shapeCircle:
		c := coll{ctx: ctx}
		center, _ := c.position(join(path, "center"), m["center"])
		r, _ := c.num(join(path, "radiusM"), m["radiusM"], radiusMin, radiusMax)
		return Shape{Kind: shapeCircle, Center: &center, RadiusM: &r}, c.first(path)
	}
	return Shape{}, &zIssue{path: path, is: invalidUnion}
}

// ---- top level ----

// zod renders the first issue of one request in its language.
type zod struct{ ctx context.Context }

func (z zod) fail(i *zIssue) []error {
	is := i.is
	if slices.Contains(customMsgs, is.ID) {
		is = zodx.Custom(z.ctx, is.ID)
	}
	return is.At(z.ctx, zodx.Body, i.path)
}

// customMsgs are the messages of the schema: the catalogue translates them, not zod.
var customMsgs = []string{
	msgID, msgOpenRing, msgName, msgLoader, msgNeedLimit, msgParent, msgNode, msgNothing,
	msgLoadMin, msgLoadMax, msgUrgMat, msgUrgTarget,
}

func custom(path, msg string) *zIssue { return &zIssue{path: path, is: zodx.Issue{ID: msg, EN: msg}} }

func badJSON(ctx context.Context) []error {
	return []error{apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))}
}

// object reads the body like parseJson: not JSON is the 400 BAD_REQUEST, another JSON value is invalid_type at the root.
// Numbers are read like JSON.parse (one past the float64 range is +-Infinity).
func (z zod) object(raw []byte) (map[string]any, []error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, badJSON(z.ctx)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, badJSON(z.ctx)
	}
	v = jsNumbers(v)
	m, ok := v.(map[string]any)
	if !ok {
		return nil, zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(z.ctx, zodx.Body, "")
	}
	return m, nil
}

func jsNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		f, _ := strconv.ParseFloat(string(x), 64) //nolint:errcheck // a range error still returns +-Inf, like JS
		return f
	case []any:
		for i := range x {
			x[i] = jsNumbers(x[i])
		}
	case map[string]any:
		for k := range x {
			x[k] = jsNumbers(x[k])
		}
	}
	return v
}

func invalid(key, expected string, v any, present bool) *zIssue {
	return &zIssue{path: key, is: zodx.InvalidType(expected, typeOf(v, present))}
}

// name is z.string().trim().min(3, msg).max(80) (lengths in code points).
func name(m map[string]any) (string, *zIssue) {
	v, present := m[keyName]
	s, ok := v.(string)
	if !ok {
		return "", invalid(keyName, zodx.TypeString, v, present)
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < nameMin:
		return "", custom(keyName, msgName)
	case n > nameMax:
		return "", &zIssue{path: keyName, is: zodx.StrBound(true, nameMax)}
	}
	return s, nil
}

// enum is z.enum(values): a missing key, another type and another value read alike.
func enum(m map[string]any, key string, values []string) (string, *zIssue) {
	if s, ok := m[key].(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	return "", &zIssue{path: key, is: zodx.Enum(values)}
}

// speed is z.number().int().min(5).max(80).nullable() of a sent key.
func speed(m map[string]any) (*int16, *zIssue) {
	v := m[keySpeed]
	if v == nil {
		return nil, nil
	}
	f, ok := v.(float64)
	var is zodx.Issue
	switch {
	case !ok || math.IsInf(f, 0):
		is = zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v))
	case f != math.Trunc(f):
		is = zodx.InvalidType(zodx.TypeInt, zodx.TypeNumber)
	case f > zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, "<=", strconv.FormatInt(zodx.MaxSafeInt, 10))
	case f < -zodx.MaxSafeInt:
		is = zodx.NumBound(zodx.TypeInt, ">=", strconv.FormatInt(-zodx.MaxSafeInt, 10))
	case f < speedMin:
		is = zodx.NumBound(zodx.TypeNumber, ">=", strconv.Itoa(speedMin))
	case f > speedMax:
		is = zodx.NumBound(zodx.TypeNumber, "<=", strconv.Itoa(speedMax))
	default:
		n := int16(f)
		return &n, nil
	}
	return nil, &zIssue{path: keySpeed, is: is}
}

// nullableStr is z.string()...nullable() of a sent key; check is the rule of the string.
func nullableStr(m map[string]any, key string, check func(string) *zIssue) (*string, *zIssue) {
	v := m[key]
	if v == nil {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, invalid(key, zodx.TypeString, v, true)
	}
	if is := check(s); is != nil {
		return nil, is
	}
	return &s, nil
}

func material(s string) *zIssue {
	if jsstr.CodePoints(s) > materialMax {
		return &zIssue{path: keyMaterial, is: zodx.StrBound(true, materialMax)}
	}
	return nil
}

func pattern(key string, re *regexp.Regexp, msg string) func(string) *zIssue {
	return func(s string) *zIssue {
		if re.MatchString(s) {
			return nil
		}
		return custom(key, msg)
	}
}

func boolean(m map[string]any, key string) (bool, *zIssue) {
	v := m[key]
	b, ok := v.(bool)
	if !ok {
		return false, invalid(key, "boolean", v, true)
	}
	return b, nil
}

// loadMin is z.number().min(0.5, msg).max(30, msg).nullable() of a sent key.
func loadMin(m map[string]any) (*jsjson.Num, *zIssue) {
	v := m[keyLoadMin]
	if v == nil {
		return nil, nil
	}
	f, ok := v.(float64)
	switch {
	case !ok || math.IsInf(f, 0):
		return nil, &zIssue{path: keyLoadMin, is: zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v))}
	case f < loadMinMin:
		return nil, custom(keyLoadMin, msgLoadMin)
	case f > loadMinMax:
		return nil, custom(keyLoadMin, msgLoadMax)
	}
	n := jsjson.Num(f)
	return &n, nil
}

// urgentTarget is z.object({unit: z.enum(URGENT_TARGET_UNITS), value: z.number().positive().max(1e6)}).nullable() of
// a sent key: the unit issue comes before the value issue (key order).
func urgentTarget(m map[string]any) (*Target, *zIssue) {
	v := m[keyTarget]
	if v == nil {
		return nil, nil
	}
	o, ok := v.(map[string]any)
	if !ok {
		return nil, invalid(keyTarget, zodx.TypeObject, v, true)
	}
	unit, e := enum(o, "unit", mining.UrgentTargetUnits)
	if e != nil {
		e.path = join(keyTarget, e.path)
		return nil, e
	}
	path := join(keyTarget, "value")
	raw, present := o["value"]
	f, ok := raw.(float64)
	var is zodx.Issue
	switch {
	case !ok || math.IsInf(f, 0):
		return nil, invalid(path, zodx.TypeNumber, raw, present)
	case f <= 0:
		is = zodx.NumBound(zodx.TypeNumber, ">", "0")
	case f > targetMax:
		is = zodx.NumBound(zodx.TypeNumber, "<=", strconv.Itoa(targetMax))
	default:
		return &Target{Unit: unit, Value: jsjson.Num(f)}, nil
	}
	return nil, &zIssue{path: path, is: is}
}

// createGeofence is createGeofenceSchema.parse.
func (z zod) createGeofence(raw []byte) (CreateInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateInput{}, errs
	}
	in := CreateInput{IsActive: true, Shape: Shape{Kind: shapePoly}}
	var e *zIssue
	given := func(k string) bool { _, ok := m[k]; return ok }
	steps := []func(){
		func() { in.Name, e = name(m) },
		func() { in.Type, e = enum(m, keyType, geofenceTypes) },
		func() { in.SpeedLimitKmh, e = speed(m) },
		func() { in.MaterialCode, e = nullableStr(m, keyMaterial, material) },
		func() { in.LoaderUnitID, e = nullableStr(m, keyLoader, pattern(keyLoader, unitIDRe, msgLoader)) },
		func() { in.LoadMin, e = loadMin(m) },
		func() {
			if given(keyActive) {
				in.IsActive, e = boolean(m, keyActive)
			}
		},
		func() {
			if given(keyUrgent) {
				in.Urgent, e = boolean(m, keyUrgent)
			}
		},
		func() { in.UrgentTarget, e = urgentTarget(m) },
		func() { in.Geometry, e = geometry(z.ctx, keyGeometry, m[keyGeometry], given(keyGeometry)) },
		func() {
			if given(keyShape) {
				in.Shape, e = shape(z.ctx, keyShape, m[keyShape])
			}
		},
		func() { in.ParentID, e = nullableStr(m, keyParentID, pattern(keyParentID, idRe, msgID)) },
	}
	for _, step := range steps {
		if step(); e != nil {
			return CreateInput{}, z.fail(e)
		}
	}
	if e := createRefine(in); e != nil {
		return CreateInput{}, z.fail(e)
	}
	return in, nil
}

// createRefine is the refines of the create object, in order.
func createRefine(in CreateInput) *zIssue {
	switch {
	case in.Type == typeSpeedZone && in.SpeedLimitKmh == nil:
		return custom(keySpeed, msgNeedLimit)
	case (in.Type == typeDestination) != (in.ParentID != nil):
		return custom(keyParentID, msgParent)
	case in.Urgent && in.Type != typeDumping:
		// the old dictionary has no entry for this text, so zod's own English shows (kept)
		return &zIssue{path: keyUrgent, is: zodx.Issue{ID: msgUrgType, EN: invalidUnion.EN}}
	case in.Urgent && in.MaterialCode == nil:
		return custom(keyMaterial, msgUrgMat)
	case !in.Urgent && in.UrgentTarget != nil:
		return custom(keyTarget, msgUrgTarget)
	}
	return nil
}

// updateGeofence is updateGeofenceSchema.parse: every field optional, at least one besides expectUpdatedAt and
// confirmRouteChange.
func (z zod) updateGeofence(raw []byte) (UpdateInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return UpdateInput{}, errs
	}
	p := UpdateInput{Keys: []string{}} // Object.keys of a patch with only nodeId is [], not null
	var e *zIssue
	steps := []struct {
		key string
		run func()
	}{
		{keyName, func() { p.Name, e = ptr(name(m)) }},
		{keyType, func() { p.Type, e = ptr(enum(m, keyType, updateTypes)) }},
		// a sent key also marks its Opt as set (an issue returns before p is used)
		{keySpeed, func() { p.SpeedLimitKmh.Val, e = speed(m); p.SpeedLimitKmh.Set = true }},
		{keyMaterial, func() { p.MaterialCode.Val, e = nullableStr(m, keyMaterial, material); p.MaterialCode.Set = true }},
		{keyLoader, func() {
			p.LoaderUnitID.Val, e = nullableStr(m, keyLoader, pattern(keyLoader, unitIDRe, msgLoader))
			p.LoaderUnitID.Set = true
		}},
		{keyLoadMin, func() { p.LoadMin.Val, e = loadMin(m); p.LoadMin.Set = true }},
		{keyActive, func() { p.IsActive, e = ptr(boolean(m, keyActive)) }},
		{keyUrgent, func() { p.Urgent, e = ptr(boolean(m, keyUrgent)) }},
		{keyTarget, func() { p.UrgentTarget.Val, e = urgentTarget(m); p.UrgentTarget.Set = true }},
		{keyGeometry, func() { p.Geometry, e = ptr(geometry(z.ctx, keyGeometry, m[keyGeometry], true)) }},
		{keyShape, func() { p.Shape, e = ptr(shape(z.ctx, keyShape, m[keyShape])) }},
		{keyNode, func() {
			p.NodeID.Val, e = nullableStr(m, keyNode, pattern(keyNode, nodeRe, msgNode))
			p.NodeID.Set = true
		}},
		{keyConfirm, func() { p.ConfirmRouteChange, e = boolean(m, keyConfirm) }},
		{keyMoveEnd, func() { p.MoveRoadEnd, e = ptr(boolean(m, keyMoveEnd)) }},
		{keyExpect, func() { p.ExpectUpdatedAt, e = expectUpdatedAt(m[keyExpect]) }},
	}
	changes := false
	for _, st := range steps {
		if _, given := m[st.key]; !given {
			continue
		}
		if st.run(); e != nil {
			return UpdateInput{}, z.fail(e)
		}
		control := st.key == keyExpect || st.key == keyConfirm || st.key == keyMoveEnd
		if !control {
			changes = true
		}
		if !control && st.key != keyNode {
			p.Keys = append(p.Keys, st.key)
		}
	}
	if !changes {
		return UpdateInput{}, z.fail(custom("", msgNothing))
	}
	return p, nil
}

// ptr stores a parsed value of a patch field and passes the issue through.
func ptr[T any](v T, e *zIssue) (*T, *zIssue) {
	if e != nil {
		return nil, e
	}
	return &v, nil
}

// expectUpdatedAt is z.iso.datetime({ offset: true }), read like `new Date(s)` (milliseconds; more digits are cut).
func expectUpdatedAt(v any) (*time.Time, *zIssue) {
	s, ok := v.(string)
	if !ok {
		return nil, invalid(keyExpect, zodx.TypeString, v, true)
	}
	if !datetimeRe.MatchString(s) {
		return nil, &zIssue{path: keyExpect, is: invalidDatetime}
	}
	t, err := time.Parse(time.RFC3339Nano, cutFraction(s))
	if err != nil {
		return nil, &zIssue{path: keyExpect, is: invalidDatetime}
	}
	t = time.UnixMilli(t.UnixMilli()).UTC()
	return &t, nil
}

// cutFraction keeps at most 9 digits of the fraction of seconds (time.Parse reads no more; JS keeps 3).
func cutFraction(s string) string {
	const maxDigits = 9
	dot := strings.IndexByte(s, '.')
	if dot < 0 {
		return s
	}
	end := dot + 1
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end-dot-1 <= maxDigits {
		return s
	}
	return s[:dot+1+maxDigits] + s[end:]
}

// geofenceID is geofenceIdSchema.parse of the id in the URL (no path in the message).
func (z zod) geofenceID(raw string) []error {
	if idRe.MatchString(raw) {
		return nil
	}
	return z.fail(custom("", msgID))
}
