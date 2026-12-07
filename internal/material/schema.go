package material

// The request schemas of the material admin: materialCodeParam (M:materials.schema.ts:7), materialCreateSchema and
// materialPatchSchema (S:material.ts:68, :83). The old zod parse is done by hand, field by field in schema order, and
// the first issue wins like `err.issues[0]`. Each issue is a huma.ErrorDetail with the final text in the request
// language, so httpx prints it as "Data yang dikirim tidak valid (path): text." The body is read from RawBody and not
// by Huma, because zod's own texts (custom messages, "diterima undefined") differ from Huma's.

import (
	"context"
	"encoding/json"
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

// Wire values of the material enums (S:material.ts:7-15).
const (
	KindWaste   = "waste"
	KindProduct = "product"
	UnitBCM     = "BCM"
	UnitTON     = "TON"
	UnitWMT     = "WMT"
)

var (
	kinds  = []string{KindWaste, KindProduct}
	units  = []string{UnitBCM, UnitTON, UnitWMT}
	colors = []string{"chart-1", "chart-2", "chart-3", "chart-4", "chart-5", "chart-6"}
)

// codePattern is MATERIAL_CODE_RE (S:material.ts:17); JS and Go agree on `$` (end of text only).
const codePattern = `^[A-Z][A-Z0-9_]{1,9}$`

var codeRe = regexp.MustCompile(codePattern)

// Limits of the schema.
const (
	nameMin     = 2
	nameMax     = 60
	densityMax  = 10
	payloadMax  = 500
	sortMin     = 0
	sortMax     = 999
	modelIDMin  = 1
	maxSafeInt  = 9007199254740991 // Number.MAX_SAFE_INTEGER, the bound of zod's .int()
	keyPrefix   = "body"
	keyDensity  = "densityTPerBcm"
	typeObject  = "object"
	typeArray   = "array"
	typeNumber  = "number"
	typeString  = "string"
	typeBoolean = "boolean"
)

// MATERIAL_MSG (S:material.ts:30): Indonesian source texts, translated through the catalogue.
const (
	msgCode     = "Kode 2 sampai 10 karakter: huruf besar, angka, atau garis bawah, diawali huruf."
	msgName     = "Nama 2 sampai 60 karakter."
	msgUnitKind = "Waste pakai BCM atau TON. Product pakai TON atau WMT."
	msgPayload  = "Payload harus lebih dari 0 dan maksimal 500."
	msgDensity  = "Densitas harus lebih dari 0 dan maksimal 10 t/BCM."
	msgModelDup = "Model truk muncul dua kali di tabel payload."
	msgEmpty    = "Tidak ada yang diubah."
)

// unitAllowed is unitAllowed (S:material.ts:25): waste is BCM or TON, product is TON or WMT.
func unitAllowed(kind, unit string) bool {
	if kind == KindWaste {
		return unit == UnitBCM || unit == UnitTON
	}
	return kind == KindProduct && (unit == UnitTON || unit == UnitWMT)
}

// PayloadInput is one row of the payload table: nominal payload of a truck model for the material.
type PayloadInput struct {
	ModelID string  `json:"modelId"`
	Payload float64 `json:"payload"`
}

// CreateInput is MaterialCreateInput, after zod: code trimmed and upper case, defaults filled.
type CreateInput struct {
	Code           string         `json:"code"`
	Name           string         `json:"name"`
	Kind           string         `json:"kind"`
	Unit           string         `json:"unit"`
	DensityTPerBcm *float64       `json:"densityTPerBcm"`
	Color          string         `json:"color"`
	Sort           int16          `json:"sort"`
	IsActive       bool           `json:"isActive"`
	Payloads       []PayloadInput `json:"payloads"`
}

// PatchInput is MaterialPatchInput: only the fields the body had. Density has three states (absent, null, number),
// so DensitySet says it was given. Payloads nil means absent; an empty list clears the payloads.
type PatchInput struct {
	Name       *string
	Kind       *string
	Unit       *string
	Density    *float64
	DensitySet bool
	Color      *string
	Sort       *int16
	IsActive   *bool
	Payloads   *[]PayloadInput
}

// auditData is `{ ...patch }`: the given keys only (the order does not matter, the column is jsonb).
func (p PatchInput) auditData() map[string]any {
	d := map[string]any{}
	set := func(k string, v any, ok bool) {
		if ok {
			d[k] = v
		}
	}
	set("name", p.Name, p.Name != nil)
	set("kind", p.Kind, p.Kind != nil)
	set("unit", p.Unit, p.Unit != nil)
	set(keyDensity, p.Density, p.DensitySet)
	set("color", p.Color, p.Color != nil)
	set("sort", p.Sort, p.Sort != nil)
	set("isActive", p.IsActive, p.IsActive != nil)
	set("payloads", p.Payloads, p.Payloads != nil)
	return d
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

// custom is an issue with a message of the schema (MATERIAL_MSG), translated by the catalogue.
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

// bound is too_small (small true) or too_big of an inclusive limit. origin string counts characters.
func (z zod) bound(path string, small bool, origin, limit string) *huma.ErrorDetail {
	idHead, enHead, op := "Terlalu besar", "Too big", "<="
	if small {
		idHead, enHead, op = "Terlalu kecil", "Too small", ">="
	}
	if origin == typeString {
		return z.issue(path,
			fmt.Sprintf("%s: diharapkan string memiliki %s%s karakter", idHead, op, limit),
			fmt.Sprintf("%s: expected string to have %s%s characters", enHead, op, limit))
	}
	return z.issue(path,
		fmt.Sprintf("%s: diharapkan %s menjadi %s%s", idHead, origin, op, limit),
		fmt.Sprintf("%s: expected %s to be %s%s", enHead, origin, op, limit))
}

// invalidOption is zod's invalid_value of z.enum: the values are JSON quoted, joined with "|".
func (z zod) invalidOption(path string, values []string) *huma.ErrorDetail {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = strconv.Quote(v)
	}
	list := strings.Join(quoted, "|")
	return z.issue(path, "Pilihan tidak valid: diharapkan salah satu dari "+list, "Invalid option: expected one of "+list)
}

// badJSON is parseJson's 400 for a body that is not JSON (an empty body too).
func badJSON(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
}

// object reads the body as a JSON object (z.object: anything else is invalid_type).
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

// codeParam is materialCodeParam: z.string().regex(RE), no trim and no upper case (the URL is exact). Parsed on its
// own, so the old message has no "(path)".
func (z zod) codeParam(raw string) []error {
	if codeRe.MatchString(raw) {
		return nil
	}
	return []error{z.issue("",
		"String tidak valid: harus sesuai pola /"+codePattern+"/", "Invalid string: must match pattern /"+codePattern+"/")}
}

// codeBody is materialCodeSchema: trim, upper case, then the pattern with the schema's own message.
// shortcut: strings.ToUpper uses simple case mapping; JS toUpperCase also does full case mapping ("ß" to "SS", ligatures
// such as "ﬁ" to "FI"), which would turn such a code into a valid one. Other known gaps of reading the body with
// encoding/json instead of JS: a number out of float64 range ("1e400") is a parse error here (400 "not JSON") and
// Infinity in JS (a zod issue), and a UTF-8 BOM before the JSON is refused here while Request.json() strips it. No real
// client sends these; upgrade with x/text/cases and a BOM-trimming, range-tolerant decoder if one ever does.
func (z zod) codeBody(m map[string]any) (string, *huma.ErrorDetail) {
	s, e := z.str(m, "code")
	if e != nil {
		return "", e
	}
	s = strings.ToUpper(jsstr.Trim(s))
	if !codeRe.MatchString(s) {
		return "", z.custom("code", msgCode)
	}
	return s, nil
}

func (z zod) str(m map[string]any, key string) (string, *huma.ErrorDetail) {
	v, present := m[key]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(key, typeString, v, present)
	}
	return s, nil
}

