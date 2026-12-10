package zodx

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsstr"
)

// What zod reports as received for a value that is not there: a missing body key or path value, and
// URLSearchParams.get of a missing query key.
const (
	MissingKey   = "undefined"
	MissingQuery = "null"
)

// StringRule is one zod `z.string().regex(re, msg)` check of a Huma Resolve method.
type StringRule struct {
	Location string // Huma location; "" for a bare schema.parse (the old message then has no "(path)")
	Value    *string
	Missing  string // what zod reports as received when Value is nil (MissingKey or MissingQuery)
	Re       *regexp.Regexp
	Msg      string
}

// FirstIssue is zod's first issue over the rules in order, as one Huma error detail (nil when all pass). The message is
// final (translated); httpx keeps a message it does not recognise.
func FirstIssue(ctx huma.Context, rules ...StringRule) []error {
	c := ctx.Context()
	for _, r := range rules {
		var text string
		switch {
		case r.Value == nil:
			text = InvalidType(TypeString, r.Missing).Text(c)
		case !r.Re.MatchString(*r.Value):
			text = i18n.Tr(c, r.Msg)
		default:
			continue
		}
		return []error{&huma.ErrorDetail{Location: r.Location, Message: text}}
	}
	return nil
}

// BodyIssue is one zod issue at a body path with a custom message, the text through the dictionary.
func BodyIssue(ctx huma.Context, path, text string) []error {
	return []error{&huma.ErrorDetail{Location: Body + "." + path, Message: i18n.Tr(ctx.Context(), text)}}
}

// QueryValue is URLSearchParams.get: nil when the key is absent.
func QueryValue(ctx huma.Context, key string) *string {
	u := ctx.URL()
	q := u.Query()
	if !q.Has(key) {
		return nil
	}
	v := q.Get(key)
	return &v
}

// PositiveID is `z.coerce.number().int().positive()` of a path segment, with the messages in the Huma words httpx renders
// as zod text without a path (ParseID gives the finished zod text instead).
// shortcut: JS Number also reads hex ("0x1A") and "Infinity"; those are NaN here. Upgrade if a client sends them.
func PositiveID(raw string) (int64, []error) {
	s := jsstr.Trim(raw)
	n, err := strconv.ParseFloat(s, 64)
	switch {
	case s == "":
		n, err = 0, nil
	case err != nil || math.IsInf(n, 0) || strings.ContainsAny(s, "xXnN_"):
		return 0, []error{&huma.ErrorDetail{Message: "invalid integer", Value: "not a number"}} // httpx: received NaN
	}
	switch {
	case n != math.Trunc(n):
		return 0, []error{&huma.ErrorDetail{Message: "invalid integer", Value: s}}
	case n > MaxSafeInt: // zod .int() is a safe-integer check, before .positive()
		return 0, []error{&huma.ErrorDetail{Message: "expected number <= 9007199254740991"}}
	case n < -MaxSafeInt:
		return 0, []error{&huma.ErrorDetail{Message: "expected number >= -9007199254740991"}}
	case n <= 0:
		return 0, []error{&huma.ErrorDetail{Message: "expected number > 0"}}
	}
	return int64(n), nil
}
