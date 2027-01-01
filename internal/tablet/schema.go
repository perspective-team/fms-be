package tablet

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/zodx"
)

// Patterns of S:domain-enums.ts UNIT_ID_RE, OPERATOR_ID_RE and the login PIN (M:tablet/tablet.schema.ts).
var (
	unitIDRe     = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)
	operatorIDRe = regexp.MustCompile(`^(?:OPR-[A-Z]?\d{4}|STF-\d{2})$`)
	pinRe        = regexp.MustCompile(`^\d{4,6}$`)
)

// Custom zod messages of tablet.schema.ts.
const (
	msgUnitID     = "Kode unit tidak valid"
	msgOperatorID = "Operator tidak valid"
	msgPin        = "PIN berupa 4 sampai 6 angka"
)

// TabletLoginBody is loginSchema. The fields are optional to Huma so the missing key and the pattern are reported by
// Resolve with zod's texts, in key order; a value of the wrong type is still refused by Huma first.
type TabletLoginBody struct {
	UnitID     *string `json:"unitId,omitempty" doc:"Required. Unit code, for example DT-101 (UNIT_ID_RE)."`
	OperatorID *string `json:"operatorId,omitempty" doc:"Required. Operator id, for example OPR-1001 (^(?:OPR-[A-Z]?\\d{4}|STF-\\d{2})$)."`
	Pin        *string `json:"pin,omitempty" doc:"Required. 4 to 6 digits."`
}

// Resolve applies the three regex checks of loginSchema with their own messages.
func (b *TabletLoginBody) Resolve(ctx huma.Context) []error {
	return zodx.FirstIssue(ctx,
		zodx.StringRule{Location: "body.unitId", Value: b.UnitID, Missing: zodx.MissingKey, Re: unitIDRe, Msg: msgUnitID},
		zodx.StringRule{Location: "body.operatorId", Value: b.OperatorID, Missing: zodx.MissingKey, Re: operatorIDRe, Msg: msgOperatorID},
		zodx.StringRule{Location: "body.pin", Value: b.Pin, Missing: zodx.MissingKey, Re: pinRe, Msg: msgPin},
	)
}

// RosterInput is GET /api/tablet/roster?unit=: `tabletUnitIdSchema.parse(searchParams.get('unit'))`, a bare parse,
// so the message has no "(path)".
type RosterInput struct {
	Unit string `query:"unit" doc:"Unit code (required), for example DT-101."`
}

// Resolve checks the unit like the old parse (a missing unit is received null).
func (*RosterInput) Resolve(ctx huma.Context) []error {
	return zodx.FirstIssue(ctx, zodx.StringRule{Value: zodx.QueryValue(ctx, "unit"), Missing: zodx.MissingQuery, Re: unitIDRe, Msg: msgUnitID})
}

// RosterPhotoInput is GET /api/tablet/operators/{id}/photo?unit=: the unit is parsed first, then the id
// (tablet.controller.ts:30), both bare parses.
type RosterPhotoInput struct {
	ID   string `path:"id" doc:"Operator id, for example OPR-1001."`
	Unit string `query:"unit" doc:"Unit code of the login screen (required)."`
}

// Resolve checks the unit, then the operator id.
func (in *RosterPhotoInput) Resolve(ctx huma.Context) []error {
	return zodx.FirstIssue(ctx,
		zodx.StringRule{Value: zodx.QueryValue(ctx, "unit"), Missing: zodx.MissingQuery, Re: unitIDRe, Msg: msgUnitID},
		zodx.StringRule{Value: &in.ID, Missing: zodx.MissingKey, Re: operatorIDRe, Msg: msgOperatorID},
	)
}

// ---- work flow bodies (Task 9) ----
//
// Each body is the zod schema of M:tablet/tablet.schema.ts. Huma checks the JSON types, bounds and patterns its tags can
// express (httpx renders them as zod text); Resolve reports what zod said in its own words: a missing key, a custom
// message, a check after .trim(), a record key. Huma's issues come first, then the first Resolve issue in key order, so
// a body with several bad fields can name another field than zod did (normal clients never send one).
// shortcut: a wrong JSON type on honest (custom zod error) gets zod's default text, not the custom one; upgrade like hm
// (a raw field checked in Resolve) if a client ever sends one.