// name is z.string().trim().min(2, msg).max(60, msg).
func (z zod) name(m map[string]any) (string, *huma.ErrorDetail) {
	s, e := z.str(m, "name")
	if e != nil {
		return "", e
	}
	s = jsstr.Trim(s)
	if n := jsstr.CodePoints(s); n < nameMin || n > nameMax {
		return "", z.custom("name", msgName)
	}
	return s, nil
}

// enum is z.enum(values): a missing key, another type and another value are all invalid_value.
func (z zod) enum(m map[string]any, key string, values []string) (string, *huma.ErrorDetail) {
	if s, ok := m[key].(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	return "", z.invalidOption(key, values)
}

// density is z.number(msg).positive(msg).max(10, msg).nullable(): every failure shows msg. A missing key (create:
// default(null)) and null both give nil.
func (z zod) density(m map[string]any) (*float64, *huma.ErrorDetail) {
	v := m[keyDensity]
	if v == nil {
		return nil, nil
	}
	f, isNum := v.(float64)
	if !isNum || !(f > 0) || f > densityMax {
		return nil, z.custom(keyDensity, msgDensity)
	}
	return &f, nil
}

// sort is z.number().int().min(0).max(999), zod 4 checks in that order.
func (z zod) sort(m map[string]any) (int16, *huma.ErrorDetail) {
	v, present := m["sort"]
	f, isNum := v.(float64)
	switch {
	case !isNum:
		return 0, z.invalidType("sort", typeNumber, v, present)
	case f != math.Trunc(f):
		return 0, z.invalidType("sort", "int", v, true)
	case f > maxSafeInt:
		return 0, z.bound("sort", false, "int", strconv.FormatInt(maxSafeInt, 10))
	case f < -maxSafeInt:
		return 0, z.bound("sort", true, "int", strconv.FormatInt(-maxSafeInt, 10))
	case f < sortMin:
		return 0, z.bound("sort", true, typeNumber, strconv.Itoa(sortMin))
	case f > sortMax:
		return 0, z.bound("sort", false, typeNumber, strconv.Itoa(sortMax))
	}
	return int16(f), nil
}

func (z zod) boolean(m map[string]any, key string) (bool, *huma.ErrorDetail) {
	v, present := m[key]
	b, ok := v.(bool)
	if !ok {
		return false, z.invalidType(key, typeBoolean, v, present)
	}
	return b, nil
}

// payloads is the payload table: an array of { modelId: string.min(1), payload: number } and the refine that a
// model appears once. The row objects strip unknown keys.
func (z zod) payloads(m map[string]any) ([]PayloadInput, *huma.ErrorDetail) {
	v, present := m["payloads"]
	list, ok := v.([]any)
	if !ok {
		return nil, z.invalidType("payloads", typeArray, v, present)
	}
	out := make([]PayloadInput, 0, len(list))
	seen := make(map[string]bool, len(list))
	for i, item := range list {
		path := "payloads." + strconv.Itoa(i)
		row, ok := item.(map[string]any)
		if !ok {
			return nil, z.invalidType(path, typeObject, item, true)
		}
		id, e := z.rowString(path, row)
		if e != nil {
			return nil, e
		}
		pv, isNum := row["payload"].(float64)
		if !isNum || !(pv > 0) || pv > payloadMax {
			return nil, z.custom(path+".payload", msgPayload)
		}
		out = append(out, PayloadInput{ModelID: id, Payload: pv})
		seen[id] = true
	}
	if len(seen) != len(out) {
		return nil, z.custom("payloads", msgModelDup)
	}
	return out, nil
}

// rowString is `modelId: z.string().min(1)` of one payload row.
func (z zod) rowString(path string, row map[string]any) (string, *huma.ErrorDetail) {
	v, present := row["modelId"]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(path+".modelId", typeString, v, present)
	}
	if jsstr.CodePoints(s) < modelIDMin {
		return "", z.bound(path+".modelId", true, typeString, strconv.Itoa(modelIDMin))
	}
	return s, nil
}

