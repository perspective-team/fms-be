package tablet

import (
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
)

// Patterns of S:domain-enums.ts UNIT_ID_RE, OPERATOR_ID_RE and the login PIN (M:tablet/tablet.schema.ts).
var (
	unitIDRe     = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)
	operatorIDRe = regexp.MustCompile(`^(?:OPR-W?\d{4}|STF-\d{2})$`)
	pinRe        = regexp.MustCompile(`^\d{4,6}$`)
)

// Custom zod messages of tablet.schema.ts.
const (
	msgUnitID     = "Kode unit tidak valid"
	msgOperatorID = "Operator tidak valid"
	msgPin        = "PIN berupa 4 sampai 6 angka"
	// missingKey is what zod reports as received for a missing body key or path value.
	missingKey = "undefined"
)

// zodMissing is zod's own invalid_type text for a value that is not there (`undefined` for a missing key, `null`
// for URLSearchParams.get of a missing query), in the request language.
func zodMissing(loc i18n.Locale, received string) string {
	if loc == i18n.LocaleEN {
		return "Invalid input: expected string, received " + received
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

// firstIssue is zod's first issue over the rules in order, as one Huma error detail (nil when all pass). The
// message is final (translated); httpx keeps a message it does not recognise.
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

// TabletLoginBody is loginSchema. The fields are optional to Huma so the missing key and the pattern are reported by
// Resolve with zod's texts, in key order; a value of the wrong type is still refused by Huma first.
type TabletLoginBody struct {
	UnitID     *string `json:"unitId,omitempty" doc:"Required. Unit code, for example DT-101 (UNIT_ID_RE)."`
	OperatorID *string `json:"operatorId,omitempty" doc:"Required. Operator id, for example OPR-1001 (^(?:OPR-W?\\d{4}|STF-\\d{2})$)."`
	Pin        *string `json:"pin,omitempty" doc:"Required. 4 to 6 digits."`
}

// Resolve applies the three regex checks of loginSchema with their own messages.
func (b *TabletLoginBody) Resolve(ctx huma.Context) []error {
	return firstIssue(ctx,
		stringRule{"body.unitId", b.UnitID, missingKey, unitIDRe, msgUnitID},
		stringRule{"body.operatorId", b.OperatorID, missingKey, operatorIDRe, msgOperatorID},
		stringRule{"body.pin", b.Pin, missingKey, pinRe, msgPin},
	)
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

// RosterInput is GET /api/tablet/roster?unit=: `tabletUnitIdSchema.parse(searchParams.get('unit'))`, a bare parse,
// so the message has no "(path)".
type RosterInput struct {
	Unit string `query:"unit" doc:"Unit code (required), for example DT-101."`
}

// Resolve checks the unit like the old parse (a missing unit is received null).
func (*RosterInput) Resolve(ctx huma.Context) []error {
	return firstIssue(ctx, stringRule{"", queryValue(ctx, "unit"), "null", unitIDRe, msgUnitID})
}

// RosterPhotoInput is GET /api/tablet/operators/{id}/photo?unit=: the unit is parsed first, then the id
// (tablet.controller.ts:30), both bare parses.
type RosterPhotoInput struct {
	ID   string `path:"id" doc:"Operator id, for example OPR-1001."`
	Unit string `query:"unit" doc:"Unit code of the login screen (required)."`
}

// Resolve checks the unit, then the operator id.
func (in *RosterPhotoInput) Resolve(ctx huma.Context) []error {
	return firstIssue(ctx,
		stringRule{"", queryValue(ctx, "unit"), "null", unitIDRe, msgUnitID},
		stringRule{"", &in.ID, missingKey, operatorIDRe, msgOperatorID},
	)
}

// ---- work flow bodies (Task 9) ----
//
// Each body is the zod schema of M:tablet/tablet.schema.ts. Huma checks the JSON types, bounds and patterns its tags can
// express (httpx renders them as zod text); Resolve reports what zod said in its own words: a missing key, a custom
// message, a check after .trim(), a record key. Huma's issues come first, then the first Resolve issue in key order, so
// a body with several bad fields can name another field than zod did (normal clients never send one).
// shortcut: a wrong JSON type on a field with a custom zod error (hm, honest) gets zod's default text, not the custom one;
// upgrade by typing those fields `any` if a client ever sends one.

var p2hKeyRe = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)

// Zod texts of the work flow bodies (Indonesian; en.go has zod's English for the default ones).
const (
	maxSafeInt     = 1<<53 - 1 // Number.MAX_SAFE_INTEGER
	msgHMStart     = "Isi horse meter awal dulu"
	msgHMEnd       = "Isi horse meter akhir dulu"
	msgHonest      = `Centang "Saya menjawab dengan jujur" dulu`
	msgStatusRef   = "Status ini tidak bisa dipilih dari tablet"
	msgInvalidKey  = "Kunci tidak valid di record"
	msgNoRecord    = "Input tidak valid: diharapkan record, diterima undefined"
	msgNoObject    = "Input tidak valid: diharapkan object, diterima undefined"
	msgNoBoolean   = "Input tidak valid: diharapkan boolean, diterima undefined"
	msgNoString    = "Input tidak valid: diharapkan string, diterima undefined"
	maxReasonLen   = 200
	maxP2HNoteLen  = 300
	maxBdNoteLen   = 500
	unitStatusEnum = "operating,delay,standby,breakdown,maintenance,offline" // S:domain-enums.ts UNIT_STATUSES
)

// issue is one zod issue at a body path, the text through the dictionary.
func issue(ctx huma.Context, path, text string) []error {
	return []error{&huma.ErrorDetail{Location: "body." + path, Message: i18n.Tr(ctx.Context(), text)}}
}

// tooLong is zod's `.max(n)` issue in the Huma words httpx renders as zod text.
func tooLong(path string, n int) []error {
	return []error{&huma.ErrorDetail{Location: "body." + path, Message: "expected length <= " + strconv.Itoa(n)}}
}

// trimMax is `z.string().trim().max(n)`: v is trimmed in place, nil when it fits.
func trimMax(v *string, path string, n int) []error {
	if v == nil {
		return nil
	}
	*v = jsstr.Trim(*v)
	if jsstr.CodePoints(*v) > n {
		return tooLong(path, n)
	}
	return nil
}

// P2HBody is p2hSchema: items (all form items, true = safe), reasons per X item, the HM start, a note.
type P2HBody struct {
	Items   map[string]bool   `json:"items,omitempty" doc:"Required. Every item of the unit's P2H form, true = safe, false = X. Keys ^[a-z0-9_]{1,16}$."`
	Reasons map[string]string `json:"reasons,omitempty" doc:"Reason per X item (trimmed, at most 200 characters), required for every X item."`
	HM      *float64          `json:"hm,omitempty" minimum:"0" maximum:"999999.9" doc:"Required. HM start read from the unit's HM meter (hours)."`
	Note    *string           `json:"note,omitempty" doc:"Optional note, trimmed, at most 300 characters."`
}

// Resolve reports the zod issues of p2hSchema in key order; record keys in sorted order (zod: JSON key order).
func (b *P2HBody) Resolve(ctx huma.Context) []error {
	if b.Items == nil {
		return issue(ctx, "items", msgNoRecord)
	}
	for _, k := range slices.Sorted(maps.Keys(b.Items)) {
		if !p2hKeyRe.MatchString(k) {
			return issue(ctx, "items."+k, msgInvalidKey)
		}
	}
	if b.Reasons == nil {
		b.Reasons = map[string]string{} // .default({})
	}
	for _, k := range slices.Sorted(maps.Keys(b.Reasons)) {
		if !p2hKeyRe.MatchString(k) {
			return issue(ctx, "reasons."+k, msgInvalidKey)
		}
		v := b.Reasons[k]
		if errs := trimMax(&v, "reasons."+k, maxReasonLen); errs != nil {
			return errs
		}
		b.Reasons[k] = v
	}
	if b.HM == nil {
		return issue(ctx, "hm", msgHMStart)
	}
	return trimMax(b.Note, "note", maxP2HNoteLen)
}

// FitAnswersBody is the answers object of fitCheckSchema: all four questions are required.
type FitAnswersBody struct {
	Slept6h    *bool `json:"slept6h,omitempty" doc:"Required. Slept 6 hours or more."`
	Medication *bool `json:"medication,omitempty" doc:"Required. Taking medication."`
	Problem    *bool `json:"problem,omitempty" doc:"Required. Has a problem."`
	Ready      *bool `json:"ready,omitempty" doc:"Required. Ready to work."`
}

// FitCheckBody is fitCheckSchema: the answers and the honesty statement, which must be true.
type FitCheckBody struct {
	Answers *FitAnswersBody `json:"answers,omitempty" doc:"Required. Fit to work answers."`
	Honest  *bool           `json:"honest,omitempty" doc:"Required, must be true (\"Saya menjawab dengan jujur\")."`
}

// Resolve reports a missing answer, then `z.literal(true)` of honest with its own message.
func (b *FitCheckBody) Resolve(ctx huma.Context) []error {
	if b.Answers == nil {
		return issue(ctx, "answers", msgNoObject)
	}
	for _, q := range []struct {
		key string
		v   *bool
	}{{"slept6h", b.Answers.Slept6h}, {"medication", b.Answers.Medication}, {"problem", b.Answers.Problem}, {"ready", b.Answers.Ready}} {
		if q.v == nil {
			return issue(ctx, "answers."+q.key, msgNoBoolean)
		}
	}
	if b.Honest == nil || !*b.Honest {
		return issue(ctx, "honest", msgHonest)
	}
	return nil
}

// ShiftEndBody is shiftEndSchema: the HM end and the confirmation of a large HM gap.
type ShiftEndBody struct {
	HM              *float64 `json:"hm,omitempty" minimum:"0" maximum:"999999.9" doc:"Required. HM end read from the unit's HM meter (hours)."`
	ConfirmLargeGap *bool    `json:"confirmLargeGap,omitempty" doc:"The operator saw the large HM gap warning and still closes the session (default false)."`
}

// Resolve reports a missing HM end with the old message.
func (b *ShiftEndBody) Resolve(ctx huma.Context) []error {
	if b.HM == nil {
		return issue(ctx, "hm", msgHMEnd)
	}
	return nil
}

// StatusBody is statusSchema.
type StatusBody struct {
	Status     *string `json:"status,omitempty" enum:"operating,delay,standby,breakdown,maintenance,offline" doc:"Required. New status; offline and breakdown cannot be chosen on the tablet."`
	ReasonCode *string `json:"reasonCode,omitempty" nullable:"true" pattern:"^[SDMFRP]\\d{2}$" doc:"Required, may be null. Delay code of the status (standby and delay need one)."`
}

// StatusInput is POST /api/tablet/status; the raw body tells a missing reasonCode (zod: required) from null.
type StatusInput struct {
	RawBody []byte
	Body    StatusBody
}

// Resolve reports a missing status like the zod enum, the refine message, then a missing reasonCode.
func (in *StatusInput) Resolve(ctx huma.Context) []error {
	b := in.Body
	if b.Status == nil {
		return []error{&huma.ErrorDetail{
			Location: "body.status", Message: `expected value to be one of "` + strings.ReplaceAll(unitStatusEnum, ",", ", ") + `"`, Value: "",
		}}
	}
	if *b.Status == string(mining.StatusOffline) || *b.Status == string(mining.StatusBreakdown) {
		return issue(ctx, "status", msgStatusRef)
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(in.RawBody, &keys) == nil {
		if _, ok := keys["reasonCode"]; !ok {
			return issue(ctx, "reasonCode", msgNoString)
		}
	}
	return nil
}

// TabletBreakdownBody is tabletBreakdownSchema.
type TabletBreakdownBody struct {
	CategoryCode *string `json:"categoryCode,omitempty" pattern:"^B\\d{2}$" doc:"Required. Breakdown category, for example B01; B09 (Lainnya) needs a note of 3 characters."`
	Note         *string `json:"note,omitempty" doc:"Optional description, trimmed, at most 500 characters."`
}

// Resolve reports a missing category and a note over 500 characters after the trim.
func (b *TabletBreakdownBody) Resolve(ctx huma.Context) []error {
	if b.CategoryCode == nil {
		return issue(ctx, "categoryCode", msgNoString)
	}
	return trimMax(b.Note, "note", maxBdNoteLen)
}

// OrderAckInput is POST /api/tablet/orders/{id}/ack: `idSchema.parse(id)`, a bare z.coerce.number().int().positive(),
// after requireTablet (the route checked the session first).
type OrderAckInput struct {
	ID string `path:"id" doc:"Dispatch order id (a positive integer)."`
	id int64
}

// Resolve is Number(id), then the int and positive checks, in the Huma words httpx renders as zod text without a path.
// shortcut: JS Number also reads hex ("0x1A") and "Infinity"; those are NaN here. Upgrade if a client sends them.
func (in *OrderAckInput) Resolve(_ huma.Context) []error {
	s := jsstr.Trim(in.ID)
	n, err := strconv.ParseFloat(s, 64)
	switch {
	case s == "":
		n, err = 0, nil
	case err != nil || math.IsInf(n, 0) || strings.ContainsAny(s, "xXnN_"):
		return []error{&huma.ErrorDetail{Message: "invalid integer", Value: "not a number"}} // httpx: received NaN
	}
	switch {
	case n != math.Trunc(n):
		return []error{&huma.ErrorDetail{Message: "invalid integer", Value: s}}
	case n > maxSafeInt: // zod .int() is a safe-integer check, before .positive()
		return []error{&huma.ErrorDetail{Message: "expected number <= 9007199254740991"}}
	case n < -maxSafeInt:
		return []error{&huma.ErrorDetail{Message: "expected number >= -9007199254740991"}}
	case n <= 0:
		return []error{&huma.ErrorDetail{Message: "expected number > 0"}}
	}
	in.id = int64(n)
	return nil
}
