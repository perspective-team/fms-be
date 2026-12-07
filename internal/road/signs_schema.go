package road

// The request schemas of the road sign routes: createSignSchema, updateSignSchema, epsgSchema, importSchema and
// signIdSchema (M:roads/road-signs.schema.ts). The old zod parse is done by hand, field by field in schema order, and
// the first issue wins like `err.issues[0]`. Each issue is a huma.ErrorDetail with the final text in the request
// language, so httpx prints "Data yang dikirim tidak valid (path): text." The body is read from RawBody and not by
// Huma, because zod's own texts differ from Huma's. The rule helpers follow internal/material/schema.go.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// Wire values of SIGN_TYPES (S:road-signs.ts) and of the sign direction.
const (
	signText        = "text" // signSpeedLimit lives in editor_service.go
	keySpeedLimit   = "speedLimitKmh"
	keyIsActive     = "isActive"
	signDirBoth     = "both"
	signKeySignType = "signType"
)

// signRadix is the base of a 0x, 0o or 0b number literal (the letter, lower case).
var signRadix = map[byte]int{'x': hexBase, 'o': octBase, 'b': binBase}

// Bases of the number literals.
const (
	hexBase = 16
	octBase = 8
	binBase = 2
)

var (
	signTypes       = []string{signSpeedLimit, "uphill", "downhill", "sharp_curve", "intersection", "stop", "equipment_area", "dust", "no_overtaking", signText}
	signDirections  = []string{"forward", "reverse", signDirBoth}
	signImportKinds = []string{DxfKindSign, DxfKindSta}
	// dxfEPSG is DXF_EPSG: the coordinate systems a DXF file may use (UTM 50S, the site default, and its neighbours).
	dxfEPSG = []int{32750, 32749, 32650, 32651}
)

// Limits of the schemas.
const (
	signLimitMin    = 5  // limit: z.number().int().min(5).max(80)
	signLimitMax    = 80 // also checkSign's own range
	signLabelMax    = 40 // label: z.string().trim().min(1).max(40)
	signBlockMax    = 120
	signItemsMin    = 1
	signItemsMax    = 500
	signDefaultEPSG = 32750
	szMaxSafeInt    = 9007199254740991 // Number.MAX_SAFE_INTEGER, the bound of zod's .int()
	szBody          = "body"
	szObject        = "object"
	szNumber        = "number"
	szString        = "string"
	szBoolean       = "boolean"
	szInt           = "int"
	szArray         = "array"
	szNull          = "null"
	szUndefined     = "undefined"
)

// Site box a sign or an imported point must lie in (lon and lat of the schemas) and the texts of the limits.
const (
	signLonMin, signLonMax = 116.81, 116.89
	signLatMin, signLatMax = -0.65, -0.59
	signLonMinText         = "116.81"
	signLonMaxText         = "116.89"
	signLatMinText         = "-0.65"
	signLatMaxText         = "-0.59"
)

// Texts of the schema, Indonesian source texts translated through the catalogue.
const (
	msgNothingChanged = "Tidak ada yang diubah"
	msgSignID         = "ID rambu tidak valid"
	msgEPSG           = "Sistem koordinat tidak didukung"
)

// caseBit turns an ASCII letter to lower case.
const caseBit = 0x20

var signIDRe = regexp.MustCompile(`^RS-\d{4}$`)

// signCreate is CreateSignInput after zod: the direction defaulted.
type signCreate struct {
	Lon, Lat      float64
	SignType      string
	SpeedLimitKmh *int
	Label         *string
	Direction     string
}

// signPatch is UpdateSignInput: only the keys the body had, in schema order in Keys. A nullable field has two states
// besides absent (null and a value), so Set says it was given.
type signPatch struct {
	SignType      *string
	SpeedLimitKmh *int
	SpeedSet      bool
	Label         *string
	LabelSet      bool
	Direction     *string
	IsActive      *bool
	Keys          []string
}

