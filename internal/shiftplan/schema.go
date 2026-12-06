package shiftplan

import (
	"encoding/json"
	"math"
	"regexp"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/shift"
)

// The bodies are the zod schemas of M:shifts/shifts.schema.ts. Huma checks the JSON types; Resolve reports what zod said
// in its own words (a missing key, the custom hour text, the datetime and id checks), in key order. As in the tablet
// bodies, Huma's own issues come first, then the first Resolve issue.

// clockRe is the `clock` regex of shifts.schema.ts.
var clockRe = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// msgClock is the custom message of the `clock` regex (it has an English entry in the dictionary).
const msgClock = "Format jam HH:MM, contoh 06:00."

// datetimeRe is zod 4.6.7 `regexes.datetime({ offset: true })`, the check of `z.iso.datetime({ offset: true })`: a
// valid calendar date, `T`, hours:minutes:seconds with optional fraction, then `Z` or an offset.
var datetimeRe = regexp.MustCompile(`^(?:(?:\d\d[2468][048]|\d\d[13579][26]|\d\d0[48]|[02468][048]00|[13579][26]00)-02-29|` +
	`\d{4}-(?:(?:0[13578]|1[02])-(?:0[1-9]|[12]\d|3[01])|(?:0[469]|11)-(?:0[1-9]|[12]\d|30)|(?:02)-(?:0[1-9]|1\d|2[0-8])))` +
	`T(?:(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|([+-](?:[01]\d|2[0-3]):[0-5]\d)))$`)

// maxSafeInt is Number.MAX_SAFE_INTEGER (zod .int() is a safe integer check).
const maxSafeInt = 1<<53 - 1

// missing is zod's invalid_type text for a key that is not there, or is null where null is not allowed (Huma reads null
// into a nil pointer, so it never complains). English always says undefined (see httpx invalidType).
func missing(ctx huma.Context, keys map[string]json.RawMessage, field, expected string) []error {
	received := "undefined"
	if string(keys[field]) == "null" {
		received = "null"
	}
	text := "Input tidak valid: diharapkan " + expected + ", diterima " + received
	if i18n.LocaleFrom(ctx.Context()) == i18n.LocaleEN {
		text = "Invalid input: expected " + expected + ", received undefined"
	}
	return []error{&huma.ErrorDetail{Location: "body." + field, Message: text}}
}

// bodyKeys is the top level of the raw body; nil when it is not a JSON object (Huma has reported that already).
func bodyKeys(raw []byte) map[string]json.RawMessage {
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(raw, &keys)
	return keys
}

// ShiftChangeBody is shiftChangeSchema: the four hours of the new schedule. The fields are optional to Huma so a missing
// key gets zod's text.
type ShiftChangeBody struct {
	DSStart       *string `json:"dsStart,omitempty" doc:"Required. Start of the day shift, site time HH:MM (a multiple of 15 minutes)."`
	NSStart       *string `json:"nsStart,omitempty" doc:"Required. Start of the night shift, site time HH:MM."`
	DSIshomaStart *string `json:"dsIshomaStart,omitempty" doc:"Required. Start of the ISHOMA break of the day shift, HH:MM."`
	NSIshomaStart *string `json:"nsIshomaStart,omitempty" doc:"Required. Start of the ISHOMA break of the night shift, HH:MM."`
}

// check is the first issue of the four clock fields, zod order.
func (b *ShiftChangeBody) check(ctx huma.Context, keys map[string]json.RawMessage) []error {
	for _, f := range []struct {
		name string
		v    *string
	}{{"dsStart", b.DSStart}, {"nsStart", b.NSStart}, {"dsIshomaStart", b.DSIshomaStart}, {"nsIshomaStart", b.NSIshomaStart}} {
		switch {
		case f.v == nil:
			return missing(ctx, keys, f.name, "string")
		case !clockRe.MatchString(*f.v):
			return []error{&huma.ErrorDetail{Location: "body." + f.name, Message: i18n.Tr(ctx.Context(), msgClock)}}
		}
	}
	return nil
}