var p2hKeyRe = regexp.MustCompile(`^[a-z0-9_]{1,16}$`)

// Zod texts of the work flow bodies (Indonesian; en.go has zod's English for the default ones).
const (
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

// itemsPath is the list of the P2H and of the waiting taps.
const itemsPath = "body.items"

// maxHM is `.max(999_999.9)` of the HM fields.
const maxHM = 999_999.9

// hmValue is `z.number().nonnegative().max(999_999.9)` on a decoded JSON value that was sent.
func hmValue(v any) (*float64, *zodx.Issue) {
	n, isNum := v.(float64)
	var is zodx.Issue
	switch {
	case !isNum:
		is = zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v))
	case n < 0:
		is = zodx.NumBound(zodx.TypeNumber, ">=", "0")
	case n > maxHM:
		is = zodx.NumBound(zodx.TypeNumber, "<=", strconv.FormatFloat(maxHM, 'f', -1, 64))
	default:
		return &n, nil
	}
	return nil, &is
}

// P2HBody is p2hSchema: items (all form items, true = safe), reasons per X item, the HM start, a note. items and hm
// are taken as they come and checked in Resolve: zod's words for a record, and a null hm is refused where a missing one
// is allowed.
type P2HBody struct {
	RawItems any               `json:"items,omitempty" doc:"Required. Object: every item of the unit's P2H form, true = safe, false = X. Keys ^[a-z0-9_]{1,16}$."`
	Reasons  map[string]string `json:"reasons,omitempty" doc:"Reason per X item (trimmed, at most 200 characters), required for every X item."`
	RawHM    json.RawMessage   `json:"hm,omitempty" doc:"Optional number 0 to 999999.9 (not null): HM start typed by the operator (hours). Left out: the system HM, the lastHm of the state."`
	Note     *string           `json:"note,omitempty" doc:"Optional note, trimmed, at most 300 characters."`
	Items    map[string]bool   `json:"-"` // RawItems after Resolve
	HM       *float64          `json:"-"` // RawHM after Resolve, nil when not sent
}

// Resolve reports the zod issues of p2hSchema in key order; record keys in sorted order (zod: JSON key order).
func (b *P2HBody) Resolve(ctx huma.Context) []error {
	// shortcut: `"items": null` decodes like a missing key, so it says "diterima undefined" where zod says null;
	// upgrade to json.RawMessage if a client ever sends null.
	if b.RawItems == nil {
		return zodx.BodyIssue(ctx, "items", msgNoRecord)
	}
	items, isObject := b.RawItems.(map[string]any)
	if !isObject {
		return []error{&huma.ErrorDetail{Location: itemsPath, Message: "expected record", Value: b.RawItems}}
	}
	b.Items = make(map[string]bool, len(items))
	for _, k := range slices.Sorted(maps.Keys(items)) {
		if !p2hKeyRe.MatchString(k) {
			return zodx.BodyIssue(ctx, "items."+k, msgInvalidKey)
		}
		ok, isBool := items[k].(bool)
		if !isBool {
			return []error{&huma.ErrorDetail{Location: "body.items." + k, Message: "expected boolean", Value: items[k]}}
		}
		b.Items[k] = ok
	}
	if b.Reasons == nil {
		b.Reasons = map[string]string{} // .default({})
	}
	for _, k := range slices.Sorted(maps.Keys(b.Reasons)) {
		if !p2hKeyRe.MatchString(k) {
			return zodx.BodyIssue(ctx, "reasons."+k, msgInvalidKey)
		}
		v := b.Reasons[k]
		if errs := trimMax(&v, "reasons."+k, maxReasonLen); errs != nil {
			return errs
		}
		b.Reasons[k] = v
	}
	if len(b.RawHM) > 0 {
		var v any
		_ = json.Unmarshal(b.RawHM, &v) // part of a body that was already decoded
		hm, is := hmValue(v)
		if is != nil {
			return is.At(ctx.Context(), zodx.Body, "hm")
		}
		b.HM = hm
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
		return zodx.BodyIssue(ctx, "answers", msgNoObject)
	}
	for _, q := range []struct {
		key string
		v   *bool
	}{{"slept6h", b.Answers.Slept6h}, {"medication", b.Answers.Medication}, {"problem", b.Answers.Problem}, {"ready", b.Answers.Ready}} {
		if q.v == nil {
			return zodx.BodyIssue(ctx, "answers."+q.key, msgNoBoolean)
		}
	}
	if b.Honest == nil || !*b.Honest {
		return zodx.BodyIssue(ctx, "honest", msgHonest)
	}
	return nil
}