// importItem is one row of the import: the preview row the user kept. SignType, SpeedLimitKmh and Label are
// optional.
type importItem struct {
	Kind          string
	Block         *string
	SignType      *string
	SpeedLimitKmh *int
	Label         *string
	Lon, Lat      float64
}

// signZod makes the issues of one request, in its language.
type signZod struct {
	ctx context.Context
	loc i18n.Locale
}

func newSignZod(ctx context.Context) signZod { return signZod{ctx: ctx, loc: i18n.LocaleFrom(ctx)} }

// issue is one finished text. path is the zod path joined with dots, empty for the root.
func (z signZod) issue(path, id, en string) *huma.ErrorDetail {
	loc := szBody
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
func (z signZod) custom(path, msg string) *huma.ErrorDetail {
	t := i18n.Tr(z.ctx, msg)
	return z.issue(path, t, t)
}

// received is zod's name of the JS type of a value; present is false for a missing key (undefined).
func szReceived(v any, present bool) string {
	switch v.(type) {
	case nil:
		if !present {
			return szUndefined
		}
		return szNull
	case string:
		return szString
	case bool:
		return szBoolean
	case float64:
		return szNumber
	case []any:
		return szArray
	default:
		return szObject
	}
}

// invalidTypeText is zod's invalid_type with the received name already known. English always says "received
// undefined": the old zodMessage re-rendered the issue without its input (see httpx invalidType).
func (z signZod) invalidTypeText(path, expected, got string) *huma.ErrorDetail {
	return z.issue(path,
		fmt.Sprintf("Input tidak valid: diharapkan %s, diterima %s", expected, got),
		fmt.Sprintf("Invalid input: expected %s, received undefined", expected))
}

func (z signZod) invalidType(path, expected string, v any, present bool) *huma.ErrorDetail {
	return z.invalidTypeText(path, expected, szReceived(v, present))
}

// bound is too_small (small true) or too_big of an inclusive limit. origin string counts characters, array items.
func (z signZod) bound(path string, small bool, origin, limit string) *huma.ErrorDetail {
	idHead, enHead, op := "Terlalu besar", "Too big", "<="
	if small {
		idHead, enHead, op = "Terlalu kecil", "Too small", ">="
	}
	switch origin {
	case szString:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan string memiliki %s%s karakter", idHead, op, limit),
			fmt.Sprintf("%s: expected string to have %s%s characters", enHead, op, limit))
	case szArray:
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan array memiliki %s%s item", idHead, op, limit),
			fmt.Sprintf("%s: expected array to have %s%s items", enHead, op, limit))
	}
	return z.issue(path,
		fmt.Sprintf("%s: diharapkan %s menjadi %s%s", idHead, origin, op, limit),
		fmt.Sprintf("%s: expected %s to be %s%s", enHead, origin, op, limit))
}

// invalidOption is zod's invalid_value of z.enum: the values are JSON quoted, joined with "|".
func (z signZod) invalidOption(path string, values []string) *huma.ErrorDetail {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	list := strings.Join(quoted, "|")
	return z.issue(path, "Pilihan tidak valid: diharapkan salah satu dari "+list, "Invalid option: expected one of "+list)
}

