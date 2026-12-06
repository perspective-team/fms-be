package master

// The request schemas of Master Data: unit, operator, delay code and quick message, create and update, and the key in
// the URL (A:lib/master-records.ts, masterKeyParam). The old zod parse is done by hand, field by field in schema order,
// and the first issue wins like `err.issues[0]`. Each issue is a huma.ErrorDetail with the final text in the request
// language, so httpx prints it as "Data yang dikirim tidak valid (path): text." The body is read from RawBody and not by
// Huma, because zod's own texts (custom messages, "diterima undefined") differ from Huma's. testdata/zod.json (made by
// testdata/zod-oracle.mjs from the old schemas run with zod 4.6.7) checks every rule below.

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

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// zod's names of the JS types.
const (
	typeObject  = "object"
	typeArray   = "array"
	typeNumber  = "number"
	typeString  = "string"
	typeBoolean = "boolean"
	bodyPath    = "body"
	keyUpdated  = "expectUpdatedAt"
)

// zod makes the issues of one request, in its language.
type zod struct {
	ctx context.Context
	loc i18n.Locale
}

func newZod(ctx context.Context) zod { return zod{ctx: ctx, loc: i18n.LocaleFrom(ctx)} }

// issue is one finished text. path is the zod path, empty for the root.
func (z zod) issue(path, id, en string) *huma.ErrorDetail {
	loc := bodyPath
	if path != "" {
		loc += "." + path
	}
	text := id
	if z.loc == i18n.LocaleEN {
		text = en
	}
	return &huma.ErrorDetail{Location: loc, Message: text}
}

// custom is an issue with a message of the schema (MASTER_MSG), translated by the catalogue.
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

// stringBound is zod's too_small or too_big of a string length (limits are inclusive).
func (z zod) stringBound(small bool, limit int) *huma.ErrorDetail {
	idHead, enHead, op := "Terlalu besar", "Too big", "<="
	if small {
		idHead, enHead, op = "Terlalu kecil", "Too small", ">="
	}
	n := strconv.Itoa(limit)
	return z.issue("",
		fmt.Sprintf("%s: diharapkan string memiliki %s%s karakter", idHead, op, n),
		fmt.Sprintf("%s: expected string to have %s%s characters", enHead, op, n))
}

// badJSON is parseJson's 400 for a body that is not JSON (an empty body too).
func badJSON(ctx context.Context) error {
	return apperr.BadRequest(i18n.Tr(ctx, "Body permintaan bukan JSON yang valid."))
}

// object reads the body as a JSON object (z.object: anything else is invalid_type). Numbers are read like JSON.parse:
// one past the float64 range is +Infinity or -Infinity (the rules then refuse it), not a body that is not JSON.
func (z zod) object(raw []byte) (map[string]any, []error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, []error{badJSON(z.ctx)}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) { // text after the value
		return nil, []error{badJSON(z.ctx)}
	}
	v = jsNumber(v)
	m, ok := v.(map[string]any)
	if !ok {
		return nil, []error{z.invalidType("", typeObject, v, true)}
	}
	for k, f := range m {
		m[k] = jsNumber(f)
	}
	return m, nil
}

// jsNumber turns a json.Number into the float64 JS would hold (ParseFloat gives +-Inf with a range error); other
// values pass through.
func jsNumber(v any) any {
	n, ok := v.(json.Number)
	if !ok {
		return v
	}
	f, _ := strconv.ParseFloat(string(n), 64) //nolint:errcheck // a range error still returns +-Inf, like JS
	return f
}

// keyParam is masterKeyParam.parse(raw).toUpperCase(): the regex, then 2 to 20 characters, parsed on its own, so the old
// message has no "(path)".
func (z zod) keyParam(raw string) (string, []error) {
	switch n := jsstr.CodePoints(raw); {
	case !keyRe.MatchString(raw):
		return "", []error{z.issue("",
			"String tidak valid: harus sesuai pola /"+keyPattern+"/", "Invalid string: must match pattern /"+keyPattern+"/")}
	case n < keyMin:
		return "", []error{z.stringBound(true, keyMin)}
	case n > keyMax:
		return "", []error{z.stringBound(false, keyMax)}
	}
	// shortcut: strings.ToUpper is simple case mapping; JS toUpperCase also maps "ß" to "SS". The key is ASCII (the
	// regex above), so it never matters here.
	return strings.ToUpper(raw), nil
}

// ---- field rules ----