// ShiftEndBody is shiftEndSchema: the HM end and the confirmation of a large HM gap, both optional.
type ShiftEndBody struct {
	HM              *float64 `json:"hm,omitempty" minimum:"0" maximum:"999999.9" doc:"HM end typed by the operator (hours), not null. Left out: the system HM, the hmEnd of the shift summary."`
	ConfirmLargeGap bool     `json:"confirmLargeGap,omitempty" doc:"The operator saw the large HM gap warning and still closes the session (default false)."`
}

// ShiftEndInput is POST /api/tablet/shift-end. The body is read raw: it may be empty (tablets of 15 Dec send none), and
// zod told null from missing.
type ShiftEndInput struct {
	RawBody []byte
	in      ShiftEndBody
}

// Resolve is parseJsonOrEmpty(req, shiftEndSchema): an empty or blank body is `{}`.
func (r *ShiftEndInput) Resolve(ctx huma.Context) []error {
	c := ctx.Context()
	if jsstr.Trim(string(r.RawBody)) == "" {
		return nil
	}
	var v any
	if json.Unmarshal(r.RawBody, &v) != nil {
		return []error{apperr.BadRequest(i18n.Tr(c, "Body permintaan bukan JSON yang valid."))}
	}
	o, isObject := v.(map[string]any)
	if !isObject {
		return zodx.InvalidType(zodx.TypeObject, zodx.JSType(v)).At(c, zodx.Body, "")
	}
	if raw, sent := o["hm"]; sent {
		hm, is := hmValue(raw)
		if is != nil {
			return is.At(c, zodx.Body, "hm")
		}
		r.in.HM = hm
	}
	if raw, sent := o["confirmLargeGap"]; sent {
		confirm, isBool := raw.(bool)
		if !isBool {
			return zodx.InvalidType("boolean", zodx.JSType(raw)).At(c, zodx.Body, "confirmLargeGap")
		}
		r.in.ConfirmLargeGap = confirm
	}
	return nil
}

// StatusBody is statusSchema.
type StatusBody struct {
	Status     *string `json:"status,omitempty" enum:"operating,delay,standby,breakdown,maintenance,offline" doc:"Required. New status; offline and breakdown cannot be chosen on the tablet."`
	ReasonCode *string `json:"reasonCode,omitempty" nullable:"true" pattern:"^[SDMFRP]\\d{2}$" doc:"Required, may be null. Delay code of the status (standby and delay need one)."`
	ClientID   *string `json:"clientId,omitempty" pattern:"^[\\w-]{8,64}$" doc:"Optional id made once per tap: a resend with the same id gets the first answer and changes nothing."`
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
		return zodx.BodyIssue(ctx, "status", msgStatusRef)
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(in.RawBody, &keys) == nil {
		if _, ok := keys["reasonCode"]; !ok {
			return zodx.BodyIssue(ctx, "reasonCode", msgNoString)
		}
	}
	return nil
}

// TabletBreakdownBody is tabletBreakdownSchema.
type TabletBreakdownBody struct {
	CategoryCode *string `json:"categoryCode,omitempty" pattern:"^B\\d{2}$" doc:"Required. Breakdown category, for example B01; B09 (Lainnya) needs a note of 3 characters."`
	Note         *string `json:"note,omitempty" doc:"Optional description, trimmed, at most 500 characters."`
	ClientID     *string `json:"clientId,omitempty" pattern:"^[\\w-]{8,64}$" doc:"Optional id made once per tap: a resend with the same id gets the first answer and changes nothing."`
}

// Resolve reports a missing category and a note over 500 characters after the trim.
func (b *TabletBreakdownBody) Resolve(ctx huma.Context) []error {
	if b.CategoryCode == nil {
		return zodx.BodyIssue(ctx, "categoryCode", msgNoString)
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
func (in *OrderAckInput) Resolve(_ huma.Context) []error {
	id, errs := zodx.PositiveID(in.ID)
	in.id = id
	return errs
}
