package breakdown

// Request parsing of the control room routes. The old backend parsed with zod and showed the first issue as
// "Data yang dikirim tidak valid (path): text." (M:breakdowns/breakdowns.schema.ts, A:server/http.ts). A discriminated
// union (the update body) and a field that is "any JSON value" cannot be described to Huma without Huma's own texts and
// order, so the body is taken as a plain JSON object and every check runs here, in zod's order, with zod's words in both
// languages. The Huma error detail carries the final text; httpx only adds the "(path)" from its Location.

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/zodx"
)

var (
	// unitIDRe is UNIT_ID_RE and categoryRe the `^B\d{2}$` of the category checks (S:domain-enums.ts).
	unitIDRe    = regexp.MustCompile(`^[A-Z0-9]{1,10}(?:[ -][A-Z0-9]{1,8}){1,3}$`)
	categoryRe  = regexp.MustCompile(`^B\d{2}$`)
	isoDateTime = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|` +
		`\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))` +
		`T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-](?:[01]\d|2[0-3]):[0-5]\d)$`) // z.iso.datetime({ offset: true })
)

const (
	maxAssigneeLen = 80 // maxNoteLen (500) is in api_service.go
	maxHM          = 999_999.9
	// actionKey is the discriminator of the update body.
	actionKey = "action"
)

// updateActions are the discriminator values in schema order (the English issue lists them).
var updateActions = []string{ActionAcknowledge, ActionDispatch, ActionStartRepair, ActionResolve, ActionSetETA, ActionSetCategory, ActionSetHM}

// object is a JSON object body.
type object map[string]any

// text is `z.string()` and the checks that follow: the key must be there (undefined) and a string.
func (o object) text(key string) (string, *zodx.Issue) {
	v, ok := o[key]
	if !ok {
		is := zodx.InvalidType(zodx.TypeString, "undefined")
		return "", &is
	}
	s, isString := v.(string)
	if !isString {
		is := zodx.InvalidType(zodx.TypeString, zodx.JSType(v))
		return "", &is
	}
	return s, nil
}

// trimmed is `z.string().trim().min(min).max(max)` (0 means no such check); trimming uses the JS whitespace set and
// lengths count code points. optional is `.optional()`: a missing key passes (null does not).
func (o object) trimmed(key string, minLen, maxLen int, optional bool) (string, bool, *zodx.Issue) {
	if _, ok := o[key]; !ok && optional {
		return "", false, nil
	}
	s, is := o.text(key)
	if is != nil {
		return "", false, is
	}
	s = jsstr.Trim(s)
	n := jsstr.CodePoints(s)
	switch {
	case minLen > 0 && n < minLen:
		b := zodx.StrBound(false, minLen)
		return "", false, &b
	case maxLen > 0 && n > maxLen:
		b := zodx.StrBound(true, maxLen)
		return "", false, &b
	}
	return s, true, nil
}

// matching is `z.string().regex(re, msg)`: msg is the custom message, translated here.
func (o object) matching(ctx context.Context, key string, re *regexp.Regexp, msg string) (string, *zodx.Issue) {
	s, is := o.text(key)
	if is != nil {
		return "", is
	}
	if !re.MatchString(s) {
		t := zodx.Custom(ctx, msg)
		return "", &t
	}
	return s, nil
}

// hm is `hmValue.nullable()` (+ `.optional()`): a number from 0 to 999999.9, or null. set tells a key that was sent.
func (o object) hm(key string, optional bool) (val *float64, set bool, is *zodx.Issue) {
	v, ok := o[key]
	if !ok {
		if optional {
			return nil, false, nil
		}
		t := zodx.InvalidType(zodx.TypeNumber, "undefined")
		return nil, false, &t
	}
	if v == nil {
		return nil, true, nil
	}
	n, isNum := v.(float64)
	var t zodx.Issue
	switch {
	case !isNum:
		t = zodx.InvalidType(zodx.TypeNumber, zodx.JSType(v))
	case n < 0:
		t = zodx.NumBound(zodx.TypeNumber, ">=", "0")
	case n > maxHM:
		t = zodx.NumBound(zodx.TypeNumber, "<=", strconv.FormatFloat(maxHM, 'f', -1, 64))
	default:
		return &n, true, nil
	}
	return nil, false, &t
}

// dateTime is `z.iso.datetime({ offset: true })`; the time is what `new Date(value)` reads.
func (o object) dateTime(key string) (time.Time, *zodx.Issue) {
	s, is := o.text(key)
	if is != nil {
		return time.Time{}, is
	}
	if t, ok := ParseDateTime(s); ok {
		return t, nil
	}
	bad := zodx.Issue{ID: "tanggal dan waktu format ISO tidak valid", EN: "Invalid ISO datetime"}
	return time.Time{}, &bad
}

// ParseDateTime reads a `z.iso.datetime({ offset: true })` value.
func ParseDateTime(s string) (time.Time, bool) {
	if !isoDateTime.MatchString(s) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// BreakdownCreateBody is the body of POST /api/breakdowns: a JSON object, checked in Resolve (createBreakdownSchema).
type BreakdownCreateBody map[string]any

// CreateRequest is POST /api/breakdowns. The route runs the access check first, then the body parse, like the old controller.
type CreateRequest struct {
	Body BreakdownCreateBody `doc:"Object with unitId (UNIT_ID_RE), categoryCode (^B\\d{2}$) and optional note (trimmed, at most 500 characters)."`
	in   CreateInput
}

// Resolve is createBreakdownSchema: unitId, categoryCode, note, the first issue wins.
func (r *CreateRequest) Resolve(ctx huma.Context) []error {
	c, o := ctx.Context(), object(r.Body)
	unit, is := o.matching(c, "unitId", unitIDRe, "Kode unit tidak valid")
	if is != nil {
		return is.At(c, zodx.Body, "unitId")
	}
	category, is := o.matching(c, "categoryCode", categoryRe, "Kategori breakdown tidak valid")
	if is != nil {
		return is.At(c, zodx.Body, "categoryCode")
	}
	note, has, is := o.trimmed("note", 0, maxNoteLen, true)
	if is != nil {
		return is.At(c, zodx.Body, "note")
	}
	r.in = CreateInput{UnitID: unit, CategoryCode: category}
	if has {
		r.in.Note = &note
	}
	return nil
}

// BreakdownUpdateBody is the body of PATCH /api/breakdowns/{id}: a JSON object, checked in Resolve (updateBreakdownSchema).
type BreakdownUpdateBody map[string]any

// UpdateRequest is PATCH /api/breakdowns/{id}. The old controller checked access, then the id, then the body.
type UpdateRequest struct {
	ID   string               `path:"id" doc:"Breakdown id (a positive integer)."`
	Body *BreakdownUpdateBody `doc:"Object with action: acknowledge | dispatch (assignee) | start_repair | resolve (note) | set_eta (etaAt, ISO time with offset) | set_category (categoryCode) | set_hm (hmAtReport, hmAtResolve)."`

	id int64
	in UpdateInput
}

// Resolve is breakdownIdSchema.parse(id), then updateBreakdownSchema. A body that is empty or not JSON is the 400 of
// parseJson (Huma reports the not-JSON case itself; this covers the empty body, and the nil body of both).
func (r *UpdateRequest) Resolve(ctx huma.Context) []error {
	c := ctx.Context()
	id, is := zodx.ParseID(r.ID)
	if is != nil {
		return is.At(c, zodx.Body, "")
	}
	r.id = id
	if r.Body == nil {
		// a nil body with content was the JSON `null`: zod's object issue, not parseJson's 400
		if hr, _ := humago.Unwrap(ctx); hr.ContentLength > 0 {
			return zodx.InvalidType(zodx.TypeObject, "null").At(c, zodx.Body, "")
		}
		return []error{apperr.BadRequest(i18n.Tr(c, "Body permintaan bukan JSON yang valid."))}
	}
	in, errs := parseUpdate(c, object(*r.Body))
	r.in = in
	return errs
}

// parseUpdate is updateBreakdownSchema: the discriminator, then the fields of that variant in schema order.
func parseUpdate(ctx context.Context, o object) (UpdateInput, []error) {
	action, _ := o[actionKey].(string)
	if !slices.Contains(updateActions, action) {
		quoted := make([]string, len(updateActions))
		for i, a := range updateActions {
			quoted[i] = "'" + a + "'"
		}
		is := zodx.Issue{ID: "Input tidak valid", EN: "Invalid discriminator value. Expected " + strings.Join(quoted, " | ")}
		return UpdateInput{}, is.At(ctx, zodx.Body, actionKey)
	}
	in := UpdateInput{Action: action}
	var (
		is   *zodx.Issue
		path string
	)
	switch action {
	case ActionDispatch:
		in.Assignee, _, is = o.trimmed("assignee", 1, maxAssigneeLen, false)
		path = "assignee"
	case ActionResolve:
		_, _, is = o.trimmed("note", 0, maxNoteLen, true)
		path = "note"
	case ActionSetETA:
		in.ETAAt, is = o.dateTime("etaAt")
		path = "etaAt"
	case ActionSetCategory:
		in.CategoryCode, is = o.matching(ctx, "categoryCode", categoryRe, "Kategori breakdown tidak valid")
		path = "categoryCode"
	case ActionSetHM:
		if in.HMAtReport, _, is = o.hm("hmAtReport", false); is != nil {
			return in, is.At(ctx, zodx.Body, "hmAtReport")
		}
		in.HMAtResolve.Val, in.HMAtResolve.Set, is = o.hm("hmAtResolve", true)
		path = "hmAtResolve"
	}
	if is != nil {
		return in, is.At(ctx, zodx.Body, path)
	}
	return in, nil
}

// SuggestionRequest is GET /api/breakdowns/{id}/suggestion: only the id is parsed.
type SuggestionRequest struct {
	ID string `path:"id" doc:"Breakdown id (a positive integer)."`
	id int64
}

// Resolve is breakdownIdSchema.parse(id).
func (r *SuggestionRequest) Resolve(ctx huma.Context) []error {
	id, is := zodx.ParseID(r.ID)
	if is != nil {
		return is.At(ctx.Context(), zodx.Body, "")
	}
	r.id = id
	return nil
}