// enum is z.enum(values): a missing key, another type and another value are all invalid_value.
func (z signZod) enum(path string, v any, values []string) (string, *huma.ErrorDetail) {
	if s, ok := v.(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	return "", z.invalidOption(path, values)
}

// object reads a JSON value as a z.object: anything else is invalid_type.
func (z signZod) object(path string, v any, present bool) (map[string]any, *huma.ErrorDetail) {
	m, ok := v.(map[string]any)
	if !ok {
		return nil, z.invalidType(path, szObject, v, present)
	}
	return m, nil
}

// body reads the request body as a JSON object.
func (z signZod) body(raw []byte) (map[string]any, []error) {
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

// join is the zod path of a child.
func szJoin(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

// number is z.number().min(lo).max(hi) of lon and lat.
func (z signZod) number(path string, v any, present bool, lo, hi float64, loText, hiText string) (float64, *huma.ErrorDetail) {
	f, ok := v.(float64)
	switch {
	case !ok:
		return 0, z.invalidType(path, szNumber, v, present)
	case f < lo:
		return 0, z.bound(path, true, szNumber, loText)
	case f > hi:
		return 0, z.bound(path, false, szNumber, hiText)
	}
	return f, nil
}

// integer is z.number().int() with optional .min(lo).max(hi); zod 4 runs the checks in that order.
func (z signZod) integer(path string, v any, present bool, lo, hi *int) (int, *huma.ErrorDetail) {
	f, ok := v.(float64)
	switch {
	case !ok:
		return 0, z.invalidType(path, szNumber, v, present)
	case f != math.Trunc(f):
		return 0, z.invalidType(path, szInt, v, true)
	case f > szMaxSafeInt:
		return 0, z.bound(path, false, szInt, strconv.FormatInt(szMaxSafeInt, 10))
	case f < -szMaxSafeInt:
		return 0, z.bound(path, true, szInt, strconv.FormatInt(-szMaxSafeInt, 10))
	case lo != nil && f < float64(*lo):
		return 0, z.bound(path, true, szNumber, strconv.Itoa(*lo))
	case hi != nil && f > float64(*hi):
		return 0, z.bound(path, false, szNumber, strconv.Itoa(*hi))
	}
	return int(f), nil
}

// text is z.string().trim() with .min(lo) (0 for none) and .max(hi) on the trimmed text; trim false keeps the text.
func (z signZod) text(path string, v any, present, trim bool, lo, hi int) (string, *huma.ErrorDetail) {
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(path, szString, v, present)
	}
	if trim {
		s = jsstr.Trim(s)
	}
	switch n := jsstr.CodePoints(s); {
	case lo > 0 && n < lo:
		return "", z.bound(path, true, szString, strconv.Itoa(lo))
	case n > hi:
		return "", z.bound(path, false, szString, strconv.Itoa(hi))
	}
	return s, nil
}

// limitField is `limit` (int 5..80); nullable lets null through (the patch).
func (z signZod) limitField(path string, v any, present, nullable bool) (*int, *huma.ErrorDetail) {
	if v == nil && present && nullable {
		return nil, nil
	}
	lo, hi := signLimitMin, signLimitMax
	n, e := z.integer(path, v, present, &lo, &hi)
	if e != nil {
		return nil, e
	}
	return &n, nil
}

// labelField is `label` (trim, 1..40); nullable lets null through (the patch).
func (z signZod) labelField(path string, v any, present, nullable bool) (*string, *huma.ErrorDetail) {
	if v == nil && present && nullable {
		return nil, nil
	}
	s, e := z.text(path, v, present, true, 1, signLabelMax)
	if e != nil {
		return nil, e
	}
	return &s, nil
}

// create is createSignSchema.parse: lon, lat, signType, speedLimitKmh, label, direction (default both).
func (z signZod) create(raw []byte) (signCreate, []error) {
	m, errs := z.body(raw)
	if errs != nil {
		return signCreate{}, errs
	}
	var in signCreate
	var e *huma.ErrorDetail
	get := func(k string) (any, bool) { v, ok := m[k]; return v, ok }
	steps := []func(){
		func() {
			v, p := get("lon")
			in.Lon, e = z.number("lon", v, p, signLonMin, signLonMax, signLonMinText, signLonMaxText)
		},
		func() {
			v, p := get("lat")
			in.Lat, e = z.number("lat", v, p, signLatMin, signLatMax, signLatMinText, signLatMaxText)
		},
		func() { v, _ := get(signKeySignType); in.SignType, e = z.enum(signKeySignType, v, signTypes) },
		func() {
			if v, p := get(keySpeedLimit); p {
				in.SpeedLimitKmh, e = z.limitField(keySpeedLimit, v, p, false)
			}
		},
		func() {
			if v, p := get("label"); p {
				in.Label, e = z.labelField("label", v, p, false)
			}
		},
		func() {
			in.Direction = signDirBoth // default('both')
			if v, p := get("direction"); p {
				in.Direction, e = z.enum("direction", v, signDirections)
			}
		},
	}
	for _, step := range steps {
		if step(); e != nil {
			return signCreate{}, []error{e}
		}
	}
	return in, nil
}

// patch is updateSignSchema.parse: every field optional, nullable limit and label, at least one key given.
func (z signZod) patch(raw []byte) (signPatch, []error) {
	m, errs := z.body(raw)
	if errs != nil {
		return signPatch{}, errs
	}
	var p signPatch
	var e *huma.ErrorDetail
	for _, key := range []string{signKeySignType, keySpeedLimit, "label", "direction", keyIsActive} {
		v, given := m[key]
		if !given {
			continue
		}
		switch key {
		case signKeySignType:
			var s string
			if s, e = z.enum(key, v, signTypes); e == nil {
				p.SignType = &s
			}
		case keySpeedLimit:
			p.SpeedSet = true
			p.SpeedLimitKmh, e = z.limitField(key, v, true, true)
		case "label":
			p.LabelSet = true
			p.Label, e = z.labelField(key, v, true, true)
		case "direction":
			var s string
			if s, e = z.enum(key, v, signDirections); e == nil {
				p.Direction = &s
			}
		case keyIsActive:
			b, ok := v.(bool)
			if !ok {
				e = z.invalidType(key, szBoolean, v, true)
			} else {
				p.IsActive = &b
			}
		}
		if e != nil {
			return signPatch{}, []error{e}
		}
		p.Keys = append(p.Keys, key)
	}
	if len(p.Keys) == 0 { // refine: at least one key
		return signPatch{}, []error{z.custom("", msgNothingChanged)}
	}
	return p, nil
}

// signID is signIdSchema: z.string().regex(/^RS-\d{4}$/, 'ID rambu tidak valid'), parsed on its own (no path).
func (z signZod) signID(id string) []error {
	if signIDRe.MatchString(id) {
		return nil
	}
	return []error{z.custom("", msgSignID)}
}

// importBody is importSchema.parse: items (1 to 500), each a kind, a block (string or null, required), and the
// optional sign type, limit (any integer) and label (trim, at most 40), then lon and lat.
func (z signZod) importBody(raw []byte) ([]importItem, []error) {
	m, errs := z.body(raw)
	if errs != nil {
		return nil, errs
	}
	v, present := m["items"]
	list, ok := v.([]any)
	if !ok {
		return nil, []error{z.invalidType("items", szArray, v, present)}
	}
	// zod 4 checks the length of an array before it reads the items (the oracle: 501 items with a bad one say too_big)
	switch n := len(list); {
	case n < signItemsMin:
		return nil, []error{z.bound("items", true, szArray, strconv.Itoa(signItemsMin))}
	case n > signItemsMax:
		return nil, []error{z.bound("items", false, szArray, strconv.Itoa(signItemsMax))}
	}
	out := make([]importItem, 0, len(list))
	for i, raw := range list {
		it, e := z.importItem("items."+strconv.Itoa(i), raw)
		if e != nil {
			return nil, []error{e}
		}
		out = append(out, it)
	}
	return out, nil
}

func (z signZod) importItem(path string, raw any) (importItem, *huma.ErrorDetail) {
	m, e := z.object(path, raw, true)
	if e != nil {
		return importItem{}, e
	}
	var it importItem
	steps := []func(){
		func() { v, _ := m["kind"]; it.Kind, e = z.enum(szJoin(path, "kind"), v, signImportKinds) },
		func() { // block: z.string().max(120).nullable(): required, null allowed
			v, p := m["block"]
			if v == nil && p {
				return
			}
			var s string
			if s, e = z.text(szJoin(path, "block"), v, p, false, 0, signBlockMax); e == nil {
				it.Block = &s
			}
		},
		func() {
			if v, p := m[signKeySignType]; p {
				var s string
				if s, e = z.enum(szJoin(path, signKeySignType), v, signTypes); e == nil {
					it.SignType = &s
				}
			}
		},
		func() {
			if v, p := m[keySpeedLimit]; p {
				var n int
				if n, e = z.integer(szJoin(path, keySpeedLimit), v, p, nil, nil); e == nil {
					it.SpeedLimitKmh = &n
				}
			}
		},
		func() {
			if v, p := m["label"]; p {
				var s string
				if s, e = z.text(szJoin(path, "label"), v, p, true, 0, signLabelMax); e == nil {
					it.Label = &s
				}
			}
		},
		func() {
			v, p := m["lon"]
			it.Lon, e = z.number(szJoin(path, "lon"), v, p, signLonMin, signLonMax, signLonMinText, signLonMaxText)
		},
		func() {
			v, p := m["lat"]
			it.Lat, e = z.number(szJoin(path, "lat"), v, p, signLatMin, signLatMax, signLatMinText, signLatMaxText)
		},
	}
	for _, step := range steps {
		if step(); e != nil {
			return importItem{}, e
		}
	}
	return it, nil
}

var (
	signDecimalRe = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$`)
	signRadixRe   = regexp.MustCompile(`^0[xXoObB][0-9a-fA-F]+$`)
)

// signJSNumber is Number(s) of a string: white space trimmed, "" is 0, Infinity, 0x 0o 0b literals, decimals; else NaN.
func signJSNumber(s string) float64 {
	s = jsstr.Trim(s)
	switch {
	case s == "":
		return 0
	case s == "Infinity" || s == "+Infinity":
		return math.Inf(1)
	case s == "-Infinity":
		return math.Inf(-1)
	case signRadixRe.MatchString(s):
		n, err := strconv.ParseUint(s[2:], signRadix[s[1]|caseBit], 64)
		if err != nil {
			return math.NaN()
		}
		return float64(n)
	case signDecimalRe.MatchString(s):
		f, _ := strconv.ParseFloat(s, 64) // an overflow gives +-Inf, like JS
		return f
	}
	return math.NaN()
}

// epsg is epsgSchema.parse(form.get('epsg') ?? undefined): z.coerce.number().int().refine(in the list).default(32750).
// raw is nil when the field is missing; isFile says the field was a file part (Number(file) is NaN).
func (z signZod) epsg(raw *string, isFile bool) (int, []error) {
	if raw == nil && !isFile {
		return signDefaultEPSG, nil
	}
	f := math.NaN()
	if !isFile {
		f = signJSNumber(*raw)
	}
	switch {
	case math.IsNaN(f):
		return 0, []error{z.invalidTypeText("", szNumber, "NaN")}
	case math.IsInf(f, 0):
		return 0, []error{z.invalidTypeText("", szNumber, szNumber)} // zod names an infinite number "number"
	case f != math.Trunc(f):
		return 0, []error{z.invalidTypeText("", szInt, szNumber)}
	case math.Abs(f) > szMaxSafeInt:
		return 0, []error{z.bound("", f < 0, szInt, strconv.FormatInt(szMaxSafeInt*int64(math.Copysign(1, f)), 10))}
	case !slices.Contains(dxfEPSG, int(f)):
		return 0, []error{z.custom("", msgEPSG)}
	}
	return int(f), nil
}

// signValidation turns the first issue of a parse that does not run in Resolve into the old VALIDATION error. The
// issues of this file carry final texts and no path here (the epsg field is parsed on its own).
func signValidation(ctx context.Context, errs []error) *apperr.Error {
	text := i18n.Tr(ctx, "cek isian")
	var d *huma.ErrorDetail
	if len(errs) > 0 && errors.As(errs[0], &d) {
		text = d.Message
	}
	return apperr.New(apperr.CodeValidation, i18n.Tr(ctx, "Data yang dikirim tidak valid{0}: {1}.", "", text), nil)
}