// str is z.string(): a missing key and another type are invalid_type.
func (z zod) str(m map[string]any, key string) (string, *huma.ErrorDetail) {
	v, present := m[key]
	s, ok := v.(string)
	if !ok {
		return "", z.invalidType(key, typeString, v, present)
	}
	return s, nil
}

// null reports a key that is present with the JSON value null (`.nullable()` accepts it).
func null(m map[string]any, key string) bool {
	v, present := m[key]
	return present && v == nil
}

// idString is z.string().trim().toUpperCase().regex(re, msg).
// shortcut: strings.ToUpper is simple case mapping; JS toUpperCase also maps "ß" to "SS", which would not match the
// pattern either way (non-ASCII), so the result is the same message.
func (z zod) idString(m map[string]any, key string, re *regexp.Regexp, msg string) (string, *huma.ErrorDetail) {
	s, e := z.str(m, key)
	if e != nil {
		return "", e
	}
	s = strings.ToUpper(jsstr.Trim(s))
	if !re.MatchString(s) {
		return "", z.custom(key, msg)
	}
	return s, nil
}

// customString is z.string({ error: msg }).min(1, msg): any other type, a missing key and "" give msg.
func (z zod) customString(m map[string]any, key, msg string) (string, *huma.ErrorDetail) {
	s, ok := m[key].(string)
	if !ok || s == "" {
		return "", z.custom(key, msg)
	}
	return s, nil
}

// enum is z.enum(values, { error: msg }): every failure is msg.
func (z zod) enum(m map[string]any, key string, values []string, msg string) (string, *huma.ErrorDetail) {
	if s, ok := m[key].(string); ok && slices.Contains(values, s) {
		return s, nil
	}
	return "", z.custom(key, msg)
}

// boolean is z.boolean().
func (z zod) boolean(m map[string]any, key string) (bool, *huma.ErrorDetail) {
	v, present := m[key]
	b, ok := v.(bool)
	if !ok {
		return false, z.invalidType(key, typeBoolean, v, present)
	}
	return b, nil
}

// boolDefault is z.boolean().default(false): a missing key is false.
func (z zod) boolDefault(m map[string]any, key string) (bool, *huma.ErrorDetail) {
	if _, present := m[key]; !present {
		return false, nil
	}
	return z.boolean(m, key)
}

// number is z.number({ error: msgNumber }): another type and a missing key give "Isi angka.".
func (z zod) number(m map[string]any, key string) (float64, *huma.ErrorDetail) {
	f, ok := m[key].(float64)
	if !ok {
		return 0, z.custom(key, msgNumber)
	}
	return f, nil
}

// intIn is `.int(msg).min(lo, msg).max(hi, msg)` of a number that is already a number: one message for all three.
func (z zod) intIn(key string, f float64, lo, hi int, msg string) *huma.ErrorDetail {
	if f != math.Trunc(f) || f < float64(lo) || f > float64(hi) {
		return z.custom(key, msg)
	}
	return nil
}

// year is num().int().min(1990).max(2100).nullable().
func (z zod) year(m map[string]any) (*int16, *huma.ErrorDetail) {
	if null(m, "year") {
		return nil, nil
	}
	f, e := z.number(m, "year")
	if e == nil {
		e = z.intIn("year", f, yearMin, yearMax, msgYear)
	}
	if e != nil {
		return nil, e
	}
	y := int16(f)
	return &y, nil
}

// hmStart is num().min(0).max(999999).
func (z zod) hmStart(m map[string]any) (float64, *huma.ErrorDetail) {
	f, e := z.number(m, "hmStart")
	if e == nil && (f < 0 || f > hmMax) {
		e = z.custom("hmStart", msgHM)
	}
	return f, e
}

// sort is num().int(msg).min(0, msg).max(999, msg).
func (z zod) sort(m map[string]any) (int16, *huma.ErrorDetail) {
	f, e := z.number(m, "sort")
	if e == nil {
		e = z.intIn("sort", f, sortMin, sortMax, msgSort)
	}
	if e != nil {
		return 0, e
	}
	return int16(f), nil
}

// optText is z.string().trim().max(max, "Terlalu panjang.").nullable().
func (z zod) optText(m map[string]any, key string, limit int) (*string, *huma.ErrorDetail) {
	if null(m, key) {
		return nil, nil
	}
	s, e := z.str(m, key)
	if e != nil {
		return nil, e
	}
	s = jsstr.Trim(s)
	if jsstr.CodePoints(s) > limit {
		return nil, z.custom(key, msgTooLong)
	}
	return &s, nil
}