// input is the change the body holds, once check passed.
func (b *ShiftChangeBody) input() shift.ChangeInput {
	return shift.ChangeInput{DSStart: *b.DSStart, NSStart: *b.NSStart, DSIshomaStart: *b.DSIshomaStart, NSIshomaStart: *b.NSIshomaStart}
}

// PreviewInput is POST /api/shifts/preview; the raw body tells null from a missing key.
type PreviewInput struct {
	RawBody []byte
	Body    ShiftChangeBody
}

// Resolve reports the first zod issue of the body.
func (in *PreviewInput) Resolve(ctx huma.Context) []error {
	return in.Body.check(ctx, bodyKeys(in.RawBody))
}

// ShiftSaveBody is saveShiftChangeSchema: the change plus what the user saw in the preview. expectScheduledId is
// required but may be null, so it is an `any` field checked in Resolve.
type ShiftSaveBody struct {
	ShiftChangeBody
	ExpectTransitionStart *string `json:"expectTransitionStart,omitempty" doc:"Required. Start of the transition shift in the preview, ISO time with Z or an offset. A different value now means the shift changed: 409."`
	RawExpectScheduledID  any     `json:"expectScheduledId,omitempty" doc:"Required, may be null. Id of the scheduled change the user saw (a positive integer), null for none. A different one now: 409."`
}

// SaveInput is POST /api/shifts; the raw body tells a missing expectScheduledId from null.
type SaveInput struct {
	RawBody []byte
	Body    ShiftSaveBody

	expectStart *time.Time
	expectID    *int64
}

// Resolve reports the first zod issue of the body: the four hours, the datetime, then the id.
func (in *SaveInput) Resolve(ctx huma.Context) []error {
	b, keys := &in.Body, bodyKeys(in.RawBody)
	if errs := b.check(ctx, keys); errs != nil {
		return errs
	}
	if b.ExpectTransitionStart == nil {
		return missing(ctx, keys, "expectTransitionStart", "string")
	}
	if !datetimeRe.MatchString(*b.ExpectTransitionStart) {
		return []error{&huma.ErrorDetail{Location: "body.expectTransitionStart", Message: "expected string to be RFC 3339 date-time"}}
	}
	// The regex only lets well formed times through; time.Parse reads a fraction of any length. A parse error would be
	// JS NaN: the preview never matches.
	if t, err := time.Parse(time.RFC3339Nano, *b.ExpectTransitionStart); err == nil {
		in.expectStart = &t
	}

	if _, ok := keys["expectScheduledId"]; !ok {
		return missing(ctx, keys, "expectScheduledId", "number")
	}
	return in.checkScheduledID()
}

// checkScheduledID is `z.number().int().positive().nullable()` on the decoded value, in the Huma words httpx renders as
// zod text.
func (in *SaveInput) checkScheduledID() []error {
	v := in.Body.RawExpectScheduledID
	if v == nil {
		return nil
	}
	const loc = "body.expectScheduledId"
	n, isNum := v.(float64)
	switch {
	case !isNum:
		return []error{&huma.ErrorDetail{Location: loc, Message: "expected number", Value: v}}
	case n != math.Trunc(n):
		return []error{&huma.ErrorDetail{Location: loc, Message: "expected integer", Value: n}}
	case n > maxSafeInt: // .int() is a safe integer check, before .positive()
		return []error{&huma.ErrorDetail{Location: loc, Message: "expected number <= 9007199254740991"}}
	case n < -maxSafeInt:
		return []error{&huma.ErrorDetail{Location: loc, Message: "expected number >= -9007199254740991"}}
	case n <= 0:
		return []error{&huma.ErrorDetail{Location: loc, Message: "expected number > 0"}}
	}
	id := int64(n)
	in.expectID = &id
	return nil
}

// params is the service input of a body that passed Resolve.
func (in *SaveInput) params() SaveParams {
	return SaveParams{ChangeInput: in.Body.input(), ExpectTransitionStart: in.expectStart, ExpectScheduledID: in.expectID}
}
