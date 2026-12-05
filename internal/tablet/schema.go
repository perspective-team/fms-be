package tablet

import (
	"regexp"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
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