// text is z.string().trim().min(2, minMsg).max(limit, "Terlalu panjang.").
func (z zod) text(m map[string]any, key, minMsg string, limit int) (string, *huma.ErrorDetail) {
	s, e := z.str(m, key)
	if e != nil {
		return "", e
	}
	s = jsstr.Trim(s)
	switch n := jsstr.CodePoints(s); {
	case n < nameMin:
		return "", z.custom(key, minMsg)
	case n > limit:
		return "", z.custom(key, msgTooLong)
	}
	return s, nil
}

// nik is z.string().trim().toUpperCase().regex(NIK, msg).nullable(): the NIK of the employee, upper case.
func (z zod) nik(m map[string]any) (*string, *huma.ErrorDetail) {
	if null(m, "employeeNo") {
		return nil, nil
	}
	s, e := z.idString(m, "employeeNo", nikRe, msgNIK)
	if e != nil {
		return nil, e
	}
	return &s, nil
}

// simperExpiry is z.string().regex(/^\d{4}-\d{2}-\d{2}$/, msg).nullable(): no trim.
func (z zod) simperExpiry(m map[string]any) (*string, *huma.ErrorDetail) {
	if null(m, "simperExpiry") {
		return nil, nil
	}
	s, e := z.str(m, "simperExpiry")
	if e != nil {
		return nil, e
	}
	if !dateRe.MatchString(s) {
		return nil, z.custom("simperExpiry", msgDate)
	}
	return &s, nil
}

// pin is z.string().regex(/^\d{4,6}$/, msg), with .nullable() for an update (null keeps the old PIN).
func (z zod) pin(m map[string]any, nullable bool) (*string, *huma.ErrorDetail) {
	if nullable && null(m, "pin") {
		return nil, nil
	}
	s, e := z.str(m, "pin")
	if e != nil {
		return nil, e
	}
	if !pinRe.MatchString(s) {
		return nil, z.custom("pin", msgPIN)
	}
	return &s, nil
}

// expectUpdatedAt is z.iso.datetime({ offset: true }).optional(): a missing key is fine, null is not.
func (z zod) expectUpdatedAt(m map[string]any) (*string, *huma.ErrorDetail) {
	v, present := m[keyUpdated]
	if !present {
		return nil, nil
	}
	s, ok := v.(string)
	if !ok {
		return nil, z.invalidType(keyUpdated, typeString, v, true)
	}
	if !updatedAtRe.MatchString(s) {
		return nil, z.issue(keyUpdated, "tanggal dan waktu format ISO tidak valid", "Invalid ISO datetime")
	}
	return &s, nil
}

// into stores a parsed value in dst and passes the issue through, so a step reads `into(&in.Name)(z.name(m))`.
func into[T any](dst *T) func(T, *huma.ErrorDetail) *huma.ErrorDetail {
	return func(v T, e *huma.ErrorDetail) *huma.ErrorDetail {
		if e == nil {
			*dst = v
		}
		return e
	}
}

// run applies the steps in schema order: the first issue is the answer, like `err.issues[0]`.
func run(steps ...func() *huma.ErrorDetail) []error {
	for _, step := range steps {
		if e := step(); e != nil {
			return []error{e}
		}
	}
	return nil
}

// ---- the schemas ----

// unit is unitCreateSchema (create) or unitUpdateSchema.
func (z zod) unit(raw []byte, create bool) (UnitInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return UnitInput{}, errs
	}
	var in UnitInput
	var steps []func() *huma.ErrorDetail
	if create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.ID)(z.idString(m, "id", unitIDRe, msgUnitID)) })
	}
	steps = append(steps,
		func() *huma.ErrorDetail { return into(&in.ModelID)(z.customString(m, "modelId", msgModel)) },
		func() *huma.ErrorDetail { return into(&in.Year)(z.year(m)) },
		func() *huma.ErrorDetail { return into(&in.HmStart)(z.hmStart(m)) },
		func() *huma.ErrorDetail { return into(&in.GpsImei)(z.optText(m, "gpsImei", imeiMax)) },
		func() *huma.ErrorDetail { return into(&in.FuelFlowMeter)(z.optText(m, "fuelFlowMeter", imeiMax)) },
		func() *huma.ErrorDetail { return into(&in.Dashcam)(z.optText(m, "dashcam", imeiMax)) },
		func() *huma.ErrorDetail { return into(&in.Tablet)(z.optText(m, "tablet", imeiMax)) },
		func() *huma.ErrorDetail { return into(&in.IsActive)(z.boolean(m, "isActive")) },
	)
	if !create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.ExpectUpdatedAt)(z.expectUpdatedAt(m)) })
	}
	if errs := run(steps...); errs != nil {
		return UnitInput{}, errs
	}
	return in, nil
}