// create is materialCreateSchema.parse: fields in schema order, then the unit and kind pair.
func (z zod) create(raw []byte) (CreateInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return CreateInput{}, errs
	}
	var in CreateInput
	var e *huma.ErrorDetail
	steps := []func(){
		func() { in.Code, e = z.codeBody(m) },
		func() { in.Name, e = z.name(m) },
		func() { in.Kind, e = z.enum(m, "kind", kinds) },
		func() { in.Unit, e = z.enum(m, "unit", units) },
		func() { in.DensityTPerBcm, e = z.density(m) },
		func() { in.Color, e = z.enum(m, "color", colors) },
		func() { in.Sort, e = z.sort(m) },
		func() {
			in.IsActive = true // default(true)
			if _, given := m["isActive"]; given {
				in.IsActive, e = z.boolean(m, "isActive")
			}
		},
		func() {
			in.Payloads = []PayloadInput{} // default([])
			if _, given := m["payloads"]; given {
				in.Payloads, e = z.payloads(m)
			}
		},
	}
	for _, step := range steps {
		if step(); e != nil {
			return CreateInput{}, []error{e}
		}
	}
	if !unitAllowed(in.Kind, in.Unit) {
		return CreateInput{}, []error{z.custom("unit", msgUnitKind)}
	}
	return in, nil
}

// patch is materialPatchSchema.parse: every field optional, at least one given.
func (z zod) patch(raw []byte) (PatchInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return PatchInput{}, errs
	}
	var p PatchInput
	steps := []struct {
		key string
		run func() *huma.ErrorDetail
	}{
		{"name", func() *huma.ErrorDetail { return into(&p.Name)(z.name(m)) }},
		{"kind", func() *huma.ErrorDetail { return into(&p.Kind)(z.enum(m, "kind", kinds)) }},
		{"unit", func() *huma.ErrorDetail { return into(&p.Unit)(z.enum(m, "unit", units)) }},
		{keyDensity, func() *huma.ErrorDetail {
			var e *huma.ErrorDetail
			p.DensitySet = true
			p.Density, e = z.density(m)
			return e
		}},
		{"color", func() *huma.ErrorDetail { return into(&p.Color)(z.enum(m, "color", colors)) }},
		{"sort", func() *huma.ErrorDetail { return into(&p.Sort)(z.sort(m)) }},
		{"isActive", func() *huma.ErrorDetail { return into(&p.IsActive)(z.boolean(m, "isActive")) }},
		{"payloads", func() *huma.ErrorDetail { return into(&p.Payloads)(z.payloads(m)) }},
	}
	for _, st := range steps {
		if _, given := m[st.key]; !given {
			continue
		}
		if e := st.run(); e != nil {
			return PatchInput{}, []error{e}
		}
	}
	if len(p.auditData()) == 0 { // refine: at least one known key
		return PatchInput{}, []error{z.custom("", msgEmpty)}
	}
	return p, nil
}

// into stores a parsed value in a PatchInput pointer field and passes the issue through, so a step reads
// `into(&p.Name)(z.name(m))`.
func into[T any](dst **T) func(T, *huma.ErrorDetail) *huma.ErrorDetail {
	return func(v T, e *huma.ErrorDetail) *huma.ErrorDetail {
		if e == nil {
			*dst = &v
		}
		return e
	}
}