// operator is operatorCreateSchema (create) or operatorUpdateSchema, with the refine that a SIMPER number needs its
// expiry. The refine runs after the fields, so it only speaks when they are all fine.
func (z zod) operator(raw []byte, create bool) (OperatorInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return OperatorInput{}, errs
	}
	var in OperatorInput
	var steps []func() *huma.ErrorDetail
	if create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.ID)(z.idString(m, "id", operatorIDRe, msgOperatorID)) })
	}
	steps = append(steps,
		func() *huma.ErrorDetail { return into(&in.Name)(z.text(m, "name", msgName, operatorMax)) },
		func() *huma.ErrorDetail { return into(&in.EmployeeNo)(z.nik(m)) },
		func() *huma.ErrorDetail { return into(&in.Crew)(z.enum(m, "crew", operatorCrews, msgCrew)) },
		func() *huma.ErrorDetail { return into(&in.Role)(z.enum(m, "role", operatorRoles, msgRole)) },
		func() *huma.ErrorDetail { return into(&in.Title)(z.optText(m, "title", titleMax)) },
		func() *huma.ErrorDetail { return into(&in.SimperNumber)(z.optText(m, "simperNumber", imeiMax)) },
		func() *huma.ErrorDetail { return into(&in.SimperPermits)(z.optText(m, "simperPermits", permitsMax)) },
		func() *huma.ErrorDetail { return into(&in.SimperExpiry)(z.simperExpiry(m)) },
		func() *huma.ErrorDetail { return into(&in.IsActive)(z.boolean(m, "isActive")) },
		func() *huma.ErrorDetail { return into(&in.PIN)(z.pin(m, !create)) },
	)
	if !create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.ExpectUpdatedAt)(z.expectUpdatedAt(m)) })
	}
	if errs := run(steps...); errs != nil {
		return OperatorInput{}, errs
	}
	// simperComplete: no number, or an expiry
	if in.SimperNumber != nil && *in.SimperNumber != "" && (in.SimperExpiry == nil || *in.SimperExpiry == "") {
		return OperatorInput{}, []error{z.custom("simperExpiry", msgSimperExpiry)}
	}
	return in, nil
}

// delayCode is delayCodeCreateSchema (create) or delayCodeUpdateSchema.
func (z zod) delayCode(raw []byte, create bool) (DelayCodeInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return DelayCodeInput{}, errs
	}
	var in DelayCodeInput
	var steps []func() *huma.ErrorDetail
	if create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.Code)(z.idString(m, "code", delayCodeRe, msgDelayCode)) })
	}
	steps = append(steps,
		func() *huma.ErrorDetail {
			return into(&in.Category)(z.enum(m, "category", delayCategories, msgCategory))
		},
		func() *huma.ErrorDetail { return into(&in.Name)(z.text(m, "name", msgName, delayNameMax)) },
		func() *huma.ErrorDetail { return into(&in.Pinned)(z.boolDefault(m, "pinned")) },
		func() *huma.ErrorDetail { return into(&in.IsActive)(z.boolean(m, "isActive")) },
	)
	if errs := run(steps...); errs != nil {
		return DelayCodeInput{}, errs
	}
	return in, nil
}

// quickMessage is quickMessageCreateSchema (create) or quickMessageUpdateSchema.
func (z zod) quickMessage(raw []byte, create bool) (QuickMessageInput, []error) {
	m, errs := z.object(raw)
	if errs != nil {
		return QuickMessageInput{}, errs
	}
	var in QuickMessageInput
	var steps []func() *huma.ErrorDetail
	if create {
		steps = append(steps, func() *huma.ErrorDetail { return into(&in.Code)(z.idString(m, "code", quickCodeRe, msgQuickCode)) })
	}
	steps = append(steps,
		func() *huma.ErrorDetail { return into(&in.Kind)(z.enum(m, "kind", quickKinds, msgKind)) },
		func() *huma.ErrorDetail { return into(&in.Text)(z.text(m, "text", msgText, quickTextMax)) },
		func() *huma.ErrorDetail { return into(&in.Sort)(z.sort(m)) },
		func() *huma.ErrorDetail { return into(&in.IsActive)(z.boolean(m, "isActive")) },
	)
	if errs := run(steps...); errs != nil {
		return QuickMessageInput{}, errs
	}
	return in, nil
}
